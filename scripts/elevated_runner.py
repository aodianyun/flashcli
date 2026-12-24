#!/usr/bin/env python3
"""Persistent elevated worker for Windows test profiles that require `admin`.

`scripts/test.py` uses this module only after resolving the selected profile
variants and finding `admin` in their declared `requires`. If the caller is
already elevated, no worker is used. Otherwise one worker is started with UAC
and kept alive across failed steps, fixes/resumes and subsequent `test.py`
invocations for this checkout. The worker accepts only `scripts/test.py` test
runner arguments (or its own two-step selftest), never an arbitrary executable
or script path, and uses the environment from its initial launch.
"""

from __future__ import annotations

import argparse
import codecs
import ctypes
import datetime as _dt
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time
import traceback
import uuid
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
STATE_DIR = ROOT / "dist" / "elevated-runner"
QUEUE_DIR = STATE_DIR / "queue"
RESPONSE_DIR = STATE_DIR / "responses"
LOG_DIR = STATE_DIR / "logs"
WORKER_FILE = STATE_DIR / "worker.json"
STOP_FILE = STATE_DIR / "stop.flag"
ERROR_FILE = STATE_DIR / "worker-error.log"
STATUS_FILE = STATE_DIR / "status.json"
LOCK_FILE = STATE_DIR / "worker.lock"
ENV_FILE = STATE_DIR / "worker-env.json"
DEFAULT_IDLE_MINUTES = 480

# Only test configuration/proxy values are copied to the elevated worker. Never
# copy executable search paths, PYTHONPATH/PYTHONSTARTUP, or tool binary paths:
# the elevated worker resolves tools itself from its own environment.
WORKER_ENV_KEYS = {
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM",
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT",
    "FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT",
    "FLASHCLI_TEST_WSL_DISTRO",
    "FLASHCLI_TEST_WSL_ROOT",
    "FLASHCLI_TEST_WSL_SOURCE",
    "FLASHCLI_TEST_WSL_CREATE",
    "FLASHCLI_TEST_WSL_BUILD_DISTRO",
    "FLASHCLI_TEST_WSL_PACKAGE_DISTRO",
    "FLASHCLI_TEST_WSL_INSTALLER_DISTRO",
    "FLASHCLI_TEST_WSL_USER",
    "FLASHCLI_TEST_WSL_ROOTFS",
    "FLASHCLI_WSL_DISTRO",
    "FLASHCLI_WSL_ROOT",
    "FLASHCLI_ALLOW_HOST_WSL",
    "FLASHCLI_ALLOW_HOST_INSTALL_SMOKE",
    "FLASHCLI_WINDOWS_FLAVOR_PROBE",
    "FLASHCLI_ACCEPTANCE_HOME",
    "FLASHCLI_SCHEDULER_HOME",
    "FLASHCLI_SCHEDULER_PORT",
    "FLASHCLI_TEST_HEARTBEAT_S",
    "FLASHCLI_TEST_PROBE_TIMEOUT_S",
    "FLASHCLI_TEST_INDEX_TIMEOUT_S",
    "FLASHCLI_TEST_SLOW_PROBE_S",
    "FLASHCLI_USE_MIRROR",
    "FLASHCLI_DESKTOP_API_URL",
    "FLASHCLI_DESKTOP_WSL_DISTRO",
    "FLASHCLI_DESKTOP_MODELS",
    "FLASHCLI_DESKTOP_MULTI",
    "FLASHCLI_DESKTOP_BASE_HOME",
    "FLASHCLI_ALLOW_HOST_DESKTOP",
    "PIP_INDEX_URL",
    "PIP_TRUSTED_HOST",
    "UV_INDEX_URL",
    "UV_DEFAULT_INDEX",
    "HF_ENDPOINT",
    "HF_HUB_ENDPOINT",
    "GOPROXY",
    "GOSUMDB",
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "NO_PROXY",
    "http_proxy",
    "https_proxy",
    "all_proxy",
    "no_proxy",
}


def _now() -> str:
    return _dt.datetime.now().astimezone().isoformat()


def is_admin() -> bool:
    if os.name != "nt":
        return False
    try:
        return bool(ctypes.windll.shell32.IsUserAnAdmin())
    except Exception:  # noqa: BLE001 - unavailability means not elevated
        return False


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if os.name != "nt":
        try:
            os.kill(pid, 0)
            return True
        except OSError:
            return False
    kernel32 = ctypes.windll.kernel32
    kernel32.OpenProcess.argtypes = [ctypes.c_ulong, ctypes.c_int, ctypes.c_ulong]
    kernel32.OpenProcess.restype = ctypes.c_void_p
    kernel32.GetExitCodeProcess.argtypes = [ctypes.c_void_p, ctypes.POINTER(ctypes.c_ulong)]
    kernel32.GetExitCodeProcess.restype = ctypes.c_int
    kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
    kernel32.CloseHandle.restype = ctypes.c_int
    handle = kernel32.OpenProcess(0x1000, False, int(pid))
    if not handle:
        return False
    try:
        code = ctypes.c_ulong()
        if not kernel32.GetExitCodeProcess(handle, ctypes.byref(code)):
            return False
        return code.value == 259  # STILL_ACTIVE
    finally:
        kernel32.CloseHandle(handle)


def _read_json(path: Path) -> dict | None:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def _write_json_atomic(path: Path, value: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp-" + uuid.uuid4().hex)
    tmp.write_text(json.dumps(value, ensure_ascii=False, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def _ensure_dirs() -> None:
    for directory in (STATE_DIR, QUEUE_DIR, RESPONSE_DIR, LOG_DIR):
        directory.mkdir(parents=True, exist_ok=True)


def _prepare_tool_path() -> None:
    """Prepend worker-resolved tool dirs without trusting client PATH edits."""
    parts: list[str] = []

    def add(path: Path | str | None) -> None:
        if not path:
            return
        resolved = str(Path(path))
        if os.path.isdir(resolved) and resolved not in parts:
            parts.append(resolved)

    add(Path(sys.executable).resolve().parent)
    uv_candidate = os.environ.get("FLASHCLI_UV_BIN") or shutil.which("uv")
    if uv_candidate and Path(uv_candidate).is_file():
        add(Path(uv_candidate).resolve().parent)
    elif os.environ.get("USERPROFILE"):
        uv_root = Path(os.environ["USERPROFILE"]) / "tools" / "uv"
        if uv_root.is_dir():
            for version_dir in sorted(uv_root.iterdir(), reverse=True):
                candidate = version_dir / "uv.exe"
                if candidate.is_file():
                    add(version_dir)
                    break

    bash = os.environ.get("FLASHCLI_BASH")
    if bash and Path(bash).is_file():
        add(Path(bash).resolve().parent)
    else:
        found = False
        git = shutil.which("git")
        if git:
            git_root = Path(git).resolve().parent.parent
            for candidate in (git_root / "bin" / "bash.exe", git_root / "usr" / "bin" / "bash.exe"):
                if candidate.is_file():
                    add(candidate.parent)
                    found = True
                    break
        if not found:
            for root in (os.environ.get("ProgramFiles"), os.environ.get("ProgramFiles(x86)")):
                if not root:
                    continue
                candidate = Path(root) / "Git" / "bin" / "bash.exe"
                if candidate.is_file():
                    add(candidate.parent)
                    break
    if parts:
        os.environ["PATH"] = os.pathsep.join(parts) + os.pathsep + os.environ.get("PATH", "")


def get_live_worker() -> dict | None:
    info = _read_json(WORKER_FILE)
    if not info:
        return None
    try:
        pid = int(info.get("pid", 0))
    except (TypeError, ValueError):
        return None
    if info.get("root") != str(ROOT) or not _pid_alive(pid):
        return None
    return info


def _launch_worker(idle_minutes: int) -> None:
    if os.name != "nt":
        raise RuntimeError("persistent elevated worker is only supported on Windows")
    _ensure_dirs()
    # A fresh worker must not inherit a stale stop request.
    STOP_FILE.unlink(missing_ok=True)
    ERROR_FILE.unlink(missing_ok=True)
    _write_json_atomic(
        ENV_FILE,
        {key: os.environ[key] for key in WORKER_ENV_KEYS if key in os.environ},
    )
    script = str(Path(__file__).resolve())
    params = subprocess.list2cmdline(
        [script, "--worker", "--self-elevated", "--idle-minutes", str(idle_minutes)]
    )
    shell32 = ctypes.windll.shell32
    shell32.ShellExecuteW.argtypes = [
        ctypes.c_void_p,
        ctypes.c_wchar_p,
        ctypes.c_wchar_p,
        ctypes.c_wchar_p,
        ctypes.c_wchar_p,
        ctypes.c_int,
    ]
    shell32.ShellExecuteW.restype = ctypes.c_void_p
    result = shell32.ShellExecuteW(None, "runas", sys.executable, params, str(ROOT), 0)
    if not result or int(result) <= 32:
        raise OSError("UAC elevation for the persistent test worker was cancelled or failed")


def ensure_worker(idle_minutes: int | None = None) -> tuple[dict, bool]:
    """Return (worker_info, reused). Starts the worker with UAC only if absent."""
    existing = get_live_worker()
    if existing:
        return existing, True
    minutes = idle_minutes
    if minutes is None:
        try:
            minutes = int(os.environ.get("FLASHCLI_ELEVATED_IDLE_MINUTES", DEFAULT_IDLE_MINUTES))
        except ValueError:
            minutes = DEFAULT_IDLE_MINUTES
    _launch_worker(max(1, minutes))
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        info = get_live_worker()
        if info:
            return info, False
        time.sleep(0.2)
    detail = ""
    try:
        detail = ERROR_FILE.read_text(encoding="utf-8", errors="replace")[-2000:]
    except OSError:
        pass
    raise RuntimeError("elevated test worker did not become ready" + (f": {detail}" if detail else ""))


def _acquire_worker_lock() -> bool:
    """Acquire the per-checkout worker lock without stealing an initializing owner."""
    for _ in range(2):
        try:
            fd = os.open(str(LOCK_FILE), os.O_CREAT | os.O_EXCL | os.O_WRONLY)
            os.write(fd, str(os.getpid()).encode("ascii"))
            os.close(fd)
            return True
        except FileExistsError:
            owner = 0
            try:
                owner = int(LOCK_FILE.read_text(encoding="ascii").strip() or "0")
            except (OSError, ValueError):
                owner = 0
            if owner and _pid_alive(owner):
                return False
            try:
                age = time.time() - LOCK_FILE.stat().st_mtime
            except OSError:
                return False
            if owner == 0 and age < 30:
                return False
            LOCK_FILE.unlink(missing_ok=True)
    return False


def stop_worker() -> int:
    _ensure_dirs()
    info = get_live_worker()
    pid = 0
    if info:
        pid = int(info["pid"])
        _write_json_atomic(STOP_FILE, {"requested": _now(), "by": os.getpid()})
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and _pid_alive(pid):
            time.sleep(0.2)
        if _pid_alive(pid) and is_admin():
            if os.name == "nt":
                subprocess.run(["taskkill", "/PID", str(pid), "/T", "/F"], check=False, capture_output=True)
            else:
                try:
                    os.kill(pid, signal.SIGTERM)
                except OSError:
                    pass
            time.sleep(0.5)
        if _pid_alive(pid):
            print(
                f"error: elevated test worker {pid} is still running; stop request was recorded, "
                "but worker registration was kept (retry after the current step exits)",
                file=sys.stderr,
            )
            return 1
    current = _read_json(WORKER_FILE)
    if not current or int(current.get("pid", 0) or 0) == pid or not _pid_alive(int(current.get("pid", 0) or 0)):
        WORKER_FILE.unlink(missing_ok=True)
    STOP_FILE.unlink(missing_ok=True)
    ENV_FILE.unlink(missing_ok=True)
    for directory in (QUEUE_DIR, RESPONSE_DIR):
        if directory.exists():
            for path in directory.glob("*.json"):
                path.unlink(missing_ok=True)
    print("elevated test worker stopped")
    return 0


def _status_path() -> Path:
    return STATUS_FILE


def _selftest_command(step: str) -> list[str]:
    code = (
        "import ctypes,json,os,sys;"
        "print(json.dumps({'admin':bool(ctypes.windll.shell32.IsUserAnAdmin()),"
        "'pid':os.getpid(),'ppid':os.getppid(),'step':sys.argv[1]}))"
    )
    return [sys.executable, "-c", code, step]


def _run_path(argv: list[str], log_path: Path, env: dict[str, str]) -> int:
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with log_path.open("ab") as log:
        proc = subprocess.Popen(
            argv,
            cwd=ROOT,
            env=env,
            stdout=log,
            stderr=subprocess.STDOUT,
        )
        while proc.poll() is None:
            if STOP_FILE.exists():
                if os.name == "nt":
                    subprocess.run(["taskkill", "/PID", str(proc.pid), "/T", "/F"], check=False, capture_output=True)
                else:
                    proc.terminate()
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
                with log_path.open("a", encoding="utf-8") as marker:
                    marker.write("\nelevated worker stop requested; active step was interrupted\n")
                return proc.returncode if proc.returncode is not None else 1
            time.sleep(0.2)
        return proc.returncode if proc.returncode is not None else 1


def _process_request(request: dict, self_elevated: bool) -> dict:
    request_id = str(request.get("id", ""))
    kind = str(request.get("kind", "test"))
    client_pid = int(request.get("client_pid", 0) or 0)
    started = _now()
    log_path = LOG_DIR / f"{request_id}.log"
    env = dict(os.environ)
    env["PYTHONUTF8"] = "1"
    env["PYTHONIOENCODING"] = "utf-8"
    steps: list[dict] = []
    exit_code = 0
    try:
        if kind == "selftest":
            for step in ("one", "two"):
                step_started = _now()
                code = _run_path(_selftest_command(step), log_path, env)
                steps.append({"name": f"selftest-step-{step}", "exit_code": code, "started": step_started, "finished": _now()})
                if code != 0:
                    exit_code = code
                    break
        elif kind == "test":
            args = request.get("args")
            if not isinstance(args, list) or not all(isinstance(item, str) for item in args):
                raise ValueError("test request args must be a list of strings")
            argv = [sys.executable, str(ROOT / "scripts" / "test.py"), *args]
            exit_code = _run_path(argv, log_path, env)
        else:
            raise ValueError(f"unknown elevated request kind: {kind!r}")
    except Exception as exc:  # noqa: BLE001 - reported in response/status
        exit_code = 1
        LOG_DIR.mkdir(parents=True, exist_ok=True)
        with log_path.open("a", encoding="utf-8") as log:
            log.write(f"\nelevated worker request failed: {exc}\n")
    finished = _now()
    status = {
        "kind": kind,
        "args": request.get("args", []),
        "request_id": request_id,
        "client_pid": client_pid,
        "worker_pid": os.getpid(),
        "worker_started_by_self_elevation": self_elevated,
        "handled_by_elevated_worker": True,
        "elevated_at_start": is_admin(),
        "started": started,
        "finished": finished,
        "exit_code": exit_code,
        "log": str(log_path),
    }
    if kind == "selftest":
        status["steps"] = steps
    _write_json_atomic(_status_path(), status)
    return {
        "id": request_id,
        "exit_code": exit_code,
        "log": str(log_path),
        "status_path": str(_status_path()),
        "worker_pid": os.getpid(),
        "started": started,
        "finished": finished,
    }


def _worker_loop(idle_minutes: int, self_elevated: bool) -> int:
    if not is_admin():
        _ensure_dirs()
        ERROR_FILE.write_text("elevated test worker must be started with administrator rights\n", encoding="utf-8")
        return 1
    _ensure_dirs()
    if not _acquire_worker_lock():
        return 0
    try:
        STOP_FILE.unlink(missing_ok=True)
        ERROR_FILE.unlink(missing_ok=True)
        extra_env = _read_json(ENV_FILE)
        if extra_env:
            os.environ.update({str(key): str(value) for key, value in extra_env.items()})
        _prepare_tool_path()
        _write_json_atomic(
            WORKER_FILE,
            {
                "pid": os.getpid(),
                "root": str(ROOT),
                "started": _now(),
                "user": os.environ.get("USERNAME") or os.environ.get("USER", ""),
                "python": sys.executable,
                "self_elevated": self_elevated,
                "idle_minutes": idle_minutes,
            },
        )
        last_activity = time.monotonic()
        while True:
            if STOP_FILE.exists():
                break
            requests = sorted(QUEUE_DIR.glob("request-*.json"))
            if not requests:
                if time.monotonic() - last_activity >= idle_minutes * 60:
                    break
                time.sleep(0.2)
                continue
            for path in requests:
                if STOP_FILE.exists():
                    break
                request = _read_json(path)
                path.unlink(missing_ok=True)
                if not request:
                    continue
                request_id = str(request.get("id", uuid.uuid4().hex))
                kind = request.get("kind", "test")
                if kind not in {"test", "selftest"} or not re.fullmatch(r"[0-9a-f]{32}", request_id):
                    continue
                if kind == "test":
                    args = request.get("args")
                    if (
                        not isinstance(args, list)
                        or not all(isinstance(item, str) for item in args)
                        or "--stop-elevated" in args
                    ):
                        continue
                try:
                    request["client_pid"] = int(request.get("client_pid", 0) or 0)
                except (TypeError, ValueError):
                    continue
                request["id"] = request_id
                request["kind"] = kind
                response = _process_request(request, self_elevated)
                _write_json_atomic(RESPONSE_DIR / f"response-{request_id}.json", response)
                last_activity = time.monotonic()
    except Exception:  # noqa: BLE001 - preserve worker failure for the next client
        _ensure_dirs()
        ERROR_FILE.write_text(traceback.format_exc(), encoding="utf-8")
        return 1
    finally:
        current = _read_json(WORKER_FILE)
        if current and int(current.get("pid", 0) or 0) == os.getpid():
            WORKER_FILE.unlink(missing_ok=True)
        STOP_FILE.unlink(missing_ok=True)
        try:
            owner = int(LOCK_FILE.read_text(encoding="ascii").strip() or "0")
        except (OSError, ValueError):
            owner = 0
        if owner == os.getpid():
            LOCK_FILE.unlink(missing_ok=True)
    return 0


def submit(args: list[str], *, kind: str = "test", follow: bool = True) -> int:
    """Run args through the persistent elevated worker and return its exit code."""
    worker, reused = ensure_worker()
    request_id = uuid.uuid4().hex
    request = {
        "id": request_id,
        "kind": kind,
        "args": list(args),
        "client_pid": os.getpid(),
        "submitted": _now(),
    }
    _ensure_dirs()
    _write_json_atomic(QUEUE_DIR / f"request-{request_id}.json", request)
    response_path = RESPONSE_DIR / f"response-{request_id}.json"
    log_path = LOG_DIR / f"{request_id}.log"
    deadline = time.monotonic() + 8 * 3600
    decoder = codecs.getincrementaldecoder("utf-8")(errors="replace")
    offset = 0
    while not response_path.exists():
        if time.monotonic() > deadline:
            raise RuntimeError("timed out waiting for the elevated test worker")
        if not _pid_alive(int(worker["pid"])):
            info = _read_json(WORKER_FILE)
            if not info or not _pid_alive(int(info.get("pid", 0) or 0)):
                detail = ""
                try:
                    detail = ERROR_FILE.read_text(encoding="utf-8", errors="replace")[-2000:]
                except OSError:
                    pass
                raise RuntimeError("elevated test worker exited before answering" + (f": {detail}" if detail else ""))
        if follow and log_path.exists():
            try:
                with log_path.open("rb") as log:
                    log.seek(offset)
                    chunk = log.read()
                    offset = log.tell()
                if chunk:
                    sys.stdout.write(decoder.decode(chunk))
                    sys.stdout.flush()
            except OSError:
                pass
        time.sleep(0.2)
    response = _read_json(response_path) or {}
    response_path.unlink(missing_ok=True)
    if follow and log_path.exists():
        try:
            with log_path.open("rb") as log:
                log.seek(offset)
                chunk = log.read()
            if chunk:
                sys.stdout.write(decoder.decode(chunk, final=True))
                sys.stdout.flush()
        except OSError:
            pass
    exit_code = int(response.get("exit_code", 1))
    mode = "reused" if reused else "started"
    print(
        f"[elevated] worker {response.get('worker_pid')} {mode}; request {request_id}; exit {exit_code}",
        flush=True,
    )
    return exit_code


def submit_test_args(args: list[str]) -> int:
    return submit(args, kind="test", follow=True)


def _selftest_direct() -> int:
    """Already-elevated selftest path: no worker/UAC is created."""
    env = dict(os.environ)
    env["PYTHONUTF8"] = "1"
    env["PYTHONIOENCODING"] = "utf-8"
    for step in ("one", "two"):
        code = subprocess.run(_selftest_command(step), cwd=ROOT, env=env).returncode
        if code != 0:
            return code
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--worker", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--self-elevated", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--idle-minutes", type=int, default=DEFAULT_IDLE_MINUTES)
    parser.add_argument("--stop", action="store_true")
    parser.add_argument("--selftest", action="store_true")
    parser.add_argument("--selftest-step", choices=("one", "two"), help=argparse.SUPPRESS)
    parsed = parser.parse_args()
    if parsed.selftest_step:
        print(json.dumps({
            "admin": bool(ctypes.windll.shell32.IsUserAnAdmin()),
            "pid": os.getpid(),
            "ppid": os.getppid(),
            "step": parsed.selftest_step,
        }))
        return 0
    if parsed.worker:
        return _worker_loop(max(1, parsed.idle_minutes), parsed.self_elevated)
    if parsed.stop:
        return stop_worker()
    if parsed.selftest:
        if is_admin():
            return _selftest_direct()
        return submit([], kind="selftest", follow=True)
    parser.error("use --stop, --selftest, or rely on scripts/test.py profile elevation")
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
