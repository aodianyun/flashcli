from __future__ import annotations

import datetime as dt
import gzip
import importlib.util
import json
import os
import sys
from pathlib import Path

import pytest

from support.paths import ROOT


def _module():
    path = ROOT / "scripts" / "release_artifacts.py"
    spec = importlib.util.spec_from_file_location("flashcli_release_artifacts", path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _tree(char: str) -> str:
    return char * 64


def _source(tmp_path: Path) -> Path:
    source = tmp_path / "attempt"
    (source / "linux").mkdir(parents=True, exist_ok=True)
    (source / "windows").mkdir(exist_ok=True)
    (source / "linux" / "cli").write_bytes(b"linux-cli")
    (source / "windows" / "cli.exe").write_bytes(b"windows-cli")
    return source


def test_freeze_is_independent_immutable_and_materializes_verified_copy(tmp_path: Path) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    source = _source(tmp_path)
    frozen = store.freeze(source, tree=_tree("a"), environment=_tree("b"))
    assert frozen.set_id == frozen.manifest["manifest_sha256"]
    assert (store.catalog_root / f"{frozen.set_id}.json").is_file()

    (source / "windows" / "cli.exe").write_bytes(b"changed after freeze")
    store.verify(frozen)
    destination = tmp_path / "materialized"
    store.materialize(frozen, destination)
    assert (destination / "windows" / "cli.exe").read_bytes() == b"windows-cli"

    # A materialized copy belongs to its consumer and cannot mutate the store.
    (destination / "windows" / "cli.exe").write_bytes(b"test-only")
    store.verify(frozen)


def test_verify_and_load_detect_corruption_and_identity_mismatch(tmp_path: Path) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    frozen = store.freeze(_source(tmp_path), tree=_tree("c"), environment=_tree("d"))
    target = frozen.path / "linux" / "cli"
    os.chmod(target, 0o600)
    target.write_bytes(b"corrupt")
    with pytest.raises(release_artifacts.ArtifactError, match="hash mismatch"):
        store.verify(frozen)
    manifest_path = frozen.path / release_artifacts.MANIFEST_NAME
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    manifest["tree"] = _tree("e")
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
    with pytest.raises(release_artifacts.ArtifactError, match="identity mismatch"):
        store.load(_tree("c"), _tree("d"), frozen.set_id)


def test_gc_marks_sets_by_tree_and_explicit_set_and_keeps_compact_catalog(tmp_path: Path) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    keep_tree = store.freeze(_source(tmp_path), tree=_tree("1"), environment=_tree("a"))
    explicit = store.freeze(_source(tmp_path), tree=_tree("2"), environment=_tree("b"))
    drop = store.freeze(_source(tmp_path), tree=_tree("3"), environment=_tree("c"))

    result = store.gc(keep_trees={keep_tree.tree}, keep_sets={explicit.set_id})
    assert result["removed_sets"] == 1
    assert result["removed_bytes"] > 0
    store.verify(keep_tree)
    store.verify(explicit)
    assert not drop.path.exists()
    assert (store.catalog_root / f"{drop.set_id}.json").is_file()


def test_session_cleanup_preserves_live_and_unexpired_debug_work_only(tmp_path: Path) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    live = store.create_session(session_id="live")
    dead = store.create_session(session_id="dead")
    debug = store.create_session(session_id="debug")
    owner = json.loads((dead / release_artifacts.OWNER_NAME).read_text(encoding="utf-8"))
    owner["pid"] = 99999999
    (dead / release_artifacts.OWNER_NAME).write_text(json.dumps(owner), encoding="utf-8")
    future = dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=2)
    (debug / "expires.json").write_text(
        json.dumps({"expires_at": future.isoformat()}), encoding="utf-8"
    )

    removed = store.cleanup_sessions()
    assert removed == ["dead"]
    assert live.exists() and debug.exists()

    store.finish_session("live", debug_hours=1)
    assert live.exists()  # debug retention is explicit and time bounded
    store.finish_session("debug")
    assert not debug.exists()


def test_remove_tree_handles_cached_artifact_paths_longer_than_legacy_windows_limit(
    tmp_path: Path,
) -> None:
    release_artifacts = _module()
    target = tmp_path.joinpath(*(["segment-0123456789abcdef" * 3] * 8))
    target.mkdir(parents=True)
    (target / "payload.bin").write_bytes(b"x")
    assert len(str(target)) > 260
    release_artifacts.remove_tree(tmp_path)
    assert not tmp_path.exists()


def test_remove_tree_retries_transient_file_handles(tmp_path: Path, monkeypatch) -> None:
    release_artifacts = _module()
    target = tmp_path / "session"
    target.mkdir()
    (target / "held").write_bytes(b"x")
    original = release_artifacts.shutil.rmtree
    attempts = 0

    def flaky(path: Path, *, onexc) -> None:
        nonlocal attempts
        attempts += 1
        if attempts < 3:
            raise OSError("file is temporarily held")
        original(path, onexc=onexc)

    monkeypatch.setattr(release_artifacts.shutil, "rmtree", flaky)
    monkeypatch.setattr(release_artifacts.time, "sleep", lambda _seconds: None)
    release_artifacts.remove_tree(target)
    assert attempts == 3
    assert not target.exists()


def test_stale_cleanup_skips_a_worktree_with_a_held_handle(
    tmp_path: Path, monkeypatch
) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    held = store.create_session(session_id="held")
    removable = store.create_session(session_id="removable")
    original = release_artifacts.remove_tree

    def remove(path: Path) -> None:
        if path == held:
            raise OSError("virtual filesystem still holds the worktree")
        original(path)

    monkeypatch.setattr(release_artifacts, "remove_tree", remove)
    monkeypatch.setattr(release_artifacts, "_pid_alive", lambda _pid: False)
    assert store.cleanup_sessions() == ["removable"]
    assert held.exists() and not removable.exists()


def test_metadata_latest_snapshot_and_compact_failure_log(tmp_path: Path) -> None:
    release_artifacts = _module()
    store = release_artifacts.ArtifactStore(tmp_path / "cache")
    first = store.freeze(
        _source(tmp_path),
        tree=_tree("a"),
        environment=_tree("b"),
        metadata={"toolchain": "first"},
    )
    assert store.find_latest(_tree("a"), _tree("b")).set_id == first.set_id
    session = store.create_session(session_id="failure")
    (session / "large.bin").write_bytes(b"x" * 1024)
    log = tmp_path / "failure.log"
    log.write_bytes(b"failed step output\n")
    store.finish_session("failure", log_path=log)
    assert not session.exists()
    history = store.history_root / "failure.log.gz"
    assert gzip.decompress(history.read_bytes()) == b"failed step output\n"
