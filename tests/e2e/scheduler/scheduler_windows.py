#!/usr/bin/env python3
"""Real-GPU native Windows flashserver scheduler acceptance.

Required: Windows with an NVIDIA GPU visible to ``nvidia-smi``, the Windows
``flashserver``/``flashcli`` dev binaries under ``dist/go``, and network access
to FlashHub/ModelScope on the first run.

The default bundles are the Windows-native OmniVoice (TTS) and Spark
(chat/completions) bundles. The script drives a real native daemon through
preload, real inference, LRU eviction between model kinds, child crash
recovery, idle stop with preload retained, and on-demand restart.

Environment overrides:
  FLASHCLI_SCHEDULER_HOME       default dist/cache/acceptance/scheduler-windows
  FLASHCLI_SCHEDULER_PORT       default 18795
  FLASHCLI_SCHEDULER_FRESH=1    remove a previously owned test home first
  FLASHCLI_SCHEDULER_MODEL_A/B  public model ids (namespace/model)
  FLASHCLI_SCHEDULER_REPO_A/B   bundle repo pins (windows/OmniVoice, ...)
  FLASHCLI_SCHEDULER_VERSION_A/B default 1.0.0
  FLASHSERVER_BIN / FLASHCLI_BIN
"""

from __future__ import annotations

import hashlib
import json
import math
import os
import shutil
import signal
import struct
import subprocess
import sys
import time
import traceback
import urllib.error
import urllib.request
import wave
from datetime import datetime, timezone
from pathlib import Path


ROOT = Path(__file__).resolve().parents[3]
BUNDLE_SRC = ROOT / "flashcli-bundle"
SERVER_BIN = Path(
    os.environ.get(
        "FLASHSERVER_BIN", ROOT / "dist" / "go" / "flashserver-windows-amd64.exe"
    )
)
CLI_BIN = Path(
    os.environ.get(
        "FLASHCLI_BIN", ROOT / "dist" / "go" / "flashcli-windows-amd64.exe"
    )
)


def _default_home() -> Path:
    explicit = os.environ.get("FLASHCLI_SCHEDULER_HOME", "").strip()
    if explicit:
        return Path(explicit)
    cache_root = os.environ.get("FLASHCLI_ACCEPTANCE_HOME", "").strip()
    base = Path(cache_root) if cache_root else ROOT / "dist" / "cache" / "acceptance"
    return base / "scheduler-windows"


HOME = _default_home()
HOME_MARKER = ".flashcli_scheduler_test_home"
PORT = int(os.environ.get("FLASHCLI_SCHEDULER_PORT", "18795"))
BASE = f"http://127.0.0.1:{PORT}"
MODEL_A = os.environ.get("FLASHCLI_SCHEDULER_MODEL_A", "k2-fsa/OmniVoice")
MODEL_B = os.environ.get(
    "FLASHCLI_SCHEDULER_MODEL_B", "XHToken/Spark-X2.6-1.7B"
)
REPO_A = os.environ.get("FLASHCLI_SCHEDULER_REPO_A", "windows/OmniVoice")
REPO_B = os.environ.get(
    "FLASHCLI_SCHEDULER_REPO_B", "windows/Spark-X2.6-1.7B"
)
VERSION_A = os.environ.get("FLASHCLI_SCHEDULER_VERSION_A", "1.0.0")
VERSION_B = os.environ.get("FLASHCLI_SCHEDULER_VERSION_B", "1.0.0")
STRICT = "--strict" in sys.argv
EVIDENCE_PATH = HOME / "last-run.json"
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))

for _stream in (sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass


def log(*args) -> None:
    print(*args, flush=True)


def now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def skip(reason: str) -> int:
    if STRICT:
        log(f"FAIL: {reason}")
        return 2
    log(f"SKIP: {reason}")
    return 0


def daemon_env() -> dict[str, str]:
    env = os.environ.copy()
    env["FLASHCLI_HOME"] = str(HOME)
    env["PYTHONUTF8"] = "1"
    env["PYTHONUNBUFFERED"] = "1"
    if (BUNDLE_SRC / "pyproject.toml").is_file():
        env.setdefault("FLASHCLI_BUNDLE_PIP_SPEC", f"{BUNDLE_SRC}[infer]")
    return env


def _bundle_source_hash() -> str:
    digest = hashlib.sha256()
    for path in sorted(BUNDLE_SRC.rglob("*")):
        if not path.is_file() or "__pycache__" in path.parts or path.suffix == ".pyc":
            continue
        digest.update(path.relative_to(BUNDLE_SRC).as_posix().encode())
        digest.update(b"\0")
        digest.update(path.read_bytes())
    return digest.hexdigest()


def install_local_bundle() -> None:
    """Keep cached bundle venvs aligned with this checkout's protocol package."""
    if not (BUNDLE_SRC / "pyproject.toml").is_file():
        return
    venvs = sorted(HOME.glob("runtimes/*/venv/Scripts/python.exe"))
    if not venvs:
        return
    source_hash = _bundle_source_hash()
    marker = HOME / ".flashcli_bundle_source.sha"
    if marker.is_file() and marker.read_text(encoding="utf-8").strip() == source_hash:
        log("local flashcli-bundle source unchanged; reusing cached venvs")
        return
    uv = shutil.which("uv")
    if not uv:
        candidates = sorted(HOME.glob("tools/uv/*/uv.exe"))
        uv = str(candidates[-1]) if candidates else None
    for python in venvs:
        if uv:
            cmd = [
                uv,
                "pip",
                "install",
                "--python",
                str(python),
                "--no-deps",
                "--reinstall",
                str(BUNDLE_SRC),
            ]
        else:
            cmd = [
                str(python),
                "-m",
                "pip",
                "install",
                "--quiet",
                "--no-deps",
                "--force-reinstall",
                str(BUNDLE_SRC),
            ]
        log("upgrading flashcli-bundle in", python)
        result = subprocess.run(
            cmd,
            cwd=ROOT,
            env=daemon_env(),
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            timeout=300,
            check=False,
        )
        if result.returncode != 0:
            log((result.stdout or "")[-1200:])
            raise RuntimeError("cannot install local flashcli-bundle into cached bundle venv")
    marker.write_text(source_hash + "\n", encoding="utf-8")


def http(
    method: str, path: str, payload: dict | None = None, timeout: float = 300
) -> dict:
    data = None if payload is None else json.dumps(payload).encode("utf-8")
    request = urllib.request.Request(
        BASE + path,
        data=data,
        method=method,
        headers={"Content-Type": "application/json"} if data is not None else {},
    )
    try:
        with OPENER.open(request, timeout=timeout) as response:
            body = response.read()
            headers = dict(response.headers.items())
            status = response.status
    except urllib.error.HTTPError as exc:
        body = exc.read()
        headers = dict(exc.headers.items()) if exc.headers else {}
        status = exc.code
    try:
        parsed = json.loads(body.decode("utf-8")) if body else {}
    except (UnicodeDecodeError, json.JSONDecodeError):
        parsed = None
    return {"status": status, "headers": headers, "bytes": body, "json": parsed}


def get_json(path: str, timeout: float = 30) -> tuple[int, dict]:
    response = http("GET", path, timeout=timeout)
    if response["json"] is None:
        raise RuntimeError(f"GET {path}: non-JSON response")
    return response["status"], response["json"]


def _log_tail(path: Path, limit: int = 3000) -> str:
    try:
        text = path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return "(no log)"
    return text.encode("utf-8", errors="replace").decode("utf-8", errors="replace")[-limit:]


def start_daemon(name: str, overrides: dict | None = None) -> subprocess.Popen:
    cfg = {
        "addr": f"127.0.0.1:{PORT}",
        "flashcli_bin": str(CLI_BIN),
        "public_host": "127.0.0.1",
        "log_dir": str(HOME / "serve-logs"),
        "max_loaded": 1,
        "idle_stop_seconds": 600,
        "resident_start_wait_seconds": 180,
        "resident_start_timeout_seconds": 240,
        "queue_timeout_seconds": 180,
        "placement_wait_seconds": 180,
        "inference_wait_seconds": 180,
        "queue_max": 64,
        "inference_queue_max": 16,
        "min_residency_seconds": 1,
        "starvation_seconds": 1,
        "switch_cooldown_seconds": 1,
        "auto_pull": False,
        "cpu_fallback": "disabled",
    }
    if overrides:
        cfg.update(overrides)
    cfg_path = HOME / f"{name}.json"
    cfg_path.write_text(json.dumps(cfg, indent=2), encoding="utf-8")
    log_path = HOME / f"{name}.daemon.log"
    log_file = log_path.open("wb")
    proc = subprocess.Popen(
        [str(SERVER_BIN), "--config", str(cfg_path)],
        cwd=ROOT,
        env=daemon_env(),
        stdout=log_file,
        stderr=subprocess.STDOUT,
        stdin=subprocess.DEVNULL,
    )
    proc._log_file = log_file  # type: ignore[attr-defined]
    proc._log_path = log_path  # type: ignore[attr-defined]
    deadline = time.time() + 30
    while time.time() < deadline:
        if proc.poll() is not None:
            log_file.close()
            raise RuntimeError(
                f"daemon exited early ({proc.returncode}): {_log_tail(log_path)}"
            )
        try:
            status, body = get_json("/health", timeout=2)
            if status == 200 and body.get("status") == "ok":
                log(f"[daemon:{name}] pid={proc.pid} ready")
                return proc
        except Exception:
            pass
        time.sleep(0.25)
    log_text = _log_tail(log_path)
    stop_daemon(proc)
    raise RuntimeError(f"daemon health timeout: {log_text}")


def stop_daemon(proc: subprocess.Popen | None) -> None:
    if proc is None:
        return
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=15)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=10)
    log_file = getattr(proc, "_log_file", None)
    if log_file is not None:
        log_file.close()
    log(f"[daemon] stopped pid={proc.pid}")


def models_snapshot() -> list[dict]:
    status, body = get_json("/api/v1/models")
    assert status == 200, body
    return body.get("models", [])


def scheduler_snapshot() -> dict:
    status, body = get_json("/api/v1/scheduler")
    assert status == 200, body
    return body


def resources_snapshot() -> dict:
    status, body = get_json("/api/v1/resources")
    assert status == 200, body
    return body


def entry_for(models: list[dict], model_id: str) -> dict | None:
    return next(
        (
            item
            for item in models
            if str(item.get("model", "")) == model_id
            or str(item.get("model", "")).startswith(model_id + ":")
        ),
        None,
    )


def loaded_for(resources: dict, model_id: str) -> dict | None:
    return next(
        (
            item
            for item in resources.get("loaded", [])
            if str(item.get("model", "")) == model_id
            or str(item.get("model", "")).startswith(model_id + ":")
        ),
        None,
    )


def wait_job(job_id: str, timeout: float = 1800) -> dict:
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        status, body = get_json(f"/api/v1/jobs/{job_id}", timeout=30)
        if status != 200:
            raise RuntimeError(f"job {job_id} status {status}: {body}")
        state = body.get("state")
        if state != last:
            log(f"  job {job_id} state={state}")
            last = state
        if state == "done":
            return body
        if state == "failed":
            detail = body.get("error") or body.get("message") or "preload job failed"
            raise RuntimeError(f"preload job failed: {detail}")
        time.sleep(1)
    raise RuntimeError(f"job {job_id} timeout")


def ensure_preload(model_id: str, repo: str, version: str) -> tuple[dict, dict]:
    requested = f"{model_id}:{version}" if version else model_id
    log(f"[preload] model={requested} repo={repo}")
    response = http(
        "POST",
        "/api/v1/models/preload",
        {"model": requested, "repo": repo},
        timeout=180,
    )
    body = response["json"]
    if response["status"] not in (200, 202) or body is None:
        raise RuntimeError(f"preload request failed: {response['status']} {body}")
    job = None
    if body.get("job_id"):
        job = wait_job(body["job_id"])
    deadline = time.time() + 60
    while time.time() < deadline:
        entry = entry_for(models_snapshot(), model_id)
        if entry and entry.get("preload") == "preloaded":
            want_ref = f"{repo}:{version}" if version else repo
            assert entry.get("bundle_ref") == want_ref, (
                f"preload resolved {entry.get('bundle_ref')!r}, want {want_ref!r}"
            )
            log(
                f"[preload] ready model={entry.get('model')} "
                f"bundle={entry.get('bundle_ref')}"
            )
            return body, entry
        time.sleep(0.5)
    raise RuntimeError(f"preload did not become ready for {model_id}")


def wait_until_transition(target_model: str, timeout: float = 240) -> dict:
    """Wait for post-request scheduler state to settle on *target_model*."""
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        sched = scheduler_snapshot()
        resources = resources_snapshot()
        current = (
            tuple(item.get("model", "") for item in sched.get("reservations", [])),
            tuple(item.get("model", "") for item in resources.get("loaded", [])),
        )
        if current != last:
            log("  state reservations=", current[0], "loaded=", current[1])
            last = current
        loaded = loaded_for(resources, target_model)
        if len(current[0]) == 1 and (
            current[0][0] == target_model
            or current[0][0].startswith(target_model + ":")
        ) and loaded is not None:
            return {"scheduler": sched, "pid": loaded.get("pid"), "resources": resources}
        time.sleep(0.25)
    raise RuntimeError(f"scheduler did not settle on {target_model}: {last}")


def wait_no_resident(timeout: float = 40) -> bool:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if not scheduler_snapshot().get("reservations"):
            return True
        time.sleep(0.5)
    return False


def generate_reference_audio(path: Path) -> None:
    """Write a short decodable WAV for OmniVoice's required reference fields."""
    rate = 24000
    seconds = 1.5
    count = int(rate * seconds)
    with wave.open(str(path), "wb") as wav:
        wav.setnchannels(1)
        wav.setsampwidth(2)
        wav.setframerate(rate)
        frames = bytearray()
        for i in range(count):
            t = i / rate
            envelope = min(1.0, i / (rate * 0.05), (count - i) / (rate * 0.05))
            sample = envelope * (
                0.22 * math.sin(2 * math.pi * 220 * t)
                + 0.08 * math.sin(2 * math.pi * 440 * t)
            )
            frames += struct.pack("<h", int(max(-1.0, min(1.0, sample)) * 32767))
        wav.writeframes(frames)


def gateway_with_start_retry(path: str, payload: dict) -> tuple[dict, float]:
    started = time.time()
    response = None
    for attempt in range(8):
        response = http("POST", path, payload, timeout=300)
        body = response["json"]
        if response["status"] == 503 and isinstance(body, dict):
            code = (body.get("error") or {}).get("code")
            if code in ("model_starting", "model_loading") and attempt < 7:
                raw = (
                    response["headers"].get("Retry-After")
                    or response["headers"].get("retry-after")
                    or "1"
                )
                try:
                    delay = min(5.0, max(0.25, float(raw)))
                except ValueError:
                    delay = 1.0
                log(f"  gateway starting retry status=503 code={code} retry_after={delay}")
                time.sleep(delay)
                continue
        break
    assert response is not None
    return response, time.time() - started


def tts_request(reference_audio: Path) -> dict:
    payload = {
        "model": MODEL_A,
        "voice": "alloy",
        "input": "Native Windows scheduler acceptance test.",
        "reference_audio": str(reference_audio),
        "reference_text": "synthetic reference tone",
        "language": "en",
        "response_format": "wav",
    }
    response, elapsed = gateway_with_start_retry("/v1/audio/speech", payload)
    data = response["bytes"]
    log(
        f"[tts] status={response['status']} elapsed={elapsed:.2f}s bytes={len(data)} "
        f"content_type={response['headers'].get('Content-Type')}"
    )
    if response["status"] != 200:
        log("tts error:", data[:1000].decode("utf-8", errors="replace"))
        raise RuntimeError(f"TTS request failed: HTTP {response['status']}")
    assert data[:4] == b"RIFF" and data[8:12] == b"WAVE", data[:32]
    assert len(data) > 20000, len(data)
    return {
        "elapsed_s": round(elapsed, 3),
        "bytes": len(data),
        "content_type": response["headers"].get("Content-Type"),
    }


def chat_request() -> dict:
    payload = {
        "model": MODEL_B,
        "messages": [
            {"role": "user", "content": "What is 2+2? Answer with one digit."}
        ],
        "max_tokens": 48,
        "temperature": 0,
        "chat_template_kwargs": {"enable_thinking": False},
    }
    response, elapsed = gateway_with_start_retry("/v1/chat/completions", payload)
    body = response["json"]
    log(f"[chat] status={response['status']} elapsed={elapsed:.2f}s")
    if response["status"] != 200 or not isinstance(body, dict):
        raise RuntimeError(
            f"chat request failed: HTTP {response['status']} {str(body)[:800]}"
        )
    message = body["choices"][0]["message"]
    text = (message.get("content") or message.get("reasoning_content") or "").strip()
    assert text, body
    return {"elapsed_s": round(elapsed, 3), "text": text, "usage": body.get("usage")}


def assert_ready(
    model_id: str, phase: str, previous_pid: int | None = None
) -> tuple[int, dict]:
    result = wait_until_transition(model_id)
    pid = int(result["pid"])
    log(f"[{phase}] ready model={model_id} pid={pid}")
    if previous_pid is not None:
        assert pid != previous_pid, (phase, pid, previous_pid)
    return pid, result


def main() -> int:
    if os.name != "nt":
        return skip("native Windows scheduler acceptance requires Windows")
    if shutil.which("nvidia-smi") is None:
        return skip("nvidia-smi not found")
    if not SERVER_BIN.is_file() or not CLI_BIN.is_file():
        return skip(
            f"-windows dev binaries not found: {SERVER_BIN.name}/{CLI_BIN.name} "
            "(run the Windows dev-bins build)"
        )

    if os.environ.get("FLASHCLI_SCHEDULER_FRESH") == "1" and HOME.exists():
        if not (HOME / HOME_MARKER).is_file():
            raise RuntimeError(
                f"refusing to delete FLASHCLI_SCHEDULER_HOME={HOME}: missing ownership marker"
            )
        shutil.rmtree(HOME)
    HOME.mkdir(parents=True, exist_ok=True)
    (HOME / HOME_MARKER).write_text("windows scheduler acceptance cache\n", encoding="utf-8")

    reference = HOME / "scheduler_reference.wav"
    generate_reference_audio(reference)
    evidence: dict = {
        "started_at": now_iso(),
        "host": os.environ.get("COMPUTERNAME"),
        "home": str(HOME),
        "models": {
            "A": f"{MODEL_A} -> {REPO_A}:{VERSION_A}",
            "B": f"{MODEL_B} -> {REPO_B}:{VERSION_B}",
        },
        "phases": {},
        "ok": False,
    }
    proc: subprocess.Popen | None = None
    try:
        log("== phase 1: preload, real inference, LRU eviction ==")
        proc = start_daemon("max1", {"idle_stop_seconds": 600})
        preload_a, _ = ensure_preload(MODEL_A, REPO_A, VERSION_A)
        preload_b, _ = ensure_preload(MODEL_B, REPO_B, VERSION_B)
        evidence["phases"]["preload_a"] = preload_a
        evidence["phases"]["preload_b"] = preload_b
        install_local_bundle()
        initial = models_snapshot()
        for model_id in (MODEL_A, MODEL_B):
            entry = entry_for(initial, model_id)
            assert entry is not None, (model_id, initial)
            assert entry.get("preload") == "preloaded" and entry.get("resident") == "stopped", entry

        evidence["phases"]["tts_first"] = tts_request(reference)
        pid_a, state_a = assert_ready(MODEL_A, "tts_first")
        evidence["phases"]["tts_first_pid"] = pid_a
        assert loaded_for(resources_snapshot(), MODEL_B) is None

        evidence["phases"]["chat_switch"] = chat_request()
        pid_b, state_b = assert_ready(MODEL_B, "chat_switch", previous_pid=pid_a)
        evidence["phases"]["chat_switch_pid"] = pid_b
        assert loaded_for(resources_snapshot(), MODEL_A) is None

        evidence["phases"]["tts_switch_back"] = tts_request(reference)
        pid_a2, state_a2 = assert_ready(
            MODEL_A, "tts_switch_back", previous_pid=pid_b
        )
        evidence["phases"]["tts_switch_back_pid"] = pid_a2
        assert loaded_for(resources_snapshot(), MODEL_B) is None

        log("== phase 2: resident child crash recovery ==")
        os.kill(pid_a2, signal.SIGTERM)
        assert wait_no_resident(timeout=20), "killed resident was not reconciled"
        evidence["phases"]["crash_tts"] = tts_request(reference)
        pid_a3, state_a3 = assert_ready(
            MODEL_A, "tts_after_crash", previous_pid=pid_a2
        )
        evidence["phases"]["crash_restart_pid"] = pid_a3
        max1_log = getattr(proc, "_log_path", HOME / "max1.daemon.log")
        max1_text = _log_tail(max1_log, limit=200000)
        assert "sched evict" in max1_text, "expected scheduler LRU eviction logs"
        assert "sched stopped" in max1_text, "expected scheduler stop logs"
        stop_daemon(proc)
        proc = None
        time.sleep(1)

        log("== phase 3: idle stop keeps preload; restart on demand ==")
        proc = start_daemon("idle6", {"idle_stop_seconds": 6})
        evidence["phases"]["idle_tts"] = tts_request(reference)
        pid_idle1, _ = assert_ready(MODEL_A, "idle_first")
        idle_started = time.time()
        assert wait_no_resident(timeout=40), "idle resident did not stop"
        waited = time.time() - idle_started
        evidence["phases"]["idle_stop_s"] = round(waited, 2)
        log(f"[idle] resident stopped after {waited:.2f}s")
        for model_id in (MODEL_A, MODEL_B):
            entry = entry_for(models_snapshot(), model_id)
            assert entry is not None, (model_id, models_snapshot())
            assert entry.get("preload") == "preloaded" and entry.get("resident") == "stopped", entry
        evidence["phases"]["idle_tts_restart"] = tts_request(reference)
        pid_idle2, _ = assert_ready(MODEL_A, "idle_restart", previous_pid=pid_idle1)
        evidence["phases"]["idle_restart_pid"] = pid_idle2
        idle_log = getattr(proc, "_log_path", HOME / "idle6.daemon.log")
        idle_text = _log_tail(idle_log, limit=200000)
        assert "reason=idle_stop" in idle_text, "expected idle_stop scheduler log"
        evidence["ok"] = True
        log("NATIVE_WINDOWS_SCHEDULER_E2E_PASS")
        return 0
    except Exception as exc:
        evidence["error"] = repr(exc)
        evidence["traceback"] = traceback.format_exc()
        raw = traceback.format_exc()
        log("FAIL:", str(exc).encode("utf-8", errors="replace").decode("utf-8", errors="replace"))
        log(raw[-3000:])
        return 1
    finally:
        stop_daemon(proc)
        evidence["finished_at"] = now_iso()
        try:
            EVIDENCE_PATH.write_text(
                json.dumps(evidence, ensure_ascii=False, indent=2), encoding="utf-8"
            )
            log("evidence:", EVIDENCE_PATH)
        except OSError:
            pass


if __name__ == "__main__":
    raise SystemExit(main())
