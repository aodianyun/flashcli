#!/usr/bin/env python3
"""Materialize a committed Git tree without ignored or working-tree files."""

from __future__ import annotations

import hashlib
import json
import os
import stat
import subprocess
import tarfile
from pathlib import Path, PurePosixPath

from release_identity import SourceIdentity, source_identity


MANIFEST_NAME = ".flashcli-materialized-source.json"


class MaterializationError(RuntimeError):
    pass


def _safe_member(name: str) -> PurePosixPath:
    path = PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts:
        raise MaterializationError(f"unsafe archive path: {name!r}")
    return path


def _sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def materialize_tree(root: Path, destination: Path, *, commit: str) -> dict:
    """Extract `git archive <commit>` and write a verifiable identity manifest."""
    destination = destination.resolve()
    if destination.exists():
        raise MaterializationError(f"materialization destination already exists: {destination}")
    destination.mkdir(parents=True)
    proc = subprocess.Popen(
        ["git", "-C", str(root), "archive", "--format=tar", commit],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    assert proc.stdout is not None
    records: list[dict] = []
    try:
        with tarfile.open(fileobj=proc.stdout, mode="r|*") as archive:
            for member in archive:
                rel = _safe_member(member.name)
                target = destination.joinpath(*rel.parts)
                if member.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                    continue
                target.parent.mkdir(parents=True, exist_ok=True)
                if member.isfile():
                    source = archive.extractfile(member)
                    if source is None:
                        raise MaterializationError(f"cannot read archive member: {member.name}")
                    data = source.read()
                    target.write_bytes(data)
                    if member.mode & stat.S_IXUSR:
                        target.chmod(target.stat().st_mode | stat.S_IXUSR)
                    records.append(
                        {
                            "path": rel.as_posix(),
                            "kind": "file",
                            "size": len(data),
                            "sha256": _sha256_bytes(data),
                            "executable": bool(member.mode & stat.S_IXUSR),
                        }
                    )
                elif member.issym():
                    try:
                        target.symlink_to(member.linkname)
                    except OSError as exc:
                        raise MaterializationError(
                            f"cannot materialize symlink {member.name}: {exc}"
                        ) from exc
                    records.append(
                        {
                            "path": rel.as_posix(),
                            "kind": "symlink",
                            "target": member.linkname,
                        }
                    )
                else:
                    raise MaterializationError(
                        f"unsupported archive member type for {member.name}"
                    )
    finally:
        # tarfile stops at the end-of-archive marker without necessarily
        # consuming every trailing block. Waiting without reading would
        # deadlock, while closing the pipe immediately can turn a large,
        # otherwise successful archive into an empty-stderr write error.
        # Drain the remaining stream first, then wait for the producer.
        proc.stdout.read()
        proc.stdout.close()
        stderr = proc.stderr.read() if proc.stderr is not None else b""
        if proc.stderr is not None:
            proc.stderr.close()
        code = proc.wait()
    if code != 0:
        raise MaterializationError(
            "git archive failed: " + stderr.decode("utf-8", "replace").strip()
        )
    identity = source_identity(root)
    if identity is None or identity.commit != commit or not identity.clean:
        raise MaterializationError("formal materialization requires a clean committed Git tree")
    records.sort(key=lambda item: item["path"])
    canonical = json.dumps(records, sort_keys=True, separators=(",", ":")).encode("utf-8")
    manifest = {
        "schema": 1,
        "commit": identity.commit,
        "git_tree": identity.git_tree,
        "clean": True,
        "materialization": "git-archive",
        "mode_verification": "none" if os.name == "nt" else "posix",
        "files": records,
        "content_sha256": _sha256_bytes(canonical),
    }
    (destination / MANIFEST_NAME).write_text(
        json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8"
    )
    return manifest


def materialized_identity(root: Path) -> SourceIdentity | None:
    """Return the source identity recorded by the trusted outer materializer."""
    path = root.resolve() / MANIFEST_NAME
    try:
        manifest = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if (
        not isinstance(manifest, dict)
        or manifest.get("schema") != 1
        or manifest.get("materialization") != "git-archive"
        or manifest.get("clean") is not True
    ):
        return None
    commit = str(manifest.get("commit") or "")
    tree = str(manifest.get("git_tree") or "")
    mode_verification = manifest.get("mode_verification", "posix")
    records = manifest.get("files")
    if (
        not commit
        or len(tree) not in {40, 64}
        or mode_verification not in {"none", "posix"}
        or not isinstance(records, list)
    ):
        return None
    for record in records:
        if not isinstance(record, dict):
            return None
        raw = str(record.get("path") or "")
        try:
            rel = _safe_member(raw)
        except MaterializationError:
            return None
        target = root.resolve().joinpath(*rel.parts)
        try:
            if record.get("kind") == "symlink":
                if not target.is_symlink() or os.readlink(target) != record.get("target"):
                    return None
            else:
                if not target.is_file() or target.is_symlink():
                    return None
                if not isinstance(record.get("executable"), bool):
                    return None
                if (
                    mode_verification == "posix"
                    and os.name != "nt"
                    and bool(target.stat().st_mode & stat.S_IXUSR) != record["executable"]
                ):
                    return None
                data = target.read_bytes()
                if len(data) != int(record.get("size", -1)) or _sha256_bytes(data) != record.get("sha256"):
                    return None
        except OSError:
            return None
    return SourceIdentity(commit, tree, True, "", f"tree:{tree}")


__all__ = ["MANIFEST_NAME", "MaterializationError", "materialize_tree", "materialized_identity"]
