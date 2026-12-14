#!/usr/bin/env python3
"""Profile-based test runner.

Profiles select (tier, module) paths and an environment contract. The runner
preflights required capabilities, runs pytest/go/cargo/commands, and fails when
a selected test is skipped. The `release` profile is one profile with
`--target gate|linux|linux-arm64|windows` and `--gpu`. Without `--target` it
runs every target applicable to the current host: Linux runs gate + linux +
linux-arm64; Windows runs the Linux targets inside WSL, then the native windows
package. `--target` narrows the run to exactly the named targets. On Windows the
Linux targets use a dedicated `flashserver_test_ubuntu24` WSL distro (cloned
once from the prepared Ubuntu-24.04 template or, with
`FLASHCLI_TEST_WSL_SOURCE=rootfs`, a clean rootfs) stored under `D:/WSL`; the
host runtime distro `flashserver_ubuntu` is refused.

Release runs are step-based and resumable: each successful step is recorded in
`dist/test-state/` with the commit/tree, command, environment, and outputs it
produced. A rerun on the same tree skips a step only when that fingerprint still
matches and its outputs exist. `--fresh` executes every step again (useful after
changing a global toolchain/cache); `--resume` enables the same behavior for
non-release profiles. Every step has a bounded timeout and emits a heartbeat, so
a stalled mirror or build is visible instead of hanging silently.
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
TESTS = ROOT / "tests"
PROFILES_PATH = TESTS / "profiles.json"
DIST = ROOT / "dist"
REPORTS = DIST / "test-reports"
TIMINGS = REPORTS / "timings.jsonl"
STATE_DIR = DIST / "test-state"
TIMING_HISTORY = 20
STATE_VERSION = 1
HOST_RUNTIME_WSL_DISTRO = "flashserver_ubuntu"
TEST_WSL_DISTRO = "flashserver_test_ubuntu24"
UBUNTU_ROOTFS_NAME = "noble-server-cloudimg-amd64-root.tar.xz"
UBUNTU_ROOTFS_BASES = (
    "https://mirrors.tuna.tsinghua.edu.cn/ubuntu-cloud-images/noble/current",
    "https://mirrors.ustc.edu.cn/ubuntu-cloud-images/noble/current",
    "https://cloud-images.ubuntu.com/noble/current",
)
# Values forwarded from the Windows runner into the WSL child. Path-valued
# variables must already be WSL paths; Windows paths are not forwarded.
WSL_FORWARD_ENV = (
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
    "FLASHCLI_TEST_PY312",
    "FLASHRT_INCLUDE_DIRS",
)
WSL_PATH_ENV = {"FLASHCLI_ACCEPTANCE_HOME", "FLASHCLI_TEST_PY312", "FLASHRT_INCLUDE_DIRS"}

sys.path.insert(0, str(TESTS))
from support.capabilities import (  # noqa: E402
    SLOW_PROBE_S,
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


def profiles_need_wsl(profiles: list[dict]) -> bool:
    """A profile needs the Linux test distro when it declares `linux`."""
    return any("linux" in profile.get("requires", []) for profile in profiles)


def resolve_profiles(
    names: list[str], data: dict, targets: list[str], gpu: bool
) -> tuple[list[dict], list[str]]:
    profiles = data["profiles"]
    resolved: list[dict] = []
    selected_targets: list[str] = []
    list_keys = {
        "include",
        "modules",
        "requires",
        "commands",
        "steps",
        "go_packages",
        "go_tags",
        "optional",
    }

    def merge(base: dict, child: dict) -> dict:
        out = dict(base)
        for key, value in child.items():
            if key in list_keys:
                out[key] = list(out.get(key, [])) + list(value)
            else:
                out[key] = value
        return out

    def one(name: str, seen: set[str]) -> dict:
        if name in seen:
            raise ProfileError(f"profile extends cycle: {name}")
        if name not in profiles:
            raise ProfileError(f"unknown profile: {name}")
        raw = profiles[name]
        if "extends" in raw:
            base = one(raw["extends"], seen | {name})
            merged = merge(base, raw)
            merged.pop("extends", None)
            return merged
        return dict(raw)

    def target_profile(name: str, raw: dict) -> dict:
        nonlocal selected_targets
        if targets:
            unknown = [t for t in targets if t not in raw["targets"]]
            if unknown:
                raise ProfileError(
                    f"unknown release target(s): {', '.join(unknown)}; "
                    f"choose from {', '.join(raw['targets'])}"
                )
            chosen = list(targets)
        else:
            current = platform.system().lower()
            arch = host_arch()
            chosen = [
                target
                for target, block in raw["targets"].items()
                if (not block.get("platform") or block["platform"] == current)
                and (not block.get("host_arch") or block["host_arch"] == arch)
            ]
            if not chosen:
                raise ProfileError(
                    f"the release profile has no target for host {current!r}; "
                    f"targets: {', '.join(raw['targets'])}"
                )
        if gpu and "gate" not in chosen:
            raise ProfileError("--gpu requires the release `gate` target")
        merged: dict = {"budget_s": 0}
        for target in chosen:
            block = raw["targets"][target]
            merged = merge(merged, block)
        merged["budget_s"] = sum(
            int(raw["targets"][target].get("budget_s", 0)) for target in chosen
        )
        merged["targets"] = chosen
        platforms = {
            raw["targets"][target].get("platform")
            for target in chosen
            if raw["targets"][target].get("platform")
        }
        if len(platforms) > 1:
            raise ProfileError(
                "cannot mix release targets for different platforms: "
                + ", ".join(sorted(platforms))
            )
        arches = {
            raw["targets"][target].get("host_arch")
            for target in chosen
            if raw["targets"][target].get("host_arch")
        }
        if len(arches) > 1:
            raise ProfileError(
                "cannot mix release targets for different host architectures: "
                + ", ".join(sorted(arches))
            )
        if gpu:
            merged["requires"] = list(
                dict.fromkeys([*merged.get("requires", []), "gpu", "native_host_abi"])
            )
            merged["gpu_required"] = True
        selected_targets = chosen
        return merged

    for name in names:
        raw = profiles[name]
        if "targets" in raw:
            resolved.append(target_profile(name, raw))
        else:
            if targets:
                raise ProfileError("--target is only valid for the release profile")
            if gpu:
                raise ProfileError("--gpu is only valid for the release gate")
            resolved.append(one(name, set()))
    return resolved, selected_targets


def release_target_plan(
    data: dict, requested: list[str], gpu: bool, host: str
) -> tuple[list[str], list[str], list[str]]:
    """Split release targets for a Windows host.

    On Windows the Linux targets must run inside WSL; the windows target runs
    natively. Linux hosts use the normal single-host resolution path.
    """
    raw = data["profiles"]["release"]["targets"]
    if requested:
        chosen = list(requested)
        unknown = [t for t in chosen if t not in raw]
        if unknown:
            raise ProfileError(
                f"unknown release target(s): {', '.join(unknown)}; "
                f"choose from {', '.join(raw)}"
            )
    elif host == "windows":
        # A Windows release host is expected to have WSL: run the complete
        # Linux gate/package set there, then the native Windows package.
        arch = host_arch()
        chosen = [
            target
            for target, block in raw.items()
            if not block.get("host_arch") or block["host_arch"] == arch
        ]
    else:
        chosen = [
            target
            for target, block in raw.items()
            if not block.get("platform") or block["platform"] == host
        ]
    if gpu and "gate" not in chosen:
        raise ProfileError("--gpu requires the release `gate` target")
    linux_targets = [t for t in chosen if raw[t].get("platform") == "linux"]
    windows_targets = [t for t in chosen if raw[t].get("platform") == "windows"]
    other = [t for t in chosen if not raw[t].get("platform")]
    if other:
        raise ProfileError(
            "release target(s) without a platform cannot be split on Windows: "
            + ", ".join(other)
        )
    return chosen, linux_targets, windows_targets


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


def step_entries_to_steps(entries: list, default_timeout: float) -> list[Step]:
    """Accept both the legacy `commands` list and named `steps` objects."""
    steps: list[Step] = []
    for index, entry in enumerate(entries, start=1):
        if isinstance(entry, dict):
            run = entry.get("run")
            if not isinstance(run, list) or not run:
                raise ProfileError(f"step #{index} has no `run` list")
            name = str(entry.get("name") or command_phase(run))
            timeout = entry.get("timeout_s", default_timeout)
            expected = entry.get("expected_s")
            outputs = [str(item) for item in entry.get("outputs", [])]
        elif isinstance(entry, (list, tuple)):
            run = list(entry)
            name = command_phase(run)
            timeout = default_timeout
            expected = None
            outputs = []
        else:  # pragma: no cover - guarded by the profiles meta-test
            raise ProfileError(f"step #{index} must be a list or object, got {type(entry).__name__}")
        steps.append(
            Step(
                name=name,
                argv=_resolve_argv([str(item) for item in run]),
                timeout_s=float(timeout) if timeout else None,
                expected_s=float(expected) if expected else None,
                outputs=outputs,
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


def _preferred_wsl_distro(exe: str) -> str:
    """Pick the release distro, preferring Ubuntu 24.04 when available."""
    names = _wsl_distro_names(exe)
    for preferred in ("Ubuntu-24.04", "Ubuntu-22.04"):
        if preferred in names:
            return preferred
    return ""


def _release_wsl_distro(exe: str | None = None) -> str:
    """The distro release tests will use, without starting it."""
    exe = exe or _wsl_exe()
    explicit = os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
    if explicit:
        return explicit
    preferred = _preferred_wsl_distro(exe)
    if preferred:
        return preferred
    # If only the host runtime distro is installed, WSL may default to it.
    # Name it explicitly so the release guard can reject it.
    if HOST_RUNTIME_WSL_DISTRO in _wsl_distro_names(exe):
        return HOST_RUNTIME_WSL_DISTRO
    return ""


def require_disposable_wsl() -> str:
    """Refuse to run release tests inside the host's flashserver_ubuntu runtime.

    Release Linux targets install packages and start/stop systemd units; doing
    that in the distro owned by the host-installed flashcli-desktop can disrupt
    the user's runtime. Use a separate distro (for example Ubuntu-24.04) or set
    FLASHCLI_ALLOW_HOST_WSL=1 when that impact is intentional.
    """
    distro = _release_wsl_distro()
    if distro == HOST_RUNTIME_WSL_DISTRO and os.environ.get("FLASHCLI_ALLOW_HOST_WSL") != "1":
        raise ProfileError(
            f"refusing to run release tests in the host runtime distro "
            f"{HOST_RUNTIME_WSL_DISTRO!r}: packaging install-smoke installs/starts "
            "flashserver there and can disrupt the host flashcli-desktop. Set "
            "FLASHCLI_WSL_DISTRO to a disposable distro (for example Ubuntu-24.04) "
            "or FLASHCLI_ALLOW_HOST_WSL=1 if you accept the impact."
        )
    return distro


def release_commit_on_origin_dev(root: Path = ROOT) -> tuple[bool, str]:
    """Check that HEAD is reachable from origin/dev after fetching it.

    A release is only valid for a commit that is already merged into ``dev``:
    ``dev`` is PR-only, so a local or unpushed commit has no reviewed history
    and cannot be the released tip. The caller turns a False result into a hard
    profile error; tests call this directly with a temporary repository.
    """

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


def test_wsl_rootfs() -> Path:
    """A clean Ubuntu 24.04 rootfs (never a clone of the user's distro)."""
    override = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS", "").strip()
    if override:
        path = Path(override)
        if not path.is_file():
            raise ProfileError(f"FLASHCLI_TEST_WSL_ROOTFS does not exist: {path}")
        return path
    cache = _test_wsl_root() / "rootfs" / UBUNTU_ROOTFS_NAME
    if cache.is_file() and cache.stat().st_size > 50 * 1024 * 1024:
        print(f"[wsl] using cached Ubuntu rootfs: {cache}", flush=True)
        return cache
    cache.parent.mkdir(parents=True, exist_ok=True)
    explicit = os.environ.get("FLASHCLI_TEST_WSL_ROOTFS_URL", "").strip()
    urls = [explicit] if explicit else [
        base.rstrip("/") + "/" + UBUNTU_ROOTFS_NAME for base in UBUNTU_ROOTFS_BASES
    ]
    tmp = cache.with_suffix(cache.suffix + ".part")
    last_error = ""
    for url in urls:
        try:
            _download_rootfs(url, tmp)
            os.replace(tmp, cache)
            return cache
        except Exception as exc:  # noqa: BLE001 - retry the next mirror
            last_error = str(exc)
            print(f"[wsl] rootfs download failed ({url}): {exc}", flush=True)
            try:
                tmp.unlink()
            except OSError:
                pass
    raise ProfileError(
        "cannot obtain an Ubuntu 24.04 rootfs for the test WSL distro: "
        + (last_error or "no mirror responded")
        + "; set FLASHCLI_TEST_WSL_ROOTFS to a local rootfs tar, or "
        "FLASHCLI_TEST_WSL_ROOTFS_URL to a reachable mirror"
    )


def _sanitize_cloned_distro(exe: str, distro: str) -> None:
    """Drop user home/secrets copied from the prepared template.

    Toolchains in /usr/local and /root/.cargo remain; only per-user data and
    caches are removed. This is best-effort: a stale file must not fail a run.
    """
    script = (
        "find /home -mindepth 1 -maxdepth 1 -exec rm -rf {} + 2>/dev/null || true; "
        "dpkg -r flashserver flashcli-desktop >/dev/null 2>&1 || true; "
        "rm -rf /root/.ssh /root/.gnupg /root/.aws /root/.netrc "
        "/root/.cache /root/.npm /root/.bash_history "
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
        [exe, "-d", distro, "-u", "root", "--", "sh", "-c", script],
        dict(os.environ),
        timeout=180,
        stream=True,
    )
    if result.returncode != 0:
        print(
            f"[i] could not fully sanitize cloned test distro {distro!r}; "
            "use FLASHCLI_TEST_WSL_SOURCE=rootfs for a clean image",
            flush=True,
        )


def _configure_test_distro(exe: str, distro: str) -> None:
    """Enable systemd in the imported cloud image (idempotent)."""
    script = (
        "grep -q '^systemd=true' /etc/wsl.conf 2>/dev/null || "
        "printf '[boot]\\nsystemd=true\\n' >> /etc/wsl.conf"
    )
    result = run_process(
        [exe, "-d", distro, "-u", "root", "--", "sh", "-c", script],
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
    if image.is_file() and image.stat().st_size > 100 * 1024 * 1024:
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
    return image


def ensure_test_wsl() -> str:
    """Return a disposable WSL distro for release Linux targets.

    On Windows this creates (once) a dedicated import named
    ``flashserver_test_ubuntu24`` from a clean Ubuntu 24.04 cloud rootfs. It
    never clones the user's Ubuntu distro and never reuses the host runtime
    distro ``flashserver_ubuntu``. Explicit ``FLASHCLI_WSL_DISTRO`` wins, but it
    must already exist. ``FLASHCLI_TEST_WSL_CREATE=0`` disables auto-creation.
    """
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
        return explicit

    distro = os.environ.get("FLASHCLI_TEST_WSL_DISTRO", TEST_WSL_DISTRO).strip()
    if not distro:
        distro = TEST_WSL_DISTRO
    if distro == HOST_RUNTIME_WSL_DISTRO:
        raise ProfileError(
            f"FLASHCLI_TEST_WSL_DISTRO must not be the host runtime distro "
            f"{HOST_RUNTIME_WSL_DISTRO!r}"
        )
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
    candidates = [template] if template else ["Ubuntu-24.04", "Ubuntu-22.04"]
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
            "(Ubuntu-24.04 or FLASHCLI_TEST_WSL_TEMPLATE)"
        )
    else:
        if source == "auto":
            print(
                "[wsl] no prepared Ubuntu template found; importing a clean Ubuntu "
                "rootfs. Install the Go/Rust/Python test toolchain in this distro "
                "before running the gate, or install Ubuntu-24.04 and recreate it.",
                flush=True,
            )
        image = test_wsl_rootfs()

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
        raise ProfileError(
            f"wsl --import {distro!r} failed (exit {result.returncode}); "
            "check that WSL2 is enabled and the disk has enough free space"
        )
    if created_image:
        _sanitize_cloned_distro(exe, distro)
    _configure_test_distro(exe, distro)
    if created_image and os.environ.get("FLASHCLI_TEST_WSL_KEEP_IMAGE") != "1":
        try:
            created_image.unlink()
        except OSError:
            pass
    print(f"[wsl] dedicated test distro ready: {distro}", flush=True)
    return distro


def _wsl_base() -> list[str]:
    exe = _wsl_exe()
    cmd = [exe]
    distro = _release_wsl_distro(exe)
    if distro:
        cmd.extend(["-d", distro])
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


def run_release_in_wsl(args, targets: list[str], check_only: bool = False) -> int:
    return run_profiles_in_wsl(args, ["release"], targets, check_only)


def run_profiles_in_wsl(
    args,
    profiles: list[str],
    targets: list[str] | None = None,
    check_only: bool = False,
) -> int:
    require_disposable_wsl()
    root = _wsl_path()
    profile_args = " ".join(shlex.quote(name) for name in profiles)
    child = (
        f"cd {shlex.quote(root)} && "
        "export PATH=/usr/local/go/bin:$HOME/.cargo/bin:/usr/lib/wsl/lib:$PATH"
    )
    for key in WSL_FORWARD_ENV:
        value = os.environ.get(key, "")
        if not value:
            continue
        if key in WSL_PATH_ENV and not value.startswith("/"):
            continue
        child += f" && export {key}={shlex.quote(value)}"
    child += f" && python3 scripts/test.py {profile_args}"
    if targets:
        child += " --target " + shlex.quote(",".join(targets))
    if check_only:
        child += " --check-env"
    if args.gpu:
        child += " --gpu"
    if args.no_build:
        child += " --no-build"
    if args.allow_skips:
        child += " --allow-skips"
    if args.fresh:
        child += " --fresh"
    if args.resume:
        child += " --resume"
    for module in args.module:
        child += " --module " + shlex.quote(module)
    cmd = [*_wsl_base(), "-e", "bash", "-lc", child]
    label = "preflight" if check_only else "run"
    target_text = f" targets={','.join(targets)}" if targets else ""
    print(
        f"[wsl] delegating {label} {','.join(profiles)}{target_text} to "
        f"{_release_wsl_distro() or 'the WSL default distro'}",
        flush=True,
    )
    result = run_process(cmd, dict(os.environ), cwd=ROOT, stream=True)
    return result.returncode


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
    print("+ " + " ".join(str(x) for x in argv), flush=True)
    started = time.monotonic()
    kwargs: dict = {
        "cwd": str(cwd or ROOT),
        "env": env,
        "start_new_session": os.name != "nt",
    }
    log = None
    try:
        if stream:
            proc = subprocess.Popen(argv, **kwargs)
        else:
            log = tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace")
            proc = subprocess.Popen(argv, stdout=log, stderr=subprocess.STDOUT, **kwargs)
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
    """Commit + working-tree state.

    A release step is reusable only for the exact code state that produced it;
    a dirty edit invalidates the fingerprint even when the commit is unchanged.
    """
    head = _git(root, "rev-parse", "HEAD")
    status = _git(root, "status", "--porcelain=v1", "--untracked-files=all")
    if head is None or status is None:
        return None
    dirty = hashlib.sha256(status.encode("utf-8")).hexdigest()[:16]
    return f"{head.strip()}:{dirty}"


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
        "platform": platform.platform(),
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


def can_resume(
    record: dict | None, fingerprint: str, step: Step, root: Path = ROOT
) -> bool:
    if not record or not record.get("ok"):
        return False
    if record.get("fingerprint") != fingerprint:
        return False
    return not _outputs_present(step, root)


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


def write_preflight_failure(
    label: str,
    targets: list[str],
    requires: list[str],
    checks: list[dict],
    message: str,
    profiles: list[str] | None = None,
) -> None:
    """Persist a failed preflight so the environment failure is auditable too."""
    report = {
        "profile": profiles or (["release"] if targets else [label]),
        "label": label,
        "targets": targets,
        "commit": subprocess.run(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD"],
            capture_output=True,
            text=True,
        ).stdout.strip(),
        "platform": platform.platform(),
        "requires": requires,
        "preflight": checks,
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


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="*", help="profile name(s), e.g. pr, gateway scheduler")
    parser.add_argument("--module", action="append", default=[], help="intersect with module globs")
    parser.add_argument(
        "--target",
        action="append",
        default=[],
        help="release target: gate, linux, linux-arm64, windows; default is every host-applicable target; repeat or comma-separate",
    )
    parser.add_argument(
        "--gpu",
        action="store_true",
        help="require the real GPU scheduler matrix for the release gate",
    )
    parser.add_argument("--no-build", action="store_true", help="reuse existing dist/go binaries")
    parser.add_argument("--allow-skips", action="store_true", help="do not fail on skipped tests")
    parser.add_argument("--list", action="store_true", help="print selected files and exit")
    parser.add_argument("--list-steps", action="store_true", help="print the executable step plan and exit")
    parser.add_argument("--check-env", action="store_true", help="probe required capabilities and exit")
    parser.add_argument(
        "--fresh",
        action="store_true",
        help="execute every step even when a successful result exists for this tree",
    )
    parser.add_argument(
        "--resume",
        action="store_true",
        help="reuse successful steps for other profiles (release resumes by default)",
    )
    parser.add_argument("--timings", action="store_true", help="print recent profile timings and exit")
    args = parser.parse_args()
    if args.module and "release" in args.profiles and not args.list:
        parser.error(
            "--module cannot be combined with the release profile; the release gate must run every selected test"
        )
    if args.allow_skips and set(args.profiles) & {"pr", "release", "heavy"}:
        parser.error(
            "--allow-skips is not allowed for pr/release/heavy; move the test to the profile that owns its environment"
        )

    if args.timings:
        return show_timing_history()
    if not args.profiles:
        parser.error("at least one profile is required (or use --timings)")

    raw_targets = list(
        dict.fromkeys(
            item.strip()
            for value in args.target
            for item in value.split(",")
            if item.strip()
        )
    )
    data = load_data()

    # The release profile is the publishing gate, not an edit loop: gate
    # evidence is only valid for a commit that is already merged into dev (dev
    # is PR-only). Refuse before any expensive preflight or package build.
    if "release" in args.profiles and not args.list and not args.list_steps:
        require_release_commit_on_dev()

    # Windows development profiles that need Linux tools run in the same
    # disposable test distro as release. UI Automation (`desktop`) and `bench`
    # stay native. `--list`/`--list-steps` never create a distro.
    if (
        platform.system().lower() == "windows"
        and args.profiles != ["release"]
        and not args.list
        and not args.list_steps
    ):
        preview, _ = resolve_profiles(args.profiles, data, raw_targets, args.gpu)
        if profiles_need_wsl(preview):
            if os.environ.get("FLASHCLI_TEST_WSL_DISABLE") == "1":
                print(
                    "[i] FLASHCLI_TEST_WSL_DISABLE=1: running this Linux profile "
                    "natively; it will normally fail the linux capability check",
                    flush=True,
                )
            else:
                distro = ensure_test_wsl()
                os.environ["FLASHCLI_WSL_DISTRO"] = distro
                return run_profiles_in_wsl(
                    args, args.profiles, None, check_only=args.check_env
                )

    # Windows release hosts run the Linux gate/packages inside WSL and the
    # Windows package natively. Preflight both sides before the expensive run.
    local_gpu = args.gpu
    local_preflight: list[dict] | None = None
    if (
        args.profiles == ["release"]
        and platform.system().lower() == "windows"
        and not args.list
        and not args.list_steps
    ):
        _, linux_targets, windows_targets = release_target_plan(
            data, raw_targets, args.gpu, "windows"
        )
        if windows_targets:
            # Fail before the expensive WSL run when the native Windows
            # prerequisites (for example an elevated shell) are missing.
            local_profiles, _ = resolve_profiles(["release"], data, windows_targets, False)
            local_requires = local_profiles[0].get("requires", [])
            local_preflight = evaluate_requirements(local_requires)
            local_missing = _print_preflight(local_preflight, args.check_env)
            if local_missing:
                message = "missing requirements: " + "; ".join(local_missing)
                write_preflight_failure(
                    "release-" + "-".join(windows_targets),
                    windows_targets,
                    local_requires,
                    local_preflight,
                    message,
                    ["release"],
                )
                raise ProfileError(message)
        if linux_targets:
            distro = ensure_test_wsl()
            os.environ["FLASHCLI_WSL_DISTRO"] = distro
            code = run_release_in_wsl(args, linux_targets, check_only=True)
            if code != 0:
                return code
            if args.check_env:
                return 0
            code = run_release_in_wsl(args, linux_targets)
            if code != 0:
                return code
        if args.check_env:
            return 0
        if not windows_targets:
            return 0
        raw_targets = windows_targets
        local_gpu = False

    profiles, release_targets = resolve_profiles(args.profiles, data, raw_targets, local_gpu)
    label = "-".join(args.profiles)
    if release_targets:
        if not raw_targets or release_targets == ["gate"]:
            label = "release"
        else:
            label = "release-" + "-".join(release_targets)
    if args.module:
        label += "-" + "-".join(args.module)

    requires: list[str] = []
    include: list[str] = []
    modules: list[str] = []
    entries: list = []
    optional_blocks: list[dict] = []
    go_packages: list[str] = []
    go_tags: list[str] = []
    go = False
    go_coverage = False
    gofmt = False
    build_bins = False
    want_platform = None
    for profile in profiles:
        requires.extend(profile.get("requires", []))
        include.extend(profile.get("include", []))
        modules.extend(profile.get("modules", []))
        entries.extend(profile.get("commands", []))
        entries.extend(profile.get("steps", []))
        optional_blocks.extend(profile.get("optional", []))
        go_packages.extend(profile.get("go_packages", []))
        go_tags.extend(profile.get("go_tags", []))
        go = go or bool(profile.get("go"))
        go_coverage = go_coverage or bool(profile.get("go_coverage"))
        gofmt = gofmt or bool(profile.get("gofmt"))
        build_bins = build_bins or bool(profile.get("build_dev_bins"))
        if profile.get("platform"):
            if want_platform and want_platform != profile["platform"]:
                raise ProfileError(
                    f"conflicting platforms: {want_platform} vs {profile['platform']}"
                )
            want_platform = profile["platform"]

    budgets = [p["budget_s"] for p in profiles if p.get("budget_s")]
    budget_s = min(budgets) if budgets else None
    default_timeout = max(300.0, float(budget_s or 1800) * 2)

    requires = list(dict.fromkeys(requires))

    current = platform.system().lower()
    if want_platform and want_platform != current and not (args.list or args.list_steps):
        raise ProfileError(f"profile requires {want_platform}, current host is {current}")

    if local_preflight is not None:
        checks = local_preflight
    elif args.list or args.list_steps:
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
            write_preflight_failure(label, release_targets, requires, checks, message, args.profiles)
            raise ProfileError(message)

    if args.check_env:
        for block in optional_blocks:
            want = list(block.get("requires", []))
            unmet = missing_requirements(want)
            if unmet:
                print(
                    f"[preflight] i      {block.get('description', 'optional block')}: "
                    + "; ".join(unmet),
                    flush=True,
                )
            else:
                print(
                    f"[preflight] ok     {block.get('description', 'optional block')}",
                    flush=True,
                )
        return 0

    if not (args.list or args.list_steps) and "dev_bins" in requires and (
        args.no_build or not build_bins
    ):
        stale = stale_dev_bins(ROOT)
        if stale:
            raise ProfileError(
                "--no-build/reused dev binaries are older than go/ sources ("
                + ", ".join(stale)
                + "); run scripts/build_dev_bins.sh (or release --target gate) and retry"
            )

    # Optional blocks add work only when their own capabilities are present. A
    # missing optional capability prints a hint and keeps the base profile
    # (for example, release without a GPU). Hard requirements still fail above.
    optional_ran: list[dict] = []
    optional_skipped: list[dict] = []
    optional_budgets: list[int] = []
    for block in optional_blocks:
        want = list(block.get("requires", []))
        unmet = missing_requirements(want)
        record = {"requires": want, "description": block.get("description", "")}
        if unmet:
            hint = block.get("hint") or ("optional requirements not met: " + "; ".join(unmet))
            print(f"[i] {hint}", flush=True)
            record["ran"] = False
            record["missing"] = unmet
            optional_skipped.append(record)
            continue
        entries.extend(block.get("steps", []))
        entries.extend(block.get("commands", []))
        include.extend(block.get("include", []))
        modules.extend(block.get("modules", []))
        go_packages.extend(block.get("go_packages", []))
        go_tags.extend(block.get("go_tags", []))
        if block.get("budget_s"):
            optional_budgets.append(int(block["budget_s"]))
        record["ran"] = True
        optional_ran.append(record)
    if optional_budgets:
        budget_s = sum([budget_s or 0, *optional_budgets])

    include = list(dict.fromkeys(include))
    modules = list(dict.fromkeys(modules))
    go_packages = list(dict.fromkeys(go_packages)) or ["./..."]
    go_tags = list(dict.fromkeys(go_tags))
    steps = step_entries_to_steps(entries, default_timeout)

    profile_module_paths: list[str] = []
    for name in modules:
        if name not in data["modules"]:
            raise ProfileError(f"unknown module: {name}")
        profile_module_paths.extend(data["modules"][name])
    selected = expand_patterns(include + profile_module_paths, data["modules"], args.module)
    selected = sorted(selected)

    dev_bins_step: Step | None = None
    if build_bins and not args.no_build:
        dev_bins_step = Step(
            name="dev-bins",
            argv=["bash", str(ROOT / "scripts" / "build_dev_bins.sh"), str(DIST / "go")],
            timeout_s=600,
            expected_s=120,
            outputs=[
                "dist/go/flashcli-linux-amd64",
                "dist/go/flashserver-linux-amd64",
            ],
        )

    if args.list:
        for path in selected:
            print(path.relative_to(TESTS))
        return 0
    if args.list_steps:
        plan: list[tuple[str, float | None, float | None, list[str]]] = []
        if dev_bins_step is not None:
            plan.append(
                (dev_bins_step.name, dev_bins_step.timeout_s, dev_bins_step.expected_s, dev_bins_step.outputs)
            )
        if gofmt:
            plan.append(("gofmt", 120, 30, []))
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

    if not selected and not steps and not go and dev_bins_step is None:
        raise ProfileError("profile selected no tests or commands")

    env = dict(os.environ)
    # WSL exposes the Windows NVIDIA driver here, not always on PATH. Keep the
    # capability probe and the scheduler/E2E children on the same PATH.
    if os.name != "nt":
        env["PATH"] = "/usr/lib/wsl/lib:" + env.get("PATH", "")
    env["FLASHCLI_TEST_PROFILE"] = ",".join(args.profiles)
    if release_targets:
        env["FLASHCLI_TEST_TARGET"] = ",".join(release_targets)
    env["FLASHCLI_TEST_STRICT"] = "0" if args.allow_skips else "1"
    env.setdefault("FLASHCLI_ACCEPTANCE_HOME", "/tmp/flashcli-acceptance")
    env.setdefault("PYTHONUNBUFFERED", "1")
    if "dev_bins" in requires or release_targets:
        # Keep the fingerprint stable across target selections: a package-only
        # run sees the same binary pointers as a full gate run. The files are
        # produced by the dev-bins/go-assets step before any test consumes them.
        env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-linux-amd64"))
        env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-linux-amd64"))

    release_gate = "gate" in release_targets
    report: dict = {
        "profile": args.profiles,
        "label": label,
        "targets": release_targets,
        "gpu_required": bool(args.gpu),
        "release_gate": release_gate,
        "modules": args.module,
        "commit": subprocess.run(
            ["git", "-C", str(ROOT), "rev-parse", "HEAD"],
            capture_output=True,
            text=True,
        ).stdout.strip(),
        "platform": platform.platform(),
        "requires": requires,
        "preflight": checks,
        "optional": {"ran": optional_ran, "skipped": optional_skipped},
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
        report["ok"] = code == 0
        report["duration_s"] = round(time.time() - started, 2)
        report["phases"] = phases
        report["steps_resumed"] = sum(
            1 for item in report["steps"] if item.get("status") == "resumed"
        )
        if failed_phase:
            report["failed_phase"] = failed_phase
        path = write_report(label, report)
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

    state_enabled = bool(release_targets) or args.resume
    use_resume = state_enabled and not args.fresh
    state = StepState(STATE_DIR / ("release.json" if release_targets else f"{label}.json"), state_enabled)
    tree = tree_fingerprint(ROOT) if state_enabled else None
    if state_enabled and tree is None:
        print(
            "[i] cannot read git HEAD/status; step resume is disabled for this run",
            flush=True,
        )
        state.enabled = False
        use_resume = False
    if state.enabled:
        state.load()

    def fingerprint(step: Step) -> str:
        return step_fingerprint(step, tree or "", env)

    def execute(step: Step) -> StepResult:
        result = run_step(step, env, state, fingerprint(step), use_resume, report)
        if not result.resumed:
            record_phase(step.name, result.duration_s)
        return result

    if dev_bins_step is not None:
        result = execute(dev_bins_step)
        if result.returncode != 0:
            return finish(result.returncode, "dev-bins")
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
        go_log = str((REPORTS / "go-test.jsonl").relative_to(ROOT))
        step = Step(
            name="go",
            argv=cmd,
            timeout_s=default_timeout,
            expected_s=float(budget_s or 0) or None,
            outputs=[go_log],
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

    if release_gate and not args.allow_skips:
        marker = DIST / "e2e-pass.json"
        marker.parent.mkdir(parents=True, exist_ok=True)
        pytest_skipped = (report.get("pytest") or {}).get("skipped", 0)
        go_skipped = (report.get("go") or {}).get("skipped", 0)
        marker.write_text(
            json.dumps(
                {
                    "commit": report["commit"],
                    "heavy": True,
                    "network": True,
                    "strict": True,
                    "skipped": pytest_skipped + go_skipped,
                    "profile": "release",
                    "targets": release_targets,
                    "gpu_required": bool(args.gpu),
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
        print(f"[test-profile] wrote {marker.relative_to(ROOT)}")
    return finish(0)


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except ProfileError as exc:
        print(f"[test-profile] ERROR: {exc}", file=sys.stderr)
        raise SystemExit(2)
