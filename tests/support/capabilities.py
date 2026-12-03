"""Test-profile capability checks.

The runner calls :func:`missing_requirements` before collecting tests. A missing
capability is a hard error for the selected profile, never a skipped test.
"""

from __future__ import annotations

import importlib.util
import os
import platform
import shutil
import subprocess
import sys
from pathlib import Path

from support.paths import ROOT

_REQUIRED_MODULES = {
    "test_extras": ("fastapi", "uvicorn", "httpx", "websockets", "multipart"),
}


def _has_module(name: str) -> bool:
    return importlib.util.find_spec(name) is not None


def _has_gpu() -> bool:
    if shutil.which("nvidia-smi") is None:
        return False
    proc = subprocess.run(["nvidia-smi", "-L"], capture_output=True, text=True)
    return proc.returncode == 0 and "GPU" in proc.stdout


def _has_network() -> bool:
    import urllib.request

    try:
        with urllib.request.urlopen("https://flashhub.aodianyun.com/api/v1/models?page=1&page_size=1", timeout=15):
            return True
    except Exception:
        return False


def _has_network_github() -> bool:
    import urllib.request

    try:
        req = urllib.request.Request("https://github.com", method="HEAD")
        with urllib.request.urlopen(req, timeout=15):
            return True
    except Exception:
        return False


def _has_flashrt() -> bool:
    raw = os.environ.get("FLASHRT_INCLUDE_DIRS", "/app/FlashRT/runtime/include:/app/FlashRT/exec/include")
    return any((Path(d) / "flashrt" / "model_runtime.h").is_file() for d in raw.split(":") if d)


def _has_cargo() -> bool:
    if shutil.which("cargo") is not None:
        return True
    home = Path.home()
    candidates = [home / ".cargo" / "bin" / "cargo"]
    candidates += sorted((home / ".rustup" / "toolchains").glob("*/bin/cargo.exe"))
    return any(path.is_file() for path in candidates)


def _has_inno_setup() -> bool:
    if shutil.which("iscc") is not None or shutil.which("ISCC.exe") is not None:
        return True
    roots = [os.environ.get("ProgramFiles(x86)", ""), os.environ.get("ProgramFiles", "")]
    return any((Path(root) / "Inno Setup 6" / "ISCC.exe").is_file() for root in roots if root)


def missing_requirements(requirements: list[str]) -> list[str]:
    missing: list[str] = []
    for req in requirements:
        if req == "python":
            if sys.version_info < (3, 10):
                missing.append("python>=3.10")
        elif req == "go":
            if shutil.which("go") is None:
                missing.append("go>=1.24")
        elif req == "linux":
            if platform.system() != "Linux":
                missing.append("Linux (use WSL on Windows)")
        elif req == "windows":
            if platform.system() != "Windows":
                missing.append("Windows")
        elif req == "root":
            if not hasattr(os, "geteuid") or os.geteuid() != 0:
                missing.append("root")
        elif req == "gpu":
            if not _has_gpu():
                missing.append("NVIDIA GPU visible to nvidia-smi")
        elif req == "network":
            if not _has_network():
                missing.append("network access to FlashHub")
        elif req == "network_github":
            if not _has_network_github():
                missing.append("network access to github.com")
        elif req == "c_compiler":
            if not (shutil.which("cc") or shutil.which("gcc")):
                missing.append("C compiler (cc/gcc)")
        elif req == "flashrt":
            if not _has_flashrt():
                missing.append("FlashRT headers (set FLASHRT_INCLUDE_DIRS)")
        elif req == "test_extras":
            absent = [name for name in _REQUIRED_MODULES[req] if not _has_module(name)]
            if absent:
                missing.append("Python test extras: " + ", ".join(absent))
        elif req == "dev_bins":
            for name in ("flashcli-linux-amd64", "flashserver-linux-amd64"):
                if not (ROOT / "dist" / "go" / name).is_file():
                    missing.append(f"dist/go/{name}")
        elif req == "desktop_exe":
            if not (ROOT / "desktop" / "target" / "release" / "flashcli-desktop.exe").is_file():
                missing.append("desktop/target/release/flashcli-desktop.exe")
        elif req == "cargo":
            if not _has_cargo():
                missing.append("cargo")
        elif req == "dpkg":
            for tool in ("dpkg-deb", "dpkg-shlibdeps"):
                if shutil.which(tool) is None:
                    missing.append(f"{tool} (dpkg-dev)")
        elif req == "inno_setup":
            if not _has_inno_setup():
                missing.append("Inno Setup 6 (ISCC.exe)")
        else:
            missing.append(f"unknown capability {req!r}")
    return missing
