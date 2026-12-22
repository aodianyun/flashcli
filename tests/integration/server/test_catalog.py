"""Real flashserver catalog/gateway resolution against a fake FlashHub."""

from __future__ import annotations

import json
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from support.acceptance import free_port, http_json, wait_json


class _Hub(BaseHTTPRequestHandler):
    device_id = ""
    requests: list[str] = []
    report: dict = {}

    def do_PUT(self):  # noqa: N802
        type(self).device_id = self.path.rsplit("/", 1)[-1]
        type(self).requests.append(self.path)
        length = int(self.headers.get("Content-Length", "0"))
        type(self).report = json.loads(self.rfile.read(length) or b"{}")
        body = json.dumps({"code": 0, "data": {"device_id": type(self).device_id, "organization_id": 7}})
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body.encode())

    def do_GET(self):  # noqa: N802
        type(self).requests.append(self.path)
        if self.path.startswith("/api/v1/models/Qwen/Qwen3-8B"):
            payload = {
                "code": 0,
                "data": {
                    "id": 5, "name": "qwen3", "model_name": "Qwen/Qwen3-8B",
                    "version": "1.0.0", "version_id": 9, "version_count": 1,
                    "organization": {"name": "xym", "display_name": "xym"},
                    "device_id": type(self).device_id,
                    "files": [{"file_path": "flashcli-bundle.json", "file_size": 1, "download_url": "http://x"}],
                },
            }
        elif self.path.startswith("/api/v1/models"):
            payload = {
                "code": 0,
                "data": {
                    "total": 1, "page": 1, "page_size": 100, "organization_id": 7,
                    "list": [{
                        "id": 5, "name": "qwen3", "model_name": "Qwen/Qwen3-8B",
                        "version": "1.0.0", "version_count": 1,
                        "organization": {"name": "xym", "display_name": "xym"},
                        "device_id": type(self).device_id,
                    }],
                },
            }
        elif self.path.startswith("/api/v1/tags"):
            payload = {"code": 0, "data": [{"id": 1, "name": "LLM", "name_cn": "LLM"}]}
        else:
            self.send_response(404)
            self.end_headers()
            return
        body = json.dumps(payload)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body.encode())

    def log_message(self, *_args):
        return


def _server(binary, cli_env, home, port, hub):
    cfg = {
        "addr": f"127.0.0.1:{port}",
        "log_dir": str(home / "home" / "logs" / "serve"),
        "max_loaded": 1,
    }
    cfg_path = home / "catalog-flashserver.json"
    cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
    env = dict(
        cli_env,
        FLASHCLI_SKIP_PREFLIGHT="1",
        FLASHCLI_DEVICE_ID="flc_test_device",
        FLASHCLI_FLASHHUB_WEB_API=f"http://127.0.0.1:{hub.server_port}/api/v1",
    )
    log_path = home / "catalog-flashserver.log"
    log_file = log_path.open("w", encoding="utf-8")
    proc = subprocess.Popen(
        [str(binary), "--config", str(cfg_path)],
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


def test_catalog_and_gateway_resolution(flashserver_bin, cli_env, home):
    _Hub.device_id = ""
    _Hub.requests.clear()
    _Hub.report = {}
    hub = ThreadingHTTPServer(("127.0.0.1", 0), _Hub)
    thread = threading.Thread(target=hub.serve_forever, daemon=True)
    thread.start()
    port = free_port()
    proc = _server(flashserver_bin, cli_env, home, port, hub)
    base = f"http://127.0.0.1:{port}"
    try:
        status, devices = http_json(f"{base}/api/v1/catalog")
        assert status == 200, devices
        assert devices["repos"][0]["model_name"] == "Qwen/Qwen3-8B"
        assert devices["organization_id"] == 7
        assert "device_id" not in json.dumps(devices), devices

        status, detail = http_json(f"{base}/api/v1/catalog/Qwen/Qwen3-8B")
        assert status == 200, detail
        assert detail["repo"]["version"] == "1.0.0"
        assert "device_id" not in json.dumps(detail), detail

        status, models = http_json(f"{base}/v1/models")
        assert status == 200, models
        assert any(item["id"] == "Qwen/Qwen3-8B" for item in models["data"])
        assert "device_id" not in json.dumps(models), models

        status, model = http_json(f"{base}/v1/models/Qwen/Qwen3-8B")
        assert status == 200, model
        assert model["id"] == "Qwen/Qwen3-8B"

        status, cleaned = http_json(f"{base}/api/v1/models/clean", {"models": ["Qwen/Qwen3-8B"]})
        assert status == 200, cleaned
        result = cleaned["results"][0]
        assert result["model"] == "Qwen/Qwen3-8B"
        assert result["removed"] is False

        deadline = time.time() + 20
        while time.time() < deadline and not (
            _Hub.device_id == "flc_test_device" and _Hub.report.get("gpu_model")
        ):
            time.sleep(0.2)
        assert any("device_id=flc_test_device" in item for item in _Hub.requests)
        assert _Hub.device_id == "flc_test_device"
        assert _Hub.report.get("gpu_model"), _Hub.report
        assert "-py" not in _Hub.report["gpu_model"], _Hub.report
        assert not (home / "home" / "flashserver" / "device.json").exists(), "device id must not be persisted"
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
        hub.shutdown()
