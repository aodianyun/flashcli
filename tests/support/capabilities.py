"""Test-profile capability checks.

``scripts/test_env_check.py`` calls :func:`evaluate_requirements` before a test run. A
missing capability is reported as a hard prerequisite failure, never a skipped test. Every
probe is bounded so an unreachable mirror or a broken toolchain fails with a
remediation message instead of hanging the run.
"""

from __future__ import annotations

import json
import os
import platform
import re
import shutil
import subprocess
import sys
import sysconfig
import time
import urllib.error
import urllib.request
from pathlib import Path

from support.paths import ROOT
from support.shell import resolve_bash

_SCRIPTS = ROOT / "scripts"
if str(_SCRIPTS) not in sys.path:
    sys.path.insert(0, str(_SCRIPTS))

from test_environment import TEST_EXTRAS_MODULES, probe_python_environment  # noqa: E402

_REQUIRED_MODULES = {"test_extras": TEST_EXTRAS_MODULES}

def _env_float(name: str, default: float) -> float:
    try:
        return float(os.environ.get(name, "") or default)
    except ValueError:
        return default


# Probe budgets. A wrong PyPI mirror or an unresponsive endpoint must fail (or
# warn) quickly instead of turning into an invisible multi-minute stall.
PROBE_TIMEOUT_S = _env_float("FLASHCLI_TEST_PROBE_TIMEOUT_S", 10)
INDEX_TIMEOUT_S = _env_float("FLASHCLI_TEST_INDEX_TIMEOUT_S", 8)
SLOW_PROBE_S = _env_float("FLASHCLI_TEST_SLOW_PROBE_S", 3)
DEFAULT_PYPI_INDEX = "https://pypi.org/simple/"


def _run(cmd: list[str], timeout: float = PROBE_TIMEOUT_S) -> subprocess.CompletedProcess | None:
    try:
        return subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError):
        return None


def _nvidia_smi() -> str | None:
    found = shutil.which("nvidia-smi")
    if found:
        return found
    if platform.system() == "Windows":
        root = os.environ.get("SystemRoot", "").strip() or r"C:\Windows"
        candidate = Path(root) / "System32" / "nvidia-smi.exe"
        if candidate.is_file():
            return str(candidate)
        return None
    # WSL exposes the Windows driver here; `flashserver` also adds this PATH.
    wsl = Path("/usr/lib/wsl/lib/nvidia-smi")
    return str(wsl) if wsl.is_file() else None


def _version_at_least(text: str, want: tuple[int, ...]) -> bool:
    match = re.search(r"(\d+(?:\.\d+)+)", text)
    if not match:
        return False
    got = tuple(int(part) for part in match.group(1).split("."))
    return got >= want


def _go_binary() -> str | None:
    explicit = os.environ.get("GO", "").strip()
    if explicit:
        return explicit if Path(explicit).is_file() or shutil.which(explicit) else None
    return shutil.which("go")


def _go_version(text: str) -> tuple[int, int, int] | None:
    match = re.search(r"go(\d+)\.(\d+)(?:\.(\d+))?", text)
    if not match:
        return None
    return (int(match.group(1)), int(match.group(2)), int(match.group(3) or 0))


def _check_go() -> tuple[bool, str]:
    binary = _go_binary()
    if not binary:
        return False, "go>=1.24 (not on PATH; set GO=/path/to/go)"
    proc = _run([binary, "version"])
    if proc is None or proc.returncode != 0:
        return False, "go>=1.24 (cannot run `go version`)"
    version = _go_version(proc.stdout)
    if version is None:
        return False, f"go>=1.24 (unrecognized: {proc.stdout.strip()[:80]})"
    text = ".".join(str(part) for part in version)
    return version >= (1, 24, 0), f"go {text} ({binary})"


def _check_git_bash() -> tuple[bool, str]:
    if platform.system() != "Windows":
        return True, "Git Bash (not required on this host)"
    candidate = resolve_bash(os.environ)
    if candidate == "bash":
        candidate = shutil.which("bash") or "bash"
    proc = _run([candidate, "--version"])
    text = (proc.stdout if proc else "") or ""
    if proc is not None and proc.returncode == 0 and any(
        marker in text.lower() for marker in ("msys", "mingw", "cygwin")
    ):
        return True, f"Git for Windows Bash ({candidate})"
    return False, (
        "Git for Windows Bash (set FLASHCLI_BASH or install Git for Windows; "
        "the WindowsApps bash alias is not a native shell)"
    )


def _check_gpu() -> tuple[bool, str]:
    smi = _nvidia_smi()
    if smi is None:
        return False, "NVIDIA GPU visible to nvidia-smi (nvidia-smi not found)"
    proc = _run([smi, "-L"])
    if proc is None or proc.returncode != 0 or "GPU" not in proc.stdout:
        return False, "NVIDIA GPU visible to nvidia-smi (no device reported)"
    first = next((line.strip() for line in proc.stdout.splitlines() if line.strip()), "GPU")
    return True, first


def _check_native_host_abi() -> tuple[bool, str]:
    """The default scheduler bundles are built against Ubuntu 24.04 libs."""
    glibc = _run(["ldd", "--version"])
    if glibc is None or glibc.returncode != 0 or not _version_at_least(glibc.stdout, (2, 38)):
        return False, "glibc>=2.38 + GLIBCXX>=3.4.32 for the scheduler bundles (Ubuntu 24.04)"
    libstdcxx = Path("/usr/lib/x86_64-linux-gnu/libstdc++.so.6")
    if not libstdcxx.is_file():
        return False, "glibc>=2.38 + GLIBCXX>=3.4.32 for the scheduler bundles (missing libstdc++)"
    strings = _run(["strings", str(libstdcxx)], timeout=15)
    versions = re.findall(r"GLIBCXX_(\d+(?:\.\d+)+)", strings.stdout if strings else "")
    ok = any(
        tuple(int(part) for part in version.split(".")) >= (3, 4, 32)
        for version in versions
    )
    if not ok:
        return False, "glibc>=2.38 + GLIBCXX>=3.4.32 for the scheduler bundles (old libstdc++)"
    return True, "glibc>=2.38 + GLIBCXX>=3.4.32"


def _system_proxies() -> dict[str, str]:
    """Resolve the proxy a browser/user session actually uses.

    On Windows ``urllib.request.getproxies()`` returns ``getproxies_environment()
    or getproxies_registry()``; a session that only exports ``NO_PROXY`` makes
    the environment mapping non-empty and hides the system registry proxy (for
    example Clash/v2ray) that browsers use. Merge the registry first and let
    explicit environment proxies override it, preserving ``no`` bypass entries.
    """
    if platform.system() != "Windows":
        try:
            return {str(k): str(v) for k, v in urllib.request.getproxies().items() if v}
        except Exception:  # noqa: BLE001
            return {}
    proxies: dict[str, str] = {}
    registry = getattr(urllib.request, "getproxies_registry", None)
    if registry is not None:
        try:
            proxies.update({str(k): str(v) for k, v in registry().items() if v})
        except Exception:  # noqa: BLE001
            pass
    try:
        proxies.update({str(k): str(v) for k, v in urllib.request.getproxies_environment().items() if v})
    except Exception:  # noqa: BLE001
        pass
    return proxies


def _probe_url(
    url: str, timeout: float = PROBE_TIMEOUT_S, *, allow_http_error: bool = True
) -> tuple[bool, str]:
    request = urllib.request.Request(url, method="GET", headers={"User-Agent": "flashcli-preflight"})
    try:
        opener = urllib.request.build_opener(urllib.request.ProxyHandler(_system_proxies()))
        with opener.open(request, timeout=timeout) as response:
            return True, f"HTTP {response.status}"
    except urllib.error.HTTPError as exc:
        # Generic service probes treat 4xx as reachable connectivity; a package
        # index needs a readable /simple/ response, and 401/403/404 means it
        # cannot resolve packages. Any 5xx also means the endpoint is broken.
        if exc.code >= 500 or not allow_http_error:
            return False, f"HTTP {exc.code}"
        return True, f"HTTP {exc.code}"
    except Exception as exc:  # noqa: BLE001 - report the probe failure verbatim
        return False, str(exc)[:160] or exc.__class__.__name__


_VM_NAME_RE = re.compile(r"^[A-Za-z0-9_.-]{1,64}$")


def _windows_install_smoke_vm_names() -> tuple[str, str, str]:
    vm = os.environ.get("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", "").strip()
    native = (
        os.environ.get("FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT", "").strip()
        or "clean-no-wsl-v3"
    )
    wsl = (
        os.environ.get("FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT", "").strip()
        or "wsl-ready-logon"
    )
    return vm, native, wsl


def _parse_vm_status(stdout: str) -> dict | None:
    for line in reversed(stdout.splitlines()):
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            value = json.loads(line)
        except ValueError:
            continue
        if isinstance(value, dict) and "vm" in value and "ok" in value:
            return value
    return None


def _powershell() -> str | None:
    return shutil.which("powershell.exe") or shutil.which("powershell")


def _run_vm_status_script(
    vm: str, native: str, wsl: str
) -> tuple[dict | None, str]:
    powershell = _powershell()
    if not powershell:
        return None, "PowerShell is unavailable"
    script = ROOT / "tests" / "release" / "windows-vm" / "scripts" / "Get-VMStatus.ps1"
    if not script.is_file():
        return None, f"missing Hyper-V status script: {script}"
    proc = _run(
        [
            powershell,
            "-NoProfile",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            str(script),
            "-VMName",
            vm,
            "-NativeCheckpoint",
            native,
            "-WslCheckpoint",
            wsl,
        ],
        timeout=30,
    )
    if proc is None:
        return None, "Hyper-V status probe failed or timed out"
    payload = _parse_vm_status(proc.stdout or "")
    if payload is None:
        detail = ((proc.stderr or "") + "\n" + (proc.stdout or "")).strip()
        first = next((line.strip() for line in detail.splitlines() if line.strip()), "")
        return None, f"invalid Hyper-V status probe output: {first[:160]}"
    return payload, ""


def _source_ready_for_broker() -> bool:
    scripts_dir = str(ROOT / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    try:
        from release_identity import source_identity  # noqa: PLC0415
        from release_materialization import (  # noqa: PLC0415
            MANIFEST_NAME,
            materialized_identity,
        )

        if (ROOT / MANIFEST_NAME).is_file():
            identity = materialized_identity(ROOT)
        else:
            identity = source_identity(ROOT)
        return identity is not None and identity.clean
    except ImportError:
        return True


def _submit_readonly_broker_workflow(
    workflow: str, extra: dict
) -> tuple[dict | None, str]:
    if not _source_ready_for_broker():
        return (
            None,
            "Hyper-V access requires elevation; the source tree must be clean and "
            "committed for the read-only elevated probe (commit or stash changes, "
            "or run from an elevated shell)",
        )
    try:
        import elevated_runner  # noqa: PLC0415

        result = elevated_runner.submit_workflow(
            workflow,
            source=ROOT,
            timeout_s=120,
            follow=False,
            quiet=True,
            extra=extra,
        )
    except Exception as exc:  # noqa: BLE001 - UAC/broker failures are preflight failures
        detail = str(exc)[:240]
        if "verified Git-archive materialization" in detail:
            detail = "the source tree must be clean and committed for the read-only elevated probe"
        return (
            None,
            "Hyper-V access requires elevation; approve the broker UAC or run from an elevated "
            f"shell ({detail})",
        )
    return result, ""


def _probe_vm_via_broker(
    vm: str, native: str, wsl: str
) -> tuple[dict | None, str]:
    result, error = _submit_readonly_broker_workflow(
        "hyperv-vm-status",
        {
            "parameters": {
                "VMName": vm,
                "NativeCheckpoint": native,
                "WslCheckpoint": wsl,
            }
        },
    )
    if result is None:
        return None, error
    stdout = str(result.get("stdout") or "")
    payload = _parse_vm_status(stdout)
    if payload is None:
        detail = str(result.get("stderr") or stdout or "").strip()
        return None, f"elevated Hyper-V probe returned no status: {detail[:200]}"
    return payload, ""


def _parse_vm_discovery(stdout: str) -> dict | None:
    for line in reversed(stdout.splitlines()):
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            value = json.loads(line)
        except ValueError:
            continue
        if (
            isinstance(value, dict)
            and "ok" in value
            and isinstance(value.get("candidates"), list)
            and isinstance(value.get("vms"), list)
        ):
            return value
    return None


def _run_vm_discovery_script(
    native: str, wsl: str
) -> tuple[dict | None, str]:
    powershell = _powershell()
    if not powershell:
        return None, "PowerShell is unavailable"
    script = ROOT / "tests" / "release" / "windows-vm" / "scripts" / "Find-CleanVMs.ps1"
    if not script.is_file():
        return None, f"missing Hyper-V discovery script: {script}"
    proc = _run(
        [
            powershell,
            "-NoProfile",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            str(script),
            "-NativeCheckpoint",
            native,
            "-WslCheckpoint",
            wsl,
        ],
        timeout=30,
    )
    if proc is None:
        return None, "Hyper-V discovery probe failed or timed out"
    payload = _parse_vm_discovery(proc.stdout or "")
    if payload is None:
        detail = ((proc.stderr or "") + "\n" + (proc.stdout or "")).strip()
        first = next((line.strip() for line in detail.splitlines() if line.strip()), "")
        return None, f"invalid Hyper-V discovery probe output: {first[:160]}"
    return payload, ""


def _discover_vms_via_broker(
    native: str, wsl: str
) -> tuple[dict | None, str]:
    result, error = _submit_readonly_broker_workflow(
        "hyperv-vm-discover",
        {
            "parameters": {
                "NativeCheckpoint": native,
                "WslCheckpoint": wsl,
            }
        },
    )
    if result is None:
        return None, error
    stdout = str(result.get("stdout") or "")
    payload = _parse_vm_discovery(stdout)
    if payload is None:
        detail = str(result.get("stderr") or stdout or "").strip()
        return None, f"elevated Hyper-V discovery returned no status: {detail[:200]}"
    return payload, ""


def discover_clean_vms(
    native: str | None = None, wsl: str | None = None
) -> tuple[dict | None, str]:
    """Find local Hyper-V VMs that own both required clean checkpoints."""
    if platform.system() != "Windows":
        return None, "clean Hyper-V VM discovery requires a Windows host"
    _, default_native, default_wsl = _windows_install_smoke_vm_names()
    native = native or default_native
    wsl = wsl or default_wsl
    for key, value in (
        ("FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT", native),
        ("FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT", wsl),
    ):
        if not _VM_NAME_RE.fullmatch(value):
            return None, f"{key} has an invalid VM/checkpoint name: {value!r}"
    payload, error = _run_vm_discovery_script(native, wsl)
    if payload is not None and payload.get("access_denied"):
        payload, error = _discover_vms_via_broker(native, wsl)
    if payload is None:
        return None, error
    if not payload.get("ok"):
        return None, str(payload.get("error") or "Hyper-V VM discovery failed")
    return payload, ""


def _format_vm_status(payload: dict) -> tuple[bool, str]:
    vm = str(payload.get("vm") or "")
    checkpoints = [str(item) for item in payload.get("checkpoints") or []]
    required = [str(item) for item in payload.get("required") or []] or checkpoints
    if payload.get("access_denied"):
        return False, f"Hyper-V access denied for VM {vm!r}"
    if not payload.get("vm_found"):
        error = str(payload.get("error") or "not registered")
        return False, f"Hyper-V VM {vm!r} not found ({error})"
    if not payload.get("ok"):
        missing = [str(item) for item in payload.get("missing") or []]
        detail = ", ".join(missing) or str(payload.get("error") or "unknown error")
        return (
            False,
            f"VM {vm} ({payload.get('state', '?')}) missing checkpoint(s): {detail}; "
            "create them with tests/release/windows-vm/scripts/New-Environment.ps1",
        )
    return True, (
        f"VM {vm} ({payload.get('state', '?')}); checkpoints {', '.join(required)}"
    )


def _check_windows_install_smoke_vm() -> tuple[bool, str]:
    if platform.system() != "Windows":
        return False, "clean Hyper-V VM smoke requires a Windows host"
    vm, native, wsl = _windows_install_smoke_vm_names()
    if not vm:
        return (
            False,
            "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM (not set; point it at a clean local "
            "Hyper-V VM name such as FLASHTEST-VHD)",
        )
    for key, value in (
        ("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", vm),
        ("FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT", native),
        ("FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT", wsl),
    ):
        if not _VM_NAME_RE.fullmatch(value):
            return False, f"{key} has an invalid VM/checkpoint name: {value!r}"
    payload, error = _run_vm_status_script(vm, native, wsl)
    via_broker = False
    if payload is not None and payload.get("access_denied"):
        via_broker = True
        payload, error = _probe_vm_via_broker(vm, native, wsl)
    if payload is None:
        return False, f"Hyper-V VM {vm!r} status unavailable: {error}"
    ok, detail = _format_vm_status(payload)
    if ok and via_broker:
        detail += " (read-only broker probe)"
    return ok, detail


def _check_network() -> tuple[bool, str]:
    probes = (
        ("FlashHub", "https://flashhub-api.aodianyun.com/api/v1/apps?page=1&page_size=1"),
        (
            "hf-mirror",
            "https://hf-mirror.com/hf-internal-testing/tiny-random-gpt2/resolve/main/config.json",
        ),
        ("ModelScope", "https://www.modelscope.cn"),
        ("GitHub", "https://github.com"),
        ("Gitee", "https://gitee.com"),
    )
    failures: list[str] = []
    details: list[str] = []
    for name, url in probes:
        ok, detail = _probe_url(url, timeout=15)
        if not ok:
            failures.append(f"{name}: {detail}")
        else:
            details.append(f"{name} {detail}")
    if failures:
        return False, "network prerequisites unreachable (" + "; ".join(failures) + ")"
    return True, "live endpoints reachable (" + "; ".join(details) + ")"


def _check_network_github() -> tuple[bool, str]:
    ok, detail = _probe_url("https://github.com", timeout=15)
    return ok, f"github.com reachable ({detail})" if ok else f"github.com unreachable ({detail})"


def _probe_desktop_health(api: str) -> tuple[bool, str]:
    url = api.rstrip("/") + "/health"
    try:
        with urllib.request.urlopen(url, timeout=10) as response:
            payload = json.loads(response.read() or b"{}")
    except Exception as exc:  # noqa: BLE001 - report the exact readiness failure
        return False, f"{url}: {str(exc)[:160] or exc.__class__.__name__}"
    if payload.get("status") != "ok":
        return False, f"{url}: status={payload.get('status')!r}"
    return True, url


def _check_desktop_env() -> tuple[bool, str]:
    api = os.environ.get("FLASHCLI_DESKTOP_API_URL", "").strip()
    if not api:
        distro = (
            os.environ.get("FLASHCLI_DESKTOP_WSL_DISTRO", "").strip()
            or os.environ.get("FLASHCLI_TEST_WSL_DISTRO", "").strip()
            or "flashserver_test_ubuntu24"
        )
        base = os.environ.get("FLASHCLI_DESKTOP_BASE_HOME", "").strip()
        if not base:
            base = "/root/.flashcli/desktop-acceptance-base"
        allow_host = os.environ.get("FLASHCLI_ALLOW_HOST_DESKTOP") == "1"
        if not allow_host and distro in {
            "flashserver_ubuntu",
            "Ubuntu",
            "Ubuntu-24.04",
            "Ubuntu-22.04",
        }:
            return False, (
                f"FLASHCLI_DESKTOP_WSL_DISTRO={distro!r} is not a disposable test distro; "
                "use a dedicated flashserver_test_* distro or set FLASHCLI_ALLOW_HOST_DESKTOP=1"
            )
        if not base.startswith("/"):
            return False, f"FLASHCLI_DESKTOP_BASE_HOME must be an absolute WSL path, got {base!r}"
        wsl = shutil.which("wsl.exe") or shutil.which("wsl")
        if not wsl:
            return False, "desktop auto mode needs wsl.exe"
        try:
            proc = subprocess.run(
                [wsl, "-d", distro, "-u", "root", "--", "test", "-d", base],
                capture_output=True,
                text=True,
                timeout=60,
            )
        except (OSError, subprocess.SubprocessError) as exc:
            return False, f"cannot check disposable WSL desktop base home ({distro}:{base}): {exc}"
        if proc.returncode != 0:
            return False, (
                f"disposable WSL desktop base home not found: {distro}:{base}; "
                "prepare it or set FLASHCLI_DESKTOP_BASE_HOME"
            )
        return True, f"auto disposable WSL daemon distro={distro} base={base}"
    models = [
        item.strip()
        for item in os.environ.get("FLASHCLI_DESKTOP_MODELS", "").split(",")
        if item.strip()
    ]
    multi = os.environ.get("FLASHCLI_DESKTOP_MULTI", "1") != "0"
    needed = 3 if multi else 1
    distro = os.environ.get("FLASHCLI_DESKTOP_WSL_DISTRO", "").strip()
    home = os.environ.get("FLASHCLI_DESKTOP_WSL_HOME", "").strip()
    allow_host = os.environ.get("FLASHCLI_ALLOW_HOST_DESKTOP") == "1"
    missing = []
    if not api:
        missing.append("FLASHCLI_DESKTOP_API_URL")
    if len(models) < needed:
        missing.append(
            f"FLASHCLI_DESKTOP_MODELS needs {needed} model ids "
            f"(got {len(models)}; set FLASHCLI_DESKTOP_MULTI=0 for a UI-only run)"
        )
    if not distro:
        missing.append(
            "FLASHCLI_DESKTOP_WSL_DISTRO (disposable WSL distro for the test daemon)"
        )
    if not home:
        missing.append(
            "FLASHCLI_DESKTOP_WSL_HOME (disposable daemon FLASHCLI_HOME inside that distro)"
        )
    if missing:
        return False, "; ".join(missing)
    if not allow_host:
        if distro in {"flashserver_ubuntu", "Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04"}:
            return False, (
                f"FLASHCLI_DESKTOP_WSL_DISTRO={distro!r} is not a disposable test distro; "
                "use a dedicated flashserver_test_* distro or set FLASHCLI_ALLOW_HOST_DESKTOP=1"
            )
        if home.rstrip("/") in {"/root/.flashcli", "~/.flashcli"}:
            return False, (
                f"FLASHCLI_DESKTOP_WSL_HOME={home!r} is the shared daemon home; use a "
                "disposable home/copy or set FLASHCLI_ALLOW_HOST_DESKTOP=1"
            )
        host_state = os.environ.get("LOCALAPPDATA", "").strip()
        if host_state:
            host_url = Path(host_state) / "flashcli-desktop" / "api-url.txt"
            if host_url.is_file():
                try:
                    host_api = host_url.read_text(encoding="utf-8").strip().rstrip("/")
                except OSError:
                    host_api = ""
                if host_api and host_api == api.rstrip("/"):
                    return False, (
                        f"FLASHCLI_DESKTOP_API_URL matches the host desktop state ({api}); "
                        "point it at a disposable runtime or set FLASHCLI_ALLOW_HOST_DESKTOP=1"
                    )
    ok, detail = _probe_desktop_health(api)
    if not ok:
        return False, f"desktop API not ready ({detail})"
    return True, f"{api} ready; {len(models)} model id(s); disposable distro={distro} home={home}"


def _mirror_env_value(keys: tuple[str, ...]) -> str:
    """Read the install-time mirror file the way test fixtures do."""
    home = os.environ.get("HOME") or os.environ.get("USERPROFILE")
    if not home:
        return ""
    path = Path(home).expanduser() / ".flashcli" / "mirror.env"
    if not path.is_file():
        return ""
    try:
        lines = path.read_text(encoding="utf-8").splitlines()
    except OSError:
        return ""
    values: dict[str, str] = {}
    for line in lines:
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values.setdefault(key.strip(), value.strip())
    for key in keys:
        if values.get(key):
            return values[key]
    return ""


def prepared_uv_binary() -> Path | None:
    """Resolve uv installed alongside the active prepared test interpreter.

    ``sysconfig`` locates console scripts for both virtual environments
    (Windows ``Scripts/uv.exe``, POSIX ``bin/uv``) and system interpreters
    (for example the shared WSL test environment installs into
    ``/usr/local/bin``).
    """
    name = "uv.exe" if os.name == "nt" else "uv"
    candidate = Path(sysconfig.get_path("scripts")) / name
    if candidate.is_file():
        return candidate
    found = shutil.which("uv")
    return Path(found) if found else None


def python_index_url(*, include_mirror_file: bool = True) -> str:
    """The pip/uv index the host and bundles will actually use.

    Environment probes include the install-time mirror file. Acceptance
    fixtures pass ``include_mirror_file=False`` so host profile state cannot
    leak into isolated tests.
    """
    keys = ("UV_DEFAULT_INDEX", "UV_INDEX_URL", "PIP_INDEX_URL")
    for key in keys:
        value = os.environ.get(key, "").strip()
        if value:
            return value
    if include_mirror_file:
        from_mirror = _mirror_env_value(keys)
        if from_mirror:
            return from_mirror
    return DEFAULT_PYPI_INDEX


def _check_python_index() -> tuple[bool, str]:
    url = python_index_url()
    parsed = url.split(":", 1)[0].lower()
    if parsed not in {"http", "https"}:
        return True, f"{url} (non-HTTP index; probe skipped)"
    ok, detail = _probe_url(
        url, timeout=INDEX_TIMEOUT_S, allow_http_error=False
    )
    if not ok:
        return (
            False,
            f"PyPI index {url} unreachable ({detail}); fix UV_INDEX_URL/PIP_INDEX_URL "
            f"or unset it to use {DEFAULT_PYPI_INDEX}",
        )
    return True, f"{url} reachable ({detail})"


def _check_flashrt() -> tuple[bool, str]:
    raw = os.environ.get(
        "FLASHRT_INCLUDE_DIRS", "/app/FlashRT/runtime/include:/app/FlashRT/exec/include"
    )
    dirs = [d for d in raw.split(os.pathsep) if d]
    if any((Path(d) / "flashrt" / "model_runtime.h").is_file() for d in dirs):
        return True, "FlashRT headers"
    return False, "FlashRT headers (set FLASHRT_INCLUDE_DIRS)"


def _python312_binary() -> str | None:
    """The ServeEngine integration fixtures declare python_abi=312."""
    candidates = [
        os.environ.get("FLASHCLI_TEST_PY312"),
        sys.executable,
        shutil.which("python3.12"),
        "/usr/local/bin/python3.12",
        "/opt/python3.12/bin/python3.12",
    ]
    if platform.system() == "Windows":
        for name in ("python3.12", "python"):
            found = shutil.which(name)
            if found:
                candidates.append(found)
        local = os.environ.get("LOCALAPPDATA", "").strip()
        files = os.environ.get("ProgramFiles", "").strip()
        if local:
            candidates.append(str(Path(local) / "Programs" / "Python" / "Python312" / "python.exe"))
        if files:
            candidates.append(str(Path(files) / "Python312" / "python.exe"))
        py = shutil.which("py")
        if py:
            proc = _run([py, "-3.12", "-c", "import sys; print(sys.executable)"])
            if proc is not None and proc.returncode == 0 and proc.stdout.strip():
                candidates.insert(0, proc.stdout.strip())
    for candidate in candidates:
        if not candidate or not Path(candidate).is_file():
            continue
        proc = _run(
            [candidate, "-c", "import sys; raise SystemExit(0 if sys.version_info[:2] == (3, 12) else 1)"]
        )
        if proc is not None and proc.returncode == 0:
            return candidate
    return None


def _cargo_binary() -> str | None:
    found = shutil.which("cargo")
    if found:
        return found
    home = Path.home()
    candidates = [home / ".cargo" / "bin" / "cargo"]
    candidates += sorted((home / ".rustup" / "toolchains").glob("*/bin/cargo.exe"))
    for path in candidates:
        if path.is_file():
            return str(path)
    return None


def _has_admin() -> bool:
    if platform.system() == "Windows":
        import ctypes

        return bool(ctypes.windll.shell32.IsUserAnAdmin())
    return hasattr(os, "geteuid") and os.geteuid() == 0


def newest_go_source(root: Path = ROOT) -> float:
    newest = 0.0
    for path in (root / "go").rglob("*"):
        if not path.is_file():
            continue
        if path.suffix == ".go" or path.name in {"go.mod", "go.sum"}:
            newest = max(newest, path.stat().st_mtime)
    return newest


def dev_bin_names(system: str | None = None) -> tuple[str, ...]:
    os_name = (system or platform.system()).lower()
    if os_name == "windows":
        return ("flashcli-windows-amd64.exe", "flashserver-windows-amd64.exe")
    return ("flashcli-linux-amd64", "flashserver-linux-amd64")


def stale_dev_bins(root: Path = ROOT) -> list[str]:
    """Dev binaries older than go/ sources cannot represent the current code."""
    newest = newest_go_source(root)
    stale: list[str] = []
    for name in dev_bin_names():
        path = root / "dist" / "go" / name
        if not path.is_file():
            continue
        if path.stat().st_mtime < newest:
            stale.append(path.relative_to(root).as_posix())
    return stale


def _check_requirement(req: str) -> tuple[bool, str]:
    if req == "python":
        ok = sys.version_info >= (3, 10)
        return ok, f"python {platform.python_version()} ({sys.executable})"
    if req == "go":
        return _check_go()
    if req == "linux":
        return platform.system() == "Linux", f"host {platform.system()}"
    if req == "windows":
        return platform.system() == "Windows", f"host {platform.system()}"
    if req == "root":
        ok = hasattr(os, "geteuid") and os.geteuid() == 0
        return ok, "root" if ok else "root (rerun with sudo/root)"
    if req == "admin":
        ok = _has_admin()
        return ok, "administrator/elevated shell" if ok else "administrator/elevated shell required"
    if req == "git_bash":
        return _check_git_bash()
    if req == "gpu":
        return _check_gpu()
    if req == "native_host_abi":
        return _check_native_host_abi()
    if req == "network":
        return _check_network()
    if req == "network_github":
        return _check_network_github()
    if req == "windows_install_smoke_vm":
        return _check_windows_install_smoke_vm()
    if req == "desktop_env":
        return _check_desktop_env()
    if req == "python_index":
        return _check_python_index()
    if req == "c_compiler":
        found = shutil.which("cc") or shutil.which("gcc") or (
            shutil.which("cl") if platform.system() == "Windows" else None
        )
        return (found is not None), f"C compiler ({found or 'cc/gcc not found'})"
    if req == "flashrt":
        return _check_flashrt()
    if req == "test_extras":
        probe = probe_python_environment(
            Path(sys.executable), TEST_EXTRAS_MODULES, repository_root=ROOT
        )
        return probe.ok, (
            "Python test extras"
            if probe.ok
            else "Python test extras: " + probe.detail
        )
    if req == "dev_bins":
        missing = [
            f"dist/go/{name}"
            for name in dev_bin_names()
            if not (ROOT / "dist" / "go" / name).is_file()
        ]
        return not missing, ("dev binaries" if not missing else ", ".join(missing))
    if req == "desktop_exe":
        path = ROOT / "desktop" / "target" / "release" / "flashcli-desktop.exe"
        return path.is_file(), str(path.relative_to(ROOT))
    if req == "python312":
        found = _python312_binary()
        return found is not None, "Python 3.12" if found else (
            "Python 3.12 (serve bundle fixtures; set FLASHCLI_TEST_PY312)"
        )
    if req == "cargo":
        found = _cargo_binary()
        return found is not None, f"cargo ({found or 'not found'})"
    if req == "dpkg":
        missing = [tool for tool in ("dpkg-deb", "dpkg-shlibdeps") if shutil.which(tool) is None]
        return not missing, "dpkg-dev" if not missing else "dpkg-dev: " + ", ".join(missing)
    if req == "inno_setup":
        powershell = shutil.which("powershell.exe") or shutil.which("powershell")
        if not powershell:
            return False, "Inno Setup 6.6+ (PowerShell unavailable)"
        try:
            result = subprocess.run(
                [powershell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File",
                 str(ROOT / "scripts" / "check_inno_setup.ps1")],
                capture_output=True, text=True, timeout=15, check=False,
            )
        except subprocess.TimeoutExpired:
            return False, "Inno Setup 6.6+ (compiler version check timed out after 15s)"
        if result.returncode != 0:
            lines = (result.stderr or result.stdout).splitlines()
            reason = next((line.strip() for line in lines if line.strip()), "version check failed")
            if len(reason) > 300:
                reason = reason[:297] + "..."
            return False, f"Inno Setup 6.6+ ({reason})"
        try:
            compiler = json.loads(result.stdout)
            return True, f"Inno Setup {compiler['version']} ({compiler['path']})"
        except (ValueError, KeyError, TypeError):
            return False, "Inno Setup 6.6+ (invalid compiler probe result)"
    return False, f"unknown capability {req!r}"


def evaluate_requirements(requirements: list[str]) -> list[dict]:
    """Probe every requirement and record its outcome and duration.

    Each probe is independently timed so `test_env_check.py` can name a slow mirror
    before the main run spends minutes waiting on it.
    """
    results: list[dict] = []
    for req in requirements:
        started = time.monotonic()
        try:
            ok, detail = _check_requirement(req)
        except Exception as exc:  # noqa: BLE001 - a probe must never crash the runner
            ok, detail = False, f"probe failed: {exc}"
        results.append(
            {
                "requirement": req,
                "ok": ok,
                "detail": detail,
                "seconds": round(time.monotonic() - started, 2),
            }
        )
    return results


def missing_requirements(requirements: list[str]) -> list[str]:
    return [
        f"{item['requirement']}: {item['detail']}"
        for item in evaluate_requirements(requirements)
        if not item["ok"]
    ]
