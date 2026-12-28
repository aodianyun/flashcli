#!/usr/bin/env python3
"""Resolve and validate the exact release toolchain identity."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
LOCK_PATH = ROOT / "scripts" / "release_toolchain.lock.json"
VM_LOCK_PATH = ROOT / "tests" / "release" / "windows-vm" / "versions.lock"


class EnvironmentError(RuntimeError):
    pass


def _run(argv: list[str], *, timeout: float = 30) -> str:
    try:
        proc = subprocess.run(
            argv,
            capture_output=True,
            timeout=timeout,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
    except (OSError, subprocess.SubprocessError):
        return "missing"
    if proc.returncode != 0:
        return "missing"
    lines = [line.strip() for line in proc.stdout.splitlines() if line.strip()]
    return lines[0] if lines else "missing"


def _read_os_release() -> dict[str, str]:
    values: dict[str, str] = {}
    try:
        lines = Path("/etc/os-release").read_text(encoding="utf-8").splitlines()
    except OSError:
        return values
    for line in lines:
        if "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key] = value.strip().strip('"')
    return values


def _wsl_version() -> str:
    exe = shutil.which("wsl.exe")
    if not exe:
        return "missing"
    try:
        raw = subprocess.run([exe, "--version"], capture_output=True, timeout=30).stdout
    except (OSError, subprocess.SubprocessError):
        return "missing"
    for encoding in ("utf-16-le", "utf-8"):
        text = raw.decode(encoding, errors="ignore").replace("\x00", " ")
        match = re.search(r"\b\d+\.\d+\.\d+(?:\.\d+)?\b", text)
        if match:
            return match.group(0)
    return "missing"


def _inno_version() -> str:
    if os.name != "nt":
        return "n/a"
    try:
        import winreg

        roots = (
            winreg.HKEY_LOCAL_MACHINE,
            winreg.HKEY_CURRENT_USER,
        )
        paths = (
            r"Software\Microsoft\Windows\CurrentVersion\Uninstall",
            r"Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall",
        )
        for root in roots:
            for key_path in paths:
                try:
                    key = winreg.OpenKey(root, key_path)
                except OSError:
                    continue
                with key:
                    for index in range(winreg.QueryInfoKey(key)[0]):
                        name = winreg.EnumKey(key, index)
                        with winreg.OpenKey(key, name) as child:
                            try:
                                display = str(winreg.QueryValueEx(child, "DisplayName")[0])
                                version = str(winreg.QueryValueEx(child, "DisplayVersion")[0])
                            except OSError:
                                continue
                            if display.lower().startswith("inno setup"):
                                return version
    except (ImportError, OSError):
        pass
    return "missing"


def detect_role() -> str:
    if os.environ.get("FLASHCLI_TEST_WSL") == "1" or platform.system() == "Linux":
        info = _read_os_release()
        ident = info.get("ID", "linux")
        version = info.get("VERSION_ID", "unknown")
        return f"{ident}-{version}-amd64"
    if platform.system() == "Windows":
        return "windows-amd64"
    return f"{platform.system().lower()}-{platform.machine().lower()}"


def _normalized_python_version() -> str:
    return f"Python {platform.python_version()}"


def _uv_version() -> str:
    raw = _run(["uv", "--version"])
    match = re.search(r"\buv\s+(\d+\.\d+\.\d+)\b", raw)
    return match.group(1) if match else raw


def observe_components(role: str) -> dict[str, str]:
    if role.startswith("windows-"):
        return {
            "go": _run(["go", "version"]),
            "rustc": _run(["rustc", "--version"]),
            "cargo": _run(["cargo", "--version"]),
            "python": _normalized_python_version(),
            "uv": _uv_version(),
            "inno_setup": _inno_version(),
            "wsl_runtime": _wsl_version(),
            "git": _run(["git", "--version"]),
        }
    return {
        "go": _run(["go", "version"]),
        "rustc": _run(["rustc", "--version"]),
        "cargo": _run(["cargo", "--version"]),
        "python": _normalized_python_version(),
        "uv": _uv_version(),
        "dpkg": _run(["dpkg", "--version"]),
        "git": _run(["git", "--version"]),
    }


def load_lock(path: Path = LOCK_PATH) -> dict:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        raise EnvironmentError(f"cannot read toolchain lock {path}: {exc}") from exc
    if not isinstance(value, dict) or value.get("schema") != 1:
        raise EnvironmentError(f"unsupported toolchain lock schema: {path}")
    return value


def validate_components(role: str, components: dict[str, str], lock: dict | None = None) -> list[str]:
    lock = lock or load_lock()
    expected = (lock.get("roles") or {}).get(role)
    if not isinstance(expected, dict):
        return [f"toolchain role {role!r} is not pinned in scripts/release_toolchain.lock.json"]
    mismatches = []
    for key, wanted in sorted(expected.items()):
        actual = components.get(key, "missing")
        if actual != wanted:
            mismatches.append(f"{key}: expected {wanted!r}, observed {actual!r}")
    return mismatches


def vm_lock_digest(path: Path = VM_LOCK_PATH) -> str:
    try:
        return hashlib.sha256(path.read_bytes()).hexdigest()
    except OSError as exc:
        raise EnvironmentError(f"cannot read VM versions lock {path}: {exc}") from exc


def validate_vm_lock(actual_digest: str, lock: dict | None = None) -> list[str]:
    lock = lock or load_lock()
    expected = str(lock.get("vm_versions_lock_sha256") or "")
    if not expected:
        return ["scripts/release_toolchain.lock.json has no vm_versions_lock_sha256"]
    if actual_digest != expected:
        return [
            f"VM versions lock: expected {expected!r}, observed {actual_digest!r}"
        ]
    return []


def environment_identity(role: str | None = None, *, check: bool = True) -> dict:
    role = role or detect_role()
    lock = load_lock()
    components = observe_components(role)
    mismatches = validate_components(role, components, lock)
    actual_vm_digest = vm_lock_digest()
    mismatches.extend(validate_vm_lock(actual_vm_digest, lock))
    if check and mismatches:
        raise EnvironmentError(
            "release toolchain does not match the lock for " + role + ": " + "; ".join(mismatches)
        )
    lock_digest = hashlib.sha256(LOCK_PATH.read_bytes()).hexdigest()
    payload = {
        "role": role,
        "toolchain_lock_sha256": lock_digest,
        "vm_versions_lock_sha256": actual_vm_digest,
        "components": components,
    }
    digest = hashlib.sha256(
        json.dumps(payload, sort_keys=True, separators=(",", ":")).encode("utf-8")
    ).hexdigest()
    return {"digest": digest, **payload, "mismatches": mismatches}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--role")
    parser.add_argument("--no-check", action="store_true")
    args = parser.parse_args(argv)
    try:
        value = environment_identity(args.role, check=not args.no_check)
    except EnvironmentError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(value, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
