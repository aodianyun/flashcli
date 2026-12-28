"""Shared pytest fixtures and test-profile enforcement."""

from __future__ import annotations

import os
import platform
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

import pytest

TESTS_DIR = Path(__file__).resolve().parent
if str(TESTS_DIR) not in sys.path:
    sys.path.insert(0, str(TESTS_DIR))
SCRIPTS_DIR = TESTS_DIR.parent / "scripts"
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

from support.acceptance import CELL as ACCEPTANCE_CELL  # noqa: E402
from support.capabilities import _python312_binary, dev_bin_names  # noqa: E402
from support.paths import ROOT  # noqa: E402
from workspace_paths import apply_work_env, temp_root  # noqa: E402

_MIRROR_ENV_KEYS = (
    "HF_ENDPOINT",
    "FLASHCLI_USE_MIRROR",
    "FLASHCLI_PREFER_HF_MIRROR",
    "FLASHCLI_PREFER_GITHUB_MIRROR",
    "FLASHCLI_GIT_PROXY",
    "PIP_INDEX_URL",
    "PIP_TRUSTED_HOST",
)


def _mirror_module():
    import flashcli_bundle.runtime.mirror as mirror_mod

    return mirror_mod


def _reset_mirror_state() -> None:
    mirror_mod = _mirror_module()
    mirror_mod._APPLIED = False


_SKIPPED: set[str] = set()


def pytest_configure(config: pytest.Config) -> None:
    """Neutralize install-time mirror exports before test modules import flashcli."""
    _SKIPPED.clear()
    os.environ["FLASHCLI_NO_MIRROR"] = "1"
    for key in _MIRROR_ENV_KEYS:
        os.environ.pop(key, None)
    _reset_mirror_state()
    if os.name == "nt":
        apply_work_env(os.environ)
        tmp = temp_root()
        tmp.mkdir(parents=True, exist_ok=True)
        tempfile.tempdir = str(tmp)


@pytest.fixture(autouse=True)
def _neutral_mirror_env(monkeypatch: pytest.MonkeyPatch) -> None:
    """Unit tests assume default (non-mirror) behavior unless they set env explicitly."""
    mirror_mod = _mirror_module()

    for key in _MIRROR_ENV_KEYS:
        monkeypatch.delenv(key, raising=False)
    monkeypatch.delenv("FLASHCLI_NO_MIRROR", raising=False)
    monkeypatch.setattr(mirror_mod, "_load_mirror_env_file", lambda: None)
    mirror_mod._APPLIED = False


def pytest_runtest_logreport(report: pytest.TestReport) -> None:
    if report.skipped:
        _SKIPPED.add(report.nodeid)


def pytest_sessionfinish(session: pytest.Session, exitstatus: int) -> None:
    """Fail a strict profile when anything was skipped instead of executed."""
    if os.environ.get("FLASHCLI_TEST_STRICT") != "1":
        return
    if not _SKIPPED:
        return
    session.exitstatus = pytest.ExitCode.TESTS_FAILED
    print(
        f"\n[test-profile] FAIL: {len(_SKIPPED)} test(s) were skipped in a strict profile:",
        file=sys.stderr,
    )
    for nodeid in sorted(_SKIPPED):
        print(f"  - {nodeid}", file=sys.stderr)


def _newest_go_source() -> float:
    newest = 0.0
    for path in (ROOT / "go").rglob("*"):
        if not path.is_file():
            continue
        if path.suffix == ".go" or path.name in {"go.mod", "go.sum"}:
            newest = max(newest, path.stat().st_mtime)
    return newest


def _binary(env_name: str, name: str) -> Path:
    raw = os.environ.get(env_name)
    path = Path(raw) if raw else ROOT / "dist" / "go" / name
    if not path.is_file():
        pytest.fail(f"{env_name} not found: {path} (run scripts/build_dev_bins.sh)")
    if not raw and path.stat().st_mtime < _newest_go_source():
        pytest.fail(
            f"{path} is older than go/ sources; run "
            f"`bash scripts/build_dev_bins.sh` (not build_go.sh) or set {env_name}"
        )
    return path


@pytest.fixture(scope="session")
def flashcli_bin() -> Path:
    name = dev_bin_names()[0]
    return _binary("FLASHCLI_GO_BIN", name)


@pytest.fixture(scope="session")
def flashserver_bin() -> Path:
    return _binary("FLASHSERVER_BIN", dev_bin_names()[1])


@pytest.fixture(scope="session")
def go_binary(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """Path to a flashcli-go binary, built once when Go is available."""
    env_bin = os.environ.get("FLASHCLI_GO_BIN")
    if env_bin and Path(env_bin).is_file():
        return Path(env_bin)
    if shutil.which("go") is None:
        pytest.fail("go toolchain not available; select a profile that requires Go")
    out = tmp_path_factory.mktemp("gobin") / "flashcli-go"
    proc = subprocess.run(
        ["go", "build", "-o", str(out), "./cmd/flashcli"],
        cwd=ROOT / "go",
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        pytest.fail(f"go build failed: {proc.stderr.strip()[:1000]}")
    return out


@pytest.fixture(scope="session")
def acceptance_cache() -> Path:
    """Shared cache root for expensive reusable artifacts (uv/venv/toolchains)."""
    raw = os.environ.get("FLASHCLI_ACCEPTANCE_HOME", "").strip()
    path = Path(raw) if raw else ROOT / "dist" / "cache" / "acceptance"
    path.mkdir(parents=True, exist_ok=True)
    return path


@pytest.fixture
def home(tmp_path: Path) -> Path:
    """Per-test mutable acceptance root; never shared between tests/runs."""
    path = tmp_path / "acceptance"
    (path / "home").mkdir(parents=True, exist_ok=True)
    return path


def _reusable_uv(acceptance_cache: Path) -> Path | None:
    """Prepared uv toolchain in the shared acceptance cache, if present."""
    name = "uv.exe" if os.name == "nt" else "uv"
    candidate = acceptance_cache / "tools" / "uv" / name
    if candidate.is_file():
        return candidate
    return None


@pytest.fixture
def cli_env(home: Path, acceptance_cache: Path) -> dict[str, str]:
    from support.windows_isolation import WINDOWS_ISOLATION_DEFAULTS

    env = dict(os.environ)
    env.update(WINDOWS_ISOLATION_DEFAULTS)
    env.update(
        {
            "FLASHCLI_HOME": str(home / "home"),
            # Expensive uv/Python downloads are shared in the cache root; the
            # mutable FLASHCLI_HOME above stays test-owned.
            "UV_CACHE_DIR": str(acceptance_cache / "uv"),
            "FLASHCLI_BUNDLE_PIP_SPEC": str(ROOT / "flashcli-bundle"),
            "FLASHCLI_SETUP_PYTHON": sys.executable,
            "FLASHCLI_SKIP_CUDA_USERLAND": "1",
            "FLASHCLI_SKIP_WEIGHTS": "1",
            "FLASHCLI_RUNTIME_ENV_KEY": ACCEPTANCE_CELL,
        }
    )
    uv_bin = os.environ.get("FLASHCLI_UV_BIN", "").strip()
    if not uv_bin:
        cached = _reusable_uv(acceptance_cache)
        if cached is not None:
            env["FLASHCLI_UV_BIN"] = str(cached)
    if not env.get("FLASHCLI_PY312_BIN"):
        python312 = _python312_binary()
        if python312:
            env["FLASHCLI_PY312_BIN"] = python312
    # Reuse the host's mirror settings when present so venv installs stay local-fast.
    home_dir = os.environ.get("HOME") or os.environ.get("USERPROFILE") or "~"
    mirror = Path(home_dir).expanduser() / ".flashcli" / "mirror.env"
    if mirror.is_file():
        for line in mirror.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, value = line.split("=", 1)
            env.setdefault(key.strip(), value.strip())
    return env
