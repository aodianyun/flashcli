#!/usr/bin/env python3
"""Immutable release artifact store with bounded work-session cleanup."""

from __future__ import annotations

import argparse
import datetime as dt
import gzip
import hashlib
import json
import os
import re
import shutil
import stat
import sys
import time
import uuid
from dataclasses import dataclass
from pathlib import Path


MANIFEST_NAME = "manifest.json"
OWNER_NAME = "owner.json"
HEX_RE = re.compile(r"^[0-9a-f]{16,128}$")


class ArtifactError(RuntimeError):
    pass


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _write_json(path: Path, value: object) -> None:
    tmp = path.with_name(path.name + ".tmp-" + uuid.uuid4().hex)
    tmp.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def _remove_readonly(function, path, _exc):
    os.chmod(path, stat.S_IWRITE | stat.S_IREAD)
    function(path)


def _windows_long_path(path: Path) -> Path:
    if os.name != "nt":
        return path
    absolute = os.path.abspath(path)
    if absolute.startswith("\\\\?\\"):
        return Path(absolute)
    if absolute.startswith("\\\\"):
        return Path("\\\\?\\UNC\\" + absolute[2:])
    return Path("\\\\?\\" + absolute)


def remove_tree(path: Path) -> None:
    path = _windows_long_path(path)
    if path.is_symlink() or path.is_file():
        path.unlink(missing_ok=True)
        return
    if path.exists():
        for attempt in range(5):
            try:
                shutil.rmtree(path, onexc=_remove_readonly)
                return
            except OSError:
                if attempt == 4 or not path.exists():
                    raise
                # WSL/uv test children can release NTFS handles just after the
                # parent exits. Retry the same deletion without weakening it.
                time.sleep(0.2 * (2**attempt))


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if os.name == "nt":
        import ctypes

        kernel32 = ctypes.windll.kernel32
        handle = kernel32.OpenProcess(0x1000, False, int(pid))
        if not handle:
            return False
        try:
            code = ctypes.c_ulong()
            return bool(kernel32.GetExitCodeProcess(handle, ctypes.byref(code))) and code.value == 259
        finally:
            kernel32.CloseHandle(handle)
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


@dataclass(frozen=True)
class ArtifactSet:
    tree: str
    environment: str
    set_id: str
    path: Path
    manifest: dict


class ArtifactStore:
    def __init__(self, cache_root: Path):
        self.root = cache_root.resolve()
        self.work_root = self.root / "work"
        self.sets_root = self.root / "artifacts"
        self.catalog_root = self.root / "catalog"
        self.history_root = self.root / "history"

    def create_session(self, *, session_id: str | None = None, tree: str = "") -> Path:
        ident = session_id or f"{int(time.time())}-{os.getpid()}-{uuid.uuid4().hex[:10]}"
        if not re.fullmatch(r"[A-Za-z0-9._-]+", ident):
            raise ArtifactError("invalid session ID")
        path = self.work_root / ident
        path.mkdir(parents=True, exist_ok=False)
        _write_json(
            path / OWNER_NAME,
            {
                "session_id": ident,
                "pid": os.getpid(),
                "created_at": dt.datetime.now(dt.timezone.utc).isoformat(),
                "tree": tree if HEX_RE.fullmatch(tree) else "",
            },
        )
        return path

    def active_session_trees(self) -> set[str]:
        """Trees owned by another live release work session in this cache."""
        result: set[str] = set()
        if not self.work_root.is_dir():
            return result
        for path in self.work_root.iterdir():
            if not path.is_dir():
                continue
            owner = _read_json(path / OWNER_NAME) or {}
            try:
                pid = int(owner.get("pid", 0) or 0)
            except (TypeError, ValueError):
                continue
            tree = str(owner.get("tree") or "")
            if pid != os.getpid() and _pid_alive(pid) and HEX_RE.fullmatch(tree):
                result.add(tree)
        return result

    def finish_session(
        self,
        session_id: str,
        *,
        debug_hours: float = 0,
        log_path: Path | None = None,
    ) -> None:
        path = self._session_path(session_id)
        if log_path is not None and log_path.is_file():
            self.history_root.mkdir(parents=True, exist_ok=True)
            target = self.history_root / f"{session_id}.log.gz"
            tmp = target.with_name(target.name + ".tmp-" + uuid.uuid4().hex)
            with log_path.open("rb") as source, gzip.open(tmp, "wb") as output:
                shutil.copyfileobj(source, output)
            os.replace(tmp, target)
        if debug_hours > 0:
            expires = dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=debug_hours)
            _write_json(path / "expires.json", {"expires_at": expires.isoformat()})
            return
        try:
            remove_tree(path)
        except OSError:
            # The compact failure log is already durable. A virtualized
            # filesystem can release a deleted worktree's handles after this
            # process exits; leave that session for bounded cleanup later
            # instead of masking the test result.
            return

    def _session_path(self, session_id: str) -> Path:
        if not re.fullmatch(r"[A-Za-z0-9._-]+", session_id):
            raise ArtifactError("invalid session ID")
        return self.work_root / session_id

    def cleanup_sessions(self, *, now: dt.datetime | None = None) -> list[str]:
        removed: list[str] = []
        if not self.work_root.is_dir():
            return removed
        now = now or dt.datetime.now(dt.timezone.utc)
        for path in sorted(self.work_root.iterdir()):
            if not path.is_dir():
                continue
            owner = _read_json(path / OWNER_NAME) or {}
            try:
                pid = int(owner.get("pid", 0) or 0)
            except (TypeError, ValueError):
                pid = 0
            expires = _read_json(path / "expires.json") or {}
            keep_for_debug = False
            if expires.get("expires_at"):
                try:
                    keep_for_debug = dt.datetime.fromisoformat(expires["expires_at"]) > now
                except (TypeError, ValueError):
                    keep_for_debug = False
            if keep_for_debug or _pid_alive(pid):
                continue
            try:
                remove_tree(path)
            except OSError:
                # Best-effort housekeeping must not block a new release run on
                # a transient handle held by a stopped VM/WSL filesystem.
                continue
            removed.append(path.name)
        return removed

    def freeze(
        self,
        source: Path,
        *,
        tree: str,
        environment: str,
        metadata: dict | None = None,
    ) -> ArtifactSet:
        if not HEX_RE.fullmatch(tree) or not HEX_RE.fullmatch(environment):
            raise ArtifactError("tree and environment must be lowercase hexadecimal digests")
        source = source.resolve()
        if not source.is_dir():
            raise ArtifactError(f"artifact source is not a directory: {source}")
        records = []
        for path in sorted(item for item in source.rglob("*") if item.is_file()):
            if path.is_symlink():
                raise ArtifactError(f"artifact source contains a symlink: {path}")
            rel = path.relative_to(source).as_posix()
            records.append({"path": rel, "size": path.stat().st_size, "sha256": sha256_file(path)})
        if not records:
            raise ArtifactError("artifact source is empty")
        extra = metadata if isinstance(metadata, dict) else {}
        manifest = {
            "tree": tree,
            "environment": environment,
            "files": records,
            "metadata": extra,
        }
        canonical = json.dumps(manifest, sort_keys=True, separators=(",", ":")).encode("utf-8")
        manifest_digest = hashlib.sha256(canonical).hexdigest()
        set_id = manifest_digest
        target = self.sets_root / tree / environment / set_id
        manifest["set_id"] = set_id
        manifest["manifest_sha256"] = manifest_digest
        self.sets_root.mkdir(parents=True, exist_ok=True)
        if target.exists():
            existing = self.load(tree, environment, set_id)
            if existing.manifest.get("files") != records:
                raise ArtifactError(f"artifact digest collision at {target}")
            return existing
        staging = self.sets_root / (".staging-" + uuid.uuid4().hex)
        staging.mkdir(parents=True)
        try:
            for record in records:
                src = source / Path(record["path"])
                dest = staging / Path(record["path"])
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, dest)
                dest.chmod(stat.S_IREAD | stat.S_IWRITE)
            _write_json(staging / MANIFEST_NAME, manifest)
            target.parent.mkdir(parents=True, exist_ok=True)
            os.replace(staging, target)
        except Exception:
            remove_tree(staging)
            raise
        self.catalog_root.mkdir(parents=True, exist_ok=True)
        _write_json(self.catalog_root / f"{set_id}.json", manifest)
        return self.load(tree, environment, set_id)

    def load(self, tree: str, environment: str, set_id: str) -> ArtifactSet:
        if not all(HEX_RE.fullmatch(item) for item in (tree, environment, set_id)):
            raise ArtifactError("invalid artifact identity")
        path = self.sets_root / tree / environment / set_id
        manifest = _read_json(path / MANIFEST_NAME)
        if not manifest:
            raise ArtifactError(f"missing artifact manifest: {path}")
        if manifest.get("tree") != tree or manifest.get("environment") != environment:
            raise ArtifactError(f"artifact identity mismatch: {path}")
        unsigned = {
            key: manifest[key]
            for key in ("tree", "environment", "files", "metadata")
            if key in manifest
        }
        canonical = json.dumps(unsigned, sort_keys=True, separators=(",", ":")).encode("utf-8")
        if hashlib.sha256(canonical).hexdigest() != set_id:
            raise ArtifactError(f"artifact manifest digest mismatch: {path}")
        return ArtifactSet(tree, environment, set_id, path, manifest)

    def find_latest(self, tree: str, environment: str) -> ArtifactSet | None:
        """Return the newest complete set for an exact tree/environment identity."""
        if not HEX_RE.fullmatch(tree) or not HEX_RE.fullmatch(environment):
            raise ArtifactError("invalid artifact identity")
        parent = self.sets_root / tree / environment
        if not parent.is_dir():
            return None
        candidates: list[tuple[float, str]] = []
        for path in parent.iterdir():
            if not path.is_dir() or not HEX_RE.fullmatch(path.name):
                continue
            manifest_path = path / MANIFEST_NAME
            try:
                candidates.append((manifest_path.stat().st_mtime, path.name))
            except OSError:
                continue
        if not candidates:
            return None
        _, set_id = max(candidates)
        result = self.load(tree, environment, set_id)
        self.verify(result)
        return result

    def verify(self, artifact_set: ArtifactSet) -> None:
        for record in artifact_set.manifest.get("files", []):
            path = artifact_set.path / Path(record["path"])
            if not path.is_file() or path.is_symlink():
                raise ArtifactError(f"artifact file missing or unsafe: {path}")
            if path.stat().st_size != record["size"] or sha256_file(path) != record["sha256"]:
                raise ArtifactError(f"artifact hash mismatch: {record['path']}")

    def materialize(self, artifact_set: ArtifactSet, destination: Path) -> None:
        self.verify(artifact_set)
        destination = destination.resolve()
        if destination.exists():
            raise ArtifactError(f"materialization destination already exists: {destination}")
        destination.mkdir(parents=True)
        for record in artifact_set.manifest["files"]:
            src = artifact_set.path / Path(record["path"])
            dest = destination / Path(record["path"])
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src, dest)
            # The store object is immutable; the materialized private copy is
            # writable so a resumed build or test workspace can own its state.
            dest.chmod(stat.S_IREAD | stat.S_IWRITE)

    def gc(
        self,
        *,
        keep_trees: set[str],
        keep_sets: set[str] | None = None,
        remove_staging_older_s: float = 3600,
    ) -> dict:
        keep_sets = keep_sets or set()
        removed_sets = 0
        removed_bytes = 0
        if self.sets_root.is_dir():
            for tree_dir in self.sets_root.iterdir():
                if not tree_dir.is_dir() or tree_dir.name.startswith(".staging-"):
                    continue
                if tree_dir.name in keep_trees:
                    continue
                for env_dir in tree_dir.iterdir():
                    if not env_dir.is_dir():
                        continue
                    for set_dir in env_dir.iterdir():
                        if set_dir.name in keep_sets:
                            continue
                        removed_bytes += sum(
                            item.stat().st_size for item in set_dir.rglob("*") if item.is_file()
                        )
                        remove_tree(set_dir)
                        removed_sets += 1
        cutoff = time.time() - remove_staging_older_s
        if self.sets_root.is_dir():
            for path in self.sets_root.glob(".staging-*"):
                if path.stat().st_mtime < cutoff:
                    remove_tree(path)
        return {"removed_sets": removed_sets, "removed_bytes": removed_bytes}

    def cleanup_history(self, *, older_than_days: float = 30) -> int:
        """Remove expired compact failure logs without touching artifact sets."""
        if not self.history_root.is_dir():
            return 0
        cutoff = time.time() - older_than_days * 86400
        removed = 0
        for path in self.history_root.glob("*.log.gz"):
            try:
                expired = path.stat().st_mtime < cutoff
            except OSError:
                continue
            if expired:
                path.unlink(missing_ok=True)
                removed += 1
        return removed


def _read_json(path: Path) -> dict | None:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    sub = parser.add_subparsers(dest="command", required=True)
    create = sub.add_parser("create-session")
    create.add_argument("--session-id")
    finish = sub.add_parser("finish-session")
    finish.add_argument("--session-id", required=True)
    finish.add_argument("--debug-hours", type=float, default=0)
    finish.add_argument("--log", type=Path)
    cleanup = sub.add_parser("cleanup-sessions")
    freeze = sub.add_parser("freeze")
    freeze.add_argument("--source", type=Path, required=True)
    freeze.add_argument("--tree", required=True)
    freeze.add_argument("--environment", required=True)
    verify = sub.add_parser("verify")
    verify.add_argument("--tree", required=True)
    verify.add_argument("--environment", required=True)
    verify.add_argument("--set-id", required=True)
    materialize = sub.add_parser("materialize")
    materialize.add_argument("--tree", required=True)
    materialize.add_argument("--environment", required=True)
    materialize.add_argument("--set-id", required=True)
    materialize.add_argument("--destination", type=Path, required=True)
    gc = sub.add_parser("gc")
    gc.add_argument("--keep-tree", action="append", default=[])
    gc.add_argument("--keep-set", action="append", default=[])
    latest = sub.add_parser("latest")
    latest.add_argument("--tree", required=True)
    latest.add_argument("--environment", required=True)
    args = parser.parse_args(argv)
    try:
        store = ArtifactStore(args.cache)
        if args.command == "create-session":
            print(json.dumps({"session": str(store.create_session(session_id=args.session_id))}))
        elif args.command == "finish-session":
            store.finish_session(
                args.session_id,
                debug_hours=args.debug_hours,
                log_path=args.log,
            )
        elif args.command == "cleanup-sessions":
            print(json.dumps({"removed": store.cleanup_sessions()}))
        elif args.command == "freeze":
            result = store.freeze(args.source, tree=args.tree, environment=args.environment)
            print(json.dumps({"set_id": result.set_id, "manifest": str(result.path / MANIFEST_NAME)}))
        elif args.command == "verify":
            store.verify(store.load(args.tree, args.environment, args.set_id))
            print("artifact snapshot: ok")
        elif args.command == "materialize":
            store.materialize(
                store.load(args.tree, args.environment, args.set_id), args.destination
            )
        elif args.command == "latest":
            result = store.find_latest(args.tree, args.environment)
            if result is None:
                raise ArtifactError("no artifact snapshot exists for this source identity")
            print(json.dumps({"set_id": result.set_id, "path": str(result.path)}))
        else:
            result = store.gc(keep_trees=set(args.keep_tree), keep_sets=set(args.keep_set))
            result["removed_history"] = store.cleanup_history()
            print(json.dumps(result))
    except (ArtifactError, OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
