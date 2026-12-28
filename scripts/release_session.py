#!/usr/bin/env python3
"""Run formal release profiles from snapshots in isolated materialized trees."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
import re

from release_artifacts import ArtifactStore, remove_tree
from release_environment import EnvironmentError, environment_identity
from release_identity import source_identity
from release_materialization import materialize_tree


SNAPSHOT_EXCLUDES = {"cache", "release-cache", "release", ".tmp", "tmp"}
HOST_TAG_RE = re.compile(r"^v(\d+)\.(\d+)\.(\d+)\.(\d{8})$")


class ReleaseSessionError(RuntimeError):
    pass


def default_cache_root(root: Path) -> Path:
    raw = os.environ.get("FLASHCLI_RELEASE_CACHE", "").strip()
    if raw:
        path = Path(raw).expanduser()
        return path if path.is_absolute() else root / path
    if os.name == "nt":
        base = Path(os.environ.get("LOCALAPPDATA") or Path.home() / "AppData" / "Local")
        return base / "flashcli" / "release-cache"
    base = Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")
    return base / "flashcli" / "release-cache"


def published_keep_trees(root: Path, *, limit: int = 3) -> set[str]:
    """Resolve the newest published host tags to their immutable Git trees."""
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), "tag", "--list", "v*"],
            capture_output=True,
            text=True,
            timeout=30,
        )
    except (OSError, subprocess.SubprocessError):
        return set()
    if proc.returncode != 0:
        return set()
    tags = sorted(
        (tuple(int(part) for part in match.groups()), tag)
        for tag in proc.stdout.splitlines()
        if (match := HOST_TAG_RE.fullmatch(tag.strip()))
    )
    kept: set[str] = set()
    for _, tag in tags[-max(1, limit) :]:
        resolved = subprocess.run(
            ["git", "-C", str(root), "rev-parse", f"{tag}^{{tree}}"],
            capture_output=True,
            text=True,
            timeout=30,
        )
        tree = resolved.stdout.strip()
        if resolved.returncode == 0 and re.fullmatch(r"[0-9a-f]{40,64}", tree):
            kept.add(tree)
    return kept


def elevation_state_path(root: Path) -> Path:
    """Resolve the persistent broker identity for the original workspace."""
    override = os.environ.get("FLASHCLI_ELEVATION_STATE", "").strip()
    if override:
        return Path(override).expanduser().resolve()
    workspace = hashlib.sha256(
        str(root.resolve()).casefold().encode("utf-8")
    ).hexdigest()[:16]
    base = Path(os.environ.get("LOCALAPPDATA") or tempfile.gettempdir()) / "flashcli" / "elevation"
    return base / workspace


def _wsl_identity(distro: str) -> dict:
    exe = shutil.which("wsl.exe")
    if not exe:
        return {"role": distro, "unavailable": "wsl.exe is not installed"}
    try:
        win_root = subprocess.run(
            [exe, "-d", distro, "-e", "wslpath", "-a", str(Path(__file__).resolve().parents[1])],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
        if win_root.returncode != 0 or not win_root.stdout.strip():
            return {"role": distro, "unavailable": "WSL distro is unavailable"}
        linux_root = win_root.stdout.strip().splitlines()[-1]
        proc = subprocess.run(
            [
                exe,
                "-d",
                distro,
                "-e",
                "bash",
                "-lc",
                f"cd {linux_root} && FLASHCLI_TEST_WSL=1 python3 scripts/release_environment.py",
            ],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=90,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return {"role": distro, "unavailable": str(exc)}
    if proc.returncode != 0:
        return {"role": distro, "unavailable": (proc.stderr or proc.stdout).strip()}
    try:
        value = json.loads(proc.stdout.strip().splitlines()[-1])
    except (ValueError, IndexError):
        return {"role": distro, "unavailable": "invalid environment identity output"}
    return value


def composite_environment(*, include_wsl: bool = True) -> dict:
    host = environment_identity()
    entries: list[dict] = [host]
    if host["role"].startswith("windows-") and include_wsl:
        for distro in ("flashserver_test_ubuntu24", "flashserver_test_ubuntu22"):
            entries.append(_wsl_identity(distro))
    payload = [
        {key: entry.get(key) for key in sorted(entry) if key != "mismatches"}
        for entry in entries
    ]
    digest = hashlib.sha256(
        json.dumps(payload, sort_keys=True, separators=(",", ":")).encode("utf-8")
    ).hexdigest()
    return {"digest": digest, "host": host, "roles": entries}


def _copy_tree(source: Path, destination: Path) -> None:
    for item in source.iterdir():
        target = destination / item.name
        if item.is_symlink():
            raise ReleaseSessionError(f"snapshot contains an unsafe symlink: {item}")
        if item.is_dir():
            shutil.copytree(item, target, dirs_exist_ok=True)
        elif item.is_file():
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(item, target)


def snapshot_dist(source_root: Path, snapshot_root: Path) -> None:
    dist = source_root / "dist"
    destination = snapshot_root / "dist"
    destination.mkdir(parents=True, exist_ok=True)
    if not dist.is_dir():
        return
    for item in dist.iterdir():
        if item.name in SNAPSHOT_EXCLUDES:
            continue
        if item.is_symlink():
            raise ReleaseSessionError(f"refusing to freeze symlink from dist: {item}")
        if item.name == "release":
            continue
        if item.is_dir():
            shutil.copytree(item, destination / item.name, dirs_exist_ok=True)
        else:
            shutil.copy2(item, destination / item.name)


def resolve_snapshot(root: Path, *, include_wsl: bool = True) -> dict:
    """Materialize the newest complete immutable snapshot for HEAD into a session."""
    root = root.resolve()
    identity = source_identity(root)
    if identity is None or not identity.clean:
        raise ReleaseSessionError("artifact snapshots require a clean committed Git tree")
    environment = composite_environment(include_wsl=include_wsl)
    store = ArtifactStore(default_cache_root(root))
    store.cleanup_sessions()
    artifact = store.find_latest(identity.git_tree, environment["digest"])
    if artifact is None:
        raise ReleaseSessionError(
            "no complete artifact snapshot exists for this Git tree and toolchain; "
            "run python scripts/test.py release first"
        )
    session_id = f"stage-{identity.git_tree[:12]}-{os.getpid()}"
    session = store.create_session(session_id=session_id)
    destination = session / "snapshot"
    store.materialize(artifact, destination)
    return {
        "session_id": session_id,
        "destination": str(destination),
        "cache_root": str(store.root),
        "set_id": artifact.set_id,
        "git_tree": identity.git_tree,
        "environment": environment["digest"],
        "manifest": str(artifact.path / "manifest.json"),
    }


class ReleaseMaterializedRun:
    def __init__(self, root: Path, *, include_wsl: bool = True):
        identity = source_identity(root)
        if identity is None:
            raise ReleaseSessionError("cannot determine the current Git source identity")
        if not identity.clean:
            raise ReleaseSessionError("formal release profiles require a clean working tree")
        self.root = root.resolve()
        self.identity = identity
        self.store = ArtifactStore(default_cache_root(self.root))
        self.store.cleanup_sessions()
        keep_trees = (
            published_keep_trees(self.root)
            | self.store.active_session_trees()
            | {identity.git_tree}
        )
        self.store.gc(keep_trees=keep_trees)
        self.session_id = f"release-{identity.git_tree[:12]}-{os.getpid()}"
        self.session = self.store.create_session(
            session_id=self.session_id,
            tree=identity.git_tree,
        )
        self.source = self.session / "source"
        self.snapshot = self.session / "snapshot"
        self.log = self.session / "run.log"
        self.environment = composite_environment(include_wsl=include_wsl)
        self.environment_digest = self.environment["digest"]
        self._finished = False

    def prepare(self) -> None:
        manifest = materialize_tree(self.root, self.source, commit=self.identity.commit)
        if manifest.get("git_tree") != self.identity.git_tree:
            raise ReleaseSessionError("materialized Git tree does not match HEAD")
        existing = self.store.find_latest(self.identity.git_tree, self.environment_digest)
        if existing is not None:
            restored = self.session / "restored"
            self.store.materialize(existing, restored)
            _copy_tree(restored, self.source)
            remove_tree(restored)

    def environment_vars(self) -> dict[str, str]:
        env = dict(os.environ)
        env["FLASHCLI_RELEASE_INNER"] = "1"
        env["FLASHCLI_RELEASE_ENVIRONMENT_DIGEST"] = self.environment_digest
        env["PYTHONUTF8"] = "1"
        env["PYTHONIOENCODING"] = "utf-8"
        env["FLASHCLI_ELEVATION_STATE"] = str(elevation_state_path(self.root))
        env["FLASHCLI_ELEVATION_WORKSPACE_ROOT"] = str(self.root.resolve())
        return env

    def run(self, argv: list[str]) -> int:
        self.prepare()
        command = [sys.executable, str(self.source / "scripts" / "test.py"), *argv]
        env = self.environment_vars()
        print(f"[release-session] materialized {self.identity.git_tree[:12]} at {self.source}", flush=True)
        ok = False
        proc: subprocess.Popen | None = None
        try:
            with self.log.open("wb") as log:
                proc = subprocess.Popen(
                    command,
                    cwd=self.source,
                    env=env,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                )
                assert proc.stdout is not None
                while True:
                    chunk = proc.stdout.read(65536)
                    if not chunk:
                        break
                    log.write(chunk)
                    log.flush()
                    sys.stdout.buffer.write(chunk)
                    sys.stdout.buffer.flush()
                code = proc.wait()
            ok = code == 0
            if ok:
                self.freeze()
            return code
        except KeyboardInterrupt:
            if proc is not None and proc.poll() is None:
                if os.name == "nt":
                    subprocess.run(
                        ["taskkill", "/PID", str(proc.pid), "/T", "/F"],
                        check=False,
                        capture_output=True,
                    )
                else:
                    proc.terminate()
                proc.wait(timeout=30)
            raise
        finally:
            self.finish(ok=ok)

    def freeze(self) -> None:
        snapshot_dist(self.source, self.snapshot)
        metadata = {
            "schema": 1,
            "commit": self.identity.commit,
            "environment": self.environment,
            "materialization": "git-archive",
        }
        self.store.freeze(
            self.snapshot,
            tree=self.identity.git_tree,
            environment=self.environment_digest,
            metadata=metadata,
        )

    def finish(self, *, ok: bool) -> None:
        if self._finished:
            return
        self._finished = True
        self.store.finish_session(
            self.session_id,
            debug_hours=0,
            log_path=self.log if not ok else None,
        )


__all__ = [
    "ReleaseMaterializedRun",
    "ReleaseSessionError",
    "composite_environment",
    "default_cache_root",
    "resolve_snapshot",
    "snapshot_dist",
]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    resolve = sub.add_parser("resolve-snapshot")
    resolve.add_argument("--root", type=Path, required=True)
    resolve.add_argument("--no-wsl", action="store_true")
    args = parser.parse_args(argv)
    try:
        if args.command == "resolve-snapshot":
            print(
                json.dumps(
                    resolve_snapshot(args.root, include_wsl=not bool(args.no_wsl)),
                    sort_keys=True,
                )
            )
    except (ReleaseSessionError, EnvironmentError, OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
