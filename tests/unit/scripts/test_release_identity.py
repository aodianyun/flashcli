from __future__ import annotations

import importlib.util
import subprocess
import sys
from pathlib import Path

from support.paths import ROOT


def _identity_module():
    path = ROOT / "scripts" / "release_identity.py"
    spec = importlib.util.spec_from_file_location("flashcli_release_identity", path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _git(root: Path, *args: str) -> str:
    proc = subprocess.run(
        ["git", "-C", str(root), *args],
        check=True,
        capture_output=True,
        text=True,
    )
    return proc.stdout.strip()


def _repo(tmp_path: Path) -> Path:
    _git(tmp_path, "init", "-q")
    _git(tmp_path, "config", "user.email", "identity@example.invalid")
    _git(tmp_path, "config", "user.name", "Identity Test")
    (tmp_path / "source.txt").write_text("one\n", encoding="utf-8")
    _git(tmp_path, "add", "source.txt")
    _git(tmp_path, "commit", "-q", "-m", "one")
    return tmp_path


def test_clean_tree_identity_survives_commit_metadata_changes(tmp_path: Path) -> None:
    module = _identity_module()
    repo = _repo(tmp_path)
    first = module.source_identity(repo)
    assert first and first.clean
    assert first.fingerprint == f"tree:{first.git_tree}"

    _git(repo, "commit", "--allow-empty", "-q", "-m", "metadata only")
    second = module.source_identity(repo)
    assert second and second.clean
    assert second.commit != first.commit
    assert second.git_tree == first.git_tree
    assert second.fingerprint == first.fingerprint


def test_dirty_identity_hashes_content_not_only_changed_paths(tmp_path: Path) -> None:
    module = _identity_module()
    repo = _repo(tmp_path)
    clean = module.source_identity(repo)
    assert clean
    (repo / "source.txt").write_text("two\n", encoding="utf-8")
    dirty_one = module.source_identity(repo)
    assert dirty_one and not dirty_one.clean
    assert dirty_one.fingerprint != clean.fingerprint

    (repo / "source.txt").write_text("three\n", encoding="utf-8")
    dirty_two = module.source_identity(repo)
    assert dirty_two and dirty_two.dirty_digest != dirty_one.dirty_digest
    assert dirty_two.fingerprint != dirty_one.fingerprint

    (repo / "untracked.txt").write_text("new\n", encoding="utf-8")
    with_untracked = module.source_identity(repo)
    assert with_untracked and with_untracked.fingerprint != dirty_two.fingerprint


def test_committed_content_change_changes_git_tree(tmp_path: Path) -> None:
    module = _identity_module()
    repo = _repo(tmp_path)
    first = module.source_identity(repo)
    assert first
    (repo / "source.txt").write_text("changed\n", encoding="utf-8")
    _git(repo, "add", "source.txt")
    _git(repo, "commit", "-q", "-m", "two")
    second = module.source_identity(repo)
    assert second and second.git_tree != first.git_tree
    assert second.fingerprint != first.fingerprint
