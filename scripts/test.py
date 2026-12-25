#!/usr/bin/env python3
"""Profile-based test runner.

Profiles are scenarios with explicit `platforms.linux` / `platforms.windows`
variants. The runner selects the current host's variant by default, preflights
its required capabilities, runs pytest/go/cargo/commands, and fails when a
selected test is skipped. Shared tests run natively on each platform; Linux
passing is never substituted for Windows evidence.

On Windows, `--with-wsl` explicitly adds the Linux variant in the disposable
`flashserver_test_ubuntu24` WSL distro; ordinary profiles never fall back to WSL.
`gate` and `install_smoke` are standalone profiles; `release` composes both and
defaults to all platforms (Windows native + WSL Linux on Windows; fail-closed on
Linux with a `--platform linux` hint). GPU blocks are required by default and are
waived only by the explicit, recorded `--skip-gpu` flag.

Steps are resumable by default for every profile variant: each successful phase
is recorded in `dist/test-state/<base-label>-<platform>.json` with the
commit/tree, profile/platform, command, environment, and outputs it produced.
`--fresh` executes every phase again and clears the variant's saved state.

Windows steps that explicitly declare `requires: ["admin"]` run directly when
already elevated; otherwise only that step is submitted to one persistent
elevation broker for this checkout (UAC once, reused across failures, fixes and
later administrator steps; stop with `--stop-broker`). Ordinary builds, tests,
package steps and uploads stay in the normal-privilege parent process.
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import platform
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
from dataclasses import dataclass, field
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
from tests.support.shell import resolve_bash  # noqa: E402
TESTS = ROOT / "tests"
PROFILES_PATH = TESTS / "profiles.json"
DIST = ROOT / "dist"
REPORTS = DIST / "test-reports"
TIMINGS = REPORTS / "timings.jsonl"
STATE_DIR = DIST / "test-state"
TIMING_HISTORY = 20
STATE_VERSION = 2
HOST_RUNTIME_WSL_DISTRO = "flashserver_ubuntu"
TEST_WSL_DISTRO = "flashserver_test_ubuntu24"
PACKAGE_TEST_WSL_DISTRO = "flashserver_test_ubuntu22"
DAILY_WSL_DISTROS = ("Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04")
UBUNTU_ROOTFS_NAME = "noble-server-cloudimg-amd64-root.tar.xz"
UBUNTU_ROOTFS_BASES = (
    "https://mirrors.tuna.tsinghua.edu.cn/ubuntu-cloud-images/noble/current",
    "https://mirrors.ustc.edu.cn/ubuntu-cloud-images/noble/current",
    "https://cloud-images.ubuntu.com/noble/current",
)
UBUNTU22_ROOTFS_NAME = "jammy-server-cloudimg-amd64-root.tar.xz"
UBUNTU22_ROOTFS_BASES = (
    "https://mirrors.tuna.tsinghua.edu.cn/ubuntu-cloud-images/jammy/current",
    "https://mirrors.ustc.edu.cn/ubuntu-cloud-images/jammy/current",
    "https://cloud-images.ubuntu.com/jammy/current",
)
# Values forwarded from the Windows runner into the WSL child. Path-valued
# variables must already be WSL paths; Windows paths are not forwarded.
WSL_FORWARD_ENV = (
    "FLASHCLI_RELEASE_INNER",
    "FLASHCLI_RELEASE_ENVIRONMENT_DIGEST",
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
    "FLASHCLI_SCHEDULER_PORT",
    "FLASHCLI_TEST_HEARTBEAT_S",
    "FLASHCLI_TEST_PROBE_TIMEOUT_S",
    "FLASHCLI_TEST_INDEX_TIMEOUT_S",
    "FLASHCLI_TEST_SLOW_PROBE_S",
    "FLASHCLI_ACCEPTANCE_HOME",
    "FLASHCLI_SCHEDULER_HOME",
    "FLASHCLI_TEST_PY312",
    "FLASHRT_INCLUDE_DIRS",
)
WSL_PATH_ENV = {
    "FLASHCLI_ACCEPTANCE_HOME",
    "FLASHCLI_SCHEDULER_HOME",
    "FLASHCLI_TEST_PY312",
    "FLASHRT_INCLUDE_DIRS",
}

sys.path.insert(0, str(TESTS))
sys.path.insert(0, str(ROOT / "scripts"))
from release_identity import source_identity  # noqa: E402
from support.capabilities import (  # noqa: E402
    SLOW_PROBE_S,
    _has_admin,
    evaluate_requirements,
    missing_requirements,
    stale_dev_bins,
)


class ProfileError(RuntimeError):
    pass


@dataclass
class Step:
    """One executable unit of a profile.

    `timeout_s` is a hard kill limit; `expected_s` is the review budget that
    prints a WARN without failing. `outputs` are repository-relative artifacts
    that must exist before a resumed step is trusted.
    """

    name: str
    argv: list[str]
    timeout_s: float | None = None
    expected_s: float | None = None
    outputs: list[str] = field(default_factory=list)
    extra: dict = field(default_factory=dict)
    stream: bool = True
    cwd: str | None = None
    save_output: str | None = None


@dataclass
class StepResult:
    returncode: int
    stdout: str
    stderr: str
    duration_s: float
    timed_out: bool = False
    stalled: bool = False
    resumed: bool = False


def load_data() -> dict:
    return json.loads(PROFILES_PATH.read_text(encoding="utf-8"))


def host_arch() -> str:
    raw = platform.machine().lower()
    if raw in {"x86_64", "amd64"}:
        return "amd64"
    if raw in {"aarch64", "arm64"}:
        return "arm64"
    return raw


def host_os() -> str:
    return platform.system().lower()


def profile_has_variant(name: str, data: dict, os_name: str) -> bool:
    raw = data["profiles"].get(name, {})
    return os_name in raw.get("platforms", {})


def profile_variants(name: str, data: dict) -> list[str]:
    raw = data["profiles"].get(name, {})
    return list(raw.get("platforms", {}))


def resolve_profiles(
    names: list[str], data: dict, os_name: str | None = None, skip_gpu: bool = False
) -> list[dict]:
    """Resolve each profile to its explicit variant for `os_name`.

    A missing variant is a ProfileError (with a --with-wsl hint on Windows);
    there is no implicit Linux/WSL fallback. A declared `gpu_block` is merged
    into the variant by default and omitted only when `skip_gpu` records an
    explicit waiver.
    """
    profiles = data["profiles"]
    os_name = os_name or host_os()
    list_keys = {
        "include",
        "modules",
        "requires",
        "commands",
        "steps",
        "go_packages",
        "go_tags",
    }
    resolved: list[dict] = []
    for name in names:
        if name not in profiles:
            raise ProfileError(f"unknown profile: {name}")
        raw = profiles[name]
        if "compose" in raw:
            raise ProfileError(
                f"profile {name!r} is a composition; run its components or use the release profile"
            )
        variant = raw.get("platforms", {}).get(os_name)
        if variant is None:
            hint = ""
            if os_name == "windows":
                hint = (
                    " Pass --with-wsl to run the Linux variant in WSL "
                    "(explicit Linux coverage, not native Windows evidence)."
                )
            available = ", ".join(sorted(raw.get("platforms", {}))) or "none"
            raise ProfileError(
                f"profile {name!r} has no {os_name} variant (available: {available}).{hint}"
            )
        resolved_variant = dict(variant)
        gpu_block = resolved_variant.pop("gpu_block", None)
        gpu_info: dict = {"present": bool(gpu_block), "waived": False, "blocks_skipped": []}
        if gpu_block:
            gpu_info.update(
                {
                    "requires": list(gpu_block.get("requires", [])),
                    "description": str(gpu_block.get("description", "gpu_block")),
                    "hint": str(gpu_block.get("hint", "")),
                }
            )
            if skip_gpu:
                gpu_info["waived"] = True
                gpu_info["blocks_skipped"] = ["gpu_block"]
            else:
                for key in list_keys:
                    if key in gpu_block:
                        resolved_variant[key] = list(resolved_variant.get(key, [])) + list(
                            gpu_block[key]
                        )
                resolved_variant["budget_s"] = int(
                    resolved_variant.get("budget_s", 0)
                ) + int(gpu_block.get("budget_s", 0))
        resolved_variant["profile"] = name
        resolved_variant["platform_variant"] = os_name
        resolved_variant["_gpu_block"] = gpu_info
        resolved.append(resolved_variant)
    return resolved


def release_components(data: dict) -> list[str]:
    raw = data["profiles"].get("release", {})
    components = raw.get("compose")
    if not isinstance(components, list) or not components:
        raise ProfileError("release profile has no compose list")
    return [str(name) for name in components]


def command_phase(argv: list[str]) -> str:
    """Name a command phase by its script, not a flag value or the shell."""
    candidates = [x for x in argv[1:] if x and not x.startswith("-")]
    script = next(
        (x for x in candidates if Path(x).suffix.lower() in {".py", ".sh", ".ps1", ".psm1", ".exe", ".bat"}),
        candidates[0] if candidates else argv[0],
    )
    return "command:" + Path(script).stem


def _resolve_argv(argv: list[str]) -> list[str]:
    out = []
    for item in argv:
        if item == "{desktop_wrapper}":
            out.append(str(ROOT / "tests" / "e2e" / "desktop" / "run_desktop_acceptance.ps1"))
            continue
        out.append(item.replace("{python}", sys.executable).replace("{root}", str(ROOT)))
    return out


def step_entries_to_steps(
    entries: list, default_timeout: float, arch: str | None = None
) -> list[Step]:
    """Accept both `commands` lists and named `steps` objects.

    Steps with a `host_arch` field run only on that architecture.
    """
    current_arch = arch or host_arch()
    steps: list[Step] = []
    for index, entry in enumerate(entries, start=1):
        if isinstance(entry, dict):
            if entry.get("host_arch") and entry["host_arch"] != current_arch:
                continue
            run = entry.get("run")
            if not isinstance(run, list) or not run:
                raise ProfileError(f"step #{index} has no `run` list")
            name = str(entry.get("name") or command_phase(run))
            timeout = entry.get("timeout_s", default_timeout)
            expected = entry.get("expected_s")
            outputs = [str(item) for item in entry.get("outputs", [])]
            extra = {}
            if entry.get("requires"):
                extra["requires"] = [str(item) for item in entry.get("requires", [])]
            if entry.get("workflow"):
                extra["workflow"] = str(entry["workflow"])
            if entry.get("workflow_flavor"):
                extra["workflow_flavor"] = str(entry["workflow_flavor"])
        elif isinstance(entry, (list, tuple)):
            run = list(entry)
            name = command_phase(run)
            timeout = default_timeout
            expected = None
            outputs = []
            extra = {}
        else:  # pragma: no cover - guarded by the profiles meta-test
            raise ProfileError(f"step #{index} must be a list or object, got {type(entry).__name__}")
        steps.append(
            Step(
                name=name,
                argv=_resolve_argv([str(item) for item in run]),
                timeout_s=float(timeout) if timeout else None,
                expected_s=float(expected) if expected else None,
                outputs=outputs,
                extra=extra,
            )
        )
    return dedupe_steps(steps)


def dedupe_steps(steps: list[Step]) -> list[Step]:
    """Run an identical command once when merged targets share a step."""
    out: list[Step] = []
    seen: dict[tuple[str, ...], Step] = {}
    for step in steps:
        key = tuple(step.argv)
        if key in seen:
            existing = seen[key]
            existing.outputs = list(dict.fromkeys([*existing.outputs, *step.outputs]))
            continue
        seen[key] = step
        out.append(step)
    return out


def _wsl_exe() -> str:
    exe = shutil.which("wsl.exe") or shutil.which("wsl")
    if not exe:
        raise ProfileError(
            "Windows release requires WSL; install/enable WSL and retry "
            "(optionally set FLASHCLI_WSL_DISTRO)"
        )
    return exe


def _wsl_distro_names(exe: str) -> list[str]:
    try:
        proc = subprocess.run([exe, "-l", "-q"], capture_output=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return []
    text = (proc.stdout or b"").decode("utf-16-le", errors="ignore")
    names = [line.replace("\ufeff", "").strip().strip("\x00") for line in text.splitlines()]
    return [name for name in names if name]


def _release_wsl_distro(exe: str | None = None) -> str:
    """The disposable distro selected for this delegated run, without starting it.

    Never implicitly select a developer's daily-use Ubuntu distro. When no
    explicit FLASHCLI_WSL_DISTRO is set, only the dedicated test distro names
    are considered; if only the host runtime distro exists, name it explicitly
    so the release guard rejects it with an actionable error.
    """
    exe = exe or _wsl_exe()
    explicit = os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
    if explicit:
        return explicit
    names = _wsl_distro_names(exe)
    for dedicated in (TEST_WSL_DISTRO, PACKAGE_TEST_WSL_DISTRO):
        if dedicated in names:
            return dedicated
    if HOST_RUNTIME_WSL_DISTRO in names:
        return HOST_RUNTIME_WSL_DISTRO
    return ""


def _reject_daily_or_host_distro(distro: str, action: str) -> None:
    if os.environ.get("FLASHCLI_ALLOW_HOST_WSL") == "1":
        print(
            f"[test-profile] WARN: FLASHCLI_ALLOW_HOST_WSL=1 allows {action} in "
            f"non-disposable distro {distro!r}; this is not clean release evidence",
            flush=True,
        )
        return
    if distro == HOST_RUNTIME_WSL_DISTRO:
        raise ProfileError(
            f"refusing to {action} in the host runtime distro "
            f"{HOST_RUNTIME_WSL_DISTRO!r}; use a dedicated disposable test distro "
            "or set FLASHCLI_ALLOW_HOST_WSL=1 to accept the impact"
        )
    if distro in DAILY_WSL_DISTROS:
        raise ProfileError(
            f"refusing to {action} in daily-use WSL distro {distro!r}; use the "
            "dedicated disposable test distro (for example "
            f"{PACKAGE_TEST_WSL_DISTRO!r}/{TEST_WSL_DISTRO!r}) or set "
            "FLASHCLI_ALLOW_HOST_WSL=1 to accept the impact"
        )


def _wsl_distro_version(distro: str) -> str:
    """Best-effort Ubuntu version id inside a WSL distro."""
    exe = _wsl_exe()
    user = os.environ.get("FLASHCLI_WSL_USER", "root").strip()
    cmd = [exe, "-d", distro]
    if user:
        cmd.extend(["-u", user])
    cmd.extend(
        [
            "-e",
            "sh",
            "-c",
            ". /etc/os-release 2>/dev/null && printf '%s' \"${VERSION_ID:-}\"",
        ]
    )
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=45)
    except (OSError, subprocess.SubprocessError):
        return ""
    if proc.returncode != 0:
        return ""
    return proc.stdout.strip().splitlines()[-1] if proc.stdout.strip() else ""


def ensure_package_wsl() -> str:
    """Select/create a dedicated disposable Ubuntu 22.04 test distro.

    Daily-use distros such as Ubuntu-22.04 are never selected implicitly. The
    runner uses ``flashserver_test_ubuntu22`` (cloned once from the prepared
    22.04 template or a clean 22.04 rootfs), or an explicit test distro named
    by ``FLASHCLI_LINUX_PACKAGE_WSL_DISTRO``.
    """
    exe = _wsl_exe()
    names = _wsl_distro_names(exe)
    explicit = os.environ.get("FLASHCLI_LINUX_PACKAGE_WSL_DISTRO", "").strip()
    if explicit:
        if explicit not in names:
            raise ProfileError(
                f"Linux package WSL distro {explicit!r} is not registered; "
                "set FLASHCLI_LINUX_PACKAGE_WSL_DISTRO to a disposable Ubuntu 22.04 test distro"
            )
        distro = explicit
    else:
        distro = (
            os.environ.get("FLASHCLI_TEST_WSL_PACKAGE_DISTRO", "").strip()
            or PACKAGE_TEST_WSL_DISTRO
        )
        if distro in DAILY_WSL_DISTROS or distro == HOST_RUNTIME_WSL_DISTRO:
            _reject_daily_or_host_distro(distro, "build/install Linux packages")
        distro = _ensure_disposable_wsl(
            distro,
            template_candidates=["Ubuntu-22.04"],
            rootfs_name=UBUNTU22_ROOTFS_NAME,
            rootfs_bases=UBUNTU22_ROOTFS_BASES,
        )
    _reject_daily_or_host_distro(distro, "build/install Linux packages")
    version = _wsl_distro_version(distro)
    if version != "22.04":
        raise ProfileError(
            f"Linux package builds require Ubuntu 22.04, but {distro!r} reports "
            f"VERSION_ID={version or 'unknown'}; choose a disposable Ubuntu 22.04 test distro."
        )
    return distro


def require_disposable_wsl() -> str:
    """Refuse release tests in host-runtime or daily-use WSL distros."""
    distro = _release_wsl_distro()
    if not distro:
        raise ProfileError(
            "no disposable WSL test distro selected; set FLASHCLI_WSL_DISTRO to a "
            "dedicated test distro or allow the runner to create "
            f"{TEST_WSL_DISTRO!r}"
        )
    _reject_daily_or_host_distro(distro, "run release tests")
    return distro


def release_commit_on_origin_dev(root: Path = ROOT) -> tuple[bool, str]:
    """Check that HEAD is reachable from origin/dev after fetching it.

    A release is only valid for a commit that is already merged into ``dev``:
    ``dev`` is PR-only, so a local or unpushed commit has no reviewed history
    and cannot be the released tip. The caller turns a False result into a hard
    profile error; tests call this directly with a temporary repository.
    """

    # The outer formal-profile runner validates origin/dev before creating a
    # materialized Git-archive tree. Inside that tree there is intentionally no
    # .git metadata, so trust only the verified materialization identity.
    try:
        from release_materialization import MANIFEST_NAME, materialized_identity

        if (root / MANIFEST_NAME).is_file():
            identity = materialized_identity(root)
            if identity is not None:
                return True, identity.commit
            return False, "materialized source identity is invalid or was modified"
    except ImportError:
        pass

    def run_git(*args: str, timeout: float = 120) -> subprocess.CompletedProcess:
        return subprocess.run(
            ["git", "-C", str(root), *args],
            capture_output=True,
            text=True,
            timeout=timeout,
        )

    head = run_git("rev-parse", "HEAD", timeout=30)
    if head.returncode != 0:
        return False, "cannot read HEAD: " + (head.stderr.strip() or "git rev-parse failed")
    sha = head.stdout.strip()
    fetch = run_git(
        "fetch",
        "--quiet",
        "origin",
        "+refs/heads/dev:refs/remotes/origin/dev",
    )
    if fetch.returncode != 0:
        detail = fetch.stderr.strip() or fetch.stdout.strip() or "git fetch failed"
        return False, (
            f"cannot verify release commit {sha[:12]} against origin/dev: {detail}. "
            "Configure read access to origin and retry."
        )
    ancestor = run_git("merge-base", "--is-ancestor", "HEAD", "origin/dev", timeout=60)
    if ancestor.returncode != 0:
        return False, (
            f"release commit {sha[:12]} is not on origin/dev. dev is PR-only: "
            "merge the change through a pull request before running the release "
            "gate (see CONTRIBUTING.md -> Git workflow)."
        )
    return True, sha


def require_release_commit_on_dev(root: Path = ROOT) -> None:
    """Refuse the release profile unless HEAD is on origin/dev."""

    ok, detail = release_commit_on_origin_dev(root)
    if not ok:
        raise ProfileError(detail)
    print(f"[ok] release commit {detail[:12]} is on origin/dev", flush=True)


def _test_wsl_root() -> Path:
    """Base directory for test distro disks and the rootfs cache.

    Defaults to D:/WSL (never the system drive). Override with
    FLASHCLI_TEST_WSL_ROOT when D: is unavailable or a different NTFS volume is
    preferred; the volume must exist.
    """
    raw = os.environ.get("FLASHCLI_TEST_WSL_ROOT", "").strip()
    root = Path(raw) if raw else Path("D:/WSL")
    if os.name == "nt":
        anchor = root.anchor
        if anchor and not Path(anchor).exists():
            raise ProfileError(
                f"test WSL root {root} is on {anchor}, which is not available; "
                "set FLASHCLI_TEST_WSL_ROOT to an existing NTFS volume "
                "(for example D:/WSL)"
            )
    return root


def _download_rootfs(url: str, dest: Path) -> None:
    request = urllib.request.Request(
        url, headers={"User-Agent": "flashcli-test-preflight"}
    )
    print(f"[wsl] downloading Ubuntu rootfs: {url}", flush=True)
    next_mark = 0
    with urllib.request.urlopen(request, timeout=60) as response, dest.open("wb") as out:
        total = int(response.headers.get("Content-Length") or 0)
        written = 0
        while True:
            chunk = response.read(1 << 20)
            if not chunk:
                break
            out.write(chunk)
            written += len(chunk)
            if total and written >= next_mark:
                print(
                    f"[wsl] rootfs {written * 100 // total}% "
                    f"({written >> 20}/{total >> 20} MiB)",
                    flush=True,
                )
                next_mark = written + max(total // 10, 1)
            elif not total and written >= next_mark:
                print(f"[wsl] rootfs {written >> 20} MiB", flush=True)
                next_mark = written + (100 << 20)
        if total and written < total:
            raise OSError(f"incomplete download: {written} of {total} bytes")


def _sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _artifact_cache_valid(path: Path, min_size: int, expected_sha: str = "") -> bool:
    if not path.is_file() or path.stat().st_size <= min_size:
        return False
    sidecar = path.with_name(path.name + ".sha256")
    expected = (expected_sha or "").strip().lower()
    if not expected and sidecar.is_file():
        parts = sidecar.read_text(encoding="utf-8").split()
        expected = parts[0].lower() if parts else ""
    if expected:
        actual = _sha256_file(path)
        if actual != expected:
            raise ProfileError(
                f"cached test artifact {path} failed checksum validation "
                f"(expected {expected}, got {actual}); remove it or refresh the cache"
            )
    return True


def _record_artifact_sha(path: Path) -> None:
    try:
        sidecar = path.with_name(path.name + ".sha256")
        sidecar.write_text(f"{_sha256_file(path)}  {path.name}\n", encoding="utf-8")
    except OSError:
        pass


def _test_wsl_rootfs_for(rootfs_name: str, bases: tuple[str, ...], label: str) -> Path:
    override = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS", "").strip()
    if override:
        path = Path(override)
        if not path.is_file():
            raise ProfileError(f"FLASHCLI_TEST_WSL_ROOTFS does not exist: {path}")
        expected = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS_SHA256", "")
        if expected and _sha256_file(path) != expected.strip().lower():
            raise ProfileError("FLASHCLI_TEST_WSL_ROOTFS_SHA256 does not match FLASHCLI_TEST_WSL_ROOTFS")
        return path
    cache = _test_wsl_root() / "rootfs" / rootfs_name
    expected = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS_SHA256", "")
    if _artifact_cache_valid(cache, 50 * 1024 * 1024, expected):
        print(f"[wsl] using cached {label} rootfs: {cache}", flush=True)
        return cache
    cache.parent.mkdir(parents=True, exist_ok=True)
    explicit = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS_URL", "").strip()
    urls = [explicit] if explicit else [
        base.rstrip("/") + "/" + rootfs_name for base in bases
    ]
    tmp = cache.with_suffix(cache.suffix + ".part")
    last_error = ""
    for url in urls:
        try:
            _download_rootfs(url, tmp)
            os.replace(tmp, cache)
            if expected and _sha256_file(cache) != expected.strip().lower():
                cache.unlink()
                raise OSError("rootfs checksum mismatch")
            _record_artifact_sha(cache)
            return cache
        except Exception as exc:  # noqa: BLE001 - retry the next mirror
            last_error = str(exc)
            print(f"[wsl] rootfs download failed ({url}): {exc}", flush=True)
            try:
                tmp.unlink()
            except OSError:
                pass
    raise ProfileError(
        f"cannot obtain a {label} rootfs for the test WSL distro: "
        + (last_error or "no mirror responded")
        + "; set FLASHCLI_TEST_WSL_ROOTFS to a local rootfs tar, or "
        "FLASHCLI_TEST_WSL_ROOTFS_URL to a reachable mirror"
    )


def test_wsl_rootfs() -> Path:
    """A clean Ubuntu 24.04 rootfs (never a clone of the user's distro)."""
    return _test_wsl_rootfs_for(UBUNTU_ROOTFS_NAME, UBUNTU_ROOTFS_BASES, "Ubuntu 24.04")


def _sanitize_cloned_distro(exe: str, distro: str) -> None:
    """Drop user home/secrets copied from the prepared template, fail closed.

    Toolchains in /usr/local, /root/.cargo, and /root/.rustup are kept; all
    private user/runtime state (including ~/.flashcli) is removed. Failure here
    invalidates the disposable clone and must stop the run.
    """
    script = (
        "set -eu; "
        "if [ -d /home ]; then find /home -mindepth 1 -maxdepth 1 -exec rm -rf {} +; fi; "
        "dpkg -r flashserver flashcli-desktop >/dev/null 2>&1 || true; "
        "rm -rf /root/.flashcli /root/.ssh /root/.gnupg /root/.aws /root/.netrc "
        "/root/.cache /root/.npm /root/.pip /root/.config /root/.local "
        "/root/.bash_history /root/.python_history /root/.lesshst "
        "/home/*/.flashcli /home/*/.cache /home/*/.config /home/*/.local "
        "/etc/flashserver /var/lib/flashserver /usr/local/share/flashserver "
        "/usr/local/lib/flashserver /usr/local/bin/flashcli "
        "/usr/local/bin/flashserver /usr/local/bin/flashserver-setup "
        "/usr/local/bin/flashserver-agent "
        "/etc/systemd/system/flashserver.service "
        "/etc/systemd/system/flashserver-agent.service "
        "/etc/systemd/system/multi-user.target.wants/flashserver.service "
        "/etc/systemd/system/multi-user.target.wants/flashserver-agent.service"
    )
    result = run_process(
        [exe, "-d", distro, "-u", "root", "-e", "sh", "-c", script],
        dict(os.environ),
        timeout=180,
        stream=True,
    )
    if result.returncode != 0:
        raise ProfileError(
            f"failed to sanitize cloned test distro {distro!r} (exit {result.returncode}); "
            "use FLASHCLI_TEST_WSL_SOURCE=rootfs for a clean image"
        )


def _configure_test_distro(exe: str, distro: str) -> None:
    """Enable systemd in the imported cloud image (idempotent)."""
    script = (
        "grep -q '^systemd=true' /etc/wsl.conf 2>/dev/null || "
        "printf '[boot]\\nsystemd=true\\n' >> /etc/wsl.conf"
    )
    result = run_process(
        [exe, "-d", distro, "-u", "root", "-e", "sh", "-c", script],
        dict(os.environ),
        timeout=120,
        stream=True,
    )
    if result.returncode != 0:
        raise ProfileError(
            f"cannot enable systemd in test WSL distro {distro!r} "
            f"(exit {result.returncode})"
        )
    # The changed wsl.conf only applies after a distro restart.
    run_process([exe, "--terminate", distro], dict(os.environ), timeout=60, stream=True)
    started = run_process(
        [exe, "-d", distro, "-u", "root", "--", "true"],
        dict(os.environ),
        timeout=300,
        stream=True,
    )
    if started.returncode != 0:
        raise ProfileError(f"test WSL distro {distro!r} did not start")


def _clone_template_image(exe: str, template: str) -> Path:
    """Export a prepared Ubuntu template to D:/WSL/cache for the test import."""
    cache_dir = _test_wsl_root() / "cache"
    cache_dir.mkdir(parents=True, exist_ok=True)
    image = cache_dir / f"{template}.tar"
    if _artifact_cache_valid(image, 100 * 1024 * 1024):
        print(f"[wsl] using cached template image: {image}", flush=True)
        return image
    print(
        f"[wsl] cloning prepared template {template!r} to {image} "
        "(one-time; used to keep the test toolchain)",
        flush=True,
    )
    if image.exists():
        image.unlink()
    export_timeout = float(
        os.environ.get("FLASHCLI_TEST_WSL_EXPORT_TIMEOUT_S", "3600") or 3600
    )
    result = run_process(
        [exe, "--export", template, str(image)],
        dict(os.environ),
        timeout=export_timeout,
        stream=True,
    )
    if result.returncode != 0 or not image.is_file():
        try:
            image.unlink()
        except OSError:
            pass
        raise ProfileError(
            f"wsl --export {template!r} failed (exit {result.returncode}); "
            "use FLASHCLI_TEST_WSL_SOURCE=rootfs for a clean image"
        )
    _record_artifact_sha(image)
    return image


def _cleanup_import_image(image: Path | None) -> None:
    if image and os.environ.get("FLASHCLI_TEST_WSL_KEEP_IMAGE") != "1":
        try:
            image.unlink()
        except OSError:
            pass


def _rollback_failed_distro_import(
    exe: str, distro: str, target: Path, image: Path | None
) -> None:
    run_process([exe, "--terminate", distro], dict(os.environ), timeout=120, stream=True)
    removed = run_process(
        [exe, "--unregister", distro], dict(os.environ), timeout=600, stream=True
    )
    if removed.returncode != 0:
        print(
            f"[test-profile] ERROR: cleanup failed: wsl --unregister {distro!r} "
            f"exited {removed.returncode}",
            file=sys.stderr,
            flush=True,
        )
    shutil.rmtree(target, ignore_errors=True)
    _cleanup_import_image(image)


def _ensure_disposable_wsl(
    distro: str,
    *,
    template_candidates: list[str],
    rootfs_name: str,
    rootfs_bases: tuple[str, ...],
) -> str:
    """Create/reuse a dedicated disposable distro from a template or clean rootfs."""
    exe = _wsl_exe()
    names = _wsl_distro_names(exe)
    if distro in names and os.environ.get("FLASHCLI_TEST_WSL_RESET") == "1":
        print(f"[wsl] reset requested; unregistering test distro {distro!r}", flush=True)
        run_process([exe, "--terminate", distro], dict(os.environ), timeout=60, stream=True)
        removed = run_process(
            [exe, "--unregister", distro], dict(os.environ), timeout=600, stream=True
        )
        if removed.returncode != 0:
            raise ProfileError(
                f"wsl --unregister {distro!r} failed (exit {removed.returncode})"
            )
        names = [name for name in names if name != distro]
    if distro in names:
        _configure_test_distro(exe, distro)
        return distro

    if os.environ.get("FLASHCLI_TEST_WSL_CREATE", "1") == "0":
        raise ProfileError(
            f"test WSL distro {distro!r} does not exist and "
            "FLASHCLI_TEST_WSL_CREATE=0; create it or allow auto-creation"
        )

    source = os.environ.get("FLASHCLI_TEST_WSL_SOURCE", "auto").strip().lower() or "auto"
    if source not in {"auto", "clone", "rootfs"}:
        raise ProfileError(
            f"unknown FLASHCLI_TEST_WSL_SOURCE={source!r}; use auto, clone, or rootfs"
        )
    template = os.environ.get("FLASHCLI_TEST_WSL_TEMPLATE", "").strip()
    candidates = [template] if template else template_candidates
    selected_template = next(
        (name for name in candidates if name in names and name != HOST_RUNTIME_WSL_DISTRO),
        "",
    )
    if template and not selected_template:
        raise ProfileError(
            f"FLASHCLI_TEST_WSL_TEMPLATE={template!r} is not registered "
            f"(or is the host runtime distro)"
        )

    created_image: Path | None = None
    if source in {"auto", "clone"} and selected_template:
        image = _clone_template_image(exe, selected_template)
        created_image = image
    elif source == "clone":
        raise ProfileError(
            "FLASHCLI_TEST_WSL_SOURCE=clone requires an installed Ubuntu template "
            "(Ubuntu-24.04/Ubuntu-22.04 or FLASHCLI_TEST_WSL_TEMPLATE)"
        )
    else:
        if source == "auto":
            print(
                "[wsl] no prepared Ubuntu template found; importing a clean Ubuntu "
                "rootfs. Install the Go/Rust/Python test toolchain in this distro "
                "before running the gate, or use a prepared template.",
                flush=True,
            )
        image = _test_wsl_rootfs_for(
            rootfs_name, rootfs_bases, f"Ubuntu {distro.removeprefix('flashserver_test_ubuntu') or 'test'}"
        )

    target = Path(
        os.environ.get("FLASHCLI_TEST_WSL_DIR", "").strip()
        or _test_wsl_root() / distro
    )
    if target.exists():
        if not target.is_dir():
            raise ProfileError(f"test WSL disk path is not a directory: {target}")
        if any(target.iterdir()):
            if os.environ.get("FLASHCLI_TEST_WSL_RESET") != "1":
                raise ProfileError(
                    f"test WSL disk path is not empty: {target}; remove it or set "
                    "FLASHCLI_TEST_WSL_RESET=1"
                )
            shutil.rmtree(target)
    target.parent.mkdir(parents=True, exist_ok=True)
    origin = f"template {selected_template!r}" if created_image else "clean rootfs"
    print(
        f"[wsl] creating dedicated test distro {distro!r} at {target} "
        f"from {origin}: {image}",
        flush=True,
    )
    import_timeout = float(
        os.environ.get("FLASHCLI_TEST_WSL_IMPORT_TIMEOUT_S", "3600") or 3600
    )
    result = run_process(
        [exe, "--import", distro, str(target), str(image), "--version", "2"],
        dict(os.environ),
        timeout=import_timeout,
        stream=True,
    )
    if result.returncode != 0:
        shutil.rmtree(target, ignore_errors=True)
        _cleanup_import_image(created_image)
        raise ProfileError(
            f"wsl --import {distro!r} failed (exit {result.returncode}); "
            "check that WSL2 is enabled and the disk has enough free space"
        )
    try:
        if created_image:
            _sanitize_cloned_distro(exe, distro)
        _configure_test_distro(exe, distro)
    except BaseException:
        _rollback_failed_distro_import(exe, distro, target, created_image)
        raise
    _cleanup_import_image(created_image)
    print(f"[wsl] dedicated test distro ready: {distro}", flush=True)
    return distro


def ensure_test_wsl() -> str:
    """Return/create the dedicated disposable Ubuntu 24.04 test distro."""
    explicit = os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
    exe = _wsl_exe()
    names = _wsl_distro_names(exe)
    if explicit:
        if explicit not in names:
            raise ProfileError(
                f"FLASHCLI_WSL_DISTRO={explicit!r} is not a registered WSL distro; "
                "install it first or unset it to let the runner create "
                f"{TEST_WSL_DISTRO!r}"
            )
        _reject_daily_or_host_distro(explicit, "run tests")
        return explicit

    distro = os.environ.get("FLASHCLI_TEST_WSL_DISTRO", TEST_WSL_DISTRO).strip()
    if not distro:
        distro = TEST_WSL_DISTRO
    if distro == HOST_RUNTIME_WSL_DISTRO or distro in DAILY_WSL_DISTROS:
        raise ProfileError(
            f"FLASHCLI_TEST_WSL_DISTRO must be a dedicated disposable test distro, not {distro!r}"
        )
    return _ensure_disposable_wsl(
        distro,
        template_candidates=["Ubuntu-24.04", "Ubuntu-22.04"],
        rootfs_name=UBUNTU_ROOTFS_NAME,
        rootfs_bases=UBUNTU_ROOTFS_BASES,
    )


def _wsl_base() -> list[str]:
    exe = _wsl_exe()
    distro = _release_wsl_distro(exe)
    if not distro:
        raise ProfileError(
            "no disposable WSL test distro selected; set FLASHCLI_WSL_DISTRO or "
            f"let the runner create {TEST_WSL_DISTRO!r}"
        )
    cmd = [exe, "-d", distro]
    # Linux package release smoke needs root (dpkg/systemctl). Default the
    # delegated release child to root; FLASHCLI_WSL_USER can override for a
    # custom image, but install smoke will then fail unless that user can
    # install packages.
    user = os.environ.get("FLASHCLI_WSL_USER", "root").strip()
    if user:
        cmd.extend(["-u", user])
    return cmd


def _wsl_path() -> str:
    cmd = [*_wsl_base(), "-e", "wslpath", "-a", str(ROOT)]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.SubprocessError) as exc:
        raise ProfileError(f"cannot run wslpath: {exc}") from exc
    if proc.returncode != 0 or not proc.stdout.strip():
        raise ProfileError(
            "cannot translate the repository path for WSL: "
            + (proc.stderr.strip() or "wslpath failed")
        )
    return proc.stdout.strip().splitlines()[-1]


def _cleanup_wsl_run(distro: str) -> bool:
    """Terminate the disposable test distro after a delegated run.

    This stops any lingering Linux test/daemon processes after normal exit,
    failure, or a Windows-side timeout. The reusable base disk/template stays;
    only the run's live process state is discarded.
    """
    if not distro:
        return True
    exe = _wsl_exe()
    print(f"[wsl] cleanup: terminate test distro {distro}", flush=True)
    result = run_process(
        [exe, "--terminate", distro],
        dict(os.environ),
        timeout=120,
        stream=True,
    )
    if result.returncode != 0:
        print(
            f"[test-profile] ERROR: cleanup failed: wsl --terminate {distro!r} "
            f"exited {result.returncode}",
            file=sys.stderr,
            flush=True,
        )
        return False
    return True


def _record_wsl_cleanup(profiles: list[str], distro: str, ok: bool) -> None:
    """Attach the parent-managed cleanup outcome to delegated variant reports."""
    cleanup = {
        "status": "ok" if ok else "failed",
        "distro": distro,
        "action": "wsl --terminate",
    }
    for profile in profiles:
        path = REPORTS / f"{profile}-linux.json"
        if not path.is_file():
            continue
        try:
            report = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            continue
        if not isinstance(report, dict):
            continue
        report["cleanup"] = cleanup
        write_report(f"{profile}-linux", report)
    if "gate" not in profiles:
        return
    # The WSL child writes the gate marker before the parent terminates the
    # disposable distro. Propagate the real cleanup outcome so a marker from a
    # run whose cleanup failed cannot satisfy release evidence.
    marker = DIST / "e2e-pass.json"
    if not marker.is_file():
        return
    try:
        data = json.loads(marker.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return
    platforms = data.get("platforms") if isinstance(data, dict) else None
    if not isinstance(platforms, dict) or not isinstance(platforms.get("linux"), dict):
        return
    platforms["linux"]["cleanup"] = cleanup
    marker.write_text(json.dumps(data, ensure_ascii=False) + "\n", encoding="utf-8")


def run_profiles_in_wsl(
    args,
    profiles: list[str],
    check_only: bool = False,
) -> int:
    require_disposable_wsl()
    distro = _release_wsl_distro()
    root = _wsl_path()
    profile_args = " ".join(shlex.quote(name) for name in profiles)
    child = (
        f"cd {shlex.quote(root)} && "
        "export PATH=/usr/local/go/bin:$HOME/.cargo/bin:/usr/lib/wsl/lib:$PATH && "
        "export FLASHCLI_TEST_WSL=1"
    )
    for key in WSL_FORWARD_ENV:
        value = os.environ.get(key, "")
        if not value:
            continue
        if key in WSL_PATH_ENV and not value.startswith("/"):
            continue
        child += f" && export {key}={shlex.quote(value)}"
    child += f" && python3 scripts/test.py {profile_args}"
    if check_only:
        child += " --check-env"
    if getattr(args, "skip_gpu", False):
        child += " --skip-gpu"
    if getattr(args, "no_build", False):
        child += " --no-build"
    if getattr(args, "allow_skips", False):
        child += " --allow-skips"
    if getattr(args, "list", False):
        child += " --list"
    if getattr(args, "list_steps", False):
        child += " --list-steps"
    if getattr(args, "fresh", False):
        child += " --fresh"
    for module in getattr(args, "module", []):
        child += " --module " + shlex.quote(module)
    cmd = [*_wsl_base(), "-e", "bash", "-lc", child]
    label = "preflight" if check_only else "run"
    print(
        f"[wsl] delegating {label} {','.join(profiles)} to "
        f"{_release_wsl_distro() or 'the WSL default distro'}",
        flush=True,
    )
    try:
        result = run_process(cmd, dict(os.environ), cwd=ROOT, stream=True)
    except BaseException:
        if not check_only:
            cleaned = _cleanup_wsl_run(distro)
            _record_wsl_cleanup(profiles, distro, cleaned)
        raise
    if not check_only:
        cleaned = _cleanup_wsl_run(distro)
        _record_wsl_cleanup(profiles, distro, cleaned)
        if result.returncode == 0 and not cleaned:
            return 1
    return result.returncode


def _forward_child_flags(args) -> list[str]:
    flags: list[str] = []
    if getattr(args, "skip_gpu", False):
        flags.append("--skip-gpu")
    if getattr(args, "no_build", False):
        flags.append("--no-build")
    if getattr(args, "allow_skips", False):
        flags.append("--allow-skips")
    if getattr(args, "list", False):
        flags.append("--list")
    if getattr(args, "list_steps", False):
        flags.append("--list-steps")
    if getattr(args, "check_env", False):
        flags.append("--check-env")
    if getattr(args, "fresh", False):
        flags.append("--fresh")
    for module in getattr(args, "module", []):
        flags.extend(["--module", module])
    return flags


def _invoke_profile(name: str, args, extra_env: dict[str, str] | None = None) -> int:
    """Run one component profile in a child process on the current host."""
    cmd = [
        sys.executable,
        str(Path(__file__).resolve()),
        name,
        *_forward_child_flags(args),
    ]
    env = dict(os.environ)
    if extra_env:
        env.update(extra_env)
    print(f"[profile] -> {' '.join(cmd)}", flush=True)
    proc = subprocess.run(cmd, cwd=ROOT, env=env)
    return proc.returncode


def _combine_variant_reports(base_label: str, platform_names: list[str], profile_names: list[str]) -> None:
    """Write an aggregate report from per-platform variant reports."""
    summaries: dict[str, dict] = {}
    total_duration = 0.0
    all_ok = True
    failed_phase = None
    for profile_name in profile_names:
        for platform_name in platform_names:
            path = REPORTS / f"{profile_name}-{platform_name}.json"
            if not path.is_file():
                continue
            try:
                data = json.loads(path.read_text(encoding="utf-8"))
            except (OSError, json.JSONDecodeError):
                continue
            total_duration += float(data.get("duration_s") or 0)
            ok = bool(data.get("ok"))
            all_ok = all_ok and ok
            if not ok and failed_phase is None:
                failed_phase = data.get("failed_phase") or "failed"
            summaries[f"{profile_name}.{platform_name}"] = {
                "ok": ok,
                "duration_s": data.get("duration_s"),
                "failed_phase": data.get("failed_phase"),
                "waivers": data.get("waivers", {}),
                "cleanup": data.get("cleanup", {"status": "not-required"}),
                "wsl": data.get("wsl", False),
                "report": path.name,
            }
    if not summaries:
        return
    aggregate = {
        "profile": profile_names,
        "label": base_label,
        "ok": all_ok,
        "duration_s": round(total_duration, 2),
        "variants": summaries,
        "failed_phase": failed_phase,
    }
    if len(summaries) == 1:
        only = next(iter(summaries.values()))
        only_path = REPORTS / str(only["report"])
        try:
            report = json.loads(only_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            report = {}
        report = dict(report)
        report["label"] = base_label
        report["variant_report"] = only_path.name
        report["variants"] = summaries
        write_report(base_label, report)
    else:
        write_report(base_label, aggregate)
        if len(profile_names) > 1:
            for platform_name in platform_names:
                platform_summary = {
                    key: value
                    for key, value in summaries.items()
                    if key.endswith("." + platform_name)
                }
                if not platform_summary:
                    continue
                platform_ok = all(value.get("ok") for value in platform_summary.values())
                platform_failed = next(
                    (value.get("failed_phase") for value in platform_summary.values() if not value.get("ok")),
                    None,
                )
                write_report(
                    f"{base_label}-{platform_name}",
                    {
                        "profile": profile_names,
                        "label": f"{base_label}-{platform_name}",
                        "platform": platform_name,
                        "ok": platform_ok,
                        "duration_s": round(
                            sum(float(value.get("duration_s") or 0) for value in platform_summary.values()),
                            2,
                        ),
                        "variants": platform_summary,
                        "failed_phase": platform_failed,
                    },
                )


def _run_component_in_wsl(
    args, name: str, check_only: bool = False
) -> int:
    """Run one component in its dedicated distro without leaking env to siblings."""
    previous = os.environ.get("FLASHCLI_WSL_DISTRO")
    try:
        distro = ensure_package_wsl() if name == "install_smoke" else ensure_test_wsl()
        os.environ["FLASHCLI_WSL_DISTRO"] = distro
        return run_profiles_in_wsl(args, [name], check_only=check_only)
    finally:
        if previous is None:
            os.environ.pop("FLASHCLI_WSL_DISTRO", None)
        else:
            os.environ["FLASHCLI_WSL_DISTRO"] = previous


def _run_release_in_wsl(args, components: list[str], check_only: bool = False) -> int:
    for name in components:
        code = _run_component_in_wsl(args, name, check_only=check_only)
        if code != 0:
            return code
    return 0


def _run_release(args, data: dict) -> int:
    components = release_components(data)
    requested = getattr(args, "platform", None) or "all"
    host = host_os()
    if args.with_wsl:
        raise ProfileError(
            "release uses --platform linux|windows|all; --with-wsl is for ordinary profiles"
        )
    if args.module:
        raise ProfileError(
            "--module cannot be combined with the release profile; the release gate must run every selected test"
        )
    if host == "linux":
        if requested == "windows":
            raise ProfileError(
                "release --platform windows requires a Windows host; full release of all platforms "
                "requires native Windows evidence"
            )
        if requested != "linux":
            raise ProfileError(
                "release requires all platforms by default; the current Linux host cannot "
                "provide native Windows evidence. Run the explicit Linux-only partial release with:\n"
                "  python scripts/test.py release --platform linux"
            )
        if not args.list and not args.list_steps:
            require_release_commit_on_dev()
        for name in components:
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        if not args.list and not args.list_steps:
            _combine_variant_reports("release", ["linux"], components)
        return 0

    if requested == "windows":
        if not args.list and not args.list_steps:
            require_release_commit_on_dev()
        for name in components:
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        if not args.list and not args.list_steps:
            _combine_variant_reports("release", ["windows"], components)
        return 0

    if not args.list and not args.list_steps:
        require_release_commit_on_dev()

    platform_names: list[str] = []
    if requested in {"linux", "all"}:
        if args.list or args.list_steps:
            print(
                "[i] Linux variants run in WSL on Windows; inspect them on a Linux host "
                "or with `python scripts/test.py gate --with-wsl --list-steps` from WSL",
                flush=True,
            )
        elif args.check_env:
            for name in components:
                code = _run_component_in_wsl(args, name, check_only=True)
                if code != 0:
                    return code
        else:
            code = _run_release_in_wsl(args, components)
            if code != 0:
                return code
        platform_names.append("linux")
    if requested in {"windows", "all"}:
        for name in components:
            extra = (
                {"FLASHCLI_RELEASE_PLATFORM_COMPONENT": "windows"}
                if requested == "all"
                else None
            )
            code = _invoke_profile(name, args, extra_env=extra)
            if code != 0:
                return code
        platform_names.append("windows")
    if not args.list and not args.list_steps:
        _combine_variant_reports("release", platform_names, components)
    return 0


def _run_with_wsl(args, data: dict) -> int:
    if host_os() != "windows":
        raise ProfileError("--with-wsl is only valid on Windows")
    names = list(args.profiles)
    local_names = [name for name in names if profile_has_variant(name, data, "windows")]
    missing_local = [name for name in names if name not in local_names]
    if missing_local:
        print(
            "[i] no native Windows variant for "
            + ", ".join(missing_local)
            + "; running their Linux variants in WSL only (not native Windows evidence)",
            flush=True,
        )
    def run_local() -> int:
        if not local_names:
            return 0
        code = _invoke_profile(local_names[0], args)
        if code != 0 or len(local_names) == 1:
            return code
        # Multiple local profiles are run one by one so each gets its own
        # platform-variant report and state.
        for name in local_names[1:]:
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        return 0

    if local_names and not (args.list or args.list_steps):
        code = run_local()
        if code != 0:
            return code
    if args.list or args.list_steps:
        # Inspect without creating a WSL distro: report the local variant plan
        # and note the explicit Linux/WSL addition.
        if local_names:
            code = run_local()
            if code != 0:
                return code
        if missing_local:
            print("[i] Linux/WSL variants available via --with-wsl: " + ", ".join(missing_local))
        return 0
    for name in names:
        code = _run_component_in_wsl(args, name, check_only=args.check_env)
        if code != 0:
            return code
    if not args.check_env:
        for name in names:
            _combine_variant_reports(name, ["windows", "linux"], [name])
    return 0


def expand_patterns(patterns: list[str], modules: dict, module_names: list[str]) -> set[Path]:
    selected: set[Path] = set()

    def matches(pattern: str) -> set[Path]:
        found: set[Path] = set()
        for raw in glob.glob(str(TESTS / pattern), recursive=True):
            path = Path(raw)
            if path.is_file() and path.suffix == ".py" and (
                path.name.startswith("test_") or path.name.endswith("_test.py")
            ):
                found.add(path)
        return found

    for pattern in patterns:
        selected |= matches(pattern)
    if module_names:
        module_paths: set[Path] = set()
        for name in module_names:
            if name not in modules:
                raise ProfileError(f"unknown module: {name}")
            for pattern in modules[name]:
                module_paths |= matches(pattern)
        selected &= module_paths
    return selected


def _kill_tree(proc: subprocess.Popen) -> None:
    if os.name == "nt":
        try:
            subprocess.run(
                ["taskkill", "/F", "/T", "/PID", str(proc.pid)],
                capture_output=True,
                timeout=30,
            )
        except (OSError, subprocess.SubprocessError):
            proc.kill()
        return
    try:
        os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
    except (OSError, ProcessLookupError):
        try:
            proc.kill()
        except OSError:
            pass


def _resolve_windows_bash(env: dict[str, str]) -> str:
    """Prefer Git for Windows Bash over the WindowsApps WSL bash stub."""
    return resolve_bash(env)


def _resolve_exec_argv(
    argv: list[str], env: dict[str, str], is_windows: bool | None = None
) -> list[str]:
    out = [str(item) for item in argv]
    if is_windows is None:
        is_windows = os.name == "nt"
    if is_windows and out and out[0] in {"bash", "bash.exe"}:
        resolved = _resolve_windows_bash(env)
        if resolved and resolved != "bash":
            out[0] = resolved
    return out


def run_process(
    argv: list[str],
    env: dict[str, str],
    cwd: Path | None = None,
    timeout: float | None = None,
    stream: bool = False,
    heartbeat_s: float | None = None,
) -> StepResult:
    """Run a command with a hard timeout and a visible heartbeat.

    Streamed commands inherit the terminal; captured commands write to a temp
    file so a full pipe buffer cannot deadlock the child while we wait.
    """
    heartbeat = heartbeat_s
    if heartbeat is None:
        try:
            heartbeat = float(os.environ.get("FLASHCLI_TEST_HEARTBEAT_S", "20") or 20)
        except ValueError:
            heartbeat = 20.0
    heartbeat = max(0.5, heartbeat)
    try:
        stall_s = float(os.environ.get("FLASHCLI_TEST_STALL_S", "600") or 0)
    except ValueError:
        stall_s = 600.0
    stall_s = max(0.0, stall_s)
    exec_argv = _resolve_exec_argv(argv, env)
    print("+ " + " ".join(str(x) for x in exec_argv), flush=True)
    started = time.monotonic()
    kwargs: dict = {
        "cwd": str(cwd or ROOT),
        "env": env,
        "start_new_session": os.name != "nt",
    }
    log = None
    try:
        if stream:
            proc = subprocess.Popen(exec_argv, **kwargs)
        else:
            log = tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace")
            proc = subprocess.Popen(exec_argv, stdout=log, stderr=subprocess.STDOUT, **kwargs)
    except OSError as exc:
        return StepResult(127, "", str(exc), round(time.monotonic() - started, 2))

    timed_out = False
    stalled = False
    last_size = 0
    last_change = time.monotonic()
    while True:
        elapsed = time.monotonic() - started
        wait = heartbeat
        if timeout:
            remaining = timeout - elapsed
            if remaining <= 0:
                timed_out = True
                _kill_tree(proc)
                break
            wait = min(wait, remaining)
        try:
            proc.wait(timeout=wait)
            break
        except subprocess.TimeoutExpired:
            if stall_s and log is not None:
                size = os.fstat(log.fileno()).st_size
                if size != last_size:
                    last_size = size
                    last_change = time.monotonic()
                elif time.monotonic() - last_change >= stall_s:
                    stalled = True
                    _kill_tree(proc)
                    break
            elapsed = time.monotonic() - started
            if timeout and elapsed >= timeout:
                timed_out = True
                _kill_tree(proc)
                break
            limit = f" / {timeout:.0f}s" if timeout else ""
            print(f"[step] still running after {elapsed:.0f}s{limit}", flush=True)

    if stalled:
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        tail = ""
        if log is not None:
            log.seek(0)
            lines = log.read().splitlines()
            tail = "\n".join(lines[-40:])
        print(
            f"[step] STALL after {stall_s:.0f}s without new output; child process tree killed",
            flush=True,
        )
        if tail:
            print(tail, flush=True)
    if timed_out:
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        print(f"[step] TIMEOUT after {timeout:.0f}s; child process tree killed", flush=True)
    duration = round(time.monotonic() - started, 2)
    output = ""
    if log is not None:
        log.seek(0)
        output = log.read()
        log.close()
    return StepResult(
        returncode=124 if timed_out or stalled else int(proc.returncode or 0),
        stdout=output,
        stderr="",
        duration_s=duration,
        timed_out=timed_out,
        stalled=stalled,
    )


def _git(root: Path, *args: str) -> str | None:
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), *args], capture_output=True, text=True, timeout=60
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return proc.stdout if proc.returncode == 0 else None


def tree_fingerprint(root: Path = ROOT) -> str | None:
    """Stable source fingerprint: Git tree for clean trees, content digest when dirty."""
    identity = source_identity(root)
    return identity.fingerprint if identity else None


def step_key(step: Step) -> str:
    material = json.dumps([step.name, step.argv], ensure_ascii=False)
    return hashlib.sha256(material.encode("utf-8")).hexdigest()[:16]


def step_fingerprint(step: Step, tree: str, env: dict[str, str]) -> str:
    relevant_env = {
        key: value
        for key, value in sorted(env.items())
        if key.startswith("FLASHCLI_") and not key.startswith("FLASHCLI_TEST_")
    }
    payload = {
        "version": STATE_VERSION,
        "tree": tree,
        "name": step.name,
        "argv": step.argv,
        "outputs": step.outputs,
        "timeout_s": step.timeout_s,
        "expected_s": step.expected_s,
        "platform": platform.platform(),
        "profile": env.get("FLASHCLI_TEST_PROFILE", ""),
        "platform_variant": env.get("FLASHCLI_TEST_PLATFORM", ""),
        "env": relevant_env,
        "extra": step.extra,
    }
    return hashlib.sha256(
        json.dumps(payload, ensure_ascii=False, sort_keys=True).encode("utf-8")
    ).hexdigest()


class StepState:
    """Persisted step outcomes for resumable release runs."""

    def __init__(self, path: Path, enabled: bool):
        self.path = path
        self.enabled = enabled
        self.data: dict = {"version": STATE_VERSION, "steps": {}}

    def load(self) -> None:
        if not self.enabled or not self.path.is_file():
            return
        try:
            data = json.loads(self.path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            print(f"[i] ignoring unreadable step state {self.path}: {exc}", flush=True)
            return
        if not isinstance(data, dict) or data.get("version") != STATE_VERSION:
            print(f"[i] ignoring step state with an unknown version: {self.path}", flush=True)
            return
        if isinstance(data.get("steps"), dict):
            self.data["steps"] = data["steps"]

    def clear(self) -> None:
        if not self.enabled:
            return
        self.data["steps"] = {}
        self.save()

    def record(self, key: str) -> dict | None:
        value = self.data["steps"].get(key)
        return value if isinstance(value, dict) else None

    def forget(self, key: str) -> None:
        if not self.enabled:
            return
        if self.data["steps"].pop(key, None) is not None:
            self.save()

    def remember(self, key: str, record: dict) -> None:
        if not self.enabled:
            return
        self.data["steps"][key] = record
        self.save()

    def save(self) -> None:
        if not self.enabled:
            return
        try:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            tmp = self.path.with_suffix(self.path.suffix + ".tmp")
            tmp.write_text(
                json.dumps(self.data, indent=2, ensure_ascii=False) + "\n",
                encoding="utf-8",
            )
            os.replace(tmp, self.path)
        except OSError as exc:
            print(f"[i] cannot write step state {self.path}: {exc}", flush=True)


def _outputs_present(step: Step, root: Path = ROOT) -> list[str]:
    return [name for name in step.outputs if not (root / name).exists()]


def _output_digest(path: Path) -> str | None:
    if not path.exists():
        return None
    digest = hashlib.sha256()
    if path.is_file():
        digest.update(b"file\0")
        try:
            with path.open("rb") as handle:
                for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                    digest.update(chunk)
        except OSError:
            return None
        return digest.hexdigest()
    if path.is_dir():
        digest.update(b"dir\0")
        try:
            for item in sorted(path.rglob("*")):
                rel = item.relative_to(path).as_posix().encode("utf-8", "surrogateescape")
                digest.update(rel + b"\0")
                if item.is_symlink():
                    digest.update(b"link\0" + os.readlink(item).encode("utf-8", "surrogateescape"))
                elif item.is_file():
                    digest.update(b"file\0")
                    with item.open("rb") as handle:
                        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                            digest.update(chunk)
                elif item.is_dir():
                    digest.update(b"dir\0")
                digest.update(b"\0")
        except OSError:
            return None
        return digest.hexdigest()
    return None


def _output_hashes(step: Step, root: Path = ROOT) -> dict[str, str]:
    result: dict[str, str] = {}
    for name in step.outputs:
        digest = _output_digest(root / name)
        if digest is None:
            return {}
        result[name] = digest
    return result


def can_resume(
    record: dict | None, fingerprint: str, step: Step, root: Path = ROOT
) -> bool:
    if not record or not record.get("ok"):
        return False
    if record.get("fingerprint") != fingerprint:
        return False
    if _outputs_present(step, root):
        return False
    saved_hashes = record.get("output_hashes")
    if not isinstance(saved_hashes, dict):
        return False
    return saved_hashes == _output_hashes(step, root)


def run_step(
    step: Step,
    env: dict[str, str],
    state: StepState,
    fingerprint: str,
    resume: bool,
    report: dict,
) -> StepResult:
    key = step_key(step)
    record = state.record(key) if resume else None
    if resume and can_resume(record, fingerprint, step):
        saved = float(record.get("duration_s") or 0)
        print(
            f"[skip] {step.name} (same commit/tree/command; saved {saved:.1f}s)",
            flush=True,
        )
        report["steps"].append(
            {
                "name": step.name,
                "status": "resumed",
                "exit": 0,
                "duration_s": 0,
                "saved_s": saved,
                "outputs": step.outputs,
            }
        )
        return StepResult(0, "", "", 0.0, resumed=True)

    # Invalidate before executing: an interrupted step must never be reused.
    state.forget(key)
    limits = []
    if step.timeout_s:
        limits.append(f"timeout {step.timeout_s:.0f}s")
    if step.expected_s:
        limits.append(f"expected <={step.expected_s:.0f}s")
    suffix = f" ({', '.join(limits)})" if limits else ""
    print(f"[step] {step.name}{suffix}", flush=True)
    admin_required = "admin" in step.extra.get("requires", [])
    if admin_required and os.environ.get("FLASHCLI_ADMIN_SESSION") and not _has_admin():
        result = StepResult(
            returncode=1,
            stdout="",
            stderr="administrator session was lost; nested elevation is forbidden",
            duration_s=0.0,
        )
    elif admin_required and host_os() == "windows" and not _has_admin():
        workflow = str(step.extra.get("workflow") or step.name)
        try:
            broker = _elevated_runner().submit_workflow(
                workflow,
                source=ROOT,
                env=env,
                timeout_s=float(step.timeout_s or 1800),
                follow=step.stream,
                extra=(
                    {"flavor": step.extra["workflow_flavor"]}
                    if step.extra.get("workflow_flavor")
                    else None
                ),
            )
            result = StepResult(
                returncode=int(broker.get("returncode", 1)),
                stdout=str(broker.get("stdout") or ""),
                stderr=str(broker.get("stderr") or ""),
                duration_s=float(broker.get("duration_s") or 0),
                timed_out=bool(broker.get("timed_out")),
            )
            report.setdefault("broker_workflows", []).append(
                {
                    "workflow": workflow,
                    "request_id": broker.get("request_id"),
                    "session_id": broker.get("session_id"),
                    "uac_count": 1,
                }
            )
        except Exception as exc:  # noqa: BLE001 - make broker failure a normal step failure
            result = StepResult(1, "", str(exc), 0.0)
    else:
        result = run_process(
            step.argv,
            env,
            cwd=Path(step.cwd) if step.cwd else None,
            timeout=step.timeout_s,
            stream=step.stream,
        )
    entry = {
        "name": step.name,
        "status": "executed",
        "exit": result.returncode,
        "duration_s": result.duration_s,
        "timed_out": result.timed_out,
        "stalled": result.stalled,
        "outputs": step.outputs,
    }
    if result.stalled:
        entry["status"] = "stalled"
        report["steps"].append(entry)
        return result
    if result.timed_out:
        entry["status"] = "timeout"
        report["steps"].append(entry)
        return result
    if result.returncode != 0:
        if result.stderr:
            print(result.stderr, file=sys.stderr)
        entry["status"] = "failed"
        report["steps"].append(entry)
        return result
    if step.save_output:
        target = ROOT / step.save_output
        try:
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(result.stdout, encoding="utf-8")
        except OSError as exc:
            print(
                f"[test-profile] FAIL: cannot write {step.save_output}: {exc}",
                file=sys.stderr,
            )
            result.returncode = 1
            entry["status"] = "output-write-failed"
            report["steps"].append(entry)
            return result
    missing = _outputs_present(step)
    if missing:
        print(
            "[test-profile] FAIL: step produced no declared output: " + ", ".join(missing),
            file=sys.stderr,
        )
        result.returncode = 1
        entry["status"] = "missing-output"
        entry["missing_outputs"] = missing
        report["steps"].append(entry)
        return result
    state.remember(
        key,
        {
            "name": step.name,
            "ok": True,
            "fingerprint": fingerprint,
            "duration_s": result.duration_s,
            "outputs": step.outputs,
            "output_hashes": _output_hashes(step),
            "finished_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        },
    )
    entry["status"] = "passed"
    report["steps"].append(entry)
    message = f"[ok] {step.name} {result.duration_s:.1f}s"
    if step.expected_s and result.duration_s > step.expected_s:
        message += (
            f"  WARN: exceeded expected {step.expected_s:.0f}s by "
            f"{result.duration_s - step.expected_s:.0f}s; inspect this step before merging"
        )
    print(message, flush=True)
    return result


def parse_junit(path: Path) -> dict:
    result = {
        "tests": 0,
        "failures": 0,
        "errors": 0,
        "skipped": 0,
        "skipped_tests": [],
        "slowest": [],
    }
    if not path.is_file():
        return result
    tree = ET.parse(path)
    root = tree.getroot()
    suites = [root] if root.tag == "testsuite" else root.findall("testsuite")
    slowest: list[tuple[float, str]] = []
    for suite in suites:
        result["tests"] += int(suite.attrib.get("tests", 0))
        result["failures"] += int(suite.attrib.get("failures", 0))
        result["errors"] += int(suite.attrib.get("errors", 0))
        result["skipped"] += int(suite.attrib.get("skipped", 0))
        for case in suite.findall("testcase"):
            name = case.attrib.get("name", "?")
            if case.find("skipped") is not None:
                result["skipped_tests"].append(name)
            try:
                slowest.append((float(case.attrib.get("time", 0)), name))
            except ValueError:
                pass
    result["slowest"] = [
        {"test": name, "duration_s": round(seconds, 2)}
        for seconds, name in sorted(slowest, reverse=True)[:10]
        if seconds > 0
    ]
    return result


def parse_go_json(output: str) -> dict:
    result = {
        "passed": 0,
        "failed": 0,
        "skipped": 0,
        "skipped_tests": [],
        "failed_tests": [],
        "slowest": [],
    }
    slowest: list[tuple[float, str]] = []
    for line in output.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        test = event.get("Test")
        action = event.get("Action")
        if not test:
            continue
        if action == "pass":
            result["passed"] += 1
            try:
                slowest.append((float(event.get("Elapsed", 0)), test))
            except (TypeError, ValueError):
                pass
        elif action == "fail":
            result["failed"] += 1
            result["failed_tests"].append(test)
        elif action == "skip":
            result["skipped"] += 1
            result["skipped_tests"].append(test)
    result["slowest"] = [
        {"test": name, "duration_s": round(seconds, 2)}
        for seconds, name in sorted(slowest, reverse=True)[:10]
        if seconds > 0
    ]
    return result


def write_report(name: str, report: dict) -> Path:
    REPORTS.mkdir(parents=True, exist_ok=True)
    path = REPORTS / f"{name}.json"
    path.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    return path


def _env_waivers() -> dict:
    """Record explicit host-environment overrides as non-clean evidence."""
    waivers: dict = {}
    for env_key, key, description in (
        (
            "FLASHCLI_ALLOW_HOST_WSL",
            "host_wsl",
            "allow non-disposable/host-runtime WSL distro (not clean release evidence)",
        ),
        (
            "FLASHCLI_ALLOW_HOST_INSTALL_SMOKE",
            "host_install_smoke",
            "run Windows installer smoke on the host instead of a disposable VM (not clean evidence)",
        ),
        (
            "FLASHCLI_ALLOW_HOST_DESKTOP",
            "host_desktop",
            "target the host desktop daemon/runtime instead of a disposable daemon (not clean evidence)",
        ),
        (
            "FLASHCLI_DISPOSABLE_HOST",
            "disposable_host",
            "explicitly assert a disposable Linux host/VM/container for install smoke",
        ),
    ):
        if os.environ.get(env_key) == "1":
            waivers[key] = {
                "env": env_key,
                "value": "1",
                "description": description,
                "clean_evidence": False,
            }
            print(
                f"[preflight] WARN: {env_key}=1 is recorded as a non-clean-evidence waiver: "
                f"{description}",
                flush=True,
            )
    return waivers


def write_preflight_failure(
    label: str,
    requires: list[str],
    checks: list[dict],
    message: str,
    profiles: list[str] | None = None,
    *,
    base_label: str | None = None,
    platform_os: str | None = None,
) -> None:
    """Persist a failed preflight so the environment failure is auditable too."""
    current = platform_os or host_os()
    report = {
        "profile": profiles or [label],
        "label": label,
        "base_label": base_label or label,
        "platform": current,
        "platform_detail": platform.platform(),
        "wsl": os.environ.get("FLASHCLI_TEST_WSL") == "1",
        "commit": subprocess.run(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD"],
            capture_output=True,
            text=True,
        ).stdout.strip(),
        "requires": requires,
        "preflight": checks,
        "gpu_required": False,
        "gpu_waived": False,
        "waivers": _env_waivers(),
        "cleanup": {"status": "not-required"},
        "pytest": None,
        "go": None,
        "steps": [],
        "commands": [],
        "ok": False,
        "failed_phase": "preflight",
        "duration_s": 0,
        "phases": [],
        "error": message,
    }
    try:
        path = write_report(label, report)
        aggregate = dict(report)
        aggregate["label"] = base_label or label
        aggregate["variant_report"] = path.name
        aggregate["variants"] = {
            current: {
                "ok": False,
                "duration_s": 0,
                "failed_phase": "preflight",
                "report": path.name,
            }
        }
        write_report(base_label or label, aggregate)
        append_timing(report)
        shown = path.relative_to(ROOT)
    except (OSError, ValueError) as exc:
        print(f"[i] could not write the preflight report: {exc}", flush=True)
        return
    print(f"[test-profile] FAIL {label} (preflight) -> {shown}")

def append_timing(report: dict) -> None:
    """Append one line per run so slow phases are visible without rerunning."""
    REPORTS.mkdir(parents=True, exist_ok=True)
    record = {
        "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "commit": report.get("commit", ""),
        "profile": report.get("label") or "-".join(report.get("profile") or []),
        "modules": report.get("modules") or [],
        "ok": report.get("ok", False),
        "failed_phase": report.get("failed_phase"),
        "duration_s": report.get("duration_s"),
        "phases": report.get("phases", []),
        "steps_resumed": report.get("steps_resumed", 0),
    }
    with TIMINGS.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(record, ensure_ascii=False) + "\n")


def show_timing_history(limit: int = TIMING_HISTORY) -> int:
    if not TIMINGS.is_file():
        print(f"[test-profile] no timing history at {TIMINGS}")
        return 0
    lines = TIMINGS.read_text(encoding="utf-8").splitlines()[-limit:]
    for line in lines:
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        slow = sorted(
            record.get("phases", []), key=lambda p: p.get("duration_s", 0), reverse=True
        )[:3]
        detail = ", ".join(f"{p.get('phase')}={p.get('duration_s')}s" for p in slow)
        state = "ok" if record.get("ok") else f"FAIL({record.get('failed_phase') or '?'})"
        resumed = record.get("steps_resumed") or 0
        suffix = f"  resumed={resumed}" if resumed else ""
        print(
            f"{record.get('at')}  {record.get('profile'):<24} {state:<18} "
            f"{record.get('duration_s')}s  {detail}{suffix}"
        )
    return 0


def _print_preflight(checks: list[dict], check_env: bool) -> list[str]:
    missing: list[str] = []
    for item in checks:
        state = "ok" if item["ok"] else "MISSING"
        print(
            f"[preflight] {state:<7} {item['requirement']:<18} "
            f"{item['seconds']:>5.2f}s  {item['detail']}",
            flush=True,
        )
        if item["ok"] and item["seconds"] > SLOW_PROBE_S:
            print(
                f"[preflight] WARN: {item['requirement']} probe took {item['seconds']:.1f}s; "
                "check the configured mirror/proxy before the main run",
                flush=True,
            )
        if not item["ok"]:
            missing.append(f"{item['requirement']}: {item['detail']}")
    if check_env and not missing:
        print("[preflight] environment ready", flush=True)
    return missing


def _elevated_runner():
    scripts_dir = str(ROOT / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    import elevated_runner  # noqa: PLC0415 - optional Windows elevation helper

    return elevated_runner


def should_materialize_formal_run(args) -> bool:
    if os.environ.get("FLASHCLI_RELEASE_INNER") == "1":
        return False
    # Unit tests replace these module globals with an isolated profile fixture;
    # only the real checked-in release profiles use the formal materializer.
    if PROFILES_PATH.resolve() != (TESTS / "profiles.json").resolve():
        return False
    if any(
        getattr(args, flag, False)
        for flag in ("list", "list_steps", "check_env", "timings", "stop_broker")
    ):
        return False
    names = set(getattr(args, "profiles", []) or [])
    # Keep every cheap argument error on the normal non-materialized path so a
    # malformed command cannot fetch/build a tree or trigger an administrator
    # workflow before it is rejected.
    if "release" in names and (
        getattr(args, "module", None)
        or getattr(args, "with_wsl", False)
        or len(names) != 1
    ):
        return False
    if "gate" in names and getattr(args, "module", None):
        return False
    if getattr(args, "platform", None) and "release" not in names:
        return False
    return bool(names & {"gate", "install_smoke", "release"})


def _run_materialized_formal(args) -> int:
    from release_session import ReleaseMaterializedRun, ReleaseSessionError

    names = list(args.profiles)
    if names == ["release"] and host_os() == "windows":
        # release is only valid for a reviewed commit on origin/dev. This check
        # runs against the outer checkout before any source materialization.
        require_release_commit_on_dev(ROOT)
    include_wsl = host_os() == "windows" and (
        bool(getattr(args, "with_wsl", False))
        or (names == ["release"] and getattr(args, "platform", None) in {None, "all"})
        or (names == ["install_smoke"] and getattr(args, "with_wsl", False))
    )
    try:
        session = ReleaseMaterializedRun(ROOT, include_wsl=include_wsl)
        return session.run([str(item) for item in sys.argv[1:]])
    except ReleaseSessionError as exc:
        raise ProfileError(str(exc)) from exc


def should_check_formal_environment(args) -> bool:
    if not getattr(args, "check_env", False):
        return False
    if PROFILES_PATH.resolve() != (TESTS / "profiles.json").resolve():
        return False
    return bool(set(getattr(args, "profiles", []) or []) & {"gate", "install_smoke", "release"})


def _check_formal_environment(args) -> None:
    from release_environment import EnvironmentError as ToolchainError
    from release_session import ReleaseSessionError, composite_environment

    names = list(args.profiles)
    include_wsl = host_os() == "windows" and (
        bool(getattr(args, "with_wsl", False))
        or (names == ["release"] and getattr(args, "platform", None) in {None, "all"})
    )
    try:
        environment = composite_environment(include_wsl=include_wsl)
    except (ReleaseSessionError, ToolchainError, OSError, ValueError) as exc:
        raise ProfileError(str(exc)) from exc
    print(
        "[release-environment] toolchain=" + str(environment["digest"]),
        flush=True,
    )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="*", help="profile name(s), e.g. pr, gateway scheduler")
    parser.add_argument("--module", action="append", default=[], help="intersect with module globs")
    parser.add_argument(
        "--with-wsl",
        action="store_true",
        help="Windows: additionally run the Linux variant in the disposable WSL test distro",
    )
    parser.add_argument(
        "--skip-gpu",
        action="store_true",
        help="explicitly waive the declared gpu_block (recorded in reports/evidence)",
    )
    parser.add_argument(
        "--platform",
        choices=("all", "linux", "windows"),
        default=None,
        help="release platform selection (default: all); Linux hosts require explicit --platform linux",
    )
    parser.add_argument(
        "--no-build",
        action="store_true",
        help="reuse existing snapshot outputs (normal dev profiles reuse dist/go)",
    )
    parser.add_argument("--allow-skips", action="store_true", help="do not fail on skipped tests")
    parser.add_argument("--list", action="store_true", help="print selected files and exit")
    parser.add_argument("--list-steps", action="store_true", help="print the executable step plan and exit")
    parser.add_argument("--check-env", action="store_true", help="probe required capabilities and exit")
    parser.add_argument(
        "--fresh",
        action="store_true",
        help="execute every step even when a successful result exists for this tree",
    )
    parser.add_argument("--timings", action="store_true", help="print recent profile timings and exit")
    parser.add_argument(
        "--stop-broker",
        action="store_true",
        help="Windows: stop the persistent elevation broker for this checkout and exit",
    )
    args = parser.parse_args()
    if args.allow_skips and set(args.profiles) & {"pr", "release", "heavy", "gate"}:
        parser.error(
            "--allow-skips is not allowed for pr/release/heavy/gate; move the test to the profile that owns its environment"
        )
    if args.timings:
        return show_timing_history()
    if args.stop_broker:
        return _elevated_runner().stop_worker()
    if not args.profiles:
        parser.error("at least one profile is required (or use --timings)")

    data = load_data()
    if should_materialize_formal_run(args):
        return _run_materialized_formal(args)
    if should_check_formal_environment(args):
        _check_formal_environment(args)
    if args.profiles == ["release"]:
        if args.module:
            parser.error(
                "--module cannot be combined with the release profile; the release gate must run every selected test"
            )
        return _run_release(args, data)
    if args.module and "gate" in args.profiles:
        parser.error(
            "--module cannot be combined with gate; the release gate must run every selected test"
        )
    if "release" in args.profiles:
        parser.error("the release profile cannot be combined with other profiles")
    if args.platform:
        parser.error("--platform is only valid for the release profile")
    if args.with_wsl:
        if host_os() != "windows":
            raise ProfileError("--with-wsl is only valid on Windows")
        return _run_with_wsl(args, data)

    profiles = resolve_profiles(args.profiles, data, host_os(), args.skip_gpu)
    base_label = "-".join(args.profiles)
    if args.module:
        base_label += "-" + "-".join(args.module)
    current = host_os()
    label = f"{base_label}-{current}"

    requires: list[str] = []
    include: list[str] = []
    modules: list[str] = []
    entries: list = []
    go_packages: list[str] = []
    go_tags: list[str] = []
    go = False
    go_coverage = False
    gofmt = False
    early_compile = False
    build_bins = False
    gpu_block_info: list[dict] = []
    for profile in profiles:
        requires.extend(profile.get("requires", []))
        include.extend(profile.get("include", []))
        modules.extend(profile.get("modules", []))
        entries.extend(profile.get("commands", []))
        entries.extend(profile.get("steps", []))
        go_packages.extend(profile.get("go_packages", []))
        go_tags.extend(profile.get("go_tags", []))
        go = go or bool(profile.get("go"))
        go_coverage = go_coverage or bool(profile.get("go_coverage"))
        gofmt = gofmt or bool(profile.get("gofmt"))
        early_compile = early_compile or bool(profile.get("early_compile"))
        build_bins = build_bins or bool(profile.get("build_dev_bins"))
        if profile.get("_gpu_block", {}).get("present"):
            gpu_block_info.append(profile["_gpu_block"])

    budgets = [p["budget_s"] for p in profiles if p.get("budget_s")]
    budget_s = sum(budgets) if budgets else None
    default_timeout = max(300.0, float(budget_s or 1800) * 2)

    requires = list(dict.fromkeys(requires))
    waived_gpu = any(item.get("waived") for item in gpu_block_info)
    gpu_required = any(not item.get("waived") for item in gpu_block_info)
    waivers: dict = {}
    if waived_gpu and args.skip_gpu:
        waived_blocks = list(
            dict.fromkeys(
                block
                for item in gpu_block_info
                if item.get("waived")
                for block in item.get("blocks_skipped", [])
            )
        )
        waivers["gpu"] = {
            "flag": "--skip-gpu",
            "blocks_skipped": waived_blocks or ["gpu_block"],
        }
        print(
            "[preflight] WARN: --skip-gpu explicitly waives the declared gpu_block; "
            "required non-GPU checks continue and the waiver is recorded",
            flush=True,
        )
    waivers.update(_env_waivers())

    if args.list or args.list_steps:
        # Inspecting the plan must not require the plan's environment.
        checks = []
    else:
        # A profile that builds the dev binaries must not require them to
        # already exist; the dev-bins step runs before any test consumes them.
        preflight_requires = [
            req
            for req in requires
            if not (req == "dev_bins" and build_bins and not args.no_build)
        ]
        checks = evaluate_requirements(preflight_requires)
        missing = _print_preflight(checks, args.check_env)
        if missing:
            message = "missing requirements: " + "; ".join(missing)
            if gpu_block_info and any(not item.get("waived") for item in gpu_block_info):
                message += "; pass --skip-gpu to explicitly waive the gpu_block"
            write_preflight_failure(
                label,
                requires,
                checks,
                message,
                args.profiles,
                base_label=base_label,
                platform_os=current,
            )
            raise ProfileError(message)

    if args.check_env:
        for info in gpu_block_info:
            state = "waived by --skip-gpu" if info.get("waived") else "required"
            print(f"[preflight] i      gpu_block: {state} ({info.get('description', '')})", flush=True)
        return 0

    if not (args.list or args.list_steps) and "dev_bins" in requires and (
        args.no_build or not build_bins
    ):
        stale = stale_dev_bins(ROOT)
        if stale:
            raise ProfileError(
                "--no-build/reused dev binaries are older than go/ sources ("
                + ", ".join(stale)
                + "); run scripts/build_dev_bins.sh and retry"
            )

    include = list(dict.fromkeys(include))
    modules = list(dict.fromkeys(modules))
    go_packages = list(dict.fromkeys(go_packages)) or ["./..."]
    go_tags = list(dict.fromkeys(go_tags))
    steps = step_entries_to_steps(entries, default_timeout, arch=host_arch())

    profile_module_paths: list[str] = []
    for name in modules:
        if name not in data["modules"]:
            raise ProfileError(f"unknown module: {name}")
        profile_module_paths.extend(data["modules"][name])
    selected = expand_patterns(include + profile_module_paths, data["modules"], args.module)
    selected = sorted(selected)

    dev_bins_steps: list[Step] = []
    if build_bins and not args.no_build:
        if current == "windows":
            version = "0.0.0"
            pyproject = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
            for line in pyproject.splitlines():
                stripped = line.strip()
                if stripped.startswith("version") and "=" in stripped:
                    version = stripped.split("=", 1)[1].strip().strip('"')
                    break
            for name, cmd, output in (
                ("dev-bins", "flashcli", "flashcli-windows-amd64.exe"),
                ("dev-bins-server", "flashserver", "flashserver-windows-amd64.exe"),
            ):
                dev_bins_steps.append(
                    Step(
                        name=name,
                        argv=[
                            "go",
                            "build",
                            "-trimpath",
                            "-buildvcs=false",
                            "-ldflags",
                            f"-X github.com/aodianyun/flashcli/go/internal/version.Version={version}",
                            "-o",
                            str(DIST / "go" / output),
                            f"./cmd/{cmd}",
                        ],
                        timeout_s=600,
                        expected_s=120,
                        outputs=[f"dist/go/{output}"],
                        cwd=str(ROOT / "go"),
                    )
                )
        else:
            dev_bins_steps.append(
                Step(
                    name="dev-bins",
                    argv=["bash", str(ROOT / "scripts" / "build_dev_bins.sh"), str(DIST / "go")],
                    timeout_s=600,
                    expected_s=120,
                    outputs=[
                        "dist/go/flashcli-linux-amd64",
                        "dist/go/flashserver-linux-amd64",
                    ],
                )
            )

    if args.list:
        for path in selected:
            print(path.relative_to(TESTS))
        return 0
    if args.list_steps:
        plan: list[tuple[str, float | None, float | None, list[str]]] = []
        for dev_step in dev_bins_steps:
            plan.append(
                (dev_step.name, dev_step.timeout_s, dev_step.expected_s, dev_step.outputs)
            )
        if gofmt:
            plan.append(("gofmt", 120, 30, []))
        if early_compile and go:
            plan.append(("go-compile", 600, 120, []))
        if selected:
            plan.append(("pytest", default_timeout, float(budget_s or 0) or None, []))
        if go:
            plan.append(("go", default_timeout, float(budget_s or 0) or None, []))
        for step in steps:
            plan.append((step.name, step.timeout_s, step.expected_s, step.outputs))
        for name, timeout, expected, outputs in plan:
            print(
                f"{name}\ttimeout={timeout or '-'}s\texpected={expected or '-'}s"
                + (f"\toutputs={','.join(outputs)}" if outputs else "")
            )
        return 0

    if not selected and not steps and not go and not dev_bins_steps:
        if waived_gpu:
            raise ProfileError(
                "profile has no non-GPU tests after --skip-gpu; remove the waiver or select a non-GPU profile"
            )
        raise ProfileError("profile selected no tests or commands")

    env = dict(os.environ)
    # WSL exposes the Windows NVIDIA driver here, not always on PATH. Keep the
    # capability probe and the scheduler/E2E children on the same PATH.
    if os.name != "nt":
        env["PATH"] = "/usr/lib/wsl/lib:" + env.get("PATH", "")
    env["FLASHCLI_TEST_PROFILE"] = ",".join(args.profiles)
    env["FLASHCLI_TEST_PLATFORM"] = current
    env["FLASHCLI_TEST_STRICT"] = "0" if args.allow_skips else "1"
    env.setdefault("FLASHCLI_ACCEPTANCE_HOME", str(DIST / "cache" / "acceptance"))
    env.setdefault("PYTHONUNBUFFERED", "1")
    if "dev_bins" in requires:
        # Keep the fingerprint stable across profile selections: a package-only
        # run sees the same binary pointers as a full gate run. The files are
        # produced by the dev-bins/go-assets step before any test consumes them.
        if current == "windows":
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-windows-amd64.exe"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-windows-amd64.exe"))
        else:
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-linux-amd64"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-linux-amd64"))

    gate_profile = any(item.get("profile") == "gate" for item in profiles)
    wsl_run = os.environ.get("FLASHCLI_TEST_WSL") == "1"
    if os.environ.get("FLASHCLI_ADMIN_SESSION"):
        elevation = {
            "mode": "broker_session",
            "uac_count": int(os.environ.get("FLASHCLI_ELEVATION_UAC_COUNT", "1")),
            "session_id": os.environ["FLASHCLI_ADMIN_SESSION"],
        }
    elif _has_admin():
        elevation = {"mode": "already_admin", "uac_count": 0}
    else:
        elevation = {"mode": "no_admin", "uac_count": 0}
    initial_source = source_identity(ROOT)
    environment_evidence = None
    if os.environ.get("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST"):
        from release_environment import environment_identity

        observed = environment_identity()
        environment_evidence = {
            "digest": os.environ["FLASHCLI_RELEASE_ENVIRONMENT_DIGEST"],
            "role": observed["role"],
            "components": observed["components"],
            "toolchain_lock_sha256": observed["toolchain_lock_sha256"],
            "vm_versions_lock_sha256": observed["vm_versions_lock_sha256"],
        }
    report: dict = {
        "profile": args.profiles,
        "label": label,
        "base_label": base_label,
        "platform": current,
        "platform_detail": platform.platform(),
        "wsl": wsl_run,
        "gpu_required": gpu_required,
        "gpu_waived": waived_gpu,
        "waivers": waivers,
        "cleanup": (
            {"status": "deferred-to-parent", "distro": os.environ.get("FLASHCLI_WSL_DISTRO", "")}
            if wsl_run
            else {"status": "not-required"}
        ),
        "elevation": elevation,
        "environment": environment_evidence,
        "release_gate": gate_profile,
        "modules": args.module,
        "commit": initial_source.commit if initial_source else "",
        "requires": requires,
        "preflight": checks,
        "pytest": None,
        "go": None,
        "steps": [],
        "commands": [],
        "ok": False,
    }
    started = time.time()
    phases: list[dict] = []

    def record_phase(name: str, duration: float) -> None:
        phases.append({"phase": name, "duration_s": round(duration, 2)})

    def finish(code: int, failed_phase: str | None = None) -> int:
        workflows = report.get("broker_workflows") or []
        if workflows and not os.environ.get("FLASHCLI_ADMIN_SESSION") and not _has_admin():
            report["elevation"] = {
                "mode": "broker_session",
                "uac_count": 1,
                "session_id": workflows[0].get("session_id", ""),
                "workflows": workflows,
            }
        report["ok"] = code == 0
        report["duration_s"] = round(time.time() - started, 2)
        report["phases"] = phases
        report["steps_resumed"] = sum(
            1 for item in report["steps"] if item.get("status") == "resumed"
        )
        if failed_phase:
            report["failed_phase"] = failed_phase
        path = write_report(label, report)
        aggregate = dict(report)
        aggregate["label"] = base_label
        aggregate["variant_report"] = path.name
        aggregate["variants"] = {
            current: {
                "ok": report["ok"],
                "duration_s": report.get("duration_s"),
                "failed_phase": report.get("failed_phase"),
                "waivers": report.get("waivers", {}),
                "cleanup": report.get("cleanup", {"status": "not-required"}),
                "wsl": report.get("wsl", False),
                "report": path.name,
            }
        }
        write_report(base_label, aggregate)
        append_timing(report)
        state = "PASS" if code == 0 else "FAIL"
        try:
            shown = path.relative_to(ROOT)
        except ValueError:
            shown = path
        print(f"[test-profile] {state} {label} in {report['duration_s']}s -> {shown}")
        slowest = sorted(phases, key=lambda p: p["duration_s"], reverse=True)[:3]
        if slowest:
            print(
                "[test-profile] phases: "
                + ", ".join(f"{p['phase']}={p['duration_s']}s" for p in slowest)
            )
        if report["steps_resumed"]:
            print(f"[test-profile] resumed {report['steps_resumed']} step(s)")
        if code == 0 and budget_s and report["duration_s"] > budget_s:
            print(
                f"[test-profile] WARN: {label} took {report['duration_s']}s, "
                f"budget {budget_s}s. Inspect the slowest phase above and compare with "
                f"`python scripts/test.py --timings`."
            )
        return code

    state_enabled = True
    use_resume = not args.fresh
    state_name = f"{base_label}-{current}.json"
    state = StepState(STATE_DIR / state_name, state_enabled)
    source = source_identity(ROOT)
    if source is not None:
        report["commit"] = source.commit
    tree = source.fingerprint if source else None
    git_tree_value = source.git_tree if source else ""
    report["git_tree"] = git_tree_value
    report["clean"] = bool(source and source.clean)
    if tree is None:
        print(
            "[i] cannot read git HEAD/status; step resume is disabled for this run",
            flush=True,
        )
        state.enabled = False
        use_resume = False
    if state.enabled:
        state.load()
        if args.fresh:
            state.clear()

    def fingerprint(step: Step) -> str:
        return step_fingerprint(step, tree or "", env)

    def execute(step: Step) -> StepResult:
        result = run_step(step, env, state, fingerprint(step), use_resume, report)
        if not result.resumed:
            record_phase(step.name, result.duration_s)
        return result

    if dev_bins_steps:
        for dev_step in dev_bins_steps:
            result = execute(dev_step)
            if result.returncode != 0:
                return finish(result.returncode, dev_step.name)
        if current == "windows":
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-windows-amd64.exe"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-windows-amd64.exe"))
        else:
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-linux-amd64"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-linux-amd64"))

    if gofmt:
        step = Step(
            name="gofmt",
            argv=["gofmt", "-l", "."],
            timeout_s=120,
            expected_s=30,
            stream=False,
            cwd=str(ROOT / "go"),
        )
        result = execute(step)
        if result.returncode != 0 or result.stdout.strip():
            # `gofmt -l` exits 0 even when it lists files; do not record that
            # run as a reusable success.
            state.forget(step_key(step))
            if report["steps"]:
                report["steps"][-1]["status"] = "failed"
            if result.timed_out:
                print("[test-profile] FAIL: gofmt timed out", file=sys.stderr)
            else:
                print(result.stdout + result.stderr, file=sys.stderr)
                print("[test-profile] FAIL: gofmt reported files", file=sys.stderr)
            return finish(1, "gofmt")

    if early_compile and go:
        compile_cmd = ["go", "test", "-run", "^$", "-count=1"]
        if go_tags:
            compile_cmd.append("-tags=" + ",".join(go_tags))
        compile_cmd.extend(go_packages)
        step = Step(
            name="go-compile",
            argv=compile_cmd,
            timeout_s=600,
            expected_s=120,
            stream=False,
            cwd=str(ROOT / "go"),
            extra={"packages": go_packages, "tags": go_tags},
        )
        result = execute(step)
        if result.returncode != 0:
            print(result.stdout[-8000:], file=sys.stderr)
            print(result.stderr[-4000:], file=sys.stderr)
            return finish(result.returncode, "go-compile")

    if selected:
        junit = REPORTS / f"{label}.xml"
        REPORTS.mkdir(parents=True, exist_ok=True)
        step = Step(
            name="pytest",
            argv=[
                sys.executable,
                "-m",
                "pytest",
                *[str(p) for p in selected],
                "-q",
                "--durations=10",
                f"--junitxml={junit}",
            ],
            timeout_s=default_timeout,
            expected_s=float(budget_s or 0) or None,
            outputs=[str(junit.relative_to(ROOT))],
            extra={"paths": [str(p.relative_to(TESTS)) for p in selected]},
        )
        result = execute(step)
        pytest_result = parse_junit(junit)
        pytest_result["exit"] = result.returncode
        report["pytest"] = pytest_result
        if pytest_result["slowest"]:
            print(
                "[pytest] slowest: "
                + ", ".join(
                    f"{item['test']}={item['duration_s']}s" for item in pytest_result["slowest"][:5]
                )
            )
        if pytest_result["skipped"] and not args.allow_skips:
            state.forget(step_key(step))
            print(
                f"[test-profile] FAIL: {pytest_result['skipped']} skipped pytest test(s): "
                + ", ".join(pytest_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "pytest")
        if result.returncode != 0:
            if result.timed_out:
                print(
                    f"[test-profile] pytest exceeded {step.timeout_s:.0f}s; "
                    "inspect the slowest tests above and fix the stalled environment",
                    file=sys.stderr,
                )
            return finish(result.returncode, "pytest")

    if go:
        cmd = ["go", "test", "-json", "-count=1"]
        cover_out = ""
        if go_coverage:
            REPORTS.mkdir(parents=True, exist_ok=True)
            cover_out = str(REPORTS / "go-cover.out")
            cmd.extend(["-coverprofile=" + cover_out, "-covermode=atomic"])
        if go_tags:
            cmd.append("-tags=" + ",".join(go_tags))
        cmd.extend(go_packages)
        go_log = str((REPORTS / f"go-test-{current}.jsonl").relative_to(ROOT))
        go_outputs = [go_log]
        if cover_out:
            go_outputs.append(str(Path(cover_out).relative_to(ROOT)))
        step = Step(
            name="go",
            argv=cmd,
            timeout_s=default_timeout,
            expected_s=float(budget_s or 0) or None,
            outputs=go_outputs,
            extra={"packages": go_packages, "tags": go_tags},
            stream=False,
            cwd=str(ROOT / "go"),
            save_output=go_log,
        )
        result = execute(step)
        raw = result.stdout
        if not raw and (ROOT / go_log).is_file():
            raw = (ROOT / go_log).read_text(encoding="utf-8")
        go_result = parse_go_json(raw)
        go_result["exit"] = result.returncode
        report["go"] = go_result
        if cover_out:
            report["go_coverprofile"] = str(Path(cover_out).relative_to(ROOT))
            cov = run_process(
                ["go", "tool", "cover", "-func=" + cover_out], env, cwd=ROOT / "go", timeout=120
            )
            if cov.returncode == 0:
                report["go_coverage"] = cov.stdout.strip().splitlines()[-1]
        if go_result["slowest"]:
            print(
                "[go] slowest: "
                + ", ".join(
                    f"{item['test']}={item['duration_s']}s" for item in go_result["slowest"][:5]
                )
            )
        if result.returncode != 0:
            failure_output = result.stdout[-8000:]
            if result.stderr:
                failure_output += "\n[stderr]\n" + result.stderr[-4000:]
            go_result["failure_output"] = failure_output
            REPORTS.mkdir(parents=True, exist_ok=True)
            if raw:
                try:
                    log_path = ROOT / go_log
                    log_path.parent.mkdir(parents=True, exist_ok=True)
                    log_path.write_text(raw, encoding="utf-8")
                except OSError:
                    pass
            failure_path = REPORTS / f"{label}-go-failure.log"
            failure_path.write_text(failure_output, encoding="utf-8")
            go_result["failure_log"] = str(failure_path.relative_to(ROOT))
            print(result.stdout[-8000:], file=sys.stderr)
            return finish(result.returncode, "go")
        if go_result["skipped"] and not args.allow_skips:
            state.forget(step_key(step))
            print(
                f"[test-profile] FAIL: {go_result['skipped']} skipped Go test(s): "
                + ", ".join(go_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "go")

    for step in steps:
        result = execute(step)
        report["commands"].append(
            {
                "argv": step.argv,
                "name": step.name,
                "exit": result.returncode,
                "duration_s": result.duration_s,
                "timed_out": result.timed_out,
                "stalled": result.stalled,
            }
        )
        if result.returncode != 0:
            if result.stalled:
                print(
                    f"[test-profile] {step.name} produced no output for "
                    f"{os.environ.get('FLASHCLI_TEST_STALL_S', '?')}s; the process tree was killed. "
                    "Inspect the last output above; raise FLASHCLI_TEST_STALL_S only for a known slow step.",
                    file=sys.stderr,
                )
            elif result.timed_out:
                print(
                    f"[test-profile] {step.name} exceeded {step.timeout_s:.0f}s; "
                    "the process tree was killed. Check the mirror/network/tool it was waiting on.",
                    file=sys.stderr,
                )
            return finish(result.returncode, step.name)

    if gate_profile and not args.allow_skips:
        marker = DIST / "e2e-pass.json"
        marker.parent.mkdir(parents=True, exist_ok=True)
        clean_worktree = bool(source and source.clean)
        existing: dict = {}
        if marker.is_file():
            try:
                loaded = json.loads(marker.read_text(encoding="utf-8"))
                if (
                    isinstance(loaded, dict)
                    and loaded.get("git_tree") == git_tree_value
                    and loaded.get("tree") == (tree or "")
                    and loaded.get("clean") is clean_worktree
                    and (loaded.get("environment") or {}).get("digest")
                    == (report.get("environment") or {}).get("digest")
                ):
                    existing = loaded
            except (OSError, json.JSONDecodeError):
                existing = {}
        platforms = dict(existing.get("platforms") or {})
        pytest_skipped = (report.get("pytest") or {}).get("skipped", 0)
        go_skipped = (report.get("go") or {}).get("skipped", 0)
        platform_entry = {
            "ok": True,
            "strict": True,
            "skipped": pytest_skipped + go_skipped,
            "gpu_required": gpu_required,
            "gpu_waived": waived_gpu,
            "waivers": waivers,
            "cleanup": report.get("cleanup", {"status": "not-required"}),
            "elevation": report["elevation"],
            "environment": report.get("environment"),
            "profile": ",".join(args.profiles),
            "modules": sorted(set(args.module)),
            "wsl": wsl_run,
            "tree": tree or "",
            "git_tree": git_tree_value,
            "clean": clean_worktree,
            "steps_executed": sum(
                1 for item in report["steps"] if item.get("status") == "passed"
            ),
            "steps_resumed": sum(
                1 for item in report["steps"] if item.get("status") == "resumed"
            ),
            "report": f"{label}.json",
            "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        platforms[current] = platform_entry
        total_skipped = sum(int(item.get("skipped", 0)) for item in platforms.values())
        marker.write_text(
            json.dumps(
                {
                    "commit": report["commit"],
                    "tree": tree or "",
                    "git_tree": git_tree_value,
                    "clean": clean_worktree,
                    "modules": sorted(set(args.module)),
                    "heavy": True,
                    "network": True,
                    "strict": True,
                    "skipped": total_skipped,
                    "profile": "release",
                    "environment": report.get("environment"),
                    "platforms": platforms,
                    "gpu_required": any(
                        bool(item.get("gpu_required")) for item in platforms.values()
                    ),
                    "gpu_waived": any(
                        bool(item.get("gpu_waived")) for item in platforms.values()
                    ),
                    "steps_executed": sum(
                        1 for item in report["steps"] if item.get("status") == "passed"
                    ),
                    "steps_resumed": sum(
                        1 for item in report["steps"] if item.get("status") == "resumed"
                    ),
                    "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                },
                ensure_ascii=False,
            )
            + "\n",
            encoding="utf-8",
        )
        try:
            shown_marker = marker.relative_to(ROOT)
        except ValueError:
            shown_marker = marker
        print(f"[test-profile] wrote {shown_marker}")
    return finish(0)


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except ProfileError as exc:
        print(f"[test-profile] ERROR: {exc}", file=sys.stderr)
        raise SystemExit(2)
