#!/usr/bin/env python3
"""Read-only environment checks used standalone and before profile execution."""

from __future__ import annotations

import argparse
import json
import os
import shlex
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
TESTS = ROOT / "tests"
if str(TESTS) not in sys.path:
    sys.path.insert(0, str(TESTS))
SCRIPTS = ROOT / "scripts"
if str(SCRIPTS) not in sys.path:
    sys.path.insert(0, str(SCRIPTS))

from support.capabilities import evaluate_requirements  # noqa: E402
from test_env_requirements import host_os, requirements_for  # noqa: E402
from test_environment import (  # noqa: E402
    activate_if_prepared,
    probe_python_environment,
)
from workspace_paths import apply_saved_env  # noqa: E402


NETWORK_REQUIREMENTS = {"network", "network_github", "python_index"}


def check_python_modules(
    root: Path, modules: tuple[str, ...]
) -> dict:
    """Reusable executable import check for dedicated venv selftests."""
    from test_environment import environment_python  # noqa: PLC0415

    probe = probe_python_environment(environment_python(root), modules)
    return {"ok": probe.ok, "missing": probe.missing, "detail": probe.detail}


def _wsl_kinds(profiles: list[str]) -> list[str]:
    kinds: list[str] = []
    if "install_smoke" in profiles or "release" in profiles:
        kinds.append("package")
    if any(name != "install_smoke" for name in profiles):
        kinds.append("gate")
    return kinds


def _wsl_profiles(kind: str, profiles: list[str]) -> list[str]:
    if kind == "package":
        return ["install_smoke"]
    native = [name for name in profiles if name not in {"install_smoke", "release"}]
    return native or ["gate"]


def _parse_wsl_check_result(
    kind: str, returncode: int, stdout: str, stderr: str
) -> dict:
    for line in reversed(stdout.splitlines()):
        try:
            payload = json.loads(line)
        except ValueError:
            continue
        if not isinstance(payload, dict) or "ok" not in payload:
            continue
        checks = payload.get("checks")
        failed = [
            item
            for item in (checks if isinstance(checks, list) else [])
            if isinstance(item, dict) and not item.get("ok")
        ]
        failed_requirements = [
            str(item.get("requirement")) for item in failed if item.get("requirement")
        ]
        if failed:
            output = "\n".join(
                f"MISSING {str(item.get('requirement', '')):<18} {item.get('detail', '')}"
                for item in failed
            )
        else:
            output = ""
            if not payload.get("ok") or returncode != 0:
                output = (stdout + stderr).strip()
        return {
            "kind": kind,
            "ok": bool(payload.get("ok")) and returncode == 0,
            "output": output,
            "failed_requirements": failed_requirements,
        }
    return {
        "kind": kind,
        "ok": returncode == 0,
        "output": (stdout + stderr).strip(),
        "failed_requirements": [],
    }


def _check_wsl_kind(
    kind: str, profiles: list[str], skip_gpu: bool, network: bool
) -> dict:
    from test_wsl_support import _wsl_base, _wsl_path, require_prepared_wsl  # noqa: PLC0415

    previous = os.environ.get("FLASHCLI_WSL_DISTRO")
    try:
        distro = require_prepared_wsl(kind)
        os.environ["FLASHCLI_WSL_DISTRO"] = distro
        root = _wsl_path()
        git_check = subprocess.run(
            [*_wsl_base(), "-e", "git", "-C", root, "rev-parse", "--show-toplevel"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
        git_root = git_check.stdout.strip().rstrip("/")
        if git_check.returncode != 0 or git_root != root.rstrip("/"):
            return {
                "kind": kind,
                "ok": False,
                "output": "WSL Git checkout check failed: "
                + (
                    git_check.stderr.strip()
                    or f"resolved {git_root or 'no checkout'}, expected {root}"
                ),
                "failed_requirements": [],
            }
        child_profiles = " ".join(shlex.quote(name) for name in _wsl_profiles(kind, profiles))
        flags = " --platform linux --json"
        if skip_gpu:
            flags += " --skip-gpu"
        if network:
            flags += " --network"
        command = (
            f"cd {shlex.quote(root)} && FLASHCLI_TEST_WSL=1 python3 scripts/test_env_check.py "
            f"{child_profiles}{flags}"
        )
        proc = subprocess.run(
            [*_wsl_base(), "-e", "bash", "-lc", command],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=600,
        )
        return _parse_wsl_check_result(
            kind, proc.returncode, proc.stdout, proc.stderr
        )
    except (OSError, subprocess.SubprocessError, RuntimeError, ValueError) as exc:
        return {
            "kind": kind,
            "ok": False,
            "output": str(exc),
            "failed_requirements": [],
        }
    finally:
        if previous is None:
            os.environ.pop("FLASHCLI_WSL_DISTRO", None)
        else:
            os.environ["FLASHCLI_WSL_DISTRO"] = previous


def _check_wsl(profiles: list[str], skip_gpu: bool, network: bool) -> list[dict]:
    results: list[dict] = []
    for kind in _wsl_kinds(profiles):
        results.append(_check_wsl_kind(kind, profiles, skip_gpu, network))
    return results


def check_environment(
    profiles: list[str],
    *,
    platform: str | None = None,
    skip_gpu: bool = False,
    with_wsl: bool = False,
    network: bool = False,
    no_build: bool = False,
) -> dict:
    """Check the union selected by one invocation without changing the host."""
    os_name, requirements, variants = requirements_for(
        profiles, os_name=platform, skip_gpu=skip_gpu
    )
    if not no_build and any(item.get("build_dev_bins") for item in variants):
        requirements = [item for item in requirements if item != "dev_bins"]
    if not network:
        requirements = [item for item in requirements if item not in NETWORK_REQUIREMENTS]
    checks = evaluate_requirements(requirements)
    wsl_checks = _check_wsl(profiles, skip_gpu, network) if with_wsl else []
    return {
        "profile": list(profiles),
        "platform": os_name,
        "network": network,
        "ok": all(item["ok"] for item in checks)
        and all(item["ok"] for item in wsl_checks),
        "checks": checks,
        "wsl": wsl_checks,
    }


def render_result(result: dict) -> None:
    print(f"[env-check] platform: {result['platform']}")
    for item in result["checks"]:
        state = "ok" if item["ok"] else "MISSING"
        print(
            f"[env-check] {state:<7} {item['requirement']:<18} "
            f"{item['detail']} ({item['seconds']:.2f}s)"
        )
    for item in result["wsl"]:
        print(f"[env-check] WSL {item['kind']}: {'ok' if item['ok'] else 'FAILED'}")
        if item["output"]:
            print(item["output"])
    print(f"[env-check] {'PASS' if result['ok'] else 'FAIL'}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="+", help="profile names, for example dev or release")
    parser.add_argument("--platform", choices=("linux", "windows"), default=None)
    parser.add_argument("--skip-gpu", action="store_true")
    parser.add_argument("--no-build", action="store_true")
    parser.add_argument(
        "--network",
        action="store_true",
        help="also probe live package indexes and external services",
    )
    parser.add_argument("--with-wsl", action="store_true")
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args(argv)
    if argv is None:
        try:
            activate_if_prepared(required=os.environ.get("FLASHCLI_TEST_WSL") != "1")
        except RuntimeError as exc:
            print(f"[env-check] {exc}", file=sys.stderr)
            return 2
    if args.with_wsl and host_os() != "windows":
        print("[env-check] --with-wsl is only valid on Windows", file=sys.stderr)
        return 2
    apply_saved_env(os.environ)
    try:
        result = check_environment(
            args.profiles,
            platform=args.platform,
            skip_gpu=args.skip_gpu,
            with_wsl=args.with_wsl,
            network=args.network,
            no_build=args.no_build,
        )
    except (OSError, ValueError) as exc:
        print(f"[env-check] {exc}", file=sys.stderr)
        return 2
    if args.json:
        print(json.dumps(result, ensure_ascii=False))
    else:
        render_result(result)
    if not result["ok"]:
        print(
            "[env-check] prepare the environment first: python scripts/test_env_prepare.py "
            + " ".join(args.profiles)
            + (" --with-wsl" if args.with_wsl else ""),
            file=sys.stderr,
        )
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
