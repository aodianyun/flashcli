"""Real flashserver /api/v1/apps endpoints against a local fake FlashHub.

Also covers the prepare and install jobs: the bundle tree is synced from a fake
repo so the daemon exercises the real pull path without network, and the install
script decision (`run` / `skip`) is checked end to end.
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import os
import signal
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from support.acceptance import free_port, http_json, wait_json

BUNDLE = "a/one:1.0.0"
# The external model id is deliberately different from the bundle ref so the
# tests can prove that HTTP payloads (including job progress text) never leak
# the internal ref.
MODEL = "a/one-model:1.0.0"
CELL = "sm89-cu124-linux-x86_64-py312"

BUNDLE_MANIFEST = {
    "format": "flashcli-model-bundle",
    "format_version": 4,
    "protocol_version": 1,
    "name": "one",
    "defaults": {
        "python_abi": "312",
        "entry": {"run": {"kind": "python", "module": "run", "attr": "RunEngine"}},
        "python_dependencies": {"torch": False, "pip": []},
    },
    "environments": {CELL: {"runtime": f"runtime/{CELL}"}},
}
RUN_PY = "class RunEngine:\n    def predict(self, **kw):\n        return {'echo': 'x'}\n"


def app_manifest(
    bundle: str,
    command: str | None = None,
    supported_os: list[str] | None = None,
    setup: tuple[str, str] | None = None,
) -> dict:
    install = command or "https://example.com/demo"
    manifest = {
        "format": "flashcli-application",
        "app_format_version": 1,
        "protocol_version": 1,
        "name": "demo",
        "version": "1.0.0",
        "display_name": "Demo",
        "supported": {
            "os": supported_os or ["linux", "darwin", "windows"],
            "arch": ["x86_64", "arm64"],
        },
        "install": {"commands": {"linux": install, "darwin": install, "windows": install}},
        "model": {"bundles": [{"model": bundle, "default": True, "serve": {"options": {}}}]},
        "config": [],
    }
    if setup:
        url, sha256 = setup
        manifest["setup"] = {
            "scripts": [{
                "key": "write-config",
                "kind": "python",
                "url": url,
                "sha256": sha256,
                "args": ["{base_url}", "{model}"],
            }]
        }
    return manifest


class _Hub(BaseHTTPRequestHandler):
    def _bundle_manifest(self) -> dict:
        manifest = json.loads(json.dumps(BUNDLE_MANIFEST))
        min_vram = getattr(self.server, "min_vram_mib", 0)
        if min_vram:
            manifest["resources"] = {"min_vram_mib": min_vram}
        return manifest

    def do_GET(self):  # noqa: N802
        body = None
        if self.path.startswith("/api/v1/apps?"):
            body = json.dumps(
                {
                    "code": 0,
                    "data": {
                        "list": [
                            {
                                "id": 1,
                                "name": "demo",
                                "display_name": "Demo",
                                "domain": "通用Agent",
                                "version": "1.0.0",
                                "user": {"username": "xueyueming"},
                                "supported_os": ["linux"],
                                "supported_arch": ["x86_64"],
                                "model_bundles": [{"model": MODEL, "is_default": True}],
                            }
                        ],
                        "total": 1,
                        "page": 1,
                        "page_size": 20,
                    },
                }
            ).encode()
        elif self.path.startswith("/api/v1/apps/demo"):
            command = getattr(self.server, "command", None)
            supported_os = getattr(self.server, "supported_os", None)
            setup_script = getattr(self.server, "setup_script", None)
            setup = None
            if setup_script:
                # The test pre-seeds the content-addressed setup cache, so the
                # URL only has to satisfy manifest validation.
                setup = (
                    "https://example.com/setup.py",
                    hashlib.sha256(setup_script).hexdigest(),
                )
            body = json.dumps(
                {
                    "code": 0,
                    "message": "success",
                    "data": app_manifest(MODEL, command, supported_os, setup),
                }
            ).encode()
        elif self.path == "/setup.py":
            body = getattr(self.server, "setup_script", b"")
        elif self.path.startswith("/api/v1/models/a/one-model"):
            body = json.dumps({
                "code": 0,
                "data": {
                    "id": 1,
                    "name": "one",
                    "model_name": "a/one-model",
                    "namespace": "a",
                    "organization": {"name": "a"},
                    "version": "1.0.0",
                },
            }).encode()
        elif self.path.startswith("/api/v1/repos/a/one:1.0.0"):
            manifest_bytes = json.dumps(self._bundle_manifest()).encode()
            manifest_size = len(manifest_bytes)
            run_py_size = len(RUN_PY.encode())
            files = [
                {
                    "download_url": f"http://127.0.0.1:{self.server.server_port}/repo/1/versions/1/flashcli-bundle.json",
                    "file_name": "flashcli-bundle.json",
                    "file_size": manifest_size,
                    "md5_hash": "",
                },
                {
                    "download_url": f"http://127.0.0.1:{self.server.server_port}/repo/1/versions/1/run.py",
                    "file_name": "run.py",
                    "file_size": run_py_size,
                    "md5_hash": "",
                },
                {
                    "download_url": f"http://127.0.0.1:{self.server.server_port}/repo/1/versions/1/checkpoint/model.bin",
                    "file_name": "model.bin",
                    "file_size": 16,
                    "md5_hash": "",
                },
            ]
            body = json.dumps({"code": 0, "data": {"files": files}}).encode()
        elif self.path == "/repo/1/versions/1/flashcli-bundle.json":
            body = json.dumps(self._bundle_manifest()).encode()
        elif self.path == "/repo/1/versions/1/run.py":
            body = RUN_PY.encode()
        elif self.path == "/repo/1/versions/1/checkpoint/model.bin":
            body = b"0" * 16
        if body is None:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class _HubServer(ThreadingHTTPServer):
    def __init__(
        self,
        command: str | None = None,
        supported_os: list[str] | None = None,
        setup_script: bytes | None = None,
    ):
        super().__init__(("127.0.0.1", 0), _Hub)
        self.command = command
        self.supported_os = supported_os
        self.setup_script = setup_script
        self.min_vram_mib = 0


def _start_daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub):
    port = free_port()
    cfg = tmp_path / "server.json"
    cfg.write_text(
        json.dumps(
            {
                "addr": f"127.0.0.1:{port}",
                "flashcli_bin": str(flashcli_bin),
                "log_dir": str(tmp_path / "logs"),
            }
        ),
        encoding="utf-8",
    )
    env = dict(cli_env)
    env["FLASHCLI_FLASHHUB_API"] = f"http://127.0.0.1:{hub.server_port}/api/v1/repos"
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    env["FLASHCLI_RUNTIME_ENV_KEY"] = CELL
    env["FLASHCLI_SKIP_CUDA_USERLAND"] = "1"
    env["FLASHCLI_SKIP_WEIGHTS"] = "1"
    # Never capture the daemon on an undrained pipe: a verbose runtime install
    # (uv progress for a cold cache) can fill it and block the daemon, its
    # child, and the prepare/install job forever. The daemon's own serve log
    # under tmp_path/logs keeps the diagnostics.
    # start_new_session makes the daemon a process-group leader so teardown can
    # stop the runtime installer (script/uv) with it; otherwise an orphaned
    # installer keeps the shared uv cache locks and fails the next test.
    proc = subprocess.Popen(
        [str(flashserver_bin), "--config", str(cfg)],
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.STDOUT,
        text=True,
        start_new_session=True,
    )
    return proc, f"http://127.0.0.1:{port}"


def _stop_daemon(proc) -> None:
    """Stop the daemon and every child it spawned (script/uv installs)."""
    # start_new_session makes pid the process-group id; keep using it after the
    # leader exits so surviving children are still stopped.
    pgid = proc.pid
    try:
        os.killpg(pgid, signal.SIGTERM)
    except (ProcessLookupError, PermissionError):
        pass
    try:
        proc.wait(timeout=10)
        return
    except subprocess.TimeoutExpired:
        pass
    try:
        os.killpg(pgid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()


def test_server_apps_list_and_manifest(flashserver_bin, flashcli_bin, cli_env, tmp_path):
    hub = _HubServer()
    threading.Thread(target=hub.serve_forever, daemon=True).start()
    proc, base = _start_daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub)
    try:
        wait_json(base + "/health", timeout=30)
        status, body = http_json(base + "/api/v1/apps?page=1")
        assert status == 200, body
        assert body["apps"][0]["display_name"] == "Demo"
        status, body = http_json(base + "/api/v1/apps/demo")
        assert status == 200, body
        assert body["manifest"]["name"] == "demo"
        assert body["name"] == "demo"
        status, _ = http_json(base + "/api/v1/apps/demo/status")
        assert status == 404
    finally:
        _stop_daemon(proc)
        hub.shutdown()


def _assert_public_model(model: dict, expected: str) -> None:
    assert model["model"] == expected, model
    assert "ref" not in model, "bundle ref must stay internal"


def _assert_job_events_name_model(job: dict, model: str, ref: str) -> None:
    """Job progress is user-facing: it names the model id, never the bundle ref."""
    messages = [event.get("message", "") for event in job.get("events", [])]
    assert any(model in message for message in messages), messages
    assert all(ref not in message for message in messages), messages


def _wait_job(base: str, job_id: str, timeout: float = 600.0) -> tuple[str, dict]:
    deadline = time.time() + timeout
    state, job = "", {}
    while time.time() < deadline:
        _, job = http_json(f"{base}/api/v1/jobs/{job_id}")
        state = job.get("state", "")
        if state in ("done", "failed"):
            break
        time.sleep(0.2)
    return state, job


@contextlib.contextmanager
def _fake_hub(
    command: str | None = None,
    supported_os: list[str] | None = None,
    setup_script: bytes | None = None,
):
    hub = _HubServer(command, supported_os, setup_script)
    threading.Thread(target=hub.serve_forever, daemon=True).start()
    try:
        yield hub
    finally:
        hub.shutdown()


@contextlib.contextmanager
def _daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub):
    proc, base = _start_daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub)
    try:
        wait_json(base + "/health", timeout=30)
        yield base
    finally:
        _stop_daemon(proc)


def test_server_app_prepare_pulls_bundle(flashserver_bin, flashcli_bin, cli_env, tmp_path):
    hub = _HubServer()
    threading.Thread(target=hub.serve_forever, daemon=True).start()
    proc, base = _start_daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub)
    try:
        wait_json(base + "/health", timeout=30)
        status, body = http_json(base + "/api/v1/apps/demo/prepare", {"version": "1.0.0"})
        assert status == 202, body
        job_id = body["job_id"]
        # A cold uv/venv cache on a slow link (the first prepare builds the whole
        # [infer] stack) needs more than the old 120 s budget; keep a generous
        # but still bounded wait so a real hang fails the test.
        state, job = _wait_job(base, job_id, timeout=300)
        assert state == "done", job.get("error") or job
        _assert_job_events_name_model(job, MODEL, BUNDLE)

        status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
        assert status == 200, st
        _assert_public_model(st["models"][0], MODEL)
        assert st["models"][0]["prepared"] is True
    finally:
        _stop_daemon(proc)
        hub.shutdown()


def test_server_models_dedupe_and_clean_every_cached_ref(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """One model id can have several cached bundle refs after a catalog change."""
    roots = []
    for key, ref in (
        ("a__one/1.0.0", BUNDLE),
        ("xym__one_old/1.0.0", "xym/one_old:1.0.0"),
    ):
        root = tmp_path / "home" / "bundles" / key
        root.mkdir(parents=True, exist_ok=True)
        (root / ".flashcli_bundle.json").write_text(
            json.dumps({"ref": ref, "model_id": MODEL}), encoding="utf-8"
        )
        roots.append(root)
    with _fake_hub() as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(base + "/api/v1/models")
        assert status == 200, body
        rows = [item for item in body["models"] if item["model"] == MODEL]
        assert len(rows) == 1, body
        assert rows[0]["bundle_ref"] == BUNDLE, rows[0]

        status, cleaned = http_json(
            base + "/api/v1/models/clean", {"models": [MODEL]}
        )
        assert status == 200, cleaned
        assert cleaned["results"][0]["removed"] is True, cleaned
        assert cleaned["results"][0]["model"] == MODEL, cleaned
        for root in roots:
            assert not root.exists(), f"cached ref was not cleaned: {root}"


def test_server_app_install_requires_script_decision(flashserver_bin, flashcli_bin, cli_env, tmp_path):
    """The daemon has no terminal: it must never guess about the install script."""
    with _fake_hub() as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(base + "/api/v1/apps/demo/install", {"version": "1.0.0"})
        assert status == 400, body
        assert "install_command" in body["error"]


def test_server_app_install_skip_does_not_run_script(flashserver_bin, flashcli_bin, cli_env, tmp_path):
    marker = tmp_path / "script-ran"
    command = f"printf ran > {marker}"
    with _fake_hub(command) as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(
            base + "/api/v1/apps/demo/install",
            {"version": "1.0.0", "install_command": "skip"},
        )
        assert status == 202, body
        state, job = _wait_job(base, body["job_id"])
        assert state == "done", job.get("error") or job
        _assert_job_events_name_model(job, MODEL, BUNDLE)
        assert not marker.exists()

        status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
        assert status == 200, st
        assert st["install"]["skipped"] is True
        assert not st["install"].get("executed")
        _assert_public_model(st["models"][0], MODEL)
        assert st["models"][0]["prepared"] is True

        # The externally readable server log must never expose the internal ref.
        # It keeps one line per job phase, so it need not repeat the model id.
        status, logs = http_json(base + "/api/v1/logs?kind=server&lines=500")
        assert status == 200, logs
        text = "\n".join(logs["lines"])
        assert BUNDLE not in text, text


def test_server_app_install_run_executes_script(flashserver_bin, flashcli_bin, cli_env, tmp_path):
    marker = tmp_path / "script-ran"
    command = f"printf ran > {marker}"
    with _fake_hub(command) as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(
            base + "/api/v1/apps/demo/install",
            {"version": "1.0.0", "install_command": "run"},
        )
        assert status == 202, body
        state, job = _wait_job(base, body["job_id"])
        assert state == "done", job.get("error") or job
        assert marker.read_text(encoding="utf-8") == "ran"

        status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
        assert status == 200, st
        assert st["install"]["executed"] is True
        assert not st["install"].get("skipped")


def test_server_app_install_uninstall_reinstall(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """Full cycle: install -> uninstall (purge caches) -> install again."""
    with _fake_hub() as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        for attempt in (1, 2):
            status, body = http_json(
                base + "/api/v1/apps/demo/install",
                {"version": "1.0.0", "install_command": "skip"},
            )
            assert status == 202, (attempt, body)
            state, job = _wait_job(base, body["job_id"])
            assert state == "done", (attempt, job.get("error") or job)

            status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
            assert status == 200, st
            assert st["state"] == "prepared"
            _assert_public_model(st["models"][0], MODEL)
            assert st["models"][0]["prepared"] is True

            if attempt == 1:
                status, _ = http_json(
                    base + "/api/v1/apps/demo?version=1.0.0&purge_models=1",
                    method="DELETE",
                )
                assert status == 200
                status, _ = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
                assert status == 404
                # Cleaning an already-purged model reports the model id and a
                # message without the internal bundle ref.
                status, cleaned = http_json(
                    base + "/api/v1/models/clean", {"models": [MODEL]}
                )
                assert status == 200, cleaned
                assert cleaned["results"][0]["model"] == MODEL, cleaned
                assert BUNDLE not in json.dumps(cleaned), cleaned


def test_server_app_install_configure_reinstall(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """Drives the full app lifecycle through the HTTP API only."""
    setup_script = b"""import json, os, sys
config = {"base_url": sys.argv[1], "model": sys.argv[2]}
with open(os.path.join(os.environ["HOME"], "client-config.json"), "w", encoding="utf-8") as fh:
    json.dump(config, fh)
"""
    client_home = tmp_path / "client-home"
    client_home.mkdir()
    config_path = client_home / "client-config.json"
    setup_sha = hashlib.sha256(setup_script).hexdigest()
    setup_cache = tmp_path / "home" / "setup-cache"
    setup_cache.mkdir(parents=True)
    (setup_cache / f"{setup_sha}.py").write_bytes(setup_script)

    with _fake_hub(setup_script=setup_script) as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        for attempt in (1, 2):
            status, body = http_json(
                base + "/api/v1/apps/demo/install",
                {"version": "1.0.0", "install_command": "skip"},
            )
            assert status == 202, (attempt, body)
            state, job = _wait_job(base, body["job_id"])
            assert state == "done", (attempt, job.get("error") or job)

            status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
            assert status == 200, st
            assert st["state"] == "prepared"
            _assert_public_model(st["models"][0], MODEL)

            status, st = http_json(
                base + "/api/v1/apps/demo/setup?version=1.0.0",
                {"setup_scripts": ["write-config"], "client_home": str(client_home)},
            )
            assert status == 200, st
            assert st["state"] == "ready", st
            assert st["connection"]["models"] == [MODEL]

            config = json.loads(config_path.read_text(encoding="utf-8"))
            assert config["model"] == MODEL
            assert config["base_url"].endswith("/v1")

            if attempt == 1:
                status, _ = http_json(
                    base + "/api/v1/apps/demo?version=1.0.0",
                    method="DELETE",
                )
                assert status == 200
                status, _ = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
                assert status == 404
                # Caches are kept by default, so reinstall can stay offline.
                _, models = http_json(base + "/api/v1/models")
                assert any(m["model"] == MODEL for m in models["models"])


def test_server_app_install_uses_the_client_platform(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """A Windows-only app installs from Windows while the daemon runs in WSL."""
    marker = tmp_path / "client-script-ran"
    command = f"printf ran > {marker}"
    with _fake_hub(command, supported_os=["windows"]) as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(
            base + "/api/v1/apps/demo/install",
            {
                "version": "1.0.0",
                "install_command": "client",
                "client_os": "windows",
                "client_arch": "x86_64",
            },
        )
        assert status == 202, body
        state, job = _wait_job(base, body["job_id"])
        assert state == "done", job.get("error") or job

        # The daemon must not run a command the client already handled.
        assert not marker.exists()

        status, st = http_json(base + "/api/v1/apps/demo/status?version=1.0.0")
        assert status == 200, st
        assert st["install"]["executed"] is True
        assert st["install"]["command"] == command
        _assert_public_model(st["models"][0], MODEL)
        assert st["models"][0]["prepared"] is True


def test_server_preload_versionless_normalizes_and_uses_local_cache(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """A versionless id resolves once, then local preload/list/clean stay versioned."""
    with _fake_hub() as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(base + "/api/v1/models/preload", {"model": "a/one-model"})
        assert status in (200, 202), body
        if body.get("job_id"):
            state, job = _wait_job(base, body["job_id"])
            assert state == "done", job.get("error") or job

        status, models = http_json(base + "/api/v1/models")
        assert status == 200, models
        rows = [item for item in models["models"] if item["model"] == MODEL]
        assert len(rows) == 1, models
        assert rows[0]["bundle_ref"] == BUNDLE, rows[0]

        # A versionless clean removes every cached version of the model name.
        status, cleaned = http_json(
            base + "/api/v1/models/clean", {"models": ["a/one-model"]}
        )
        assert status == 200, cleaned
        assert cleaned["results"][0]["removed"] is True, cleaned

def test_server_preload_rejects_vram_before_bundle_download(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """Admission reads flashcli-bundle.json without populating the bundle cache."""
    with _fake_hub() as hub:
        hub.min_vram_mib = 999999
        with _daemon(flashserver_bin, flashcli_bin, cli_env, tmp_path, hub) as base:
            status, body = http_json(
                base + "/api/v1/models/preload", {"model": "a/one-model"}
            )
            assert status == 409, body
            assert "999999 MiB" in body["error"], body
            assert not (tmp_path / "home" / "bundles" / "one" / "1.0.0").exists()

def test_server_storage_reports_and_cleans_stale_model_cache(
    flashserver_bin, flashcli_bin, cli_env, tmp_path
):
    """Old-device model cache is a separate rollup and is cache-cleanable."""
    old = tmp_path / "home" / "bundles" / "old" / "1.0.0"
    old.mkdir(parents=True)
    (old / ".flashcli_bundle.json").write_text(
        json.dumps(
            {
                "ref": "xym/old:1.0.0",
                "cache_key": "old/1.0.0",
                "bundle_root": str(old),
                "model_name": "a/old-model",
                "model_version": "1.0.0",
                "device_tag": "another-device",
            }
        ),
        encoding="utf-8",
    )
    weights = tmp_path / "home" / "models" / "old" / "1.0.0"
    weights.mkdir(parents=True)
    (weights / "weights.bin").write_bytes(b"x" * 32)

    with _fake_hub() as hub, _daemon(
        flashserver_bin, flashcli_bin, cli_env, tmp_path, hub
    ) as base:
        status, body = http_json(base + "/api/v1/storage")
        assert status == 200, body
        areas = {area["name"]: area for area in body["areas"]}
        assert areas["stale_models"]["rollup"] is True, body
        assert areas["stale_models"]["bytes"] > 0, body

        status, cleaned = http_json(
            base + "/api/v1/storage/clean", {"targets": ["stale_models"]}
        )
        assert status == 200, cleaned
        assert cleaned["freed_bytes"] > 0, cleaned
        assert not old.exists()
        assert not weights.exists()
