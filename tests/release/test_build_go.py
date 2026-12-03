"""Release-only checks: real builds, staging, and asset installation.

These tests run the real release scripts. They never mock the compiler, the
artifact server, or the installer: ``scripts/build_go.sh`` cross-compiles every
published Go asset, ``scripts/release_go.sh`` stages the release layout, and
``install.sh`` downloads and verifies those artifacts from a local HTTP server.
"""

from __future__ import annotations

import functools
import hashlib
import http.server
import json
import os
import re
import shutil
import struct
import subprocess
import threading
from dataclasses import dataclass
from pathlib import Path

import pytest

from support.paths import ROOT

GO_TARGETS = "linux/amd64 linux/arm64"
SETUP_WINDOWS_TARGETS = "windows/amd64"
EXPECTED_ASSETS = [
    "flashcli-linux-amd64",
    "flashcli-linux-arm64",
    "flashserver-linux-amd64",
    "flashserver-linux-arm64",
    "flashserver-agent-linux-amd64",
    "flashserver-agent-linux-arm64",
    "flashserver-setup-linux-amd64",
    "flashserver-setup-linux-arm64",
    "flashserver-agent-windows-amd64.exe",
    "flashserver-setup-windows-amd64.exe",
]


def _pyproject_version() -> str:
    text = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    match = re.search(r'^version\s*=\s*"([^"]+)"', text, re.MULTILINE)
    assert match
    return match.group(1)


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _release_env(**overrides: str) -> dict[str, str]:
    env = dict(
        os.environ,
        FLASHCLI_GO_TARGETS=GO_TARGETS,
        FLASHCLI_SETUP_WINDOWS_TARGETS=SETUP_WINDOWS_TARGETS,
    )
    env.update(overrides)
    return env


def _run(cmd: list[str], env: dict[str, str], timeout: int = 900) -> subprocess.CompletedProcess:
    return subprocess.run(
        cmd,
        cwd=ROOT,
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout,
    )


@dataclass(frozen=True)
class ReleaseAssets:
    version: str
    out: Path
    stage: Path


@pytest.fixture(scope="module")
def release_assets(tmp_path_factory: pytest.TempPathFactory) -> ReleaseAssets:
    work = tmp_path_factory.mktemp("release")
    out = work / "go"
    stage = work / "stage"
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh")],
        _release_env(FLASHCLI_GO_DIST=str(out), FLASHCLI_RELEASE_STAGE=str(stage)),
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    return ReleaseAssets(version=_pyproject_version(), out=out, stage=stage)


def _read_sums(path: Path) -> dict[str, str]:
    sums: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        digest, name = line.split(maxsplit=1)
        sums[name.strip()] = digest.lower()
    return sums


def test_release_build_covers_every_published_asset(release_assets: ReleaseAssets) -> None:
    stage = release_assets.stage
    names = sorted(path.name for path in stage.iterdir())
    assert names == sorted(EXPECTED_ASSETS + ["sha256sums.txt"]), names

    sums = _read_sums(stage / "sha256sums.txt")
    assert sorted(sums) == sorted(EXPECTED_ASSETS)
    for name in EXPECTED_ASSETS:
        path = stage / name
        assert path.is_file() and path.stat().st_size > 0, name
        assert sums[name] == _sha256(path), f"sha256 mismatch: {name}"
        assert release_assets.version.encode() in path.read_bytes(), f"missing injected version: {name}"

    for name in EXPECTED_ASSETS:
        data = (stage / name).read_bytes()
        if name.endswith(".exe"):
            assert data[:2] == b"MZ", f"{name} is not a PE executable"
            continue
        assert data[:4] == b"\x7fELF", f"{name} is not an ELF executable"
        machine = struct.unpack_from("<H", data, 18)[0]
        want = 62 if name.endswith("amd64") else 183
        assert machine == want, f"{name} ELF machine {machine} != {want}"

    flashcli = _run([str(stage / "flashcli-linux-amd64"), "version"], _release_env())
    assert flashcli.returncode == 0, flashcli.stderr
    assert flashcli.stdout.strip() == release_assets.version
    flashserver = _run([str(stage / "flashserver-linux-amd64"), "--version"], _release_env())
    assert flashserver.returncode == 0, flashserver.stderr
    assert flashserver.stdout.strip() == release_assets.version


def test_installer_scripts_syntax() -> None:
    assert shutil.which("sh"), "release profile requires sh"
    assert shutil.which("bash"), "release profile requires bash"
    for script in ["install.sh", "auto_install.sh"]:
        proc = subprocess.run(["sh", "-n", str(ROOT / script)], capture_output=True, text=True)
        assert proc.returncode == 0, f"{script}: {proc.stderr}"
    for script in [
        "scripts/build_go.sh",
        "scripts/build_linux_package.sh",
        "tests/release/linux_package.sh",
        "scripts/release_go.sh",
        "scripts/verify_release.sh",
        "scripts/verify_e2e.sh",
    ]:
        proc = subprocess.run(["bash", "-n", str(ROOT / script)], capture_output=True, text=True)
        assert proc.returncode == 0, f"{script}: {proc.stderr}"


def _go_path() -> str:
    candidates = [
        shutil.which("go"),
        str(Path.home() / ".local" / "go" / "bin" / "go"),
        "/usr/local/go/bin/go",
        "/usr/lib/go-1.24/bin/go",
    ]
    for candidate in candidates:
        if not candidate or not Path(candidate).is_file():
            continue
        proc = subprocess.run([candidate, "version"], capture_output=True, text=True)
        match = re.search(r"go(\d+)\.(\d+)", proc.stdout)
        if match and (int(match.group(1)), int(match.group(2))) >= (1, 24):
            return str(Path(candidate).parent)
    raise AssertionError("release profile requires Go >= 1.24 on PATH")


def test_install_sh_builds_from_source(tmp_path: Path) -> None:
    assert shutil.which("sh"), "release profile requires sh"
    assert shutil.which("bash"), "release profile requires bash"
    bindir = tmp_path / "bin"
    home = tmp_path / "home"
    env = dict(
        os.environ,
        FLASHCLI_HOME=str(home),
        FLASHCLI_GO_TARGETS="linux/amd64",
        PATH=_go_path() + os.pathsep + os.environ.get("PATH", ""),
    )
    proc = subprocess.run(
        ["sh", str(ROOT / "install.sh"), "--from-source", "--source-dir", str(ROOT), "--dir", str(bindir)],
        cwd=tmp_path,
        env=env,
        capture_output=True,
        text=True,
        timeout=300,
    )
    assert proc.returncode == 0, proc.stderr
    binary = bindir / "flashcli"
    assert binary.is_file()
    version = subprocess.run([str(binary), "version"], capture_output=True, text=True)
    assert version.stdout.strip() == _pyproject_version()

    install_env = home / "install.env"
    assert install_env.is_file()
    assert "FLASHCLI_BUNDLE_PIP_SPEC=" in install_env.read_text(encoding="utf-8")


class _QuietHandler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *_args) -> None:
        return


class _AssetServer:
    def __init__(self, directory: Path, version: str) -> None:
        self.root = directory
        self.version = f"v{version}"
        target = self.root / self.version
        if not target.exists():
            target.symlink_to(directory / "stage", target_is_directory=True)
        handler = functools.partial(_QuietHandler, directory=str(self.root))
        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)

    def __enter__(self) -> str:
        self.thread.start()
        return f"http://127.0.0.1:{self.httpd.server_address[1]}"

    def __exit__(self, *_exc) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(timeout=5)


def _install_env(base: str, version: str, tmp_path: Path) -> dict[str, str]:
    return dict(
        os.environ,
        FLASHCLI_HOME=str(tmp_path / "home"),
        FLASHCLI_GO_INSTALL_DIR=str(tmp_path / "bin"),
        FLASHCLI_GO_VERSION=version,
        FLASHCLI_GO_RELEASE_BASE=base,
        FLASHCLI_SKIP_APT_OS_PACKAGES="1",
        FLASHCLI_INSTALL_REPO="https://github.com/aodianyun/flashcli.git",
    )


def test_install_sh_downloads_and_verifies_release_assets(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    assert shutil.which("sh"), "release profile requires sh"
    work = tmp_path / "assets"
    work.mkdir(parents=True, exist_ok=True)
    (work / "stage").symlink_to(release_assets.stage, target_is_directory=True)
    with _AssetServer(work, release_assets.version) as base:
        env = _install_env(base, release_assets.version, tmp_path)
        proc = subprocess.run(
            ["sh", str(ROOT / "install.sh")],
            cwd=tmp_path,
            env=env,
            capture_output=True,
            text=True,
            timeout=300,
        )
    assert proc.returncode == 0, proc.stdout + proc.stderr

    binary = tmp_path / "bin" / "flashcli"
    assert binary.is_file()
    version = subprocess.run([str(binary), "version"], capture_output=True, text=True)
    assert version.stdout.strip() == release_assets.version

    install_env = (tmp_path / "home" / "install.env").read_text(encoding="utf-8")
    assert f"FLASHCLI_INSTALL_REF=v{release_assets.version}" in install_env
    assert "FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli.git" in install_env


def test_install_sh_rejects_a_bad_release_checksum(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    assert shutil.which("sh"), "release profile requires sh"
    work = tmp_path / "assets"
    bad = work / f"v{release_assets.version}"
    bad.mkdir(parents=True)
    for path in release_assets.stage.iterdir():
        if path.name != "sha256sums.txt":
            (bad / path.name).symlink_to(path)
    lines = (release_assets.stage / "sha256sums.txt").read_text(encoding="utf-8").splitlines()
    corrupted = []
    for line in lines:
        digest, name = line.split(maxsplit=1)
        if name.strip() == "flashcli-linux-amd64":
            digest = "0" * 64
        corrupted.append(f"{digest}  {name.strip()}")
    (bad / "sha256sums.txt").write_text("\n".join(corrupted) + "\n", encoding="utf-8")

    with _AssetServer(work, release_assets.version) as base:
        env = _install_env(base, release_assets.version, tmp_path)
        proc = subprocess.run(
            ["sh", str(ROOT / "install.sh")],
            cwd=tmp_path,
            env=env,
            capture_output=True,
            text=True,
            timeout=300,
        )
    assert proc.returncode != 0, proc.stdout
    assert "checksum mismatch" in (proc.stdout + proc.stderr).lower()
    assert not (tmp_path / "bin" / "flashcli").exists()


def test_release_go_requires_windows_package_evidence(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    fake = tmp_path / f"flashcli-desktop-setup-windows-amd64-v{release_assets.version}.exe"
    fake.write_bytes(b"MZ")
    stage = tmp_path / "stage"
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh"), "--windows-installer", str(fake)],
        _release_env(
            FLASHCLI_GO_DIST=str(release_assets.out),
            FLASHCLI_RELEASE_STAGE=str(stage),
            FLASHCLI_WINDOWS_EVIDENCE=str(tmp_path / "missing.json"),
        ),
    )
    assert proc.returncode != 0, proc.stdout
    assert "missing Windows package evidence" in proc.stdout + proc.stderr


def test_release_go_stages_linux_package(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    package = tmp_path / f"flashserver_{release_assets.version}_amd64.deb"
    package.write_bytes(b"!<arch>\n")
    evidence = tmp_path / "linux-package.json"
    evidence.write_text(
        json.dumps(
            {
                "version": release_assets.version,
                "packages": [
                    {
                        "name": package.name,
                        "sha256": _sha256(package),
                        "install_smoke": True,
                    }
                ],
            }
        ),
        encoding="utf-8",
    )
    stage = tmp_path / "stage"
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh"), "--linux-package", str(package)],
        _release_env(
            FLASHCLI_GO_DIST=str(release_assets.out),
            FLASHCLI_RELEASE_STAGE=str(stage),
            FLASHCLI_LINUX_EVIDENCE=str(evidence),
        ),
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    stable = stage / "flashserver-linux-amd64.deb"
    assert stable.is_file()
    assert _sha256(stable) == _sha256(package)
    assert "flashserver-linux-amd64.deb" in (stage / "sha256sums.txt").read_text(encoding="utf-8")


def test_release_go_stages_windows_server_installer(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    package = tmp_path / f"flashcli-server-setup-windows-amd64-v{release_assets.version}.exe"
    package.write_bytes(b"MZ")
    evidence = tmp_path / "windows-server-package.json"
    evidence.write_text(
        json.dumps(
            {
                "version": release_assets.version,
                "name": package.name,
                "sha256": _sha256(package),
                "install_smoke": True,
            }
        ),
        encoding="utf-8",
    )
    stage = tmp_path / "stage"
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh"), "--windows-server-installer", str(package)],
        _release_env(
            FLASHCLI_GO_DIST=str(release_assets.out),
            FLASHCLI_RELEASE_STAGE=str(stage),
            FLASHCLI_WINDOWS_SERVER_EVIDENCE=str(evidence),
        ),
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    stable = stage / "flashcli-server-setup-windows-amd64.exe"
    assert stable.is_file()
    assert _sha256(stable) == _sha256(package)
    assert "flashcli-server-setup-windows-amd64.exe" in (stage / "sha256sums.txt").read_text(
        encoding="utf-8"
    )


def test_release_go_rejects_unexpected_linux_package_name(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    package = tmp_path / "wrong-name.deb"
    package.write_bytes(b"!<arch>\n")
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh"), "--linux-package", str(package)],
        _release_env(
            FLASHCLI_GO_DIST=str(release_assets.out),
            FLASHCLI_RELEASE_STAGE=str(tmp_path / "stage"),
        ),
    )
    assert proc.returncode != 0, proc.stdout
    assert "unexpected Linux package name" in proc.stdout + proc.stderr


def test_install_sh_missing_manifest_entry_fails(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    assert shutil.which("sh"), "release profile requires sh"
    work = tmp_path / "assets"
    bad = work / f"v{release_assets.version}"
    bad.mkdir(parents=True)
    for path in release_assets.stage.iterdir():
        if path.name != "sha256sums.txt":
            (bad / path.name).symlink_to(path)
    lines = [
        line
        for line in (release_assets.stage / "sha256sums.txt").read_text(encoding="utf-8").splitlines()
        if not line.endswith("flashcli-linux-amd64")
    ]
    (bad / "sha256sums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")

    with _AssetServer(work, release_assets.version) as base:
        env = _install_env(base, release_assets.version, tmp_path)
        proc = subprocess.run(
            ["sh", str(ROOT / "install.sh")],
            cwd=tmp_path,
            env=env,
            capture_output=True,
            text=True,
            timeout=300,
        )
    assert proc.returncode != 0, proc.stdout
    assert "not listed in sha256sums.txt" in proc.stdout + proc.stderr
    assert not (tmp_path / "bin" / "flashcli").exists()
