#!/usr/bin/env python3
"""One-UAC workflow broker for Windows test and release administrator steps.

The normal-privilege parent keeps orchestration, builds, tests and uploads in
its own token. Only steps explicitly declared with requires: [admin] are submitted
to one per-workspace supervisor. The supervisor exposes a token-authenticated
loopback JSON protocol, accepts only registered workflows, and keeps that
single elevated token across failures, retries and later administrator steps.
"""

from __future__ import annotations

import argparse
import ctypes
import datetime as _dt
import hashlib
import hmac
import json
import os
import re
import secrets
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from dataclasses import dataclass
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
WORKSPACE_ROOT = (
    Path(os.environ["FLASHCLI_ELEVATION_WORKSPACE_ROOT"]).resolve()
    if os.environ.get("FLASHCLI_ELEVATION_WORKSPACE_ROOT", "").strip()
    else ROOT
)


def _default_state_dir() -> Path:
    override = os.environ.get("FLASHCLI_ELEVATION_STATE", "").strip()
    if override:
        return Path(override).expanduser().resolve()
    workspace = hashlib.sha256(str(ROOT.resolve()).casefold().encode("utf-8")).hexdigest()[:16]
    if os.name == "nt":
        base = Path(os.environ.get("LOCALAPPDATA") or tempfile.gettempdir()) / "flashcli" / "elevation"
    else:
        base = Path(tempfile.gettempdir()) / f"flashcli-elevation-{os.getuid()}"
    return base / workspace


STATE_DIR = _default_state_dir()
LOG_DIR = STATE_DIR / "logs"
BROKER_FILE = STATE_DIR / "broker.json"
TOKEN_FILE = STATE_DIR / "broker.token"
STOP_FILE = STATE_DIR / "stop.flag"
ERROR_FILE = STATE_DIR / "worker-error.log"
STATUS_FILE = STATE_DIR / "status.json"
LOCK_FILE = STATE_DIR / "worker.lock"
ENV_FILE = STATE_DIR / "worker-env.json"
DEFAULT_IDLE_MINUTES = 480
ADMIN_SESSION_ENV = "FLASHCLI_ADMIN_SESSION"
UAC_COUNT_ENV = "FLASHCLI_ELEVATION_UAC_COUNT"
ADMIN_PROFILES = {"install_smoke", "release"}
PROTOCOL_VERSION = 1
MAX_FRAME = 2 * 1024 * 1024

# Configuration and proxy values only. Executable search paths and Python
# startup hooks are never accepted from a request or copied to the worker.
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
    "FLASHCLI_TEST_PROFILE",
    "FLASHCLI_TEST_PLATFORM",
    "FLASHCLI_TEST_STRICT",
    "FLASHCLI_RELEASE_INNER",
    "FLASHCLI_RELEASE_ENVIRONMENT_DIGEST",
    "FLASHCLI_TEST_TMP",
    "FLASHCLI_WORKSPACE_ROOT",
    "TEMP",
    "TMP",
    "TMPDIR",
    "GOCACHE",
    "GOTMPDIR",
    "UV_CACHE_DIR",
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


class BrokerError(RuntimeError):
    pass


def _now() -> str:
    return _dt.datetime.now().astimezone().isoformat()


def is_admin() -> bool:
    if os.name != "nt":
        return False
    try:
        return bool(ctypes.windll.shell32.IsUserAnAdmin())
    except Exception:  # noqa: BLE001 - unavailable means not elevated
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
        return bool(kernel32.GetExitCodeProcess(handle, ctypes.byref(code))) and code.value == 259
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


def _current_user_sid() -> str | None:
    if os.name != "nt":
        return None
    try:
        proc = subprocess.run(
            ["whoami", "/user", "/fo", "csv", "/nh"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=15,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    match = re.search(r"(S-1-[0-9-]+)", proc.stdout)
    return match.group(1) if proc.returncode == 0 and match else None


def _secure_path(path: Path) -> None:
    path.mkdir(parents=True, exist_ok=True)
    if os.name != "nt":
        path.chmod(0o700)
        return
    sid = _current_user_sid()
    if not sid:
        raise BrokerError("cannot determine the current Windows user SID")
    icacls = shutil.which("icacls.exe") or shutil.which("icacls")
    if not icacls:
        raise BrokerError("icacls is required to protect the elevation broker state")
    proc = subprocess.run(
        [
            icacls,
            str(path),
            "/inheritance:r",
            "/grant:r",
            f"*{sid}:(OI)(CI)F",
            "*S-1-5-18:(OI)(CI)F",
            "*S-1-5-32-544:(OI)(CI)F",
        ],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=30,
    )
    if proc.returncode != 0:
        raise BrokerError(
            "cannot restrict elevation broker state ACL: "
            + (proc.stderr.strip() or proc.stdout.strip())
        )


def _ensure_dirs() -> None:
    _secure_path(STATE_DIR)
    LOG_DIR.mkdir(parents=True, exist_ok=True)


def _prepare_tool_path() -> None:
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
    bash = os.environ.get("FLASHCLI_BASH")
    if bash and Path(bash).is_file():
        add(Path(bash).resolve().parent)
    else:
        git = shutil.which("git")
        if git:
            root = Path(git).resolve().parent.parent
            for candidate in (root / "bin" / "bash.exe", root / "usr" / "bin" / "bash.exe"):
                if candidate.is_file():
                    add(candidate.parent)
                    break
    if parts:
        os.environ["PATH"] = os.pathsep.join(parts) + os.pathsep + os.environ.get("PATH", "")


def _token_bytes() -> bytes:
    try:
        raw = bytes.fromhex(TOKEN_FILE.read_text(encoding="ascii").strip())
    except (OSError, ValueError) as exc:
        raise BrokerError(f"cannot read broker token: {exc}") from exc
    if len(raw) < 32:
        raise BrokerError("broker token is invalid")
    return raw


def _ensure_token() -> None:
    if TOKEN_FILE.exists():
        _token_bytes()
        return
    _ensure_dirs()
    value = secrets.token_bytes(32)
    fd = os.open(str(TOKEN_FILE), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        os.write(fd, value.hex().encode("ascii"))
    finally:
        os.close(fd)
    if os.name != "nt":
        TOKEN_FILE.chmod(0o600)


def validate_test_args(args: list[str]) -> list[str]:
    if not isinstance(args, list) or not all(isinstance(item, str) for item in args):
        raise ValueError("test request args must be a list of strings")
    if not args or args[0] not in ADMIN_PROFILES:
        raise ValueError("only administrator test profiles are registered")
    allowed_flags = {"--with-wsl", "--skip-gpu", "--fresh", "--no-build", "--list-steps"}
    for item in args[1:]:
        if item == "--module" or item.startswith("--module="):
            raise ValueError("test request attempts to override the selected admin profile")
        if item.startswith("-") and item not in allowed_flags:
            raise ValueError(f"unsupported elevated test flag: {item}")
        if not item.startswith("-") and item not in {"all", "linux", "windows"}:
            raise ValueError(f"unsupported elevated test argument: {item}")
    return list(args)


def _materialized_source(value: object) -> Path:
    if not isinstance(value, str) or not value:
        raise ValueError("workflow source is required")
    source = Path(value).resolve()
    from release_identity import source_identity
    from release_materialization import materialized_identity

    identity = materialized_identity(source)
    if identity is None and source == ROOT.resolve():
        identity = source_identity(source)
        if identity is not None and not identity.clean:
            identity = None
    if identity is None:
        raise ValueError("workflow source is not a verified Git-archive materialization")
    current = source_identity(ROOT)
    if current is None or current.git_tree != identity.git_tree:
        raise ValueError("workflow source does not match the checked-out Git tree")
    return source


def _safe_env(value: object) -> dict[str, str]:
    if value is None:
        return {}
    if not isinstance(value, dict):
        raise ValueError("workflow environment must be an object")
    result: dict[str, str] = {}
    for key, raw in value.items():
        if key not in WORKER_ENV_KEYS or isinstance(raw, (dict, list)) or raw is None:
            continue
        text = str(raw)
        if "\x00" in text or len(text) > 8192:
            raise ValueError(f"unsafe environment value for {key}")
        result[key] = text
    return result


def _powershell_script(source: Path, relative: str, parameters: dict) -> list[str]:
    script = (source / relative).resolve()
    try:
        script.relative_to(source)
    except ValueError as exc:
        raise ValueError("workflow script escapes the source tree") from exc
    if not script.is_file():
        raise ValueError(f"workflow script is missing: {relative}")
    argv = ["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", str(script)]
    for key, value in sorted(parameters.items()):
        if not re.fullmatch(r"[A-Za-z][A-Za-z0-9]*", key):
            raise ValueError(f"invalid PowerShell parameter: {key}")
        if isinstance(value, bool):
            if value:
                argv.append(f"-{key}")
            continue
        text = str(value)
        if "\x00" in text or "\r" in text or "\n" in text or len(text) > 2048:
            raise ValueError(f"unsafe PowerShell value for {key}")
        argv.extend([f"-{key}", text])
    return argv


VM_CHECKPOINT = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")


def _validate_hyperv_parameters(script: str, raw: object) -> dict:
    if raw is None:
        raw = {}
    if not isinstance(raw, dict):
        raise ValueError("Hyper-V workflow parameters must be an object")
    if script == "New-VMCheckpoint.ps1":
        allowed = {"VMName", "Name", "Replace"}
    elif script == "Restore-VMCheckpoint.ps1":
        allowed = {"VMName", "Name", "NoStart"}
    else:
        raise ValueError("unregistered Hyper-V checkpoint script")
    result: dict = {}
    for key, value in raw.items():
        if key not in allowed:
            raise ValueError(f"unsupported Hyper-V checkpoint parameter: {key}")
        if key in {"VMName", "Name"}:
            if not isinstance(value, str) or not VM_CHECKPOINT.fullmatch(value):
                raise ValueError(f"invalid VM/checkpoint name for {key}")
            result[key] = value
        else:
            if not isinstance(value, bool):
                raise ValueError(f"{key} must be a boolean")
            result[key] = value
    if "VMName" not in result or "Name" not in result:
        raise ValueError("Hyper-V checkpoint workflow requires VMName and Name")
    return result


def _validate_workflow_request(payload: dict) -> dict:
    if not isinstance(payload, dict):
        raise ValueError("workflow request must be an object")
    workflow = str(payload.get("workflow") or "")
    source = _materialized_source(payload.get("source"))
    env = _safe_env(payload.get("env"))
    try:
        timeout = float(payload.get("timeout_s", 1800))
    except (TypeError, ValueError) as exc:
        raise ValueError("invalid workflow timeout") from exc
    if not (1 <= timeout <= 8 * 3600):
        raise ValueError("workflow timeout is outside 1..28800 seconds")

    if workflow in {"windows-installer-smoke", "windows-installer-package"}:
        params: dict = {}
        if workflow == "windows-installer-smoke":
            flavor = str(payload.get("flavor") or "both")
            if flavor not in {"both", "native", "wsl"}:
                raise ValueError("installer smoke flavor must be native, wsl or both")
            params["InstallSmoke"] = True
            if flavor != "both":
                params["SmokeOnly"] = True
                params["Flavor"] = flavor
        argv = _powershell_script(
            source,
            "tests/release/windows_package.ps1",
            params,
        )
        resources = (
            ("vm:FLASHTEST-VHD", "windows-installer")
            if workflow == "windows-installer-smoke"
            else ("windows-package",)
        )
    elif workflow == "cli-install-smoke-windows":
        argv = _powershell_script(source, "tests/release/cli_install_smoke_windows.ps1", {})
        resources = ("vm:FLASHTEST-VHD", "windows-installer")
    elif workflow in {"install-smoke-windows", "release-admin-phases"}:
        profile = "install_smoke" if workflow == "install-smoke-windows" else "release"
        args = validate_test_args([profile, *list(payload.get("args") or [])])
        argv = [sys.executable, str(source / "scripts" / "test.py"), *args]
        resources = ("test-profile",)
    elif workflow == "hyperv-checkpoint-manage":
        script = str(payload.get("script") or "")
        params = _validate_hyperv_parameters(script, payload.get("parameters"))
        argv = _powershell_script(
            source,
            f"tests/release/windows-vm/scripts/{script}",
            params,
        )
        resources = ("vm:FLASHTEST-VHD",)
    elif workflow in {"hyperv-vm-status", "hyperv-vm-discover"}:
        params = payload.get("parameters") or {}
        if not isinstance(params, dict):
            raise ValueError("Hyper-V status parameters must be an object")
        allowed = {"VMName", "NativeCheckpoint", "WslCheckpoint"}
        if workflow == "hyperv-vm-discover":
            allowed.discard("VMName")
        unknown = set(params) - allowed
        if unknown:
            raise ValueError(f"unsupported Hyper-V status parameters: {sorted(unknown)}")
        normalized: dict[str, str] = {}
        defaults = (
            (("VMName", ""),)
            if workflow == "hyperv-vm-status"
            else ()
        )
        for key, default in (
            *defaults,
            ("NativeCheckpoint", "clean-no-wsl-v3"),
            ("WslCheckpoint", "wsl-ready-logon"),
        ):
            value = params.get(key, default)
            if not isinstance(value, str) or not VM_CHECKPOINT.fullmatch(value):
                raise ValueError(f"invalid VM/checkpoint name for {key}")
            normalized[key] = value
        script = (
            "Get-VMStatus.ps1"
            if workflow == "hyperv-vm-status"
            else "Find-CleanVMs.ps1"
        )
        argv = _powershell_script(
            source,
            f"tests/release/windows-vm/scripts/{script}",
            normalized,
        )
        resources = (
            (f"vm:{normalized['VMName']}",)
            if workflow == "hyperv-vm-status"
            else ("vm:hyperv-discovery",)
        )
    elif workflow == "hyperv-vm-acceptance":
        script = str(payload.get("script") or "")
        params = payload.get("parameters") or {}
        if not isinstance(params, dict):
            raise ValueError("VM acceptance parameters must be an object")
        if script == "run-acceptance.ps1":
            allowed = {
                "Scenario", "VMName", "SetupExe", "ValidateOnly", "PayloadDir",
                "CleanCheckpoint", "PreflightCheckpoint", "InstalledCheckpoint",
                "WSLReadyCheckpoint", "EvidenceDir", "LedgerPath", "RetryFailed", "KeepRunning",
            }
        elif script == "run-installer-smoke.ps1":
            allowed = {
                "VMName", "Checkpoint", "Flavor", "InstallerPath", "SwitchInstallerPath",
                "GoDist", "ClientExe", "ServerOnly", "RootfsPath", "OutputJson",
                "EvidenceDir", "TimeoutSec",
            }
        else:
            raise ValueError("unregistered Hyper-V acceptance script")
        unknown = set(params) - allowed
        if unknown:
            raise ValueError(f"unsupported Hyper-V acceptance parameters: {sorted(unknown)}")
        relative = f"tests/release/windows-vm/scripts/{script}"
        argv = _powershell_script(source, relative, params)
        resources = ("vm:FLASHTEST-VHD",)
    else:
        raise ValueError(f"workflow {workflow!r} is not registered")
    return {
        "workflow": workflow,
        "source": source,
        "argv": argv,
        "env": env,
        "timeout_s": timeout,
        "resources": resources,
    }


class _JobObject:
    """Kill a workflow's complete child tree on timeout, cancel or close."""

    def __init__(self, process: subprocess.Popen):
        self.handle = None
        if os.name != "nt":
            return
        try:
            kernel32 = ctypes.windll.kernel32

            class IO_COUNTERS(ctypes.Structure):
                _fields_ = [(name, ctypes.c_ulonglong) for name in (
                    "ReadOperationCount", "WriteOperationCount", "OtherOperationCount",
                    "ReadTransferCount", "WriteTransferCount", "OtherTransferCount",
                )]

            class BASIC(ctypes.Structure):
                _fields_ = [
                    ("PerProcessUserTimeLimit", ctypes.c_longlong),
                    ("PerJobUserTimeLimit", ctypes.c_longlong),
                    ("LimitFlags", ctypes.c_ulong),
                    ("MinimumWorkingSetSize", ctypes.c_size_t),
                    ("MaximumWorkingSetSize", ctypes.c_size_t),
                    ("ActiveProcessLimit", ctypes.c_ulong),
                    ("Affinity", ctypes.c_size_t),
                    ("PriorityClass", ctypes.c_ulong),
                    ("SchedulingClass", ctypes.c_ulong),
                ]

            class EXTENDED(ctypes.Structure):
                _fields_ = [
                    ("BasicLimitInformation", BASIC),
                    ("IoInfo", IO_COUNTERS),
                    ("ProcessMemoryLimit", ctypes.c_size_t),
                    ("JobMemoryLimit", ctypes.c_size_t),
                    ("PeakProcessMemoryUsed", ctypes.c_size_t),
                    ("PeakJobMemoryUsed", ctypes.c_size_t),
                ]

            kernel32.CreateJobObjectW.argtypes = [ctypes.c_void_p, ctypes.c_wchar_p]
            kernel32.CreateJobObjectW.restype = ctypes.c_void_p
            kernel32.SetInformationJobObject.argtypes = [
                ctypes.c_void_p,
                ctypes.c_int,
                ctypes.c_void_p,
                ctypes.c_ulong,
            ]
            kernel32.SetInformationJobObject.restype = ctypes.c_int
            kernel32.AssignProcessToJobObject.argtypes = [ctypes.c_void_p, ctypes.c_void_p]
            kernel32.AssignProcessToJobObject.restype = ctypes.c_int
            kernel32.TerminateJobObject.argtypes = [ctypes.c_void_p, ctypes.c_uint]
            kernel32.TerminateJobObject.restype = ctypes.c_int
            kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
            kernel32.CloseHandle.restype = ctypes.c_int
            handle = kernel32.CreateJobObjectW(None, None)
            if not handle:
                return
            info = EXTENDED()
            info.BasicLimitInformation.LimitFlags = 0x2000
            ok = kernel32.SetInformationJobObject(handle, 9, ctypes.byref(info), ctypes.sizeof(info))
            if not ok or not kernel32.AssignProcessToJobObject(handle, int(process._handle)):
                kernel32.CloseHandle(handle)
                return
            self.handle = handle
        except Exception:  # noqa: BLE001 - taskkill remains the fallback
            self.handle = None

    def terminate(self) -> None:
        if self.handle:
            try:
                ctypes.windll.kernel32.TerminateJobObject(self.handle, 1)
            except Exception:  # noqa: BLE001
                pass

    def close(self) -> None:
        if self.handle:
            try:
                ctypes.windll.kernel32.CloseHandle(self.handle)
            except Exception:  # noqa: BLE001
                pass
            self.handle = None


def _kill_process_tree(proc: subprocess.Popen, job: _JobObject | None = None) -> None:
    if job is not None:
        job.terminate()
    if proc.poll() is None:
        if os.name == "nt":
            subprocess.run(
                ["taskkill", "/PID", str(proc.pid), "/T", "/F"],
                check=False,
                capture_output=True,
            )
        else:
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except OSError:
                proc.terminate()
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()


def _run_workflow(
    request: dict,
    *,
    cancel: threading.Event,
    out_path: Path,
    err_path: Path,
) -> dict:
    env = dict(os.environ)
    env.update(request["env"])
    env[ADMIN_SESSION_ENV] = str((_read_json(BROKER_FILE) or {}).get("session_id", ""))
    env[UAC_COUNT_ENV] = "1"
    env["PYTHONUTF8"] = "1"
    env["PYTHONIOENCODING"] = "utf-8"
    started = time.monotonic()
    timed_out = False
    with out_path.open("wb") as out, err_path.open("wb") as err:
        kwargs: dict = {}
        if os.name == "nt":
            kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
        else:
            kwargs["start_new_session"] = True
        proc = subprocess.Popen(
            request["argv"],
            cwd=request["source"],
            env=env,
            stdout=out,
            stderr=err,
            **kwargs,
        )
        job = _JobObject(proc)
        deadline = started + request["timeout_s"]
        try:
            while proc.poll() is None:
                if cancel.is_set():
                    _kill_process_tree(proc, job)
                    break
                if time.monotonic() >= deadline:
                    timed_out = True
                    _kill_process_tree(proc, job)
                    break
                time.sleep(0.1)
            code = proc.wait()
        finally:
            job.close()
    return {
        "exit_code": int(code),
        "timed_out": timed_out,
        "cancelled": cancel.is_set(),
        "duration_s": round(time.monotonic() - started, 3),
    }


@dataclass
class _Running:
    cancel: threading.Event
    started: str
    workflow: str


RUNNING: dict[str, _Running] = {}
RUNNING_LOCK = threading.Lock()
RESOURCE_LOCKS: dict[str, threading.Lock] = {}
RESOURCE_GUARD = threading.Lock()


def _resource_lock(name: str) -> threading.Lock:
    with RESOURCE_GUARD:
        return RESOURCE_LOCKS.setdefault(name, threading.Lock())


def _send_frame(sock: socket.socket, value: dict) -> None:
    data = json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    if len(data) > MAX_FRAME:
        raise ValueError("broker response is too large")
    sock.sendall(struct.pack("!I", len(data)) + data)


def _read_exact(sock: socket.socket, count: int) -> bytes:
    chunks = bytearray()
    while len(chunks) < count:
        chunk = sock.recv(count - len(chunks))
        if not chunk:
            raise EOFError("broker connection closed")
        chunks.extend(chunk)
    return bytes(chunks)


def _recv_frame(sock: socket.socket) -> dict:
    length = struct.unpack("!I", _read_exact(sock, 4))[0]
    if length <= 0 or length > MAX_FRAME:
        raise ValueError("invalid broker frame length")
    value = json.loads(_read_exact(sock, length).decode("utf-8"))
    if not isinstance(value, dict):
        raise ValueError("broker frame must be an object")
    return value


def _handle_connection(conn: socket.socket, token: bytes) -> None:
    conn.settimeout(15)
    try:
        envelope = _recv_frame(conn)
        supplied = str(envelope.get("token") or "")
        if not hmac.compare_digest(supplied, token.hex()):
            _send_frame(conn, {"ok": False, "error": "authentication failed"})
            return
        if envelope.get("version") != PROTOCOL_VERSION:
            _send_frame(conn, {"ok": False, "error": "unsupported broker protocol version"})
            return
        action = envelope.get("action")
        if action == "status":
            with RUNNING_LOCK:
                running = {key: vars(value) | {"cancel": value.cancel.is_set()} for key, value in RUNNING.items()}
            _send_frame(conn, {"ok": True, "pid": os.getpid(), "running": running})
            return
        if action == "cancel":
            request_id = str(envelope.get("request_id") or "")
            with RUNNING_LOCK:
                run = RUNNING.get(request_id)
            if run is None:
                _send_frame(conn, {"ok": False, "error": "unknown active request"})
                return
            run.cancel.set()
            _send_frame(conn, {"ok": True, "cancelled": request_id})
            return
        if action != "submit":
            _send_frame(conn, {"ok": False, "error": "unknown broker action"})
            return
        request_id = str(envelope.get("request_id") or "")
        if not re.fullmatch(r"[0-9a-f]{32}", request_id):
            _send_frame(conn, {"ok": False, "error": "invalid request ID"})
            return
        client_pid = int(envelope.get("client_pid", 0) or 0)
        if not _pid_alive(client_pid):
            _send_frame(conn, {"ok": False, "error": "requesting process is not alive"})
            return
        try:
            request = _validate_workflow_request(envelope.get("request") or {})
        except (ValueError, OSError, BrokerError) as exc:
            _send_frame(conn, {"ok": False, "error": str(exc)})
            return
        cancel = threading.Event()
        with RUNNING_LOCK:
            if request_id in RUNNING:
                _send_frame(conn, {"ok": False, "error": "duplicate request ID"})
                return
            RUNNING[request_id] = _Running(cancel, _now(), request["workflow"])
        out_path = LOG_DIR / f"{request_id}.out.log"
        err_path = LOG_DIR / f"{request_id}.err.log"
        locks = [_resource_lock(name) for name in request["resources"]]
        for lock in locks:
            lock.acquire()
        try:
            result = _run_workflow(
                request,
                cancel=cancel,
                out_path=out_path,
                err_path=err_path,
            )
            status = {
                "workflow": request["workflow"],
                "request_id": request_id,
                "client_pid": client_pid,
                "worker_pid": os.getpid(),
                "elevation_mode": "broker_session",
                "uac_count": 1,
                "started": RUNNING[request_id].started,
                "finished": _now(),
                "out_log": str(out_path),
                "err_log": str(err_path),
                **result,
            }
            _write_json_atomic(STATUS_FILE, status)
            _send_frame(conn, {"ok": True, "result": status})
        except Exception as exc:  # noqa: BLE001
            _send_frame(conn, {"ok": False, "error": f"workflow execution failed: {exc}"})
        finally:
            for lock in reversed(locks):
                lock.release()
            with RUNNING_LOCK:
                RUNNING.pop(request_id, None)
    except (OSError, EOFError, ValueError, json.JSONDecodeError) as exc:
        try:
            _send_frame(conn, {"ok": False, "error": str(exc)})
        except OSError:
            pass
    finally:
        conn.close()


def get_live_worker() -> dict | None:
    info = _read_json(BROKER_FILE)
    if not info:
        return None
    try:
        pid = int(info.get("pid", 0))
        port = int(info.get("port", 0))
    except (TypeError, ValueError):
        return None
    if info.get("root") != str(WORKSPACE_ROOT) or not (0 < port < 65536) or not _pid_alive(pid):
        return None
    return info


def _worker_arguments(idle_minutes: int) -> list[str]:
    """Build an elevated worker command with an explicit broker identity.

    Windows elevation can start the worker without the parent's overridden
    environment.  In particular, a formal release parent may deliberately pin
    the original checkout's broker state while its script lives in a temporary
    materialized tree.  The elevated process must therefore receive both paths
    on its command line instead of recomputing them from its own script path.
    """
    return [
        str(Path(__file__).resolve()),
        "--worker",
        "--self-elevated",
        "--idle-minutes",
        str(idle_minutes),
        "--state-dir",
        str(STATE_DIR),
        "--workspace-root",
        str(WORKSPACE_ROOT),
    ]


def _configure_worker_identity(state_dir: Path, workspace_root: Path) -> None:
    """Bind a newly elevated worker to the parent broker before reading secrets."""
    global STATE_DIR, LOG_DIR, BROKER_FILE, TOKEN_FILE, STOP_FILE
    global ERROR_FILE, STATUS_FILE, LOCK_FILE, ENV_FILE, WORKSPACE_ROOT
    STATE_DIR = state_dir.expanduser().resolve()
    LOG_DIR = STATE_DIR / "logs"
    BROKER_FILE = STATE_DIR / "broker.json"
    TOKEN_FILE = STATE_DIR / "broker.token"
    STOP_FILE = STATE_DIR / "stop.flag"
    ERROR_FILE = STATE_DIR / "worker-error.log"
    STATUS_FILE = STATE_DIR / "status.json"
    LOCK_FILE = STATE_DIR / "worker.lock"
    ENV_FILE = STATE_DIR / "worker-env.json"
    WORKSPACE_ROOT = workspace_root.expanduser().resolve()
    os.environ["FLASHCLI_ELEVATION_STATE"] = str(STATE_DIR)
    os.environ["FLASHCLI_ELEVATION_WORKSPACE_ROOT"] = str(WORKSPACE_ROOT)


def _launch_worker(idle_minutes: int) -> None:
    if os.name != "nt":
        raise RuntimeError("persistent elevated broker is only supported on Windows")
    _ensure_dirs()
    _ensure_token()
    STOP_FILE.unlink(missing_ok=True)
    ERROR_FILE.unlink(missing_ok=True)
    _write_json_atomic(ENV_FILE, {key: os.environ[key] for key in WORKER_ENV_KEYS if key in os.environ})
    params = subprocess.list2cmdline(_worker_arguments(idle_minutes))
    shell32 = ctypes.windll.shell32
    result = shell32.ShellExecuteW(None, "runas", sys.executable, params, str(ROOT), 0)
    if not result or int(result) <= 32:
        raise OSError("UAC elevation for the persistent broker was cancelled or failed")


def ensure_worker(idle_minutes: int | None = None) -> tuple[dict, bool]:
    if is_admin():
        raise BrokerError("process already has administrator rights; nested elevation is forbidden")
    if os.environ.get(ADMIN_SESSION_ENV):
        raise BrokerError("an elevation session is already active; nested elevation is forbidden")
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
    raise BrokerError("elevated broker did not become ready" + (f": {detail}" if detail else ""))


def _acquire_worker_lock() -> bool:
    for _ in range(2):
        try:
            fd = os.open(str(LOCK_FILE), os.O_CREAT | os.O_EXCL | os.O_WRONLY)
            os.write(fd, str(os.getpid()).encode("ascii"))
            os.close(fd)
            return True
        except FileExistsError:
            try:
                owner = int(LOCK_FILE.read_text(encoding="ascii").strip() or "0")
            except (OSError, ValueError):
                owner = 0
            if owner and _pid_alive(owner):
                return False
            try:
                if owner == 0 and time.time() - LOCK_FILE.stat().st_mtime < 30:
                    return False
            except OSError:
                return False
            LOCK_FILE.unlink(missing_ok=True)
    return False


def stop_worker() -> int:
    _ensure_dirs()
    info = get_live_worker()
    if info:
        pid = int(info["pid"])
        _write_json_atomic(STOP_FILE, {"requested": _now(), "by": os.getpid()})
        with RUNNING_LOCK:
            for run in RUNNING.values():
                run.cancel.set()
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline and _pid_alive(pid):
            time.sleep(0.2)
        if _pid_alive(pid):
            print(
                f"error: elevated broker {pid} is still running after a coordinated stop request",
                file=sys.stderr,
            )
            return 1
    BROKER_FILE.unlink(missing_ok=True)
    STOP_FILE.unlink(missing_ok=True)
    ENV_FILE.unlink(missing_ok=True)
    if LOG_DIR.exists():
        for path in LOG_DIR.glob("*.log"):
            path.unlink(missing_ok=True)
    print("elevated broker stopped")
    return 0


def _worker_loop(idle_minutes: int, self_elevated: bool) -> int:
    if not is_admin():
        _ensure_dirs()
        ERROR_FILE.write_text("elevated broker must run with administrator rights\n", encoding="utf-8")
        return 1
    try:
        _ensure_dirs()
        token = _token_bytes()
    except BrokerError as exc:
        ERROR_FILE.write_text(str(exc) + "\n", encoding="utf-8")
        return 1
    if not _acquire_worker_lock():
        return 0
    server: socket.socket | None = None
    try:
        extra_env = _read_json(ENV_FILE)
        if extra_env:
            os.environ.update({str(key): str(value) for key, value in extra_env.items()})
        _prepare_tool_path()
        STOP_FILE.unlink(missing_ok=True)
        ERROR_FILE.unlink(missing_ok=True)
        server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        server.bind(("127.0.0.1", 0))
        server.listen(16)
        server.settimeout(1.0)
        host, port = server.getsockname()
        _write_json_atomic(
            BROKER_FILE,
            {
                "protocol": PROTOCOL_VERSION,
                "pid": os.getpid(),
                "host": host,
                "port": port,
                "root": str(WORKSPACE_ROOT),
                "session_id": uuid.uuid4().hex,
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
            with RUNNING_LOCK:
                active = bool(RUNNING)
            if not active and time.monotonic() - last_activity >= idle_minutes * 60:
                break
            try:
                conn, _ = server.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            last_activity = time.monotonic()
            threading.Thread(target=_handle_connection, args=(conn, token), daemon=True).start()
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            with RUNNING_LOCK:
                if not RUNNING:
                    break
            time.sleep(0.2)
        return 0
    except Exception as exc:  # noqa: BLE001
        ERROR_FILE.write_text(f"{exc}\n", encoding="utf-8")
        return 1
    finally:
        if server is not None:
            server.close()
        BROKER_FILE.unlink(missing_ok=True)
        LOCK_FILE.unlink(missing_ok=True)


def _exchange(envelope: dict, *, info: dict | None = None) -> dict:
    info = info or get_live_worker()
    if not info:
        raise BrokerError("elevated broker is not running")
    token = _token_bytes()
    sock = socket.create_connection((info["host"], int(info["port"])), timeout=15)
    try:
        _send_frame(sock, {"version": PROTOCOL_VERSION, "token": token.hex(), **envelope})
        response = _recv_frame(sock)
    finally:
        sock.close()
    if not response.get("ok"):
        raise BrokerError(str(response.get("error") or "broker rejected request"))
    return response


def _read_chunk(path: Path, offset: int) -> tuple[bytes, int]:
    try:
        with path.open("rb") as handle:
            handle.seek(offset)
            data = handle.read()
            return data, handle.tell()
    except OSError:
        return b"", offset


def submit_workflow(
    workflow: str,
    *,
    source: Path,
    env: dict[str, str] | None = None,
    timeout_s: float = 1800,
    follow: bool = True,
    extra: dict | None = None,
    quiet: bool = False,
) -> dict:
    if is_admin() or os.environ.get(ADMIN_SESSION_ENV):
        raise BrokerError("nested elevation is forbidden")
    worker, reused = ensure_worker()
    request_id = uuid.uuid4().hex
    payload = {
        "workflow": workflow,
        "source": str(source),
        "env": {key: value for key, value in (env or {}).items() if key in WORKER_ENV_KEYS},
        "timeout_s": timeout_s,
        **(extra or {}),
    }
    sock = socket.create_connection((worker["host"], int(worker["port"])), timeout=15)
    sock.settimeout(None)
    out_path = LOG_DIR / f"{request_id}.out.log"
    err_path = LOG_DIR / f"{request_id}.err.log"
    offsets = [0, 0]
    try:
        _send_frame(
            sock,
            {
                "version": PROTOCOL_VERSION,
                "token": _token_bytes().hex(),
                "action": "submit",
                "request_id": request_id,
                "client_pid": os.getpid(),
                "request": payload,
            },
        )
        response_holder: list[dict | Exception] = []

        def receive() -> None:
            try:
                response_holder.append(_recv_frame(sock))
            except Exception as exc:  # noqa: BLE001
                response_holder.append(exc)

        thread = threading.Thread(target=receive, daemon=True)
        thread.start()
        while thread.is_alive():
            if follow:
                out, offsets[0] = _read_chunk(out_path, offsets[0])
                err, offsets[1] = _read_chunk(err_path, offsets[1])
                if out:
                    sys.stdout.buffer.write(out)
                    sys.stdout.buffer.flush()
                if err:
                    sys.stderr.buffer.write(err)
                    sys.stderr.buffer.flush()
            thread.join(0.2)
        if not response_holder:
            raise BrokerError("broker closed without a response")
        if isinstance(response_holder[0], Exception):
            raise response_holder[0]
        response = response_holder[0]
    finally:
        sock.close()
    if not response.get("ok"):
        raise BrokerError(str(response.get("error") or "broker rejected workflow"))
    result = response.get("result") or {}
    stdout = out_path.read_bytes() if out_path.exists() else b""
    stderr = err_path.read_bytes() if err_path.exists() else b""
    if follow:
        if stdout[offsets[0] :]:
            sys.stdout.buffer.write(stdout[offsets[0] :])
            sys.stdout.buffer.flush()
        if stderr[offsets[1] :]:
            sys.stderr.buffer.write(stderr[offsets[1] :])
            sys.stderr.buffer.flush()
    mode = "reused" if reused else "started"
    if not quiet:
        print(
            f"[elevated] workflow {workflow} via broker {result.get('worker_pid')} ({mode}); "
            f"request {request_id}; exit {result.get('exit_code')}",
            flush=True,
        )
    return {
        **result,
        "stdout": stdout.decode("utf-8", "replace"),
        "stderr": stderr.decode("utf-8", "replace"),
        "returncode": int(result.get("exit_code", 1)),
        "request_id": request_id,
        "session_id": worker.get("session_id", ""),
        "reused": reused,
    }


def submit_test_args(args: list[str]) -> int:
    validated = validate_test_args(args)
    workflow = "install-smoke-windows" if validated[0] == "install_smoke" else "release-admin-phases"
    result = submit_workflow(
        workflow,
        source=ROOT,
        env=os.environ,
        timeout_s=8 * 3600,
        follow=True,
    )
    return int(result.get("returncode", 1))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--worker", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--self-elevated", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--idle-minutes", type=int, default=DEFAULT_IDLE_MINUTES)
    parser.add_argument("--stop", action="store_true")
    parser.add_argument("--status", action="store_true")
    parser.add_argument("--workflow", choices=(
        "windows-installer-smoke", "windows-installer-package", "cli-install-smoke-windows",
        "hyperv-vm-acceptance", "hyperv-checkpoint-manage", "hyperv-vm-status",
        "hyperv-vm-discover",
    ))
    parser.add_argument("--source", type=Path, default=ROOT)
    parser.add_argument("--payload-json", default="{}")
    parser.add_argument("--timeout", type=float, default=1800)
    parser.add_argument("--state-dir", type=Path, default=None, help=argparse.SUPPRESS)
    parser.add_argument("--workspace-root", type=Path, default=None, help=argparse.SUPPRESS)
    parsed = parser.parse_args()
    if parsed.worker:
        if parsed.self_elevated and (
            parsed.state_dir is None or parsed.workspace_root is None
        ):
            parser.error("--self-elevated requires --state-dir and --workspace-root")
        if (parsed.state_dir is None) != (parsed.workspace_root is None):
            parser.error("--state-dir and --workspace-root must be provided together")
        if parsed.state_dir is not None:
            _configure_worker_identity(parsed.state_dir, parsed.workspace_root)
        return _worker_loop(max(1, parsed.idle_minutes), parsed.self_elevated)
    if parsed.stop:
        return stop_worker()
    if parsed.status:
        print(json.dumps({"worker": get_live_worker(), "last": _read_json(STATUS_FILE)}, indent=2))
        return 0 if get_live_worker() else 1
    if parsed.workflow:
        try:
            extra = json.loads(parsed.payload_json)
            if not isinstance(extra, dict):
                raise BrokerError("--payload-json must be an object")
            result = submit_workflow(
                parsed.workflow,
                source=parsed.source,
                env=os.environ,
                timeout_s=parsed.timeout,
                follow=True,
                extra=extra,
            )
            return int(result.get("returncode", 1))
        except (BrokerError, ValueError, OSError, json.JSONDecodeError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 1
    parser.error("use --stop, --status, --workflow, or rely on scripts/test.py")
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
