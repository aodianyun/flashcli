"""Run the Windows desktop acceptance flows against a disposable WSL daemon.

Two modes:

* Explicit: when ``FLASHCLI_DESKTOP_API_URL`` is set, the caller already
  prepared a disposable daemon. The original PowerShell wrapper is run as-is.
* Auto (default): the script prepares an isolated run home inside the
  disposable test WSL distro (overlayfs on top of a prepared base home),
  stages the current Linux ``flashcli``/``flashserver`` binaries, starts the
  daemon on a free loopback port (with a host loopback proxy when WSL cannot
  reach FlashHub directly), runs the PowerShell wrapper, then stops the
  daemon, unmounts/removes the run state, and terminates the test distro.
  Re-running is safe: stale run directories from interrupted runs are cleaned
  first, and every run uses fresh run state and a fresh port.

Environment:
  FLASHCLI_DESKTOP_TARGET        target runtime for auto mode (default: windows-wsl;
                                  native-windows and native-linux are reserved future
                                  targets with the same wrapper contract)
  FLASHCLI_DESKTOP_API_URL        set -> explicit mode (no provisioning)
  FLASHCLI_DESKTOP_MODELS         optional explicit model id list
  FLASHCLI_DESKTOP_WSL_DISTRO     disposable test distro (default from
                                  FLASHCLI_TEST_WSL_DISTRO or
                                  flashserver_test_ubuntu24)
  FLASHCLI_DESKTOP_BASE_HOME      prepared read-only base home inside WSL
                                  (default /root/.flashcli/desktop-acceptance-base)
  FLASHCLI_DESKTOP_MULTI          forwarded (0 = single-model UI run)
  FLASHCLI_DESKTOP_APPS           forwarded (0 skips the app flow)
  FLASHCLI_DESKTOP_HUB            forwarded (1 runs the heavy hub flow)
  FLASHCLI_DESKTOP_FLOW_TIMEOUT   forwarded
  FLASHCLI_ALLOW_HOST_DESKTOP     explicit non-disposable override
"""

from __future__ import annotations

import base64
import json
import os
import platform
import secrets
import select
import shlex
import shutil
import socket
import socketserver
import subprocess
import sys
import threading
import time
import urllib.parse
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
DESKTOP_PS1 = Path(__file__).with_name("run_desktop_acceptance.ps1")
TEST_WSL_DISTRO = "flashserver_test_ubuntu24"
HOST_RUNTIME_DISTRO = "flashserver_ubuntu"
DAILY_WSL_DISTROS = {"Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04"}
DEFAULT_TARGET = "windows-wsl"
SUPPORTED_TARGETS = {"windows-wsl"}
DEFAULT_BASE_HOME = "/root/.flashcli/desktop-acceptance-base"
RUN_ROOT = "/root/.flashcli-desktop-runs"
FLASHHUB_PROBE_URL = "https://flashhub-api.aodianyun.com/api/v1/models"
LOOPBACK_NO_PROXY = "127.0.0.1,localhost"
PROXY_ENV_KEYS = (
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "http_proxy",
    "https_proxy",
    "all_proxy",
)


def _log(message: str) -> None:
    print(f"[desktop-wsl] {message}", flush=True)


class HarnessError(RuntimeError):
    pass


class _ProxyServer(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True

    def __init__(self, addr: tuple[str, int]) -> None:
        super().__init__(addr, _ProxyHandler)


def _relay(a: socket.socket, b: socket.socket) -> None:
    socks = [a, b]
    try:
        while True:
            readable, _, _ = select.select(socks, [], [], 30)
            if not readable:
                continue
            for src in readable:
                data = src.recv(65536)
                if not data:
                    return
                dst = b if src is a else a
                dst.sendall(data)
    except OSError:
        pass


class _ProxyHandler(socketserver.BaseRequestHandler):
    """Minimal HTTP CONNECT/absolute-URI forward proxy bound to host loopback."""

    def handle(self) -> None:
        client: socket.socket = self.request
        upstream: socket.socket | None = None
        try:
            client.settimeout(30)
            buf = b""
            while b"\r\n\r\n" not in buf:
                chunk = client.recv(65536)
                if not chunk:
                    return
                buf += chunk
            head, rest = buf.split(b"\r\n\r\n", 1)
            lines = head.split(b"\r\n")
            parts = lines[0].decode("latin1").split(" ", 2)
            if len(parts) != 3:
                return
            method, target, version = parts
            if method.upper() == "CONNECT":
                host, _, port_text = target.rpartition(":")
                if not host:
                    return
                port = int(port_text) if port_text else 443
                upstream = socket.create_connection((host, port), timeout=30)
                upstream.settimeout(None)
                client.settimeout(None)
                client.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
                if rest:
                    upstream.sendall(rest)
                _relay(client, upstream)
                return
            parsed = urllib.parse.urlsplit(target)
            if not parsed.hostname:
                client.sendall(b"HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
                return
            port = parsed.port or (443 if parsed.scheme == "https" else 80)
            path = parsed.path or "/"
            if parsed.query:
                path += "?" + parsed.query
            headers = [
                line
                for line in lines[1:]
                if not line.lower().startswith(b"proxy-connection:")
            ]
            headers.append(f"Host: {parsed.netloc}".encode("latin1"))
            headers.append(b"Connection: close")
            upstream = socket.create_connection((parsed.hostname, port), timeout=30)
            request = (
                f"{method} {path} {version}\r\n".encode("latin1")
                + b"\r\n".join(headers)
                + b"\r\n\r\n"
                + rest
            )
            upstream.sendall(request)
            upstream.settimeout(None)
            while True:
                data = upstream.recv(65536)
                if not data:
                    break
                client.sendall(data)
        except OSError:
            try:
                client.sendall(b"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
            except OSError:
                pass
        finally:
            for sock in (upstream, client):
                if sock is not None:
                    try:
                        sock.close()
                    except OSError:
                        pass


class HostProxy:
    def __init__(self) -> None:
        self._server = _ProxyServer(("127.0.0.1", 0))
        self.port = int(self._server.server_address[1])
        self.url = f"http://127.0.0.1:{self.port}"
        self._thread = threading.Thread(
            target=self._server.serve_forever,
            kwargs={"poll_interval": 0.2},
            name="desktop-wsl-proxy",
            daemon=True,
        )

    def start(self) -> None:
        self._thread.start()

    def close(self) -> None:
        try:
            self._server.shutdown()
        finally:
            self._server.server_close()
            self._thread.join(timeout=5)


def _wsl_exe() -> str:
    exe = shutil.which("wsl.exe") or shutil.which("wsl")
    if not exe:
        raise HarnessError("wsl.exe is required for desktop acceptance auto mode")
    return exe


def _desktop_distro() -> str:
    distro = (
        os.environ.get("FLASHCLI_DESKTOP_WSL_DISTRO", "").strip()
        or os.environ.get("FLASHCLI_TEST_WSL_DISTRO", "").strip()
        or TEST_WSL_DISTRO
    )
    allow_host = os.environ.get("FLASHCLI_ALLOW_HOST_DESKTOP") == "1"
    if not allow_host and (distro == HOST_RUNTIME_DISTRO or distro in DAILY_WSL_DISTROS):
        raise HarnessError(
            f"FLASHCLI_DESKTOP_WSL_DISTRO={distro!r} is not a disposable test distro; "
            f"use a flashserver_test_* distro or set FLASHCLI_ALLOW_HOST_DESKTOP=1"
        )
    return distro


def _base_home() -> str:
    base = os.environ.get("FLASHCLI_DESKTOP_BASE_HOME", "").strip() or DEFAULT_BASE_HOME
    if not base.startswith("/"):
        raise HarnessError(
            f"FLASHCLI_DESKTOP_BASE_HOME must be an absolute WSL path, got {base!r}"
        )
    return base


def _wsl_run(
    distro: str,
    script: str,
    timeout: float = 120,
    check: bool = True,
) -> subprocess.CompletedProcess[str]:
    # Pass the script through base64 so Windows argument quoting never mangles
    # shell variables or quotes inside it.
    encoded = base64.b64encode(script.encode("utf-8")).decode("ascii")
    cmd = [
        _wsl_exe(),
        "-d",
        distro,
        "-u",
        "root",
        "--",
        "bash",
        "-lc",
        f"printf %s {encoded} | base64 -d | bash",
    ]
    proc = subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
    )
    if check and proc.returncode != 0:
        detail = (proc.stdout + proc.stderr).strip()
        raise HarnessError(
            f"WSL command failed (exit {proc.returncode}) in {distro}: {detail[:2000]}"
        )
    return proc


def _wsl_path(distro: str, path: Path) -> str:
    proc = _wsl_run(
        distro,
        f"wslpath -a {shlex.quote(path.as_posix())}",
        timeout=60,
        check=True,
    )
    if not proc.stdout.strip():
        raise HarnessError(f"wslpath -a returned no path for {path}")
    return proc.stdout.strip().splitlines()[-1]


def _ensure_linux_bins() -> tuple[Path, Path]:
    """Build the current Linux dev binaries when missing or older than go/."""
    dist = ROOT / "dist" / "go"
    bins = {
        "flashcli": dist / "flashcli-linux-amd64",
        "flashserver": dist / "flashserver-linux-amd64",
    }
    go_root = ROOT / "go"
    newest = 0.0
    for source in go_root.rglob("*.go"):
        try:
            newest = max(newest, source.stat().st_mtime)
        except OSError:
            continue
    stale = [
        name
        for name, path in bins.items()
        if not path.is_file() or path.stat().st_mtime < newest
    ]
    if not stale:
        return bins["flashcli"], bins["flashserver"]
    go_exe = shutil.which("go")
    if not go_exe:
        raise HarnessError(
            "Linux desktop-test binaries are missing/stale and 'go' is not on PATH; "
            "install Go or run scripts/build_dev_bins.sh"
        )
    dist.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env["CGO_ENABLED"] = "0"
    env["GOOS"] = "linux"
    env["GOARCH"] = "amd64"
    for name in stale:
        out = bins[name]
        _log(f"building stale Linux dev binary: {out.name}")
        proc = subprocess.run(
            [go_exe, "build", "-trimpath", "-buildvcs=false", "-o", str(out), f"./cmd/{name}"],
            cwd=str(go_root),
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=600,
        )
        if proc.returncode != 0:
            raise HarnessError(
                f"go build ./cmd/{name} failed: {(proc.stdout + proc.stderr).strip()[:2000]}"
            )
    return bins["flashcli"], bins["flashserver"]


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _http_json(url: str, timeout: float = 5) -> tuple[int, str]:
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(url, timeout=timeout) as response:
            return response.status, response.read().decode("utf-8", "replace")
    except Exception as exc:  # noqa: BLE001 - readiness probe reports exact error
        return -1, repr(exc)


def _wsl_curl_probe(distro: str, proxy_url: str | None) -> tuple[bool, str]:
    unset = " ".join(f"-u {key}" for key in PROXY_ENV_KEYS)
    if proxy_url:
        prefix = (
            f"env {unset} HTTP_PROXY={shlex.quote(proxy_url)} "
            f"HTTPS_PROXY={shlex.quote(proxy_url)} "
            f"NO_PROXY={shlex.quote(LOOPBACK_NO_PROXY)} "
            f"http_proxy={shlex.quote(proxy_url)} "
            f"https_proxy={shlex.quote(proxy_url)} "
            f"no_proxy={shlex.quote(LOOPBACK_NO_PROXY)} "
        )
    else:
        prefix = f"env {unset} "
    script = (
        f"{prefix} timeout 15 curl -sS --max-time 12 "
        "-o /dev/null -w '%{http_code}' "
        f"{shlex.quote(FLASHHUB_PROBE_URL)}"
    )
    try:
        proc = _wsl_run(distro, script, timeout=30, check=False)
    except (HarnessError, subprocess.SubprocessError) as exc:
        return False, repr(exc)
    code = (proc.stdout or "").strip()[-3:]
    ok = proc.returncode == 0 and code in {"200", "301", "302", "307", "308"}
    detail = f"exit={proc.returncode} http={code or '?'} stderr={(proc.stderr or '').strip()[:400]}"
    return ok, detail


def _cleanup_stale_runs(distro: str) -> None:
    script = f"""
set -u
run_root={shlex.quote(RUN_ROOT)}
if [ -d "$run_root" ]; then
  for d in "$run_root"/*; do
    [ -d "$d" ] || continue
    if [ -f "$d/daemon.pid" ]; then
      pid=$(cat "$d/daemon.pid" 2>/dev/null || true)
      if [ -n "$pid" ]; then
        kill -TERM "$pid" 2>/dev/null || true
        for _ in 1 2 3 4 5 6 7 8 9 10; do
          kill -0 "$pid" 2>/dev/null || break
          sleep 0.3
        done
        kill -KILL "$pid" 2>/dev/null || true
      fi
    fi
    for p in $(ps -eo pid=,args= | awk -v prefix="$d/bin/" 'index($0,prefix){{print $1}}'); do
      [ "$p" = "$$" ] && continue
      kill -TERM "$p" 2>/dev/null || true
    done
    sleep 0.3
    for p in $(ps -eo pid=,args= | awk -v prefix="$d/bin/" 'index($0,prefix){{print $1}}'); do
      [ "$p" = "$$" ] && continue
      kill -KILL "$p" 2>/dev/null || true
    done
    if mountpoint -q "$d/home" 2>/dev/null; then
      umount -l "$d/home" 2>/dev/null || true
    fi
    rm -rf "$d"
  done
fi
"""
    _wsl_run(distro, script, timeout=120)


def _prepare_run(
    distro: str,
    base_home: str,
    run_id: str,
    port: int,
    proxy_url: str | None,
    flashcli_bin: Path,
    flashserver_bin: Path,
) -> tuple[str, str]:
    run_dir = f"{RUN_ROOT}/{run_id}"
    home = f"{run_dir}/home"
    wsl_cli = _wsl_path(distro, flashcli_bin)
    wsl_srv = _wsl_path(distro, flashserver_bin)
    proxy_lines = (
        "unset " + " ".join(PROXY_ENV_KEYS)
        if not proxy_url
        else (
            f"export HTTP_PROXY={shlex.quote(proxy_url)} "
            f"HTTPS_PROXY={shlex.quote(proxy_url)} "
            f"ALL_PROXY={shlex.quote(proxy_url)} "
            f"http_proxy={shlex.quote(proxy_url)} "
            f"https_proxy={shlex.quote(proxy_url)} "
            f"all_proxy={shlex.quote(proxy_url)}"
        )
    )
    script = f"""
set -euo pipefail
run={shlex.quote(run_dir)}
home={shlex.quote(home)}
base={shlex.quote(base_home)}
if [ ! -d "$base" ]; then
  echo "prepared desktop base home not found: $base" >&2
  exit 2
fi
mkdir -p "$run/upper" "$run/work" "$home" "$run/logs" "$run/tmp" "$run/bin"
mount -t overlay overlay -o "lowerdir=$base,upperdir=$run/upper,workdir=$run/work" "$home"
cp {shlex.quote(wsl_cli)} "$run/bin/flashcli"
cp {shlex.quote(wsl_srv)} "$run/bin/flashserver"
chmod 755 "$run/bin/flashcli" "$run/bin/flashserver"
export FLASHCLI_HOME="$home"
export TMPDIR="$run/tmp"
export NO_PROXY={shlex.quote(LOOPBACK_NO_PROXY)}
export no_proxy={shlex.quote(LOOPBACK_NO_PROXY)}
{proxy_lines}
setsid nohup "$run/bin/flashserver" -addr 127.0.0.1:{port} -flashcli-bin "$run/bin/flashcli" \
  > "$run/logs/flashserver.log" 2>&1 < /dev/null &
pid=$!
echo "$pid" > "$run/daemon.pid"
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
  if [ -f "$run/logs/flashserver.log" ] && kill -0 "$pid" 2>/dev/null; then
    break
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "disposable flashserver exited during startup:" >&2
    cat "$run/logs/flashserver.log" >&2 2>/dev/null || true
    exit 1
  fi
  sleep 0.2
done
sleep 0.5
"""
    _wsl_run(distro, script, timeout=120)
    return run_dir, home


def _wait_daemon(distro: str, run_dir: str, port: int, timeout: float = 90) -> None:
    deadline = time.time() + timeout
    health_url = f"http://127.0.0.1:{port}/health"
    last = ""
    while time.time() < deadline:
        status, body = _http_json(health_url, timeout=3)
        if status == 200:
            try:
                if json.loads(body).get("status") == "ok":
                    return
            except json.JSONDecodeError:
                pass
        last = f"{status} {body[:200]}"
        proc = _wsl_run(
            distro,
            f"pid=$(cat {shlex.quote(run_dir)}/daemon.pid 2>/dev/null || true); "
            'if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then '
            f"tail -40 {shlex.quote(run_dir)}/logs/flashserver.log >&2; exit 1; fi",
            timeout=30,
            check=False,
        )
        if proc.returncode != 0:
            raise HarnessError(
                "disposable flashserver daemon exited before becoming healthy:\n"
                + (proc.stdout + proc.stderr).strip()[-3000:]
            )
        time.sleep(0.5)
    log = _wsl_run(
        distro,
        f"tail -60 {shlex.quote(run_dir)}/logs/flashserver.log",
        timeout=30,
        check=False,
    )
    raise HarnessError(
        f"disposable flashserver did not become healthy at {health_url} ({last})\n"
        + (log.stdout + log.stderr).strip()[-3000:]
    )


def _models_from_daemon(port: int) -> list[str]:
    status, body = _http_json(f"http://127.0.0.1:{port}/api/v1/models", timeout=15)
    if status != 200:
        raise HarnessError(f"GET /api/v1/models failed ({status}): {body[:500]}")
    try:
        rows = json.loads(body).get("models") or []
    except json.JSONDecodeError as exc:
        raise HarnessError(f"invalid /api/v1/models JSON: {exc}") from exc
    models = []
    for row in rows:
        if (
            isinstance(row, dict)
            and row.get("model")
            and row.get("bundle_cached")
            and row.get("weights_cached")
            and row.get("serve", True)
        ):
            models.append(str(row["model"]))
    return models


def _run_powershell_wrapper(env: dict[str, str]) -> int:
    proc = subprocess.Popen(
        [
            "powershell.exe",
            "-NoProfile",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            str(DESKTOP_PS1),
        ],
        cwd=str(ROOT),
        env=env,
    )
    try:
        return proc.wait()
    except BaseException:
        if proc.poll() is None:
            subprocess.run(
                ["taskkill", "/PID", str(proc.pid), "/T", "/F"],
                capture_output=True,
                timeout=30,
            )
        raise


def _cleanup_run(
    distro: str,
    run_dir: str,
    home: str,
    port: int,
    proxy: HostProxy | None,
    *,
    terminate_distro: bool,
) -> list[str]:
    errors: list[str] = []
    script = f"""
set +e
run={shlex.quote(run_dir)}
home={shlex.quote(home)}
if [ -f "$run/daemon.pid" ]; then
  pid=$(cat "$run/daemon.pid" 2>/dev/null || true)
  if [ -n "$pid" ]; then
    kill -TERM "$pid" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.3
    done
    kill -KILL "$pid" 2>/dev/null || true
  fi
fi
for p in $(ps -eo pid=,args= | awk -v prefix="$run/bin/" 'index($0,prefix){{print $1}}'); do
  [ "$p" = "$$" ] && continue
  kill -TERM "$p" 2>/dev/null || true
done
sleep 0.5
for p in $(ps -eo pid=,args= | awk -v prefix="$run/bin/" 'index($0,prefix){{print $1}}'); do
  [ "$p" = "$$" ] && continue
  kill -KILL "$p" 2>/dev/null || true
done
if mountpoint -q "$home" 2>/dev/null; then
  umount -l "$home" 2>/dev/null || umount "$home" 2>/dev/null || true
fi
rm -rf "$run"
after_run=0
[ -e "$run" ] && after_run=1
mount_left=0
mountpoint -q "$home" 2>/dev/null && mount_left=1
[ "$after_run" = 0 ] && [ "$mount_left" = 0 ]
"""
    try:
        _wsl_run(distro, script, timeout=120, check=True)
    except (HarnessError, subprocess.SubprocessError) as exc:
        errors.append(f"disposable run cleanup failed: {exc}")
    if port:
        deadline = time.time() + 15
        while time.time() < deadline:
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
                sock.settimeout(0.5)
                if sock.connect_ex(("127.0.0.1", port)) != 0:
                    break
            time.sleep(0.3)
        else:
            errors.append(f"daemon port {port} is still listening after cleanup")
    if proxy is not None:
        try:
            proxy.close()
        except Exception as exc:  # noqa: BLE001
            errors.append(f"host proxy cleanup failed: {exc}")
    if terminate_distro:
        try:
            proc = subprocess.run(
                [_wsl_exe(), "--terminate", distro],
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=120,
            )
            if proc.returncode != 0:
                errors.append(
                    f"wsl --terminate {distro} failed (exit {proc.returncode}): "
                    f"{(proc.stdout + proc.stderr).strip()[:500]}"
                )
        except (OSError, subprocess.SubprocessError) as exc:
            errors.append(f"wsl --terminate {distro} failed: {exc}")
    return errors


def _auto_run() -> int:
    target = os.environ.get("FLASHCLI_DESKTOP_TARGET", "").strip() or DEFAULT_TARGET
    if target not in SUPPORTED_TARGETS:
        raise HarnessError(
            f"FLASHCLI_DESKTOP_TARGET={target!r} is not implemented; "
            f"supported auto target(s): {', '.join(sorted(SUPPORTED_TARGETS))}"
        )
    if platform.system().lower() != "windows":
        raise HarnessError("desktop acceptance auto mode requires Windows (WSL + UI Automation)")
    distro = _desktop_distro()
    base_home = _base_home()
    probe = _wsl_run(
        distro,
        f"test -d {shlex.quote(base_home)} && test -d {shlex.quote(base_home)}/models",
        timeout=120,
        check=False,
    )
    if probe.returncode != 0:
        raise HarnessError(
            f"disposable WSL base home not prepared: {distro}:{base_home}\n"
            "Prepare a disposable base home with cached serve models/bundles/runtimes "
            "and set FLASHCLI_DESKTOP_BASE_HOME, then rerun."
        )
    flashcli_bin, flashserver_bin = _ensure_linux_bins()
    _log(f"cleaning stale run state in {distro}:{RUN_ROOT}")
    _cleanup_stale_runs(distro)

    port = _free_port()
    proxy: HostProxy | None = None
    direct_ok, direct_detail = _wsl_curl_probe(distro, None)
    proxy_url: str | None = None
    if direct_ok:
        _log("WSL reaches FlashHub directly; no host proxy needed")
    else:
        _log(f"WSL direct FlashHub probe failed ({direct_detail}); starting host loopback proxy")
        proxy = HostProxy()
        proxy.start()
        via_proxy_ok, via_detail = _wsl_curl_probe(distro, proxy.url)
        if not via_proxy_ok:
            proxy.close()
            raise HarnessError(
                "WSL cannot reach FlashHub directly or through the host loopback proxy "
                f"({via_detail}); disabled/dead proxy or unsupported WSL networking"
            )
        proxy_url = proxy.url
        _log(f"WSL reaches FlashHub via {proxy_url}")

    run_id = time.strftime("%Y%m%d-%H%M%S") + f"-{os.getpid()}-{secrets.token_hex(4)}"
    run_dir = f"{RUN_ROOT}/{run_id}"
    home = f"{run_dir}/home"
    env = dict(os.environ)
    started = False
    exit_code = 1
    cleanup_errors: list[str] = []
    try:
        _log(f"starting disposable daemon in {distro} (run {run_id}, port {port})")
        run_dir, home = _prepare_run(
            distro,
            base_home,
            run_id,
            port,
            proxy_url,
            flashcli_bin,
            flashserver_bin,
        )
        started = True
        _wait_daemon(distro, run_dir, port)
        models = [m.strip() for m in os.environ.get("FLASHCLI_DESKTOP_MODELS", "").split(",") if m.strip()]
        if not models:
            models = _models_from_daemon(port)
        if not models:
            raise HarnessError("disposable daemon has no cached serve models")
        need_pair = os.environ.get("FLASHCLI_DESKTOP_MULTI", "1") != "0"
        if need_pair and len(models) < 3:
            raise HarnessError(
                f"desktop acceptance needs at least 3 cached serve models for the full flow, "
                f"found {len(models)} ({', '.join(models)}); set FLASHCLI_DESKTOP_MULTI=0 "
                "for the single-model UI flow or prepare three models in the base home"
            )
        chosen = models[:3] if need_pair else models[:1]
        env.update(
            {
                "FLASHCLI_DESKTOP_API_URL": f"http://127.0.0.1:{port}",
                "FLASHCLI_DESKTOP_MODELS": ",".join(chosen),
                "FLASHCLI_DESKTOP_WSL_DISTRO": distro,
                "FLASHCLI_DESKTOP_WSL_HOME": home,
            }
        )
        _log(f"models: {', '.join(chosen)}")
        exit_code = _run_powershell_wrapper(env)
    except BaseException:
        exit_code = 1
        raise
    finally:
        cleanup_errors = _cleanup_run(
            distro,
            run_dir,
            home,
            port if started else 0,
            proxy,
            terminate_distro=started,
        )
        for error in cleanup_errors:
            print(f"[desktop-wsl] ERROR: {error}", file=sys.stderr, flush=True)
    if cleanup_errors:
        return 1
    return exit_code


def main() -> int:
    explicit = os.environ.get("FLASHCLI_DESKTOP_API_URL", "").strip()
    if explicit:
        _log("FLASHCLI_DESKTOP_API_URL is set; running explicit disposable-daemon mode")
        return _run_powershell_wrapper(dict(os.environ))
    try:
        return _auto_run()
    except HarnessError as exc:
        print(f"[desktop-wsl] ERROR: {exc}", file=sys.stderr, flush=True)
        return 1


if __name__ == "__main__":
    sys.exit(main())
