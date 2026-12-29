"""Release-only checks: real builds, staging, and asset installation.

These tests run the real release scripts. They never mock the compiler, the
artifact server, or the installer: ``scripts/build_go.sh`` cross-compiles every
build asset, ``scripts/release_go.sh`` stages the published release layout, and
``install.sh`` downloads and verifies those artifacts from a local HTTP server.
"""

from __future__ import annotations

import functools
import hashlib
import http.server
import json
import os
import platform
import re
import shutil
import struct
import subprocess
import sys
import threading
from dataclasses import dataclass
from pathlib import Path

import pytest

from support.paths import ROOT

GO_TARGETS = "linux/amd64 linux/arm64"
SETUP_WINDOWS_TARGETS = "windows/amd64"
WINDOWS_CLI_TARGETS = "windows/amd64"


def _bundle_version() -> str:
    text = (ROOT / "flashcli-bundle" / "pyproject.toml").read_text(encoding="utf-8")
    match = re.search(r'^version\s*=\s*"([^"]+)"', text, re.MULTILINE)
    assert match
    return match.group(1)


BUNDLE_WHEEL = f"flashcli_bundle-{_bundle_version()}-py3-none-any.whl"
# Everything build_go.sh produces for the packages. Only CLI binaries are
# published standalone; the runtime binaries travel inside the packages.
GO_BUILD_ASSETS = [
    "flashcli-linux-amd64",
    "flashcli-linux-arm64",
    "flashcli-windows-amd64.exe",
    "flashserver-linux-amd64",
    "flashserver-linux-arm64",
    "flashserver-windows-amd64.exe",
    "flashserver-agent-linux-amd64",
    "flashserver-agent-linux-arm64",
    "flashserver-setup-linux-amd64",
    "flashserver-setup-linux-arm64",
    "flashserver-agent-windows-amd64.exe",
    "flashserver-setup-windows-amd64.exe",
]
# The complete published asset set (plus sha256sums.txt).
PUBLISHED_ASSETS = [
    "flashcli-desktop-linux-amd64.deb",
    "flashcli-desktop-linux-arm64.deb",
    "flashcli-desktop-setup-windows-amd64.exe",
    "flashcli-desktop-setup-windows-wsl-amd64.exe",
    "flashcli-linux-amd64",
    "flashcli-linux-arm64",
    "flashcli-windows-amd64.exe",
    "flashserver-embed-linux-amd64.tar.gz",
    "flashserver-embed-linux-arm64.tar.gz",
    "flashserver-embed-windows-amd64.zip",
    BUNDLE_WHEEL,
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


def _standalone_binary(bin_dir: Path) -> Path:
    shell = subprocess.run(
        ["sh", "-c", "uname -s"], capture_output=True, text=True, timeout=30
    ).stdout.strip().lower()
    name = "flashcli.exe" if shell.startswith(("mingw", "msys", "cygwin")) else "flashcli"
    return bin_dir / name


def _release_env(**overrides: str) -> dict[str, str]:
    env = dict(
        os.environ,
        FLASHCLI_GO_TARGETS=GO_TARGETS,
        FLASHCLI_WINDOWS_CLI_TARGETS=WINDOWS_CLI_TARGETS,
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


def _temp_release_repo(tmp_path: Path, *, with_origin: bool = False) -> Path:
    """Create an isolated git repository for release-script upload tests."""
    repo = tmp_path / "temp-release-repo"
    scripts = repo / "scripts"
    scripts.mkdir(parents=True)
    for name in (
        "release_go.sh",
        "release_gate_evidence.py",
        "release_http.py",
        "release_publish.py",
        "release_tags.py",
        "release_session.py",
        "gitee_release_policy.py",
    ):
        shutil.copy2(ROOT / "scripts" / name, scripts / name)
    shutil.copy2(ROOT / "pyproject.toml", repo / "pyproject.toml")
    for args in (
        ["init", "-q"],
        ["config", "user.email", "release-test@example.invalid"],
        ["config", "user.name", "Release Test"],
        ["add", "-A"],
        ["commit", "-q", "-m", "release test fixture"],
    ):
        subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True)
    if with_origin:
        origin = tmp_path / "temp-release-origin.git"
        subprocess.run(["git", "init", "--bare", "-q", str(origin)], check=True, capture_output=True)
        subprocess.run(
            ["git", "-C", str(repo), "remote", "add", "origin", str(origin)],
            check=True,
            capture_output=True,
        )
    return repo


def _git_refs(repo: Path) -> str:
    if (repo / ".flashcli-materialized-source.json").is_file() and not (repo / ".git").exists():
        return ""
    return subprocess.run(
        ["git", "-C", str(repo), "for-each-ref", "--format=%(refname) %(objectname)"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout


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


def test_release_build_publishes_only_the_cli_binaries(release_assets: ReleaseAssets) -> None:
    stage = release_assets.stage
    names = sorted(
        path.name
        for path in stage.iterdir()
        if path.is_file() and path.name not in ("sha256sums.txt", "release.json")
    )
    expected = sorted(
        ["flashcli-linux-amd64", "flashcli-linux-arm64", "flashcli-windows-amd64.exe", BUNDLE_WHEEL]
    )
    assert names == expected, names
    assert (stage / "sha256sums.txt").is_file()
    assert (stage / "release.json").is_file()
    assert (stage / "evidence").is_dir()

    sums = _read_sums(stage / "sha256sums.txt")
    assert sorted(sums) == sorted(expected)
    for name in expected:
        path = stage / name
        assert path.is_file() and path.stat().st_size > 0, name
        assert sums[name] == _sha256(path), f"sha256 mismatch: {name}"
        if name == BUNDLE_WHEEL:
            continue
        assert release_assets.version.encode() in path.read_bytes(), f"missing injected version: {name}"
        data = path.read_bytes()
        if name.endswith(".exe"):
            assert data[:2] == b"MZ", f"{name} is not a PE executable"
            pe_offset = struct.unpack_from("<I", data, 0x3C)[0]
            assert data[pe_offset : pe_offset + 4] == b"PE\0\0", f"{name} missing PE header"
            machine = struct.unpack_from("<H", data, pe_offset + 4)[0]
            assert machine == 0x8664, f"{name} PE machine {machine:#x} != amd64"
        else:
            assert data[:4] == b"\x7fELF", f"{name} is not an ELF executable"
            machine = struct.unpack_from("<H", data, 18)[0]
            want = 62 if name.endswith("amd64") else 183
            assert machine == want, f"{name} ELF machine {machine} != {want}"

    flashcli = _run([str(stage / "flashcli-linux-amd64"), "version"], _release_env())
    assert flashcli.returncode == 0, flashcli.stderr
    assert flashcli.stdout.strip() == release_assets.version
    # Runtime binaries are still built for packaging, but never published.
    for name in ("flashserver-linux-amd64", "flashserver-agent-linux-amd64", "flashserver-setup-linux-amd64"):
        assert (release_assets.out / name).is_file(), name
        assert not (stage / name).exists(), f"{name} must not be published"


def test_linux_platform_go_assets_do_not_overwrite_windows_outputs(tmp_path: Path) -> None:
    assert shutil.which("bash"), "release profile requires bash"
    out = tmp_path / "go-assets"
    out.mkdir()
    sentinels = {
        "flashcli-windows-amd64.exe": b"windows-cli-sentinel",
        "flashserver-windows-amd64.exe": b"windows-server-sentinel",
        "flashserver-agent-windows-amd64.exe": b"windows-agent-sentinel",
        "flashserver-setup-windows-amd64.exe": b"windows-setup-sentinel",
        "flashcli_bundle-9.9.9-py3-none-any.whl": b"wheel-sentinel",
    }
    for name, data in sentinels.items():
        (out / name).write_bytes(data)
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "build_go_assets.sh"),
            "--platform",
            "linux",
            str(out),
        ],
        _release_env(),
        timeout=600,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    for name, data in sentinels.items():
        assert (out / name).read_bytes() == data, f"{name} was overwritten by Linux go-assets"
    for name in (
        "flashcli-linux-amd64",
        "flashcli-linux-arm64",
        "flashserver-linux-amd64",
        "flashserver-linux-arm64",
        "flashserver-agent-linux-amd64",
        "flashserver-setup-linux-amd64",
    ):
        assert (out / name).is_file(), name
    assert list(out.glob("flashcli_bundle-*.whl"))


def test_installer_scripts_syntax() -> None:
    assert shutil.which("sh"), "release profile requires sh"
    assert shutil.which("bash"), "release profile requires bash"
    for script in ["install.sh", "auto_install.sh", "install_linux.sh"]:
        proc = subprocess.run(["sh", "-n", str(ROOT / script)], capture_output=True, text=True)
        assert proc.returncode == 0, f"{script}: {proc.stderr}"
    for script in [
        "scripts/build_go.sh",
        "scripts/build_bundle_wheel.sh",
        "scripts/build_linux_package.sh",
        "scripts/build_release.sh",
        "tests/release/linux_package.sh",
        "scripts/release_go.sh",
        "scripts/verify_release.sh",
        "scripts/verify_e2e.sh",
    ]:
        proc = subprocess.run(["bash", "-n", str(ROOT / script)], capture_output=True, text=True)
        assert proc.returncode == 0, f"{script}: {proc.stderr}"


LINUX_ASSETS = [
    "flashcli-desktop-linux-amd64.deb",
    "flashserver-embed-linux-amd64.tar.gz",
    "flashcli-desktop-linux-arm64.deb",
    "flashserver-embed-linux-arm64.tar.gz",
]


def _fake_release_inputs(root: Path, *, windows: bool) -> None:
    (root / "go").mkdir(parents=True)
    for name in GO_BUILD_ASSETS:
        (root / "go" / name).write_text(name, encoding="utf-8")
    (root / "go" / BUNDLE_WHEEL).write_bytes(b"wheel")
    (root / "linux").mkdir()
    for name in LINUX_ASSETS:
        (root / "linux" / name).write_text(name, encoding="utf-8")
    if windows:
        for directory, name in (
            ("windows", "flashcli-desktop-setup-windows-amd64.exe"),
            ("windows", "flashcli-desktop-setup-windows-wsl-amd64.exe"),
            ("windows-embed", "flashserver-embed-windows-amd64.zip"),
        ):
            (root / directory).mkdir(exist_ok=True)
            (root / directory / name).write_text(name, encoding="utf-8")


def test_release_go_auto_assets_collects_one_versioned_directory(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=False)
    stage = tmp_path / "stage"
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--linux-only",
            "--stage",
            str(stage),
        ],
        _release_env(
            FLASHCLI_ASSET_ROOT=str(assets),
            PYTHON_BIN=sys.executable,
        ),
    )
    assert proc.returncode == 0, proc.stderr + proc.stdout
    expected = ["flashcli-linux-amd64", "flashcli-linux-arm64", BUNDLE_WHEEL] + LINUX_ASSETS
    for name in expected:
        assert (stage / name).is_file(), name
    # Go runtime binaries are packaging inputs, not published assets.
    assert not (stage / "flashserver-linux-amd64").exists()
    sums = (stage / "sha256sums.txt").read_text(encoding="utf-8")
    for name in expected:
        assert name in sums
    manifest = json.loads((stage / "release.json").read_text(encoding="utf-8"))
    assert manifest["version"] == _pyproject_version()
    assert "flashcli-desktop-linux-amd64.deb" in manifest["assets"]
    assert "flashserver-linux-amd64" not in manifest["assets"]
    assert (stage / "evidence").is_dir()


def _write_fake_evidence(root: Path, version: str) -> None:
    win = root / "windows" / "flashcli-desktop-setup-windows-amd64.exe"
    win_wsl = root / "windows" / "flashcli-desktop-setup-windows-wsl-amd64.exe"
    embed = root / "windows-embed" / "flashserver-embed-windows-amd64.zip"
    (root / "windows-package.json").write_text(
        json.dumps(
            {
                "version": version,
                "flavor": "native",
                "name": win.name,
                "sha256": _sha256(win),
                "install_smoke": True,
                "cleanup_ok": True,
                "host_install_override": False,
                "clean_vm": {
                    "flavor": "native",
                    "vm": "FLASHTEST-VHD",
                    "checkpoint": "clean-no-wsl-v3",
                    "cleanup_ok": True,
                },
                "embed": {"name": embed.name, "sha256": _sha256(embed)},
            }
        ),
        encoding="utf-8",
    )
    (root / "windows-wsl-package.json").write_text(
        json.dumps(
            {
                "version": version,
                "flavor": "wsl",
                "name": win_wsl.name,
                "sha256": _sha256(win_wsl),
                "install_smoke": True,
                "cleanup_ok": True,
                "host_install_override": False,
                "clean_vm": {
                    "flavor": "wsl",
                    "vm": "FLASHTEST-VHD",
                    "checkpoint": "wsl-ready-logon",
                    "cleanup_ok": True,
                },
            }
        ),
        encoding="utf-8",
    )
    packages = [
        {
            "kind": "package",
            "name": name,
            "sha256": _sha256(root / "linux" / name),
            "install_smoke": True,
        }
        for name in LINUX_ASSETS
    ]
    for evidence in ("linux-package.json", "linux-package-arm64.json"):
        (root / evidence).write_text(
            json.dumps({"version": version, "packages": packages, "cleanup_ok": True}),
            encoding="utf-8",
        )


def _write_fake_cli_evidence(root: Path, version: str) -> None:
    go = root / "go"
    wheel = go / BUNDLE_WHEEL
    linux = {
        "ok": True,
        "platform": "linux",
        "version": version,
        "binary_sha256": _sha256(go / "flashcli-linux-amd64"),
        "wheel": BUNDLE_WHEEL,
        "wheel_sha256": _sha256(wheel),
        "checks": ["install", "uninstall-keeps-data"],
        "cleanup_ok": True,
        "error": "",
    }
    windows = {
        "ok": True,
        "platform": "windows",
        "version": version,
        "binary_sha256": _sha256(go / "flashcli-windows-amd64.exe"),
        "server_sha256": _sha256(go / "flashserver-windows-amd64.exe"),
        "wheel": BUNDLE_WHEEL,
        "wheel_sha256": _sha256(wheel),
        "guest_exit": 0,
        "cleanup_ok": True,
        "error": "",
    }
    (root / "cli-install-smoke-linux.json").write_text(json.dumps(linux), encoding="utf-8")
    (root / "cli-install-smoke-windows.json").write_text(json.dumps(windows), encoding="utf-8")
    reports = root / "test-reports"
    reports.mkdir(exist_ok=True)
    for platform in ("linux", "windows"):
        (reports / f"cli-install-matrix-{platform}.xml").write_text(
            '<testsuite tests="1" failures="0" errors="0" skipped="0">'
            '<testcase name="install"/></testsuite>\n',
            encoding="utf-8",
        )


def test_release_verify_artifacts_checks_cli_hashes(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    version = _pyproject_version()
    _write_fake_evidence(assets, version)
    _write_fake_cli_evidence(assets, version)
    env = _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable)
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--verify-artifacts",
            "--stage",
            str(tmp_path / "stage-ok"),
        ],
        env,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr

    tampered = assets / "go" / "flashcli-windows-amd64.exe"
    tampered.write_bytes(tampered.read_bytes() + b"tampered")
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--verify-artifacts",
            "--stage",
            str(tmp_path / "stage-bad"),
        ],
        env,
    )
    assert proc.returncode != 0, proc.stdout + proc.stderr
    assert "different binary" in proc.stdout + proc.stderr


def test_release_verify_artifacts_checks_final_wheel_hash(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    version = _pyproject_version()
    _write_fake_evidence(assets, version)
    _write_fake_cli_evidence(assets, version)
    (assets / "go" / BUNDLE_WHEEL).write_bytes(b"rebuilt-after-smoke")
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--verify-artifacts",
            "--stage",
            str(tmp_path / "stage-bad-wheel"),
        ],
        _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable),
    )
    assert proc.returncode != 0, proc.stdout + proc.stderr
    assert "different wheel" in proc.stdout + proc.stderr


def test_build_release_partial_staging_does_not_require_full_evidence(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    _write_fake_evidence(assets, _pyproject_version())
    stage = tmp_path / "stage"
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "build_release.sh"),
            "--collect-only",
            "--linux",
            "--allow-partial",
            "--out",
            str(stage),
        ],
        _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable),
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert (stage / "release.json").is_file()
    assert not (stage / "flashcli-windows-amd64.exe").exists()


def test_build_release_full_collect_only_runs_final_hash_validation(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    version = _pyproject_version()
    _write_fake_evidence(assets, version)
    _write_fake_cli_evidence(assets, version)
    env = _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable)
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "build_release.sh"),
            "--collect-only",
            "--out",
            str(tmp_path / "stage-ok"),
        ],
        env,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    tampered = assets / "go" / "flashcli-linux-amd64"
    tampered.write_bytes(tampered.read_bytes() + b"tampered")
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "build_release.sh"),
            "--collect-only",
            "--out",
            str(tmp_path / "stage-bad"),
        ],
        env,
    )
    assert proc.returncode != 0, proc.stdout + proc.stderr
    assert "different binary" in proc.stdout + proc.stderr


def test_release_go_stages_exactly_the_published_asset_set(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    version = _pyproject_version()
    _write_fake_evidence(assets, version)
    stage = tmp_path / "stage"
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--stage",
            str(stage),
        ],
        _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable),
    )
    assert proc.returncode == 0, proc.stderr + proc.stdout
    staged = sorted(
        path.name
        for path in stage.iterdir()
        if path.is_file() and path.name not in ("sha256sums.txt", "release.json")
    )
    assert staged == sorted(PUBLISHED_ASSETS), staged
    assert sorted(_read_sums(stage / "sha256sums.txt")) == sorted(PUBLISHED_ASSETS)


def test_release_go_auto_assets_requires_all_platforms(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=False)
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--stage",
            str(tmp_path / "stage"),
        ],
        _release_env(
            FLASHCLI_ASSET_ROOT=str(assets),
            PYTHON_BIN=sys.executable,
        ),
    )
    assert proc.returncode != 0
    output = proc.stderr + proc.stdout
    assert "missing release asset" in output
    assert "windows" in output


def test_install_linux_url_precedence() -> None:
    assert shutil.which("sh"), "release profile requires sh"
    arch = "arm64" if platform.machine().lower() in ("aarch64", "arm64") else "amd64"
    script = str(ROOT / "install_linux.sh")

    def resolve(*args: str, env: dict[str, str] | None = None) -> str:
        run_env = dict(os.environ)
        run_env.pop("FLASHCLI_RELEASE_BASE", None)
        run_env.update(env or {})
        proc = subprocess.run(["sh", script, "--print-url", *args], capture_output=True, text=True, env=run_env)
        assert proc.returncode == 0, proc.stderr
        return proc.stdout.strip()

    assert resolve("--version", "1.0.1") == (
        f"https://github.com/aodianyun/flashcli/releases/download/v1.0.1/flashcli-desktop-linux-{arch}.deb"
    )
    assert resolve("--version", "1.0.1", "--base", "http://mirror/x") == (
        f"http://mirror/x/flashcli-desktop-linux-{arch}.deb"
    )
    assert resolve("--base", "http://mirror/x") == f"http://mirror/x/flashcli-desktop-linux-{arch}.deb"
    assert resolve(
        "--version", "1.0.1", env={"FLASHCLI_RELEASE_BASE": "http://env-mirror/y"}
    ) == f"http://env-mirror/y/flashcli-desktop-linux-{arch}.deb"

    headless = subprocess.run(["sh", script, "--headless"], capture_output=True, text=True)
    assert headless.returncode != 0
    assert "flashserver-embed" in (headless.stdout + headless.stderr)

    help_out = subprocess.run(["sh", script, "--help"], capture_output=True, text=True)
    assert help_out.returncode == 0, help_out.stderr
    assert "set -eu" not in help_out.stdout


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
        HOME=str(tmp_path / "userhome"),
        SHELL="/bin/sh",
        FLASHCLI_GO_TARGETS=(
            "windows/amd64"
            if _standalone_binary(tmp_path / "probe").name == "flashcli.exe"
            else "linux/amd64"
        ),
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
    binary = _standalone_binary(bindir / "bin")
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
        HOME=str(tmp_path / "userhome"),
        SHELL="/bin/sh",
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

    binary = _standalone_binary(tmp_path / "bin" / "bin")
    assert binary.is_file()
    assert (tmp_path / "bin" / "bin" / BUNDLE_WHEEL).is_file()
    marker = json.loads((tmp_path / "bin" / "bin" / ".flashcli-standalone.json").read_text(encoding="utf-8"))
    assert marker["owner"] == "standalone"
    assert marker["install_root"] == str(tmp_path / "bin")
    assert marker["home_dir"] == str(tmp_path / "home")
    version = subprocess.run([str(binary), "version"], capture_output=True, text=True)
    assert version.stdout.strip() == release_assets.version

    install_env = (tmp_path / "home" / "install.env").read_text(encoding="utf-8")
    assert f"FLASHCLI_INSTALL_REF=v{release_assets.version}" in install_env
    assert "FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli.git" in install_env


def test_install_sh_old_release_without_wheel_falls_back(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    work = tmp_path / "assets"
    target = work / f"v{release_assets.version}"
    target.mkdir(parents=True)
    for path in release_assets.stage.iterdir():
        if path.name in ("sha256sums.txt", BUNDLE_WHEEL):
            continue
        (target / path.name).symlink_to(path)
    lines = [
        line
        for line in (release_assets.stage / "sha256sums.txt").read_text(encoding="utf-8").splitlines()
        if not line.rstrip().endswith(".whl")
    ]
    (target / "sha256sums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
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
    assert _standalone_binary(tmp_path / "bin" / "bin").is_file()
    assert not (tmp_path / "bin" / "bin" / BUNDLE_WHEEL).exists()
    install_env = (tmp_path / "home" / "install.env").read_text(encoding="utf-8")
    assert f"FLASHCLI_INSTALL_REF=v{release_assets.version}" in install_env


def test_install_sh_accepts_binary_checksum_manifest(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    assert shutil.which("sh"), "release profile requires sh"
    work = tmp_path / "assets"
    target = work / f"v{release_assets.version}"
    target.mkdir(parents=True)
    for path in release_assets.stage.iterdir():
        if path.name != "sha256sums.txt":
            (target / path.name).symlink_to(path)
    # Older Windows/Git-Bash releases wrote `hash *name`; install.sh must accept
    # both the standard two-space form and the binary-mode marker.
    lines = []
    for line in (release_assets.stage / "sha256sums.txt").read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        digest, name = line.split(maxsplit=1)
        lines.append(f"{digest} *{name.strip()}")
    (target / "sha256sums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")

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
    version = subprocess.run(
        [str(_standalone_binary(tmp_path / "bin" / "bin")), "version"], capture_output=True, text=True
    )
    assert version.stdout.strip() == release_assets.version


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
    assert not _standalone_binary(tmp_path / "bin" / "bin").exists()


def test_release_go_requires_windows_package_evidence(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    fake = tmp_path / "flashcli-desktop-setup-windows-amd64.exe"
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
    assert "missing Windows native package evidence" in proc.stdout + proc.stderr


def test_release_go_requires_windows_wsl_package_evidence(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    fake = tmp_path / "flashcli-desktop-setup-windows-wsl-amd64.exe"
    fake.write_bytes(b"MZ")
    proc = _run(
        ["bash", str(ROOT / "scripts" / "release_go.sh"), "--windows-wsl-installer", str(fake)],
        _release_env(
            FLASHCLI_GO_DIST=str(release_assets.out),
            FLASHCLI_RELEASE_STAGE=str(tmp_path / "stage"),
            FLASHCLI_WINDOWS_WSL_EVIDENCE=str(tmp_path / "missing.json"),
        ),
    )
    assert proc.returncode != 0, proc.stdout
    assert "missing Windows WSL package evidence" in proc.stdout + proc.stderr


def test_release_go_stages_linux_package(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    package = tmp_path / "flashcli-desktop-linux-amd64.deb"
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
                "cleanup_ok": True,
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
    stable = stage / "flashcli-desktop-linux-amd64.deb"
    assert stable.is_file()
    assert _sha256(stable) == _sha256(package)
    assert "flashcli-desktop-linux-amd64.deb" in (stage / "sha256sums.txt").read_text(encoding="utf-8")


def test_release_go_rejects_headless_linux_package(
    tmp_path: Path, release_assets: ReleaseAssets
) -> None:
    package = tmp_path / "flashserver-linux-amd64.deb"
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
    assert not _standalone_binary(tmp_path / "bin" / "bin").exists()

def test_release_go_linux_only_ignores_windows_assets(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    stage = tmp_path / "stage"
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--linux-only",
            "--stage",
            str(stage),
        ],
        _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable),
    )
    assert proc.returncode == 0, proc.stderr + proc.stdout
    assert (stage / "flashcli-desktop-linux-amd64.deb").is_file()
    assert not (stage / "flashcli-desktop-setup-windows-amd64.exe").exists()
    assert not (stage / "flashcli-desktop-setup-windows-wsl-amd64.exe").exists()
    assert not (stage / "flashcli-windows-amd64.exe").exists()


def test_release_go_only_skips_platform_packages(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    stage = tmp_path / "stage"
    proc = _run(
        [
            "bash",
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--go-only",
            "--stage",
            str(stage),
        ],
        _release_env(FLASHCLI_ASSET_ROOT=str(assets), PYTHON_BIN=sys.executable),
    )
    assert proc.returncode == 0, proc.stderr + proc.stdout
    assert (stage / "flashcli-linux-amd64").is_file()
    assert (stage / "flashcli-windows-amd64.exe").is_file()
    assert not (stage / "flashserver-linux-amd64").exists()
    assert not (stage / "flashcli-desktop-linux-amd64.deb").exists()
    assert not (stage / "flashcli-desktop-setup-windows-amd64.exe").exists()
    assert not (stage / "flashcli-desktop-setup-windows-wsl-amd64.exe").exists()


def test_release_go_upload_rejects_partial_asset_set(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    _write_fake_evidence(assets, _pyproject_version())
    repo = _temp_release_repo(tmp_path)
    real_refs_before = _git_refs(ROOT)
    temp_refs_before = _git_refs(repo)
    stub_dir = tmp_path / "stub-bin"
    stub_dir.mkdir()
    marker = tmp_path / "external-tool-called.txt"
    for tool in ("gh", "curl"):
        stub = stub_dir / tool
        stub.write_text(
            '#!/bin/sh\necho "$0" >> "$TEST_EXTERNAL_TOOL_MARKER"\nexit 0\n',
            encoding="utf-8",
        )
        stub.chmod(0o755)
    env = _release_env(
        FLASHCLI_ASSET_ROOT=str(assets),
        PYTHON_BIN=sys.executable,
        FLASHCLI_ALLOW_NON_TARGET="1",
        FLASHCLI_SKIP_E2E_GATE="1",
        TEST_EXTERNAL_TOOL_MARKER=str(marker),
    )
    env["PATH"] = str(stub_dir) + os.pathsep + env["PATH"]
    try:
        proc = _run(
            [
                "bash",
                str(repo / "scripts" / "release_go.sh"),
                "--no-build",
                "--auto-assets",
                "--linux-only",
                "--upload",
                "--stage",
                str(tmp_path / "stage"),
            ],
            env,
        )
        assert proc.returncode != 0, proc.stdout + proc.stderr
        assert "upload requires the complete published asset set" in proc.stdout + proc.stderr
        assert not marker.exists(), "release validation reached an external upload tool"
        assert _git_refs(repo) == temp_refs_before, "sandbox repo refs changed before upload validation"
    finally:
        assert _git_refs(ROOT) == real_refs_before, "real repository refs/tags changed"


def test_release_upload_creates_tag_and_publishes_only_in_sandbox_repo(tmp_path: Path) -> None:
    assets = tmp_path / "assets"
    _fake_release_inputs(assets, windows=True)
    version = _pyproject_version()
    _write_fake_evidence(assets, version)
    _write_fake_cli_evidence(assets, version)
    repo = _temp_release_repo(tmp_path, with_origin=True)
    real_refs_before = _git_refs(ROOT)
    stub_dir = tmp_path / "stub-bin"
    stub_dir.mkdir()
    marker = tmp_path / "gh-called.log"
    state = tmp_path / "gh-state.json"
    gh = stub_dir / "gh"
    gh.write_text(
        f"""#!{sys.executable}
import hashlib
import json
import os
import sys
from pathlib import Path

args = sys.argv[1:]
Path(os.environ["TEST_GH_MARKER"]).open("a", encoding="utf-8").write(" ".join(args) + "\\n")
state_path = Path(os.environ["TEST_GH_STATE"])

def load():
    return json.loads(state_path.read_text(encoding="utf-8")) if state_path.exists() else None

def asset(path):
    data = Path(path).read_bytes()
    return {{"name": Path(path).name, "size": len(data), "digest": "sha256:" + hashlib.sha256(data).hexdigest()}}

if args[:2] == ["release", "view"]:
    current = load()
    if current is None:
        print("release not found", file=sys.stderr)
        raise SystemExit(1)
    print(json.dumps(current))
    raise SystemExit(0)
if args[:2] == ["release", "create"]:
    tag = args[2]
    files = []
    index = 3
    while index < len(args) and not args[index].startswith("--"):
        files.append(args[index])
        index += 1
    options = {{}}
    while index < len(args):
        if args[index] in ("--repo", "--title", "--notes", "--notes-file"):
            key = args[index]
            value = args[index + 1]
            if key == "--notes-file":
                options["notes"] = Path(value).read_text(encoding="utf-8")
            else:
                options[key] = value
            index += 2
        else:
            index += 1
    current = {{
        "tagName": tag,
        "targetCommitish": "main",
        "isDraft": False,
        "isPrerelease": False,
        "name": options["--title"],
        "body": options.get("notes", options.get("--notes", "")),
        "assets": [asset(path) for path in files],
    }}
    state_path.write_text(json.dumps(current), encoding="utf-8")
    raise SystemExit(0)
if args[:2] == ["release", "upload"]:
    current = load()
    current["assets"].append(asset(args[3]))
    state_path.write_text(json.dumps(current), encoding="utf-8")
    raise SystemExit(0)
print("unsupported gh invocation: " + " ".join(args), file=sys.stderr)
raise SystemExit(2)
""",
        encoding="utf-8",
    )
    gh.chmod(0o755)
    env = _release_env(
        FLASHCLI_ASSET_ROOT=str(assets),
        PYTHON_BIN=sys.executable,
        FLASHCLI_ALLOW_NON_TARGET="1",
        FLASHCLI_SKIP_E2E_GATE="1",
        TEST_GH_MARKER=str(marker),
        TEST_GH_STATE=str(state),
        GITEE_TOKEN="",
    )
    env["PATH"] = str(stub_dir) + os.pathsep + env["PATH"]
    tag = f"v{version}"
    command = [
        "bash",
        str(repo / "scripts" / "release_go.sh"),
        "--no-build",
        "--auto-assets",
        "--upload",
        "--allow-single-host",
        "--stage",
        str(tmp_path / "stage-upload"),
    ]
    try:
        proc = _run(command, env)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert marker.exists(), "stubbed GitHub publisher was not invoked"
        head = subprocess.run(
            ["git", "-C", str(repo), "rev-parse", "HEAD"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        tagged = subprocess.run(
            ["git", "-C", str(repo), "rev-parse", f"refs/tags/{tag}^{{}}"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        assert tagged == head
        remote_tagged = subprocess.run(
            ["git", "--git-dir", str(tmp_path / "temp-release-origin.git"), "rev-parse", f"refs/tags/{tag}^{{}}"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        assert remote_tagged == head

        # Retrying with the same already-published release (gh reports prefixed
        # sha256 digests) must pass without re-creating or uploading assets.
        create_lines = marker.read_text(encoding="utf-8").count("release create")
        assert create_lines == 1
        retry = _run(command, env)
        assert retry.returncode == 0, retry.stdout + retry.stderr
        assert "already present" in retry.stdout
        assert marker.read_text(encoding="utf-8").count("release create") == 1
        assert "release upload" not in marker.read_text(encoding="utf-8")
    finally:
        assert _git_refs(ROOT) == real_refs_before, "real repository refs/tags changed"
