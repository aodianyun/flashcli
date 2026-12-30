from __future__ import annotations

import json
from pathlib import Path

import pytest

import release_publish
from release_publish import Asset, PublishError


def _stage(tmp_path: Path) -> Path:
    stage = tmp_path / "stage"
    stage.mkdir()
    (stage / "payload.bin").write_bytes(b"payload-data")
    (stage / "sha256sums.txt").write_text("checksums\n", encoding="utf-8")
    return stage


def _state(
    assets: dict[str, Asset],
    *,
    tag: str = "v1.2.7.20261226",
    version: str = "1.2.7.20261226",
    target: str = "main",
    notes: str = "release notes",
    name: str | None = None,
    body: str | None = None,
    draft: bool = False,
    prerelease: bool = False,
) -> dict:
    return {
        "id": 123,
        "tag_name": tag,
        "target_commitish": target,
        "draft": draft,
        "prerelease": prerelease,
        "name": name or f"flashcli {version}",
        "body": notes if body is None else body,
        "assets": dict(assets),
    }


def test_digest_normalization_and_differences() -> None:
    assert release_publish.normalize_sha256("sHA256:" + "A" * 64) == "a" * 64
    assert release_publish.normalize_sha256("") == ""
    expected = {
        "a": Asset("a", 1, "a" * 64),
        "b": Asset("b", 2, "b" * 64),
    }
    actual = {
        "a": Asset("a", 1, "a" * 64),
        "b": Asset("b", 3, "b" * 64),
        "c": Asset("c", 1, "c" * 64),
    }
    missing, extra, mismatched = release_publish.asset_differences(expected, actual)
    assert missing == []
    assert extra == ["c"]
    assert mismatched == ["b"]


def test_validate_release_metadata_rejects_conflicts() -> None:
    kwargs = dict(
        tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        notes="# flashcli 1.2.7.20261226\n\nbody\n",
        tag_name="v1.2.7.20261226",
        target_commitish="main",
        draft=False,
        prerelease=False,
        name="flashcli 1.2.7.20261226",
        body="# flashcli 1.2.7.20261226\r\n\r\nbody\r\n",
    )
    release_publish.validate_release_metadata(**kwargs)
    with pytest.raises(PublishError, match="notes differ"):
        release_publish.validate_release_metadata(**{**kwargs, "body": "different"})
    with pytest.raises(PublishError, match="draft"):
        release_publish.validate_release_metadata(**{**kwargs, "draft": True})
    with pytest.raises(PublishError, match="title"):
        release_publish.validate_release_metadata(**{**kwargs, "name": "wrong"})


def test_publish_github_accepts_prefixed_digest_on_retry(tmp_path: Path, monkeypatch) -> None:
    stage = _stage(tmp_path)
    expected = release_publish.staged_assets(stage)
    state = _state(expected)
    calls: list[list[str]] = []
    view_payload = {
        "tagName": "v1.2.7.20261226",
        "targetCommitish": "main",
        "isDraft": False,
        "isPrerelease": False,
        "name": "flashcli 1.2.7.20261226",
        "body": "release notes",
        "assets": [
            {
                "name": name,
                "size": asset.size,
                "digest": "sha256:" + asset.sha256,
            }
            for name, asset in expected.items()
        ],
    }

    def fake_gh_run(args: list[str], check: bool = True):
        calls.append(list(args))
        return release_publish.subprocess.CompletedProcess(
            args=["gh", *args],
            returncode=0,
            stdout=json.dumps(view_payload),
            stderr="",
        )

    monkeypatch.setattr(release_publish.shutil, "which", lambda _name: "gh")
    monkeypatch.setattr(release_publish, "_gh_run", fake_gh_run)
    # This state is intentionally derived via _gh_release_state from the gh JSON
    # shape carrying the sha256: prefix; it must normalize before comparison.
    assert release_publish._gh_release_state("owner/repo", "v1.2.7.20261226")["assets"][
        "payload.bin"
    ] == expected["payload.bin"]
    assert release_publish.publish_github(
        repo="owner/repo",
        tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        stage=stage,
        notes="release notes",
        notes_file=None,
        allow_single_host=False,
    ) == 0
    assert all(args[:2] == ["release", "view"] for args in calls)


def test_gh_release_state_fills_missing_digest_by_public_download(monkeypatch) -> None:
    payload = {
        "tagName": "v1.2.7.20261226",
        "targetCommitish": "main",
        "isDraft": False,
        "isPrerelease": False,
        "name": "flashcli 1.2.7.20261226",
        "body": "release notes",
        "assets": [
            {
                "name": "payload.bin",
                "size": 12,
                "digest": None,
                "url": "https://example.invalid/payload.bin",
            }
        ],
    }
    downloads: list[tuple[str, dict]] = []

    def fake_download(url: str, *, headers=None, **_kwargs):
        downloads.append((url, dict(headers or {})))
        return "a" * 64

    monkeypatch.setattr(
        release_publish,
        "_gh_run",
        lambda args, check=True: release_publish.subprocess.CompletedProcess(
            args=["gh", *args],
            returncode=0,
            stdout=json.dumps(payload),
            stderr="",
        ),
    )
    monkeypatch.setattr(release_publish.release_http, "download_digest", fake_download)
    state = release_publish._gh_release_state("owner/repo", "v1.2.7.20261226")
    assert state["assets"]["payload.bin"].sha256 == "a" * 64
    assert downloads == [
        ("https://example.invalid/payload.bin", {"User-Agent": "flashcli-release"})
    ]


def test_publish_github_uploads_only_missing_assets(tmp_path: Path, monkeypatch) -> None:
    stage = _stage(tmp_path)
    expected = release_publish.staged_assets(stage)
    mutable = {"assets": {"payload.bin": expected["payload.bin"]}}
    uploads: list[list[str]] = []

    def fake_state(_repo: str, _tag: str):
        return _state(mutable["assets"])

    def fake_run(args: list[str], check: bool = True):
        uploads.append(list(args))
        if args[:2] == ["release", "upload"]:
            name = Path(args[3]).name
            mutable["assets"][name] = expected[name]

    monkeypatch.setattr(release_publish.shutil, "which", lambda _name: "gh")
    monkeypatch.setattr(release_publish, "_gh_release_state", fake_state)
    monkeypatch.setattr(release_publish, "_gh_run", fake_run)
    assert release_publish.publish_github(
        repo="owner/repo",
        tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        stage=stage,
        notes="release notes",
        notes_file=None,
        allow_single_host=False,
    ) == 0
    assert len(uploads) == 1
    assert uploads[0][:3] == ["release", "upload", "v1.2.7.20261226"]
    assert Path(uploads[0][3]).name == "sha256sums.txt"


def test_publish_github_rejects_conflicting_existing_asset(tmp_path: Path, monkeypatch) -> None:
    stage = _stage(tmp_path)
    expected = release_publish.staged_assets(stage)
    bad = {
        "payload.bin": expected["payload.bin"],
        "sha256sums.txt": Asset("sha256sums.txt", 1, "f" * 64),
    }
    calls: list[list[str]] = []
    monkeypatch.setattr(release_publish.shutil, "which", lambda _name: "gh")
    monkeypatch.setattr(release_publish, "_gh_release_state", lambda _repo, _tag: _state(bad))
    monkeypatch.setattr(
        release_publish,
        "_gh_run",
        lambda args, check=True: calls.append(list(args)),
    )
    with pytest.raises(PublishError, match="refusing to overwrite"):
        release_publish.publish_github(
            repo="owner/repo",
            tag="v1.2.7.20261226",
            version="1.2.7.20261226",
            target="main",
            commit="a" * 40,
            stage=stage,
            notes="release notes",
            notes_file=None,
            allow_single_host=False,
        )
    assert calls == []


def test_publish_github_verifies_final_state_after_create(tmp_path: Path, monkeypatch) -> None:
    stage = _stage(tmp_path)
    expected = release_publish.staged_assets(stage)
    calls: list[list[str]] = []
    views = {"count": 0}

    def fake_state(_repo: str, _tag: str):
        views["count"] += 1
        if views["count"] == 1:
            return None
        # Final verification sees a missing asset.
        return _state({"payload.bin": expected["payload.bin"]})

    def fake_run(args: list[str], check: bool = True):
        calls.append(list(args))

    monkeypatch.setattr(release_publish.shutil, "which", lambda _name: "gh")
    monkeypatch.setattr(release_publish, "_gh_release_state", fake_state)
    monkeypatch.setattr(release_publish, "_gh_run", fake_run)
    with pytest.raises(PublishError, match="verification failed"):
        release_publish.publish_github(
            repo="owner/repo",
            tag="v1.2.7.20261226",
            version="1.2.7.20261226",
            target="main",
            commit="a" * 40,
            stage=stage,
            notes="release notes",
            notes_file=None,
            allow_single_host=False,
        )
    assert calls and calls[0][:2] == ["release", "create"]


def test_publish_github_api_fallback_verifies_prefixed_digest(tmp_path: Path, monkeypatch) -> None:
    stage = _stage(tmp_path)
    expected = release_publish.staged_assets(stage)
    payload = {
        "id": 55,
        "tag_name": "v1.2.7.20261226",
        "target_commitish": "main",
        "draft": False,
        "prerelease": False,
        "name": "flashcli 1.2.7.20261226",
        "body": "release notes",
        "assets": [
            {
                "name": name,
                "size": asset.size,
                "digest": "sha256:" + asset.sha256,
                "browser_download_url": "https://example.invalid/" + name,
            }
            for name, asset in expected.items()
        ],
    }
    requests: list[tuple[str, str, bytes | None]] = []

    def fake_request(url: str, *, method: str = "GET", headers=None, data=None, **_kwargs):
        requests.append((method, url, data))
        assert headers and headers.get("Authorization") == "Bearer test-token"
        return payload

    monkeypatch.setattr(release_publish.shutil, "which", lambda _name: None)
    monkeypatch.setattr(release_publish.release_http, "request_json", fake_request)
    monkeypatch.setenv("GITHUB_TOKEN", "test-token")
    assert release_publish.publish_github(
        repo="owner/repo",
        tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        stage=stage,
        notes="release notes",
        notes_file=None,
        allow_single_host=False,
    ) == 0
    assert requests
    assert all(method == "GET" for method, _url, _data in requests)
