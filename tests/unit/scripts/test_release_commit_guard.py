"""The release gate only accepts a commit that is already on origin/dev.

The release profile is the publishing gate: a local or unpushed commit has no
reviewed history (`dev` is PR-only), so the runner must refuse it before any
expensive step starts.
"""

from __future__ import annotations

import importlib.util
import subprocess
import sys
from pathlib import Path

import pytest

from support.paths import ROOT


def _runner(*, require_environment: bool = False):
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner_release_guard", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    # dataclasses resolves string annotations through sys.modules.
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    if not require_environment:
        module._require_environment_evidence = lambda args, data: None
    return module


def _git(cwd: Path, *args: str) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["git", "-C", str(cwd), *args],
        capture_output=True,
        text=True,
        check=True,
    )


def _repo_with_origin(tmp_path: Path) -> Path:
    remote = tmp_path / "remote.git"
    subprocess.run(["git", "init", "--bare", "--quiet", str(remote)], check=True)
    work = tmp_path / "work"
    subprocess.run(["git", "clone", "--quiet", str(remote), str(work)], check=True)
    _git(work, "config", "user.email", "test@example.com")
    _git(work, "config", "user.name", "Test")
    (work / "file.txt").write_text("one\n", encoding="utf-8")
    _git(work, "add", "file.txt")
    _git(work, "commit", "-m", "init")
    _git(work, "push", "--quiet", "origin", "HEAD:refs/heads/dev")
    _git(work, "fetch", "--quiet", "origin", "dev")
    return work


def _local_commit(work: Path, text: str) -> None:
    (work / "file.txt").write_text(text, encoding="utf-8")
    _git(work, "add", "file.txt")
    _git(work, "commit", "-m", text.strip())


def test_commit_on_origin_dev_is_accepted(tmp_path: Path) -> None:
    runner = _runner()
    work = _repo_with_origin(tmp_path)

    ok, detail = runner.release_commit_on_origin_dev(work)

    assert ok, detail
    assert len(detail) == 40


def test_unmerged_commit_is_rejected(tmp_path: Path) -> None:
    runner = _runner()
    work = _repo_with_origin(tmp_path)
    _local_commit(work, "local only\n")

    ok, detail = runner.release_commit_on_origin_dev(work)

    assert not ok
    assert "not on origin/dev" in detail
    assert "PR-only" in detail


def test_missing_origin_is_reported(tmp_path: Path) -> None:
    runner = _runner()
    repo = tmp_path / "repo"
    subprocess.run(["git", "init", "--quiet", str(repo)], check=True)
    _git(repo, "config", "user.email", "test@example.com")
    _git(repo, "config", "user.name", "Test")
    (repo / "a.txt").write_text("a\n", encoding="utf-8")
    _git(repo, "add", "a.txt")
    _git(repo, "commit", "-m", "init")

    ok, detail = runner.release_commit_on_origin_dev(repo)

    assert not ok
    assert "cannot verify release commit" in detail


def test_require_raises_profile_error(tmp_path: Path) -> None:
    runner = _runner()
    work = _repo_with_origin(tmp_path)
    _local_commit(work, "local only\n")

    with pytest.raises(runner.ProfileError, match="not on origin/dev"):
        runner.require_release_commit_on_dev(work)
