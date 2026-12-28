"""Real-binary lifecycle helpers for the standalone CLI acceptance profile.

The shared test files must stay OS-neutral. This module owns the platform
mechanics: building the host binary, driving the PowerShell or POSIX installer,
isolating HOME/LOCALAPPDATA, and launching the installed executable as the
filesystem owner.
"""

from __future__ import annotations

import contextlib
import hashlib
import http.server
import json
import os
import platform
import shutil
import subprocess
import tempfile
import threading
import time
from functools import partial
from pathlib import Path
from typing import Iterator

from support.paths import ROOT
from support.processes import run_managed_command
from support.windows_isolation import (
    WINDOWS_ISOLATION_DEFAULTS,
    windows_powershell_module_path,
)

VERSION_PKG = "github.com/aodianyun/flashcli/go/internal/version.Version"
MARKER_NAME = ".flashcli-standalone.json"
TEST_VERSION_1 = "9.9.1-test"
TEST_VERSION_2 = "9.9.2-test"


def host_asset_name() -> str:
    if os.name == "nt":
        return "flashcli-windows-amd64.exe"
    machine = platform.machine().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[machine]
    return f"flashcli-linux-{arch}"


def host_executable(name: str) -> str:
    return f"{name}.exe" if os.name == "nt" else name


def bundle_wheel_pair() -> tuple[str, str]:
    """Return two consecutive valid bundle wheel names from the repo version."""
    text = (ROOT / "flashcli-bundle" / "pyproject.toml").read_text(encoding="utf-8")
    import re

    match = re.search(r'^version\s*=\s*"([^"]+)"', text, re.MULTILINE)
    assert match, "flashcli-bundle version missing"
    parts = [int(part) for part in match.group(1).split(".")]
    while len(parts) < 3:
        parts.append(0)
    first = ".".join(str(part) for part in parts[:3])
    second_parts = list(parts[:3])
    second_parts[2] += 1
    second = ".".join(str(part) for part in second_parts)
    return (
        f"flashcli_bundle-{first}-py3-none-any.whl",
        f"flashcli_bundle-{second}-py3-none-any.whl",
    )


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()


def build_go_binary(out: Path, package: str, version: str = "dev") -> Path:
    out.parent.mkdir(parents=True, exist_ok=True)
    proc = subprocess.run(
        [
            "go",
            "build",
            "-trimpath",
            "-buildvcs=false",
            "-ldflags",
            f"-s -w -X {VERSION_PKG}={version}",
            "-o",
            str(out),
            package,
        ],
        cwd=ROOT / "go",
        capture_output=True,
        text=True,
        timeout=240,
    )
    assert proc.returncode == 0, f"go build {package} failed:\n{proc.stdout}\n{proc.stderr}"
    return out


def prepare_release(
    lc: "Lifecycle",
    version: str,
    binary: Path,
    wheels: dict[str, bytes] | None = None,
    *,
    bad_checksums: set[str] | None = None,
    omit_files: set[str] | None = None,
    omit_sums: set[str] | None = None,
    dash_star: bool = False,
) -> Path:
    """Write one fake release directory served by the local HTTP fixture."""
    target = lc.releases / f"v{version.lstrip('v')}"
    target.mkdir(parents=True, exist_ok=True)
    asset = lc.asset_name
    (target / asset).write_bytes(binary.read_bytes())
    wheels = wheels or {}
    bad = bad_checksums or set()
    omitted_files = omit_files or set()
    omitted_sums = omit_sums or set()
    for name, data in wheels.items():
        if name not in omitted_files:
            (target / name).write_bytes(data)
    lines: list[str] = []
    for name in [asset, *wheels]:
        if name in omitted_sums:
            continue
        path = target / name
        digest = sha256_file(path) if path.exists() else "0" * 64
        if name in bad:
            digest = "0" * 64
        separator = " *" if dash_star else "  "
        lines.append(f"{digest}{separator}{name}")
    (target / "sha256sums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
    return target


class _ReadOnlyHandler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *_args) -> None:
        return


@contextlib.contextmanager
def serve_release(root: Path) -> Iterator[str]:
    handler = partial(_ReadOnlyHandler, directory=str(root))
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


class Lifecycle:
    def __init__(self, tmp_path: Path) -> None:
        self._windows = os.name == "nt"
        self._drop_prefix: list[str] = []
        self._owned_root = False
        if not self._windows and hasattr(os, "geteuid") and os.geteuid() == 0:
            # Running as root in a disposable WSL distro: run the installer as
            # an unprivileged user so PATH/rc-home behavior is isolated from
            # real /root and /usr/local state.
            self.work = Path(tempfile.mkdtemp(prefix="flashcli-cli-lifecycle-"))
            os.chmod(self.work, 0o755)
            self._drop_prefix = [
                shutil.which("setpriv") or "setpriv",
                "--reuid=65534",
                "--regid=65534",
                "--clear-groups",
            ]
            self._owned_root = True
        else:
            self.work = tmp_path
            self.work.mkdir(parents=True, exist_ok=True)
        self.user_home = self.work / "userhome"
        self.localappdata = self.work / "localappdata"
        self.releases = self.work / "releases"
        for path in (self.user_home, self.localappdata, self.releases):
            path.mkdir(parents=True, exist_ok=True)
        if self._drop_prefix:
            for root, dirs, files in os.walk(self.work):
                os.chown(root, 65534, 65534)
                for name in dirs:
                    os.chown(Path(root) / name, 65534, 65534)
                for name in files:
                    os.chown(Path(root) / name, 65534, 65534)

    @property
    def windows(self) -> bool:
        return self._windows

    @property
    def asset_name(self) -> str:
        return host_asset_name()

    @property
    def default_root(self) -> Path:
        if self._windows:
            return self.localappdata / "flashcli"
        return self.user_home / ".flashcli"

    @property
    def link_path(self) -> Path | None:
        if self._windows:
            return None
        return self.user_home / ".local" / "bin" / "flashcli"

    def binary(self, root: Path) -> Path:
        return root / "bin" / host_executable("flashcli")

    def make_dir(self, path: Path) -> Path:
        path.mkdir(parents=True, exist_ok=True)
        if self._drop_prefix:
            for root, dirs, files in os.walk(path):
                os.chown(root, 65534, 65534)
                for name in dirs:
                    os.chown(Path(root) / name, 65534, 65534)
                for name in files:
                    os.chown(Path(root) / name, 65534, 65534)
        return path

    def env(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        env = dict(os.environ)
        for key in (
            "FLASHCLI_HOME",
            "FLASHCLI_GO_RELEASE_BASE",
            "FLASHCLI_GO_RELEASE_API",
            "FLASHCLI_GO_VERSION",
            "FLASHCLI_GO_INSTALL_DIR",
            "FLASHCLI_INSTALL_HOME",
            "FLASHCLI_INSTALL_REPO",
            "FLASHCLI_INSTALL_REF",
            "FLASHCLI_USE_MIRROR",
        ):
            env.pop(key, None)
        env.update(
            {
                "HOME": str(self.user_home),
                "USERPROFILE": str(self.user_home),
                "LOCALAPPDATA": str(self.localappdata),
                "NO_PROXY": "127.0.0.1,localhost",
                "no_proxy": "127.0.0.1,localhost",
                "FLASHCLI_USE_MIRROR": "1",
                "FLASHCLI_SKIP_APT_OS_PACKAGES": "1",
                "FLASHCLI_TEST_STRICT": "0",
            }
        )
        env.update(WINDOWS_ISOLATION_DEFAULTS)
        if os.name == "nt":
            env["PSModulePath"] = windows_powershell_module_path(env)
        if extra:
            env.update(extra)
        return env

    def run(
        self,
        argv: list[str],
        *,
        extra_env: dict[str, str] | None = None,
        timeout: int = 180,
        cwd: Path | None = None,
        input: str | None = None,
    ) -> subprocess.CompletedProcess[str]:
        cmd = [*self._drop_prefix, *argv]
        return run_managed_command(
            cmd,
            timeout=timeout,
            input_text=input,
            cwd=str(cwd or self.work),
            env=self.env(extra_env),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            errors="replace",
        )

    def install(
        self,
        base_url: str,
        version: str,
        *,
        install_dir: Path | None = None,
        home_dir: Path | None = None,
        extra_args: list[str] | None = None,
        extra_env: dict[str, str] | None = None,
        mirror: bool = True,
    ) -> subprocess.CompletedProcess[str]:
        extra_env = dict(extra_env or {})
        extra_env["FLASHCLI_GO_RELEASE_BASE"] = base_url
        if self._windows:
            argv = [
                "powershell.exe",
                "-NoProfile",
                "-ExecutionPolicy",
                "Bypass",
                "-File",
                str(ROOT / "install.ps1"),
                "-Version",
                version,
            ]
            if mirror:
                argv += ["-Mirror"]
            argv += ["-NoModifyPath"]
            if install_dir is not None:
                argv += ["-InstallDir", str(install_dir)]
            if home_dir is not None:
                argv += ["-HomeDir", str(home_dir)]
            if extra_args:
                argv += extra_args
        else:
            argv = ["sh", str(ROOT / "install.sh")]
            if mirror:
                argv.append("--mirror")
            argv += ["--version", version]
            if install_dir is not None:
                argv += ["--dir", str(install_dir)]
            if home_dir is not None:
                argv += ["--home", str(home_dir)]
            if extra_args:
                argv += extra_args
        return self.run(argv, extra_env=extra_env, timeout=300)

    def cli(
        self,
        binary: Path,
        *args: str,
        extra_env: dict[str, str] | None = None,
        timeout: int = 120,
        input: str | None = None,
    ) -> subprocess.CompletedProcess[str]:
        return self.run([str(binary), *args], extra_env=extra_env, timeout=timeout, input=input)

    def version(self, binary: Path, extra_env: dict[str, str] | None = None) -> str:
        proc = self.cli(binary, "version", extra_env=extra_env, timeout=60)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        return proc.stdout.strip()

    def marker(self, root: Path) -> dict:
        return json.loads((root / "bin" / MARKER_NAME).read_text(encoding="utf-8"))

    def install_env(self, home: Path) -> str:
        return (home / "install.env").read_text(encoding="utf-8")

    def wait_gone(self, path: Path, timeout: float = 20.0) -> None:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if not path.exists():
                return
            time.sleep(0.2)
        raise AssertionError(f"still exists after {timeout}s: {path}")

    def cleanup(self) -> None:
        if self._owned_root and self.work.exists():
            shutil.rmtree(self.work, ignore_errors=True)
