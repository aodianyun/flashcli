"""Native Windows Python-infer acceptance: real CLI build, local bundle run/serve, and fail-closed native lanes."""

from __future__ import annotations

import hashlib
import json
import os
import platform
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

from support.acceptance import free_port, run_cli, wait_json
from support.capabilities import python_index_url
from support.paths import ROOT


def _arch_segment() -> str:
    raw = platform.machine().lower()
    if raw in {"amd64", "x86_64"}:
        return "x86_64"
    if raw in {"arm64", "aarch64"}:
        return "aarch64"
    return raw


def _acceptance_cache() -> Path:
    raw = os.environ.get("FLASHCLI_ACCEPTANCE_HOME", "").strip()
    path = Path(raw) if raw else ROOT / "dist" / "cache" / "acceptance"
    path.mkdir(parents=True, exist_ok=True)
    return path


def _bundle_source_hash() -> str:
    root = ROOT / "flashcli-bundle" / "src"
    digest = hashlib.sha256()
    for path in sorted(root.rglob("*")):
        if path.is_file() and "__pycache__" not in path.parts and path.suffix != ".pyc":
            digest.update(path.relative_to(root).as_posix().encode("utf-8"))
            digest.update(b"\0")
            digest.update(path.read_bytes())
            digest.update(b"\0")
    return digest.hexdigest()


@pytest.fixture(scope="session")
def windows_acceptance_home() -> Path:
    """Reusable prepared base (uv cache + bundle venv) across runs.

    Mutable derived cache is cleared at session start so each run still proves
    first-start behavior while expensive setup is reused. The venv fingerprint
    does not include flashcli-bundle source bytes, so invalidate runtimes when
    that source changes.
    """
    path = _acceptance_cache() / "windows-e2e"
    (path / "home").mkdir(parents=True, exist_ok=True)
    source_hash = _bundle_source_hash()
    stamp = path / "flashcli-bundle.sha256"
    try:
        previous = stamp.read_text(encoding="utf-8").strip()
    except OSError:
        previous = ""
    if previous != source_hash:
        shutil.rmtree(path / "home" / "runtimes", ignore_errors=True)
    stamp.write_text(source_hash + "\n", encoding="utf-8")
    stale = path / "home" / "models" / "derived"
    if stale.exists():
        shutil.rmtree(stale, ignore_errors=True)
    return path


def _cli_env(home: Path) -> dict[str, str]:
    env = dict(os.environ)
    index = python_index_url()
    env.update(
        {
            "FLASHCLI_HOME": str(home / "home"),
            "UV_CACHE_DIR": str(_acceptance_cache() / "uv"),
            "FLASHCLI_BUNDLE_PIP_SPEC": str(ROOT / "flashcli-bundle"),
            "FLASHCLI_SETUP_PYTHON": sys.executable,
            "FLASHCLI_PY312_BIN": sys.executable,
            "FLASHCLI_SKIP_CUDA_USERLAND": "1",
            "FLASHCLI_SKIP_WEIGHTS": "1",
            "FLASHCLI_NO_MIRROR": "1",
            "PIP_INDEX_URL": index,
            "UV_INDEX_URL": index,
            "UV_DEFAULT_INDEX": index,
            "PYTHONUNBUFFERED": "1",
        }
    )
    prepared_uv = Path(sys.executable).with_name("uv.exe" if os.name == "nt" else "uv")
    if prepared_uv.is_file():
        env["FLASHCLI_UV_BIN"] = str(prepared_uv)
    env.pop("FLASHCLI_RUNTIME_ENV_KEY", None)
    return env


def _write_bundle(root: Path, marker: Path) -> Path:
    abi = f"{sys.version_info.major}{sys.version_info.minor:02d}"
    arch = _arch_segment()
    key = f"sm89-cu124-windows-{arch}-py{abi}"
    root.mkdir(parents=True, exist_ok=True)
    (root / "run.py").write_text(
        "from __future__ import annotations\n"
        "import json\n"
        "from pathlib import Path\n"
        "\n\n"
        f"MARKER = Path({json.dumps(str(marker))})\n"
        "\n\n"
        "class RunEngine:\n"
        "    def load(self, checkpoint: Path, preset, **options) -> None:\n"
        "        self.checkpoint = checkpoint\n"
        "\n"
        "    def predict(self, *, prompt: str = '', images=None, **kwargs) -> dict:\n"
        "        import os\n"
        "        MARKER.write_text(json.dumps({'prompt': prompt, 'checkpoint': str(self.checkpoint), 'cache_dir': os.environ.get('FLASHCLI_CACHE_DIR', '')}), encoding='utf-8')\n"
        "        return {'echo': prompt}\n",
        encoding="utf-8",
    )
    (root / "serve.py").write_text(
        "from __future__ import annotations\n"
        "from pathlib import Path\n"
        "\n\n"
        "class ServeEngine:\n"
        "    model_id = 'win-echo'\n"
        "\n"
        "    def load(self, checkpoint: Path, preset, **options) -> None:\n"
        "        self.checkpoint = checkpoint\n"
        "\n"
        "    def warmup(self, spec: str | None = None) -> None:\n"
        "        return None\n",
        encoding="utf-8",
    )
    manifest = {
        "format": "flashcli-model-bundle",
        "format_version": 4,
        "protocol_version": 1,
        "name": "win_python_echo",
        "description": "Windows native Python run/serve acceptance fixture.",
        "defaults": {
            "entry": {
                "run": {"kind": "python", "module": "run", "attr": "RunEngine"},
                "serve": {
                    "kind": "python",
                    "module": "serve",
                    "attr": "ServeEngine",
                    "capabilities": [],
                },
            },
            "python_abi": abi,
            "python_dependencies": {"torch": False, "pip": []},
            "runtime_cache": {"capacity_bytes": 1024},
            "run_options": [
                {
                    "name": "prompt",
                    "type": "string",
                    "default": "hello",
                    "help": "Text to echo.",
                    "phase": "predict",
                }
            ],
            "serve_options": [
                {
                    "name": "warmup",
                    "type": "string",
                    "help": "Warmup spec.",
                    "phase": "warmup",
                }
            ],
        },
        "environments": {
            key: {"match": {"os": "windows", "arch": arch, "python_abi": abi}},
        },
    }
    (root / "flashcli-bundle.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8"
    )
    checkpoint = root / "checkpoint"
    checkpoint.mkdir(exist_ok=True)
    (checkpoint / "model.safetensors").write_bytes(b"\0" * 16)
    return root


def _kill_tree(proc: subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    if os.name == "nt":
        subprocess.run(
            ["taskkill", "/PID", str(proc.pid), "/T", "/F"],
            capture_output=True,
            timeout=30,
        )
    else:
        proc.terminate()
    try:
        proc.wait(timeout=15)
    except subprocess.TimeoutExpired:
        proc.kill()


@pytest.fixture(scope="session")
def windows_bundle(windows_acceptance_home: Path) -> tuple[Path, Path]:
    # Stable bundle path so its runtime venv key is reusable across runs; the
    # mutable derived cache is reset at session start by the home fixture.
    root = windows_acceptance_home / "bundle-root"
    root.mkdir(parents=True, exist_ok=True)
    marker = root / "run-marker.json"
    bundle = _write_bundle(root / "win_python_echo", marker)
    return bundle, marker


def test_windows_python_bundle_run(
    windows_flashcli: Path,
    windows_acceptance_home: Path,
    windows_bundle: tuple[Path, Path],
) -> None:
    env = _cli_env(windows_acceptance_home)
    bundle, marker = windows_bundle

    proc = run_cli(
        windows_flashcli,
        env,
        "run",
        str(bundle),
        "--prompt",
        "hello-windows",
        timeout=900,
    )
    assert proc.returncode == 0, (proc.stdout[-3000:] + proc.stderr[-3000:])
    assert "Done. result type=dict" in proc.stdout
    recorded = json.loads(marker.read_text(encoding="utf-8"))
    assert recorded["prompt"] == "hello-windows"
    assert Path(recorded["checkpoint"]).is_dir()
    cache_dir = Path(recorded["cache_dir"])
    assert cache_dir.is_dir(), recorded
    assert (windows_acceptance_home / "home" / "models" / "derived") in cache_dir.parents
    venv_python = next((windows_acceptance_home / "home" / "runtimes").glob("*/venv/Scripts/python.exe"))
    assert venv_python.is_file()

    # A second run reuses the prepared venv and derived runtime cache.
    second = run_cli(
        windows_flashcli,
        env,
        "run",
        str(bundle),
        "--prompt",
        "hello-windows-2",
        timeout=300,
    )
    assert second.returncode == 0, second.stdout[-3000:] + second.stderr[-3000:]
    recorded2 = json.loads(marker.read_text(encoding="utf-8"))
    assert recorded2["prompt"] == "hello-windows-2"
    assert recorded2["cache_dir"] == recorded["cache_dir"]
    assert Path(recorded["cache_dir"]).is_dir()


def test_windows_python_bundle_serve(
    windows_flashcli: Path,
    windows_acceptance_home: Path,
    windows_bundle: tuple[Path, Path],
    tmp_path: Path,
) -> None:
    env = _cli_env(windows_acceptance_home)
    bundle, _marker = windows_bundle
    port = free_port()
    log_path = tmp_path / "serve.log"
    with log_path.open("w", encoding="utf-8") as log:
        serve = subprocess.Popen(
            [
                str(windows_flashcli),
                "serve",
                str(bundle),
                "--host",
                "127.0.0.1",
                "--port",
                str(port),
            ],
            env=env,
            stdout=log,
            stderr=subprocess.STDOUT,
            text=True,
        )
        try:
            url = f"http://127.0.0.1:{port}/health"
            try:
                health = wait_json(url, timeout=120, process=serve)
            except AssertionError as exc:
                pytest.fail(
                    f"serve health did not become ready: {exc}\n"
                    + log_path.read_text(encoding="utf-8", errors="replace")[-3000:]
                )
            assert health.get("status") == "ok", health
        finally:
            _kill_tree(serve)


def test_windows_native_exec_lane_fails_closed(
    windows_flashcli: Path, tmp_path: Path
) -> None:
    env = _cli_env(tmp_path / "home")
    bundle = tmp_path / "native_exec_bundle"
    (bundle / "runtime" / "x").mkdir(parents=True)
    manifest = {
        "format": "flashcli-model-bundle",
        "format_version": 3,
        "protocol_version": 1,
        "exec_protocol_version": 1,
        "name": "win_native_echo",
        "entry": {
            "kind": "native-exec",
            "native": {"command": ["cmd.exe", "/c", "echo", "hi"], "transport": "stdio"},
            "run": {"kind": "native-exec"},
        },
        "weights": {"source": "huggingface", "repo": "org/demo", "revision": "main"},
        "runtime": {"sm89-cu124-windows-x86_64-py310": "runtime/x"},
    }
    (bundle / "flashcli-bundle.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8"
    )
    proc = run_cli(
        windows_flashcli,
        {
            **env,
            "FLASHCLI_SKIP_PREFLIGHT": "1",
            "FLASHCLI_RUNTIME_ENV_KEY": "sm89-cu124-windows-x86_64-py310",
        },
        "run",
        str(bundle),
        timeout=120,
    )
    assert proc.returncode != 0
    output = proc.stdout + proc.stderr
    assert "not supported on Windows" in output, output[-2000:]


def test_windows_native_abi_lane_fails_closed(
    windows_flashcli: Path, tmp_path: Path
) -> None:
    env = _cli_env(tmp_path / "home")
    bundle = tmp_path / "native_abi_bundle"
    (bundle / "runtime" / "x" / "native").mkdir(parents=True)
    (bundle / "runtime" / "x" / "session").mkdir(parents=True)
    (bundle / "runtime" / "x" / "native" / "win.dll").write_bytes(b"MZ")
    (bundle / "runtime" / "x" / "session" / "nexus.dll").write_bytes(b"MZ")
    manifest = {
        "format": "flashcli-model-bundle",
        "format_version": 3,
        "protocol_version": 1,
        "runtime_abi_version": 1,
        "name": "win_native_abi",
        "entry": {
            "kind": "native-abi",
            "native": {
                "library": "{runtime_dir}/native/win.dll",
                "session_library": "{runtime_dir}/session/nexus.dll",
                "loader_symbol": "flashrt_loaded_model_open",
            },
            "run": {"kind": "native-abi"},
        },
        "weights": {"source": "huggingface", "repo": "org/demo", "revision": "main"},
        "runtime": {"sm89-cu124-windows-x86_64-py310": "runtime/x"},
    }
    (bundle / "flashcli-bundle.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8"
    )
    proc = run_cli(
        windows_flashcli,
        {
            **env,
            "FLASHCLI_SKIP_PREFLIGHT": "1",
            "FLASHCLI_RUNTIME_ENV_KEY": "sm89-cu124-windows-x86_64-py310",
        },
        "run",
        str(bundle),
        timeout=120,
    )
    assert proc.returncode != 0
    output = proc.stdout + proc.stderr
    assert "not supported on Windows" in output, output[-2000:]
