#!/usr/bin/env python3
"""Windows WSL adapter used by the profile runner."""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

from test_errors import ProfileError
from test_process import StepResult, run_process

ROOT = Path(__file__).resolve().parents[1]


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

    Toolchains in /usr/local are kept, and a template user's Rust toolchain is
    moved to /root before homes are removed. All private user/runtime state
    (including ~/.flashcli and registry credentials) is removed. Failure here
    invalidates the disposable clone and must stop the run.
    """
    script = (
        "set -eu; "
        "for home in /home/*; do "
        "if [ -x \"$home/.cargo/bin/cargo\" ] && [ -d \"$home/.rustup\" ]; then "
        "rm -rf /root/.cargo /root/.rustup; "
        "mv \"$home/.cargo\" /root/.cargo; "
        "mv \"$home/.rustup\" /root/.rustup; "
        "break; fi; done; "
        "rm -f /root/.cargo/credentials /root/.cargo/credentials.toml; "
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
    """Enable systemd in the imported cloud image without restarting a ready distro."""
    probe = run_process(
        [
            exe,
            "-d",
            distro,
            "-u",
            "root",
            "-e",
            "sh",
            "-c",
            "grep -q '^systemd=true' /etc/wsl.conf 2>/dev/null "
            "&& printf configured || printf missing",
        ],
        dict(os.environ),
        timeout=60,
        stream=False,
    )
    if probe.returncode != 0:
        raise ProfileError(
            f"cannot inspect wsl.conf in test WSL distro {distro!r} "
            f"(exit {probe.returncode})"
        )
    if probe.stdout.strip() == "configured":
        return
    script = "printf '[boot]\\nsystemd=true\\n' >> /etc/wsl.conf"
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
def require_prepared_wsl(kind: str) -> str:
    """Return the persistent dedicated test distro created by test_env_prepare.py."""
    if kind not in {"gate", "package"}:
        raise ProfileError(f"unknown WSL environment kind: {kind!r}")
    if kind == "package":
        distro = (
            os.environ.get("FLASHCLI_LINUX_PACKAGE_WSL_DISTRO", "").strip()
            or os.environ.get("FLASHCLI_TEST_WSL_PACKAGE_DISTRO", "").strip()
            or PACKAGE_TEST_WSL_DISTRO
        )
        expected = "22.04"
    else:
        distro = (
            os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
            or os.environ.get("FLASHCLI_TEST_WSL_DISTRO", "").strip()
            or TEST_WSL_DISTRO
        )
        expected = "24.04"
    exe = _wsl_exe()
    if distro not in _wsl_distro_names(exe):
        raise ProfileError(
            f"prepared WSL test environment {distro!r} does not exist; "
            "run python scripts/test_env_prepare.py <profile> --with-wsl first"
        )
    _reject_daily_or_host_distro(distro, "run tests")
    version = _wsl_distro_version(distro)
    if version != expected:
        raise ProfileError(
            f"prepared WSL environment {distro!r} reports Ubuntu {version or 'unknown'}, "
            f"expected {expected}; recreate it through test_env_prepare.py"
        )
    return distro


def cleanup_prepared_wsl(kind: str) -> bool:
    """Explicitly remove one persistent test WSL environment."""
    if kind not in {"gate", "package"}:
        raise ProfileError(f"unknown WSL environment kind: {kind!r}")
    if kind == "package":
        distro = (
            os.environ.get("FLASHCLI_LINUX_PACKAGE_WSL_DISTRO", "").strip()
            or os.environ.get("FLASHCLI_TEST_WSL_PACKAGE_DISTRO", "").strip()
            or PACKAGE_TEST_WSL_DISTRO
        )
    else:
        distro = (
            os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
            or os.environ.get("FLASHCLI_TEST_WSL_DISTRO", "").strip()
            or TEST_WSL_DISTRO
        )
    if distro == HOST_RUNTIME_WSL_DISTRO or distro in DAILY_WSL_DISTROS:
        raise ProfileError(
            f"refusing to clean non-test WSL environment {distro!r}; "
            "only dedicated flashserver test environments may be removed"
        )
    exe = _wsl_exe()
    if distro not in _wsl_distro_names(exe):
        target = _test_wsl_root() / distro
        if target.exists():
            shutil.rmtree(target, ignore_errors=True)
        return True
    run_process([exe, "--terminate", distro], dict(os.environ), timeout=120, stream=True)
    removed = run_process(
        [exe, "--unregister", distro], dict(os.environ), timeout=600, stream=True
    )
    target = _test_wsl_root() / distro
    if target.exists():
        shutil.rmtree(target, ignore_errors=True)
    return removed.returncode == 0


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


def _wsl_base_for_distro(distro: str) -> list[str]:
    cmd = [_wsl_exe(), "-d", distro]
    user = os.environ.get("FLASHCLI_WSL_USER", "root").strip()
    if user:
        cmd.extend(["-u", user])
    return cmd


def _wsl_path_for_distro(distro: str) -> str:
    proc = subprocess.run(
        [*_wsl_base_for_distro(distro), "-e", "wslpath", "-a", str(ROOT)],
        capture_output=True,
        text=True,
        timeout=60,
    )
    if proc.returncode != 0 or not proc.stdout.strip():
        raise ProfileError(
            "cannot translate the repository path for WSL: "
            + (proc.stderr.strip() or "wslpath failed")
        )
    return proc.stdout.strip().splitlines()[-1]


def _portable_worktree_gitdir() -> None:
    """Make a linked worktree's .git pointer readable by Windows and Linux Git."""
    git_file = ROOT / ".git"
    if not git_file.is_file():
        return
    text = git_file.read_text(encoding="utf-8").strip()
    prefix = "gitdir:"
    if not text.lower().startswith(prefix):
        return
    raw = text[len(prefix) :].strip()
    target = Path(raw)
    if not target.is_absolute():
        return
    try:
        relative = os.path.relpath(target, ROOT)
    except ValueError as exc:
        raise ProfileError(
            f"linked worktree gitdir {target} is on a different Windows drive from {ROOT}"
        ) from exc
    git_file.write_text(
        f"gitdir: {Path(relative).as_posix()}\n", encoding="utf-8", newline="\n"
    )


def _ensure_wsl_git_access(distro: str, root: str) -> None:
    base = _wsl_base_for_distro(distro)
    configured = subprocess.run(
        [*base, "-e", "git", "config", "--global", "--get-all", "safe.directory"],
        capture_output=True,
        text=True,
        timeout=60,
    )
    trusted = set(configured.stdout.splitlines()) if configured.returncode == 0 else set()
    if root not in trusted:
        result = run_process(
            [
                *base,
                "-e",
                "git",
                "config",
                "--global",
                "--add",
                "safe.directory",
                root,
            ],
            dict(os.environ),
            timeout=60,
            stream=True,
        )
        if result.returncode != 0:
            raise ProfileError(
                f"cannot trust the dedicated WSL checkout {root}: {result.stderr.strip()}"
            )
    checked = subprocess.run(
        [*base, "-e", "git", "-C", root, "rev-parse", "--show-toplevel"],
        capture_output=True,
        text=True,
        timeout=60,
    )
    if checked.returncode != 0:
        raise ProfileError(
            "Git cannot read the WSL checkout: "
            + (checked.stderr.strip() or "git rev-parse failed")
        )
    if checked.stdout.strip().rstrip("/") != root.rstrip("/"):
        raise ProfileError(
            f"WSL Git resolved {checked.stdout.strip()!r}, expected {root!r}"
        )


def _bind_wsl_repository_package(distro: str, root: str) -> None:
    expected = f"{root.rstrip('/')}/flashcli-bundle/src"
    probe = subprocess.run(
        [
            *_wsl_base_for_distro(distro),
            "-e",
            "python3",
            "-c",
            "import flashcli_bundle; print(flashcli_bundle.__file__)",
        ],
        capture_output=True,
        text=True,
        timeout=60,
    )
    actual = probe.stdout.strip().splitlines()[-1] if probe.stdout.strip() else ""
    if probe.returncode == 0 and actual.startswith(expected + "/"):
        return
    print(
        "[wsl] rebinding flashcli-bundle editable source to the current checkout",
        flush=True,
    )
    result = run_process(
        [
            *_wsl_base_for_distro(distro),
            "-e",
            "env",
            "PIP_BREAK_SYSTEM_PACKAGES=1",
            "python3",
            "-m",
            "pip",
            "install",
            "--no-deps",
            "--no-build-isolation",
            "--editable",
            f"{root.rstrip('/')}/flashcli-bundle",
        ],
        dict(os.environ),
        timeout=300,
        stream=True,
    )
    if result.returncode != 0:
        raise ProfileError(
            "cannot bind flashcli-bundle to the current WSL checkout: "
            + (result.stderr.strip() or f"pip exited {result.returncode}")
        )


def prepare_wsl_workspace(distro: str) -> None:
    """Bind reusable WSL tool state to the current Git checkout without cloning it."""
    _portable_worktree_gitdir()
    root = _wsl_path_for_distro(distro)
    _bind_wsl_repository_package(distro, root)
    _ensure_wsl_git_access(distro, root)


def repair_wsl_test_extras(distro: str) -> None:
    """Install repository Python test extras into an otherwise usable WSL base."""
    root = _wsl_path_for_distro(distro)
    print("[wsl] incrementally installing repository Python test extras", flush=True)
    result = run_process(
        [
            *_wsl_base_for_distro(distro),
            "-e",
            "env",
            "PIP_BREAK_SYSTEM_PACKAGES=1",
            "python3",
            "-m",
            "pip",
            "install",
            "--upgrade",
            "--disable-pip-version-check",
            "--no-build-isolation",
            "--editable",
            f"{root.rstrip('/')}/flashcli-bundle[infer,test]",
        ],
        dict(os.environ),
        timeout=900,
        stream=True,
    )
    if result.returncode != 0:
        raise ProfileError(
            "cannot install repository Python test extras in WSL: "
            + (result.stderr.strip() or f"pip exited {result.returncode}")
        )
