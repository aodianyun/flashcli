#!/usr/bin/env python3
"""Clean-environment Linux standalone CLI install smoke for install_smoke.

This uses the real binary and real wheel built from the current checkout and
serves them from a loopback release fixture. It runs as an unprivileged user
with an isolated HOME so PATH symlinks and managed shell blocks never touch
the test distro's real user state.
"""

from __future__ import annotations

import argparse
import contextlib
import hashlib
import http.server
import json
import os
import pwd
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from functools import partial
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _version() -> str:
    text = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    match = re.search(r'^version\s*=\s*"([^"]+)"', text, re.MULTILINE)
    if not match:
        raise RuntimeError("cannot read host version from pyproject.toml")
    return match.group(1)


class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *_args) -> None:
        return


@contextlib.contextmanager
def serve(directory: Path):
    handler = partial(Quiet, directory=str(directory))
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


def _chown_tree(path: Path, uid: int, gid: int) -> None:
    os.chown(path, uid, gid)
    for root, dirs, files in os.walk(path):
        os.chown(root, uid, gid)
        for name in dirs:
            os.chown(Path(root) / name, uid, gid)
        for name in files:
            os.chown(Path(root) / name, uid, gid)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--go-dist", default=str(ROOT / "dist" / "go"))
    parser.add_argument("--output", default=str(ROOT / "dist" / "cli-install-smoke-linux.json"))
    args = parser.parse_args()
    go_dist = Path(args.go_dist).resolve()
    output = Path(args.output).resolve()
    version = _version()
    binary_src = go_dist / "flashcli-linux-amd64"
    server_src = go_dist / "flashserver-linux-amd64"
    if not binary_src.is_file():
        raise RuntimeError(f"missing built CLI asset: {binary_src}")
    if not server_src.is_file():
        raise RuntimeError(f"missing built flashserver asset: {server_src}")

    work = Path(tempfile.mkdtemp(prefix="flashcli-cli-install-smoke-"))
    server = None
    record: dict[str, object] = {
        "ok": False,
        "platform": "linux",
        "version": version,
        "install_root": "",
        "wheel": "",
        "binary_sha256": _sha256(binary_src),
        "wheel_sha256": "",
        "checks": [],
        "cleanup_ok": False,
        "error": "",
    }
    uid = gid = None
    try:
        if os.geteuid() == 0:
            nobody = pwd.getpwnam("nobody")
            uid, gid = nobody.pw_uid, nobody.pw_gid
            _chown_tree(work, uid, gid)
        else:
            uid = gid = os.geteuid()
        os.chmod(work, 0o755)
        user_home = work / "userhome"
        release = work / "release" / f"v{version}"
        for directory in (user_home, release):
            directory.mkdir(parents=True, exist_ok=True)
            if uid is not None:
                os.chown(directory, uid, gid)
        (user_home / ".profile").write_text("# smoke profile\n", encoding="utf-8")
        if uid is not None:
            os.chown(user_home / ".profile", uid, gid)

        wheels = sorted(go_dist.glob("flashcli_bundle-*.whl"))
        if len(wheels) == 1:
            wheel = wheels[0]
        elif len(wheels) == 0:
            wheel_dest = work / "wheel-output"
            wheel_dest.mkdir(parents=True, exist_ok=True)
            build = subprocess.run(
                ["bash", "scripts/build_bundle_wheel.sh", str(wheel_dest)],
                cwd=ROOT,
                capture_output=True,
                text=True,
                timeout=300,
            )
            if build.returncode != 0:
                raise RuntimeError(f"wheel build failed:\n{build.stdout}\n{build.stderr}")
            wheels = sorted(wheel_dest.glob("flashcli_bundle-*.whl"))
            if len(wheels) != 1:
                raise RuntimeError(f"expected one bundle wheel, got {[p.name for p in wheels]}")
            wheel = wheels[0]
        else:
            raise RuntimeError(f"expected one final bundle wheel, got {[p.name for p in wheels]}")
        asset = release / "flashcli-linux-amd64"
        wheel_copy = release / wheel.name
        shutil.copy2(binary_src, asset)
        shutil.copy2(wheel, wheel_copy)
        record["wheel"] = wheel.name
        record["wheel_sha256"] = _sha256(wheel_copy)
        lines = [
            f"{_sha256(asset)}  {asset.name}",
            f"{_sha256(wheel_copy)}  {wheel_copy.name}",
        ]
        (release / "sha256sums.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")

        env = dict(os.environ)
        for key in (
            "FLASHCLI_HOME",
            "FLASHCLI_INSTALL_HOME",
            "FLASHCLI_GO_INSTALL_DIR",
            "FLASHCLI_INSTALL_REPO",
            "FLASHCLI_INSTALL_REF",
            "FLASHCLI_USE_MIRROR",
            "FLASHCLI_NO_MIRROR",
        ):
            env.pop(key, None)
        env.update(
            {
                "HOME": str(user_home),
                "USER": "nobody",
                "LOGNAME": "nobody",
                "FLASHCLI_SKIP_APT_OS_PACKAGES": "1",
                "NO_PROXY": "127.0.0.1,localhost",
                "no_proxy": "127.0.0.1,localhost",
            }
        )
        prefix = (
            [shutil.which("setpriv") or "setpriv", f"--reuid={uid}", f"--regid={gid}", "--clear-groups"]
            if os.geteuid() == 0
            else []
        )

        def run(argv: list[str], extra_env: dict[str, str] | None = None, timeout: int = 300):
            proc_env = dict(env)
            if extra_env:
                proc_env.update(extra_env)
            return subprocess.run(
                [*prefix, *argv],
                cwd=str(work),
                env=proc_env,
                capture_output=True,
                text=True,
                timeout=timeout,
            )

        root = user_home / ".flashcli"
        binary = root / "bin" / "flashcli"
        link = user_home / ".local" / "bin" / "flashcli"
        profile = user_home / ".profile"

        with serve(work / "release") as base:
            proc = run(
                ["sh", str(ROOT / "install.sh"), "--mirror", "--version", version],
                {"FLASHCLI_GO_RELEASE_BASE": base},
            )
            if proc.returncode != 0:
                raise RuntimeError(f"install.sh failed:\n{proc.stdout}\n{proc.stderr}")
            record["install_root"] = str(root)
            if not binary.is_file():
                raise RuntimeError("installed binary missing")
            if not (root / "bin" / wheel.name).is_file():
                raise RuntimeError("installed wheel missing")
            marker = json.loads((root / "bin" / ".flashcli-standalone.json").read_text(encoding="utf-8"))
            if marker.get("owner") != "standalone" or marker.get("version") != version:
                raise RuntimeError(f"unexpected marker: {marker}")
            if Path(marker.get("install_root", "")) != root or Path(marker.get("home_dir", "")) != root:
                raise RuntimeError(f"unexpected marker roots: {marker}")
            install_env = (root / "install.env").read_text(encoding="utf-8")
            if "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git" not in install_env:
                raise RuntimeError("install.env did not record the mirror repo")
            if f"FLASHCLI_INSTALL_REF=v{version}" not in install_env:
                raise RuntimeError("install.env did not pin the installed version")
            if "FLASHCLI_USE_MIRROR=1" not in (root / "mirror.env").read_text(encoding="utf-8"):
                raise RuntimeError("mirror.env missing mirror mode")
            if not link.is_symlink() or link.resolve() != binary.resolve():
                raise RuntimeError("standalone PATH symlink missing or not pointing at install")
            if "# >>> flashcli standalone PATH >>>" not in profile.read_text(encoding="utf-8"):
                raise RuntimeError("managed PATH block was not written")
            ver = run([str(link), "version"], timeout=60)
            if ver.returncode != 0 or ver.stdout.strip() != version:
                raise RuntimeError(f"installed CLI version mismatch: {ver.stdout!r} {ver.stderr!r}")
            record["checks"].append("install")
            record["checks"].append("version-through-path-link")

            keep = root / "models" / "keep.txt"
            keep.parent.mkdir(parents=True, exist_ok=True)
            keep.write_text("keep", encoding="utf-8")
            if uid is not None:
                _chown_tree(keep.parent, uid, gid)
            proc = run([str(link), "uninstall", "--yes"])
            if proc.returncode != 0:
                raise RuntimeError(f"flashcli uninstall failed:\n{proc.stdout}\n{proc.stderr}")
            if binary.exists() or (root / "bin").exists():
                raise RuntimeError("uninstall left the standalone program directory behind")
            if not keep.is_file() or not (root / "install.env").is_file():
                raise RuntimeError("uninstall did not preserve data")
            if link.is_symlink() or "# >>> flashcli standalone PATH >>>" in profile.read_text(encoding="utf-8"):
                raise RuntimeError("uninstall left PATH link or managed block behind")
            record["checks"].append("uninstall-keeps-data")

            proc = run(
                ["sh", str(ROOT / "install.sh"), "--mirror", "--version", version],
                {"FLASHCLI_GO_RELEASE_BASE": base},
            )
            if proc.returncode != 0:
                raise RuntimeError(f"reinstall failed:\n{proc.stdout}\n{proc.stderr}")
            if not binary.is_file() or not link.is_symlink():
                raise RuntimeError("reinstall did not restore binary/symlink")
            proc = run([str(link), "purge", "--yes"])
            if proc.returncode != 0:
                raise RuntimeError(f"flashcli purge failed:\n{proc.stdout}\n{proc.stderr}")
            deadline = time.monotonic() + 10
            while root.exists() and time.monotonic() < deadline:
                time.sleep(0.1)
            if root.exists():
                raise RuntimeError("purge left the standalone install root behind")
            if link.is_symlink():
                raise RuntimeError("purge left the PATH symlink behind")
            record["checks"].append("purge-removes-program-and-data")

            empty_path = work / "empty-path"
            empty_path.mkdir(exist_ok=True)
            if uid is not None:
                os.chown(empty_path, uid, gid)
            help_env = {"PATH": str(empty_path)}
            proc = run([str(server_src), "modelserve", "--help"], help_env, timeout=60)
            if proc.returncode != 0 or "Usage: flashcli serve" not in proc.stdout:
                raise RuntimeError(
                    f"flashserver modelserve --help failed without flashcli on PATH:\n{proc.stdout}\n{proc.stderr}"
                )
            record["checks"].append("modelserve-without-flashcli-on-path")
        record["ok"] = True
    except Exception as exc:  # noqa: BLE001 - evidence must capture the failure
        record["error"] = f"{type(exc).__name__}: {exc}"
    finally:
        if server is not None:
            server.shutdown()
        try:
            shutil.rmtree(work)
            record["cleanup_ok"] = True
        except Exception as cleanup_exc:  # noqa: BLE001 - evidence captures cleanup failure
            record["cleanup_ok"] = False
            record["cleanup_error"] = f"{type(cleanup_exc).__name__}: {cleanup_exc}"
            if not record["error"]:
                record["error"] = "cleanup failed: " + record["cleanup_error"]

    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(record, indent=2))
    return 0 if record["ok"] and record["cleanup_ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
