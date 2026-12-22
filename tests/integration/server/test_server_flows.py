"""HTTP-only flashserver flows: model ids, disk lifecycle, options, scheduler.

Every request uses an external model id (a local dev bundle path is the
documented development input). Bundle refs may only appear as the display-only
``bundle_ref`` field returned by ``GET /api/v1/models``.
"""

from __future__ import annotations

import json
import subprocess
import time
import urllib.parse

from support.acceptance import free_port, http_json, prepare_bundle, wait_json


def _start_server(flashserver_bin, flashcli_bin, cli_env, home, port):
    cfg = {
        "addr": f"127.0.0.1:{port}",
        "flashcli_bin": str(flashcli_bin),
        "log_dir": str(home / "home" / "logs" / "serve"),
        "max_loaded": 2,
    }
    cfg_path = home / "flashserver.json"
    cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
    env = dict(cli_env, FLASHCLI_SKIP_PREFLIGHT="1", FLASHCLI_BIN=str(flashcli_bin))
    log_path = home / "flashserver-flow.log"
    log_file = log_path.open("w", encoding="utf-8")
    proc = subprocess.Popen(
        [str(flashserver_bin), "--config", str(cfg_path)],
        env=env,
        stdout=log_file,
        stderr=subprocess.STDOUT,
        text=True,
    )
    log_file.close()
    try:
        wait_json(f"http://127.0.0.1:{port}/health", timeout=30)
    except Exception:
        proc.kill()
        out = log_path.read_text(encoding="utf-8", errors="replace") if log_path.exists() else ""
        raise AssertionError(f"server did not start:\n{out}")
    return proc


def _stop(proc):
    proc.terminate()
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()


def _wait_job(base, job_id, timeout=120):
    deadline = time.time() + timeout
    job = {}
    while time.time() < deadline:
        _, job = http_json(f"{base}/api/v1/jobs/{job_id}")
        if job.get("state") in ("done", "failed", "canceled"):
            return job
        time.sleep(0.2)
    raise AssertionError(f"job {job_id} did not finish: {job}")


def test_server_model_api_uses_model_ids(flashserver_bin, flashcli_bin, cli_env, home):
    port = free_port()
    server = _start_server(flashserver_bin, flashcli_bin, cli_env, home, port)
    base = f"http://127.0.0.1:{port}"
    bundle = prepare_bundle("exec_echo_http", home)
    model = str(bundle)
    quoted = urllib.parse.quote(model, safe="")
    try:
        # Options are addressed by model id and echo it back.
        status, options = http_json(f"{base}/api/v1/models/options?model={quoted}")
        assert status == 200, options
        assert options["model"] == model, options

        status, saved = http_json(
            f"{base}/api/v1/models/options",
            {
                "model": model,
                "host": "127.0.0.1",
                "port": 0,
                "options": {"prompt": "hi"},
            },
            method="PUT",
        )
        assert status == 200 and saved["model"] == model, saved

        status, reset = http_json(
            f"{base}/api/v1/models/options?model={quoted}", method="DELETE"
        )
        assert status == 200 and reset["model"] == model, reset

        # Preload is a disk operation.
        status, body = http_json(f"{base}/api/v1/models/preload", {"model": model})
        assert status in (200, 202), body
        assert body["model"] == model, body
        if job_id := body.get("job_id"):
            job = _wait_job(base, job_id)
            assert job["state"] == "done", job
            assert job["model"] == model, job
            assert "ref" not in job, "jobs expose model ids, not bundle refs"

        _, models = http_json(f"{base}/api/v1/models")
        row = next(item for item in models["models"] if item["model"] == model)
        assert row["bundle_ref"] == model, row
        assert "ref" not in row, "only bundle_ref is exposed for display"

        _, gateway = http_json(f"{base}/v1/models")
        assert any(item["id"] == model for item in gateway["data"]), gateway

        # Cleanup is addressed by model id and reports the model id.
        status, cleaned = http_json(
            f"{base}/api/v1/models/clean", {"models": [model]}
        )
        assert status == 200, cleaned
        result = cleaned["results"][0]
        assert result["model"] == model, result
        assert "ref" not in result, result
        assert "requested_model" not in result, result
    finally:
        _stop(server)
