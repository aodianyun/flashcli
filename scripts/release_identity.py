#!/usr/bin/env python3
"""Git-tree source identity shared by the test runner and release gates."""

from __future__ import annotations

import hashlib
import subprocess
from dataclasses import dataclass
from pathlib import Path


@dataclass(frozen=True)
class SourceIdentity:
    commit: str
    git_tree: str
    clean: bool
    dirty_digest: str
    fingerprint: str


def _git_bytes(root: Path, *args: str) -> bytes | None:
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), *args],
            capture_output=True,
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return proc.stdout if proc.returncode == 0 else None


def _dirty_digest(root: Path, tree: str) -> str | None:
    diff = _git_bytes(root, "diff", "--binary", "--no-ext-diff", "HEAD")
    untracked = _git_bytes(root, "ls-files", "--others", "--exclude-standard", "-z")
    if diff is None or untracked is None:
        return None
    digest = hashlib.sha256(b"tree:" + tree.encode("ascii") + b"\0diff\0" + diff)
    for raw in sorted(path for path in untracked.split(b"\0") if path):
        path = root / raw.decode("utf-8", "surrogateescape")
        digest.update(b"\0path\0" + raw + b"\0content\0")
        try:
            with path.open("rb") as handle:
                for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                    digest.update(chunk)
        except OSError:
            # A file that disappeared while reading still changes the dirty
            # fingerprint; encode the failure instead of accepting stale state.
            digest.update(b"<unreadable>")
    return digest.hexdigest()


def source_identity(root: Path) -> SourceIdentity | None:
    # A formal profile runs from a Git-archive materialization with no .git
    # directory. The outer runner writes a per-file content manifest; verify
    # tracked files on every call so an edited source file cannot inherit the
    # materialized tree identity.
    try:
        from release_materialization import materialized_identity

        materialized = materialized_identity(root)
    except ImportError:
        materialized = None
    if (root / ".flashcli-materialized-source.json").exists():
        # A materialized source is never allowed to fall back to a parent Git
        # worktree when its recorded file hashes no longer match.
        return materialized
    commit_raw = _git_bytes(root, "rev-parse", "HEAD")
    tree_raw = _git_bytes(root, "rev-parse", "HEAD^{tree}")
    status = _git_bytes(root, "status", "--porcelain=v1", "--untracked-files=all")
    if commit_raw is None or tree_raw is None or status is None:
        return None
    commit = commit_raw.decode("ascii", "strict").strip()
    tree = tree_raw.decode("ascii", "strict").strip()
    if not commit or not tree:
        return None
    if status.strip() == b"":
        return SourceIdentity(commit, tree, True, "", f"tree:{tree}")
    dirty = _dirty_digest(root, tree)
    if dirty is None:
        return None
    return SourceIdentity(commit, tree, False, dirty, f"tree:{tree}:dirty:{dirty}")


def git_tree(root: Path, rev: str = "HEAD") -> str:
    raw = _git_bytes(root, "rev-parse", f"{rev}^{{tree}}")
    if raw is None:
        raise ValueError(f"cannot resolve Git tree for {rev!r} in {root}")
    tree = raw.decode("ascii", "strict").strip()
    if not tree:
        raise ValueError(f"empty Git tree for {rev!r} in {root}")
    return tree
