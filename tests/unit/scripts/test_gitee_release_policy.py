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
        "sha256sums.txt": (len(checksum), "1" * 64),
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
