from __future__ import annotations

import hashlib
import importlib.util
import sys
from pathlib import Path

import pytest

from support.paths import ROOT


def _policy():
    path = ROOT / "scripts" / "gitee_release_policy.py"
    spec = importlib.util.spec_from_file_location("flashcli_gitee_dynamic_policy", path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _complete_release(policy, ident: int, tag: str, payload_size: int = 100):
    checksum = ("0" * 64 + "  payload.bin\n").encode()
    release = policy.Release(
        ident,
        tag,
        (
            policy.Attachment(ident * 10, "payload.bin", payload_size),
            policy.Attachment(ident * 10 + 1, "sha256sums.txt", len(checksum)),
        ),
    )
    return release, checksum


def _fixture(policy):
    releases = []
    checksums = {}
    for ident, tag in enumerate(
        ("v1.2.1.20261215", "v1.2.2.20261216", "v1.2.3.20261217"), start=1
    ):
        release, checksum = _complete_release(policy, ident, tag)
        releases.append(release)
        checksums[release.id] = checksum
    tools = policy.Release(
        99,
        "tools-m314dl-v0.3.19",
        (policy.Attachment(991, "m314dl.zip", 200),),
    )
    releases.append(tools)
    return releases, checksums


def test_capacity_available_keeps_all_complete_versions_but_removes_incomplete() -> None:
    policy = _policy()
    releases, checksums = _fixture(policy)
    incomplete = policy.Release(
        4,
        "v1.2.4.20261223",
        (policy.Attachment(41, "payload.bin", 100),),
    )
    releases.append(incomplete)
    checksums[4] = None
    plan = policy.plan_retention(
        releases,
        checksums,
        current_tag="v1.2.5.20261224",
        current_assets={"payload.bin": 100, "sha256sums.txt": 78},
        quota_bytes=2000,
        safety_bytes=32,
    )
    # Current plus v1.2.3/v1.2.2 are protected; complete v1.2.1 remains too.
    assert plan.protected == (
        "v1.2.5.20261224",
        "v1.2.3.20261217",
        "v1.2.2.20261216",
    )
    assert plan.incomplete == ("v1.2.4.20261223",)
    assert plan.delete == ("v1.2.4.20261223",)
    assert "tools-m314dl-v0.3.19" not in plan.delete


def test_quota_shortage_deletes_oldest_complete_outside_protected_window() -> None:
    policy = _policy()
    releases, checksums = _fixture(policy)
    plan = policy.plan_retention(
        releases,
        checksums,
        current_tag="v1.2.4.20261223",
        current_assets={"payload.bin": 100, "sha256sums.txt": 78},
        quota_bytes=766,  # usable limit 734 after 32-byte reserve
        safety_bytes=32,
    )
    assert plan.protected == (
        "v1.2.4.20261223",
        "v1.2.3.20261217",
        "v1.2.2.20261216",
    )
    assert plan.delete == ("v1.2.1.20261215",)
    assert plan.projected_bytes <= 734


def test_quota_that_cannot_hold_protected_window_fails_before_deletion() -> None:
    policy = _policy()
    releases, checksums = _fixture(policy)
    with pytest.raises(policy.PolicyError, match="delete no protected release"):
        policy.plan_retention(
            releases,
            checksums,
            current_tag="v1.2.4.20261223",
            current_assets={"payload.bin": 100, "sha256sums.txt": 78},
            quota_bytes=732,
            safety_bytes=32,
        )


def test_partial_current_release_must_match_staged_sizes() -> None:
    policy = _policy()
    releases, checksums = _fixture(policy)
    partial, partial_checksum = _complete_release(policy, 5, "v1.2.4.20261224")
    releases.append(partial)
    checksums[5] = partial_checksum
    args = dict(
        releases=releases,
        checksums=checksums,
        current_tag=partial.tag,
        quota_bytes=2000,
        safety_bytes=32,
    )
    policy.plan_retention(**args, current_assets={"payload.bin": 100, "sha256sums.txt": 78})
    with pytest.raises(policy.PolicyError, match="conflicts with staged size"):
        policy.plan_retention(
            **args,
            current_assets={"payload.bin": 101, "sha256sums.txt": 78},
        )


def test_github_expectation_requires_exact_sizes_checksums_and_remote_digest() -> None:
    policy = _policy()
    digest = "a" * 64
    checksum = (f"{digest}  payload.bin\n").encode()
    checksum_digest = hashlib.sha256(checksum).hexdigest()
    expected = {
        "payload.bin": (100, digest),
        "sha256sums.txt": (len(checksum), checksum_digest),
    }
    good = policy.Release(
        7,
        "v1.2.7.20261227",
        (
            policy.Attachment(71, "payload.bin", 100, digest),
            policy.Attachment(72, "sha256sums.txt", len(checksum), checksum_digest),
        ),
    )
    assert policy.release_is_complete(good, checksum, expected)
    stale_hash = policy.Release(
        8,
        "v1.2.8.20261228",
        (
            policy.Attachment(81, "payload.bin", 100, "c" * 64),
            policy.Attachment(82, "sha256sums.txt", len(checksum), checksum_digest),
        ),
    )
    assert not policy.release_is_complete(stale_hash, checksum, expected)
    wrong_size = policy.Release(
        9,
        "v1.2.9.20261229",
        (
            policy.Attachment(91, "payload.bin", 99, digest),
            policy.Attachment(92, "sha256sums.txt", len(checksum), checksum_digest),
        ),
    )
    assert not policy.release_is_complete(wrong_size, checksum, expected)
    bad_checksum = checksum.replace(digest.encode(), b"d" * 64)
    assert not policy.release_is_complete(good, bad_checksum, expected)
    changed_manifest = checksum + b"\n"
    assert hashlib.sha256(changed_manifest).hexdigest() != checksum_digest
    blank_digests = policy.Release(
        11,
        "v1.2.11.20261231",
        (
            policy.Attachment(111, "payload.bin", 100),
            policy.Attachment(112, "sha256sums.txt", len(changed_manifest)),
        ),
    )
    assert not policy.release_is_complete(blank_digests, changed_manifest, expected)


def test_content_verification_failure_is_deleted_as_incomplete() -> None:
    policy = _policy()
    good, checksum = _complete_release(policy, 1, "v1.2.1.20261215")
    bad = policy.Release(
        2,
        "v1.2.2.20261216",
        tuple(
            policy.Attachment(item.id, item.name, item.size, "f" * 64 if item.name != "sha256sums.txt" else "")
            for item in good.attachments
        ),
    )
    expected = {
        "payload.bin": (100, "0" * 64),
        "sha256sums.txt": (len(checksum), hashlib.sha256(checksum).hexdigest()),
    }
    plan = policy.plan_retention(
        [good, bad],
        {1: checksum, 2: checksum},
        current_tag="v1.2.3.20261217",
        current_assets={"payload.bin": 100, "sha256sums.txt": 78},
        quota_bytes=5000,
        safety_bytes=0,
        expected_assets={"v1.2.1.20261215": expected, "v1.2.2.20261216": expected},
    )
    assert plan.protected == ("v1.2.3.20261217", "v1.2.1.20261215")
    assert plan.incomplete == ("v1.2.2.20261216",)


def test_release_missing_from_github_manifest_is_incomplete() -> None:
    policy = _policy()
    releases, checksums = _fixture(policy)
    plan = policy.plan_retention(
        releases,
        checksums,
        current_tag="v1.2.5.20261224",
        current_assets={"payload.bin": 100, "sha256sums.txt": 78},
        quota_bytes=5000,
        safety_bytes=0,
        expected_assets={},
    )
    assert plan.protected == ("v1.2.5.20261224",)
    assert plan.incomplete == (
        "v1.2.3.20261217",
        "v1.2.2.20261216",
        "v1.2.1.20261215",
    )
    assert plan.delete == plan.incomplete


def test_remote_hash_cache_rejects_tampered_attachment_without_redownload() -> None:
    policy = _policy()
    digest = "a" * 64
    checksum = (f"{digest}  payload.bin\n").encode()
    checksum_digest = hashlib.sha256(checksum).hexdigest()
    release = policy.Release(
        10,
        "v1.2.10.20261230",
        (
            policy.Attachment(101, "payload.bin", 100),
            policy.Attachment(102, "sha256sums.txt", len(checksum)),
        ),
    )
    expected = {
        "payload.bin": (100, digest),
        "sha256sums.txt": (len(checksum), checksum_digest),
    }

    class Client:
        downloads = 0

        def download_digest(self, _release, _attachment):
            self.downloads += 1
            return digest

    client = Client()
    cache: dict[str, str] = {}
    checked = policy._verified_remote_release(client, release, expected, checksum, cache)
    assert checked is not None
    assert checked.attachments[0].sha256 == digest
    assert len(cache) == 1
    # A cached actual digest is reused and compared again; the cache never
    # turns a mismatch into success.
    assert policy._verified_remote_release(client, release, expected, checksum, cache) is not None
    assert client.downloads == 1
    wrong_digest = "c" * 64
    cache.clear()
    client.downloads = 0
    client.download_digest = lambda _release, _attachment: wrong_digest
    assert policy._verified_remote_release(client, release, expected, checksum, cache) is None


def test_existing_current_attachment_hash_conflict_is_detected(tmp_path: Path) -> None:
    policy = _policy()
    assets = tmp_path / "assets"
    assets.mkdir()
    (assets / "payload.bin").write_bytes(b"a" * 100)
    (assets / "sha256sums.txt").write_bytes(b"manifest")
    staged = policy._staged_expectations(assets)
    assert staged["payload.bin"][0] == 100
    cache = {"1:11:payload.bin:100": "f" * 64}

    class Client:
        def download_digest(self, _release, _attachment):
            raise AssertionError("cached digest should be reused")

    remote = policy.Release(1, "v1.2.1.20261215", (policy.Attachment(11, "payload.bin", 100),))
    actual = policy._remote_sha256(Client(), remote, remote.attachments[0], cache)
    assert actual != staged["payload.bin"][1]

class _FakeTagStore:
    def __init__(self, *, fail_once: bool = False):
        self.deleted: list[str] = []
        self.ensured: list[tuple[str, str, str]] = []
        self.fail_once = fail_once

    def ensure_tag(self, tag: str, commit: str, message: str):
        self.ensured.append((tag, commit, message))
        return None

    def delete_tag(self, tag: str) -> bool:
        if self.fail_once:
            self.fail_once = False
            raise RuntimeError("simulated tag delete failure")
        self.deleted.append(tag)
        return True


class _RetentionClient:
    def __init__(self, policy, files, releases, tags):
        self.policy = policy
        self.base = "https://gitee.com/api/v5/repos/aodiansoft/flashcli"
        self.files = files
        self.releases = list(releases)
        self.tags = list(tags)
        self.deleted_releases: list[int] = []

    def list_releases(self):
        return list(self.releases)

    def list_tags(self):
        return list(self.tags)

    def download(self, url: str) -> bytes:
        tag = url.split("/releases/download/", 1)[1].split("/", 1)[0]
        release = next(r for r in self.releases if r.tag == tag)
        if any(item.name == "sha256sums.txt" for item in release.attachments):
            return self.files["sha256sums.txt"]
        raise self.policy.PolicyError("missing checksum manifest")

    def download_digest(self, release, attachment):
        data = self.files[attachment.name]
        return hashlib.sha256(data).hexdigest()

    def delete_release(self, release_id: int) -> bool:
        self.deleted_releases.append(release_id)
        self.releases = [r for r in self.releases if r.id != release_id]
        return True

    def list_attachments(self, release_id: int):
        return next(r.attachments for r in self.releases if r.id == release_id)


def _retention_fixture(policy, tmp_path: Path):
    payload = b"a" * 100
    checksum = (hashlib.sha256(payload).hexdigest() + "  payload.bin\n").encode()
    files = {"payload.bin": payload, "sha256sums.txt": checksum}
    assets = tmp_path / "assets"
    assets.mkdir()
    for name, data in files.items():
        (assets / name).write_bytes(data)
    complete = lambda ident, tag: policy.Release(
        ident,
        tag,
        (
            policy.Attachment(ident * 10, "payload.bin", len(payload)),
            policy.Attachment(ident * 10 + 1, "sha256sums.txt", len(checksum)),
        ),
    )
    incomplete = policy.Release(
        4,
        "v1.2.4.20261223",
        (policy.Attachment(40, "payload.bin", len(payload)),),
    )
    tools = policy.Release(
        99,
        "tools-m314dl-v0.3.19",
        (policy.Attachment(991, "m314dl.zip", 10),),
    )
    releases = [
        complete(3, "v1.2.5.20261224"),
        complete(2, "v1.2.6.20261225"),
        incomplete,
        tools,
    ]
    tags = [
        "v1.2.7.20261226",
        "v1.2.6.20261225",
        "v1.2.5.20261224",
        "v1.2.4.20261223",
        "v1.2.3.20261217",
        "tools-m314dl-v0.3.19",
    ]
    return assets, files, releases, tags


def test_apply_retention_deletes_releases_tags_and_orphans_through_tag_store(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, releases, tags = _retention_fixture(policy, tmp_path)
    client = _RetentionClient(policy, files, releases, tags)
    tag_store = _FakeTagStore()
    result = policy.apply_retention(
        client,
        current_tag="v1.2.7.20261226",
        assets_dir=assets,
        quota=10_000_000,
        safety=0,
        dry_run=False,
        github_repo="",
        verify_cache_path=tmp_path / "cache.json",
        gitee_tags=tag_store,
    )
    assert result["delete"] == ["v1.2.4.20261223"]
    assert result["orphan_tags"] == ["v1.2.3.20261217"]
    assert client.deleted_releases == [4]
    assert tag_store.deleted == ["v1.2.4.20261223", "v1.2.3.20261217"]
    assert result["protected"] == [
        "v1.2.7.20261226",
        "v1.2.6.20261225",
        "v1.2.5.20261224",
    ]


def test_apply_retention_checksum_download_failure_deletes_nothing(
    tmp_path: Path,
) -> None:
    policy = _policy()
    assets, files, releases, tags = _retention_fixture(policy, tmp_path)
    client = _RetentionClient(policy, files, releases, tags)

    def failing_download(_url: str) -> bytes:
        raise policy.PolicyError("GET https://gitee.com/file: HTTP 503: temporary")

    client.download = failing_download
    tag_store = _FakeTagStore()
    with pytest.raises(policy.PolicyError, match="HTTP 503"):
        policy.apply_retention(
            client,
            current_tag="v1.2.7.20261226",
            assets_dir=assets,
            quota=10_000_000,
            safety=0,
            dry_run=False,
            github_repo="",
            verify_cache_path=tmp_path / "cache.json",
            gitee_tags=tag_store,
        )
    assert client.deleted_releases == []
    assert tag_store.deleted == []


def test_verify_staged_attachments_rejects_duplicate_names(tmp_path: Path) -> None:
    policy = _policy()
    assets, files, _releases, _tags = _retention_fixture(policy, tmp_path)
    release = policy.Release(
        1,
        "v1.2.7.20261226",
        (
            policy.Attachment(1, "payload.bin", len(files["payload.bin"])),
            policy.Attachment(2, "payload.bin", len(files["payload.bin"])),
            policy.Attachment(3, "sha256sums.txt", len(files["sha256sums.txt"])),
        ),
    )

    class Client:
        def download_digest(self, _release, attachment):
            return hashlib.sha256(files[attachment.name]).hexdigest()

    with pytest.raises(policy.PolicyError, match="duplicate attachment"):
        policy._verify_staged_attachments(
            Client(), release, assets, {}, tmp_path / "cache.json"
        )


def test_apply_retention_retry_removes_orphan_tag_after_partial_failure(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, releases, tags = _retention_fixture(policy, tmp_path)
    client = _RetentionClient(policy, files, releases, tags)
    first_store = _FakeTagStore(fail_once=True)
    with pytest.raises(RuntimeError, match="simulated tag delete failure"):
        policy.apply_retention(
            client,
            current_tag="v1.2.7.20261226",
            assets_dir=assets,
            quota=10_000_000,
            safety=0,
            dry_run=False,
            github_repo="",
            verify_cache_path=tmp_path / "cache.json",
            gitee_tags=first_store,
        )
    assert client.deleted_releases == [4]
    assert first_store.deleted == []

    retry_store = _FakeTagStore()
    result = policy.apply_retention(
        client,
        current_tag="v1.2.7.20261226",
        assets_dir=assets,
        quota=10_000_000,
        safety=0,
        dry_run=False,
        github_repo="",
        verify_cache_path=tmp_path / "cache.json",
        gitee_tags=retry_store,
    )
    assert result["delete"] == []
    assert result["orphan_tags"] == ["v1.2.3.20261217", "v1.2.4.20261223"]
    assert retry_store.deleted == ["v1.2.3.20261217", "v1.2.4.20261223"]


class _PublishClient:
    def __init__(self, policy, files):
        self.policy = policy
        self.files = files
        self.attachments = []
        self.row = None
        self.created = False
        self.uploaded = []

    def get_release_by_tag(self, tag: str):
        return self.row

    def create_release(self, *, tag: str, name: str, body: str, target_commitish: str):
        self.created = True
        self.row = {
            "id": 77,
            "tag_name": tag,
            "name": name,
            "body": body,
            "target_commitish": target_commitish,
        }
        return self.row

    def list_attachments(self, release_id: int):
        return tuple(self.attachments)

    def upload_attachment(self, release_id: int, path: Path):
        self.uploaded.append(path.name)
        data = path.read_bytes()
        attachment = self.policy.Attachment(
            len(self.attachments) + 1000, path.name, len(data)
        )
        self.attachments.append(attachment)
        return {"id": attachment.id, "name": attachment.name, "size": attachment.size}

    def download_digest(self, release, attachment):
        return hashlib.sha256(self.files[attachment.name]).hexdigest()


def test_publish_release_creates_release_uploads_and_verifies_assets(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, _releases, _tags = _retention_fixture(policy, tmp_path)
    client = _PublishClient(policy, files)
    tag_store = _FakeTagStore()
    monkeypatch.setattr(policy, "GiteeTagStore", lambda *_args: tag_store)
    monkeypatch.setattr(
        policy,
        "apply_retention",
        lambda *_args, **_kwargs: {"protected": ["v1.2.7.20261226"], "delete": []},
    )
    notes = "# flashcli 1.2.7.20261226\n\nnotes\n"
    result = policy.publish_release(
        client,
        repo="aodiansoft/flashcli",
        github_repo="aodianyun/flashcli",
        github_token="github-token",
        current_tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        assets_dir=assets,
        notes=notes,
        git_root=tmp_path,
        gitee_remote="https://gitee.com/aodiansoft/flashcli.git",
        token="gitee-token",
        verify_cache_path=tmp_path / "cache.json",
        quota=10_000_000,
        safety=0,
    )
    assert result["release_id"] == 77
    assert client.created is True
    assert client.uploaded == ["payload.bin", "sha256sums.txt"]
    assert tag_store.ensured == [("v1.2.7.20261226", "a" * 40, notes)]


def test_gitee_client_treats_missing_release_as_none(monkeypatch) -> None:
    policy = _policy()

    def missing(*_args, **_kwargs):
        raise policy.ReleaseHTTPError("GET https://gitee.com/api: HTTP 404", status_code=404)

    monkeypatch.setattr(policy, "request_json", missing)
    client = policy.GiteeClient("aodiansoft/flashcli", "token")
    assert client.get_release_by_tag("v1.2.7.20261226") is None


def test_publish_release_resumes_partial_release_uploading_only_missing_asset(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, _releases, _tags = _retention_fixture(policy, tmp_path)
    notes = "# flashcli 1.2.7.20261226\n\nnotes\n"
    client = _PublishClient(policy, files)
    client.row = {
        "id": 88,
        "tag_name": "v1.2.7.20261226",
        "name": "flashcli 1.2.7.20261226",
        "body": notes,
        "target_commitish": "main",
    }
    client.attachments = [
        policy.Attachment(1, "payload.bin", len(files["payload.bin"]))
    ]
    tag_store = _FakeTagStore()
    monkeypatch.setattr(policy, "GiteeTagStore", lambda *_args: tag_store)
    monkeypatch.setattr(
        policy,
        "apply_retention",
        lambda *_args, **_kwargs: {"protected": ["v1.2.7.20261226"], "delete": []},
    )
    result = policy.publish_release(
        client,
        repo="aodiansoft/flashcli",
        github_repo="aodianyun/flashcli",
        github_token="github-token",
        current_tag="v1.2.7.20261226",
        version="1.2.7.20261226",
        target="main",
        commit="a" * 40,
        assets_dir=assets,
        notes=notes,
        git_root=tmp_path,
        gitee_remote="https://gitee.com/aodiansoft/flashcli.git",
        token="gitee-token",
        verify_cache_path=tmp_path / "cache.json",
        quota=10_000_000,
        safety=0,
    )
    assert result["release_id"] == 88
    assert client.created is False
    assert client.uploaded == ["sha256sums.txt"]


def test_apply_retention_rejects_duplicate_current_attachments_before_deletion(
    tmp_path: Path,
) -> None:
    policy = _policy()
    assets, files, releases, tags = _retention_fixture(policy, tmp_path)
    duplicate = policy.Release(
        1,
        "v1.2.7.20261226",
        (
            policy.Attachment(11, "payload.bin", len(files["payload.bin"])),
            policy.Attachment(12, "payload.bin", len(files["payload.bin"])),
            policy.Attachment(13, "sha256sums.txt", len(files["sha256sums.txt"])),
        ),
    )
    client = _RetentionClient(policy, files, [duplicate, *releases], tags)
    tag_store = _FakeTagStore()
    with pytest.raises(policy.PolicyError, match="duplicate attachment"):
        policy.apply_retention(
            client,
            current_tag="v1.2.7.20261226",
            assets_dir=assets,
            quota=10_000_000,
            safety=0,
            dry_run=False,
            github_repo="",
            verify_cache_path=tmp_path / "cache.json",
            gitee_tags=tag_store,
        )
    assert client.deleted_releases == []


def test_publish_release_verifies_tag_before_destructive_retention(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, _releases, _tags = _retention_fixture(policy, tmp_path)
    client = _PublishClient(policy, files)
    notes = "# flashcli 1.2.7.20261226\n\nnotes\n"

    class FailingTagStore(_FakeTagStore):
        def ensure_tag(self, tag: str, commit: str, message: str):
            raise policy.TagError("remote tag differs from local annotated tag")

    monkeypatch.setattr(policy, "GiteeTagStore", lambda *_args: FailingTagStore())
    monkeypatch.setattr(
        policy,
        "apply_retention",
        lambda *_args, **_kwargs: (_ for _ in ()).throw(
            AssertionError("retention must not run before tag verification")
        ),
    )
    with pytest.raises(policy.TagError, match="tag differs"):
        policy.publish_release(
            client,
            repo="aodiansoft/flashcli",
            github_repo="aodianyun/flashcli",
            github_token="github-token",
            current_tag="v1.2.7.20261226",
            version="1.2.7.20261226",
            target="main",
            commit="a" * 40,
            assets_dir=assets,
            notes=notes,
            git_root=tmp_path,
            gitee_remote="https://gitee.com/aodiansoft/flashcli.git",
            token="gitee-token",
            verify_cache_path=tmp_path / "cache.json",
            quota=10_000_000,
            safety=0,
        )


def test_publish_release_rejects_conflicting_release_metadata(
    tmp_path: Path, monkeypatch
) -> None:
    policy = _policy()
    assets, files, _releases, _tags = _retention_fixture(policy, tmp_path)
    client = _PublishClient(policy, files)
    client.row = {
        "id": 88,
        "tag_name": "v1.2.7.20261226",
        "name": "flashcli 1.2.7.20261226",
        "body": "wrong notes",
        "target_commitish": "main",
    }
    monkeypatch.setattr(policy, "GiteeTagStore", lambda *_args: _FakeTagStore())
    monkeypatch.setattr(
        policy,
        "apply_retention",
        lambda *_args, **_kwargs: {"protected": ["v1.2.7.20261226"], "delete": []},
    )
    with pytest.raises(policy.PolicyError, match="notes differ"):
        policy.publish_release(
            client,
            repo="aodiansoft/flashcli",
            github_repo="aodianyun/flashcli",
            github_token="github-token",
            current_tag="v1.2.7.20261226",
            version="1.2.7.20261226",
            target="main",
            commit="a" * 40,
            assets_dir=assets,
            notes="# flashcli 1.2.7.20261226\n\nnotes\n",
            git_root=tmp_path,
            gitee_remote="https://gitee.com/aodiansoft/flashcli.git",
            token="gitee-token",
            verify_cache_path=tmp_path / "cache.json",
            quota=10_000_000,
            safety=0,
        )
    assert client.uploaded == []
