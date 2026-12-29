from __future__ import annotations

import subprocess
from pathlib import Path

import pytest

import release_tags


def _git(root: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", "-C", str(root), *args],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=check,
    )


def _init_repo(tmp_path: Path) -> tuple[Path, str]:
    repo = tmp_path / "repo"
    repo.mkdir()
    _git(repo, "init", "-q")
    _git(repo, "config", "user.email", "release-test@example.invalid")
    _git(repo, "config", "user.name", "Release Test")
    (repo / "file.txt").write_text("content\n", encoding="utf-8")
    _git(repo, "add", "file.txt")
    _git(repo, "commit", "-q", "-m", "initial")
    commit = _git(repo, "rev-parse", "HEAD").stdout.strip()
    return repo, commit


def _init_bare(path: Path) -> Path:
    subprocess.run(["git", "init", "--bare", "-q", str(path)], check=True, capture_output=True)
    return path


def test_ensure_local_tag_creates_annotated_tag_and_validates_message(tmp_path: Path) -> None:
    repo, commit = _init_repo(tmp_path)
    message = "# flashcli 1.2.7.20261226\n\nRelease notes body.\n"
    tag, created = release_tags.ensure_local_tag(repo, "v1.2.7.20261226", commit, message)
    assert created is True
    assert tag.object_type == "tag"
    assert tag.commit_sha == commit
    assert release_tags.normalize_tag_message(tag.message) == release_tags.normalize_tag_message(message)

    again, created_again = release_tags.ensure_local_tag(repo, "v1.2.7.20261226", commit, message)
    assert created_again is False
    assert again.object_sha == tag.object_sha

    with pytest.raises(release_tags.TagError, match="message differs"):
        release_tags.ensure_local_tag(repo, "v1.2.7.20261226", commit, "different notes")


def test_ensure_remote_tag_pushes_and_rejects_mismatch(tmp_path: Path) -> None:
    repo, commit = _init_repo(tmp_path)
    remote = _init_bare(tmp_path / "origin.git")
    message = "release notes"
    local, _ = release_tags.ensure_local_tag(repo, "v1.2.7.20261226", commit, message)

    assert release_tags.ensure_remote_tag(repo, str(remote), local, label="origin") is True
    assert release_tags.ensure_remote_tag(repo, str(remote), local, label="origin") is False

    # A lightweight tag pointing at the same commit is not the same annotated tag.
    _git(remote, "update-ref", "refs/tags/v1.2.7.20261226", commit)
    with pytest.raises(release_tags.TagError, match="differs from the local annotated tag"):
        release_tags.ensure_remote_tag(repo, str(remote), local, label="origin")


def test_delete_remote_tag_is_idempotent(tmp_path: Path) -> None:
    repo, commit = _init_repo(tmp_path)
    remote = _init_bare(tmp_path / "gitee.git")
    local, _ = release_tags.ensure_local_tag(repo, "v1.2.7.20261226", commit, "notes")
    release_tags.ensure_remote_tag(repo, str(remote), local, label="Gitee")
    assert release_tags.delete_remote_tag(repo, str(remote), "v1.2.7.20261226") is True
    assert release_tags.delete_remote_tag(repo, str(remote), "v1.2.7.20261226") is False
    assert release_tags.remote_tag(repo, str(remote), "v1.2.7.20261226") is None


def test_gitee_tag_store_requires_token_and_syncs_annotated_tag(tmp_path: Path) -> None:
    repo, commit = _init_repo(tmp_path)
    remote = _init_bare(tmp_path / "gitee.git")
    with pytest.raises(release_tags.TagError, match="GITEE_TOKEN"):
        release_tags.ensure_gitee_tag(
            repo, str(remote), "v1.2.7.20261226", commit, "notes", token=""
        )

    store = release_tags.GiteeTagStore(repo, str(remote), "local-test-token")
    tag = store.ensure_tag("v1.2.7.20261226", commit, "notes")
    assert tag.commit_sha == commit
    remote_state = release_tags.remote_tag(repo, str(remote), "v1.2.7.20261226")
    assert remote_state is not None
    assert remote_state.object_sha == tag.object_sha
    assert remote_state.peeled_sha == commit
    assert store.delete_tag("v1.2.7.20261226") is True
    assert store.delete_tag("v1.2.7.20261226") is False


def test_gitee_auth_uses_environment_not_argv() -> None:
    args, env = release_tags._auth_config(
        "https://gitee.com/aodiansoft/flashcli.git", "secret-token-value"
    )
    assert env == {"GITEE_TOKEN": "secret-token-value"}
    assert all("secret-token-value" not in arg for arg in args)
    assert any("$GITEE_TOKEN" in arg for arg in args)
