#!/usr/bin/env python3
"""Dynamic Gitee FlashCLI release retention based on complete versions and quota."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys
import urllib.parse
from dataclasses import dataclass
from pathlib import Path


_SCRIPTS_DIR = str(Path(__file__).resolve().parent)
if _SCRIPTS_DIR not in sys.path:
    sys.path.insert(0, _SCRIPTS_DIR)

from release_http import (  # noqa: E402
    ReleaseHTTPError,
    download_digest,
    request_bytes,
    request_json,
)
from release_publish import (  # noqa: E402
    PublishError,
    normalize_notes,
    normalize_sha256,
    staged_assets,
)
from release_tags import (  # noqa: E402
    GiteeTagStore,
    TagError,
    gitee_remote_url,
)
from release_session import default_cache_root  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]

API_ROOT = "https://gitee.com/api/v5/repos"
HOST_TAG_RE = re.compile(r"^v(\d+)\.(\d+)\.(\d+)\.(\d{8})$")
DEFAULT_QUOTA = 1024 * 1024 * 1024
DEFAULT_SAFETY = 32 * 1024 * 1024


class PolicyError(RuntimeError):
    pass


def is_host_release(tag: str) -> bool:
    return HOST_TAG_RE.fullmatch(tag or "") is not None


def version_key(tag: str) -> tuple[int, int, int, int]:
    match = HOST_TAG_RE.fullmatch(tag)
    if match is None:
        raise PolicyError(f"not a FlashCLI host release: {tag!r}")
    return tuple(int(part) for part in match.groups())


@dataclass(frozen=True)
class Attachment:
    id: int
    name: str
    size: int
    sha256: str = ""


@dataclass(frozen=True)
class Release:
    id: int
    tag: str
    attachments: tuple[Attachment, ...]

    @property
    def total_bytes(self) -> int:
        return sum(item.size for item in self.attachments)


@dataclass(frozen=True)
class RetentionPlan:
    protected: tuple[str, ...]
    incomplete: tuple[str, ...]
    delete: tuple[str, ...]
    projected_bytes: int
    quota_bytes: int


def _checksum_hashes(content: bytes) -> dict[str, str] | None:
    names: dict[str, str] = {}
    for raw in content.decode("utf-8", "replace").splitlines():
        fields = raw.strip().split(maxsplit=1)
        if len(fields) != 2 or not re.fullmatch(r"[0-9a-fA-F]{64}", fields[0]):
            if raw.strip():
                return None
            continue
        name = fields[1].lstrip("*")
        if name in names:
            return None
        names[name] = fields[0].lower()
    return names or None


def release_is_complete(
    release: Release,
    checksum_content: bytes | None,
    expected: dict[str, tuple[int, str]] | None = None,
) -> bool:
    names = [item.name for item in release.attachments]
    if len(names) != len(set(names)) or "sha256sums.txt" not in names:
        return False
    checksum_hashes = _checksum_hashes(checksum_content or b"")
    if checksum_hashes is None:
        return False
    if expected is None:
        # Legacy unit-level shape check. Production retention always supplies
        # the GitHub asset expectations below.
        return set(names) == set(checksum_hashes) | {"sha256sums.txt"}
    if set(names) != set(expected):
        return False
    by_name = {item.name: item for item in release.attachments}
    for name, (size, sha256) in expected.items():
        attachment = by_name.get(name)
        if attachment is None or attachment.size != size:
            return False
        expected_sha = sha256.lower()
        if not re.fullmatch(r"[0-9a-f]{64}", expected_sha):
            return False
        if name == "sha256sums.txt":
            if hashlib.sha256(checksum_content or b"").hexdigest() != expected_sha:
                return False
        elif checksum_hashes.get(name) != expected_sha:
            return False
        if attachment.sha256 and attachment.sha256.lower() != expected_sha:
            return False
    return True


def plan_retention(
    releases: list[Release],
    checksums: dict[int, bytes | None],
    *,
    current_tag: str,
    current_assets: dict[str, int],
    quota_bytes: int,
    safety_bytes: int,
    expected_assets: dict[str, dict[str, tuple[int, str]]] | None = None,
) -> RetentionPlan:
    if not is_host_release(current_tag):
        raise PolicyError(f"not a FlashCLI host release: {current_tag!r}")
    if current_assets.get("sha256sums.txt", 0) <= 0:
        raise PolicyError("current release assets must include sha256sums.txt")
    current = next((item for item in releases if item.tag == current_tag), None)
    if current:
        for attachment in current.attachments:
            expected = current_assets.get(attachment.name)
            if expected is None or expected != attachment.size:
                raise PolicyError(
                    f"current Gitee attachment {attachment.name!r} conflicts with staged size"
                )
    historical = sorted(
        (item for item in releases if item.tag != current_tag and is_host_release(item.tag)),
        key=lambda item: version_key(item.tag),
        reverse=True,
    )
    complete: set[str] = set()
    for item in historical:
        expected = None if expected_assets is None else expected_assets.get(item.tag)
        if expected_assets is not None and expected is None:
            # Production retention verifies every historical attachment against
            # the canonical GitHub release. A Gitee-only release cannot enter
            # the protected window on the strength of its self-reported shape.
            continue
        if release_is_complete(item, checksums.get(item.id), expected):
            complete.add(item.tag)
    complete_ordered = [item for item in historical if item.tag in complete]
    protected_historical = complete_ordered[:2]
    protected = {current_tag, *(item.tag for item in protected_historical)}
    incomplete = [item for item in historical if item.tag not in complete]

    used = sum(item.total_bytes for item in releases)
    current_existing = {item.name for item in current.attachments} if current else set()
    used += sum(size for name, size in current_assets.items() if name not in current_existing)
    limit = quota_bytes - safety_bytes
    if limit <= 0:
        raise PolicyError("Gitee quota has no usable capacity after the safety reserve")

    delete: list[str] = []
    # Incomplete versions must never remain, even when capacity is available.
    for item in incomplete:
        used -= item.total_bytes
        delete.append(item.tag)

    extra_complete = sorted(
        (item for item in complete_ordered if item.tag not in protected),
        key=lambda item: version_key(item.tag),
    )
    for item in extra_complete:
        if used <= limit:
            break
        used -= item.total_bytes
        delete.append(item.tag)
    if used > limit:
        raise PolicyError(
            "Gitee quota cannot hold the current release plus the two newest complete "
            f"historical releases: projected={used} limit={limit}; delete no protected "
            "release; increase quota or reduce assets"
        )
    return RetentionPlan(
        tuple(sorted(protected, key=version_key, reverse=True)),
        tuple(item.tag for item in incomplete),
        tuple(delete),
        used,
        quota_bytes,
    )


class GiteeClient:
    def __init__(
        self,
        repo: str,
        token: str,
        *,
        timeout: float = 30.0,
        attempts: int = 4,
        backoff: float = 0.5,
    ):
        self.base = f"{API_ROOT}/{repo}"
        self.token = token
        self.timeout = timeout
        self.attempts = attempts
        self.backoff = backoff

    def _query(self, params: dict[str, object] | None = None) -> str:
        return urllib.parse.urlencode({**(params or {}), "access_token": self.token})

    def _json_request(self, method: str, path: str, **params: object):
        url = f"{self.base}{path}?{self._query(params)}"
        try:
            return request_json(
                url,
                method=method,
                headers={"Accept": "application/json", "User-Agent": "flashcli-release"},
                timeout=self.timeout,
                attempts=self.attempts,
                backoff=self.backoff,
            )
        except ReleaseHTTPError as exc:
            raise PolicyError(str(exc)) from None

    def _post_form(self, path: str, fields: dict[str, object]):
        data = urllib.parse.urlencode({**fields, "access_token": self.token}).encode("utf-8")
        try:
            return request_json(
                f"{self.base}{path}",
                method="POST",
                headers={
                    "Accept": "application/json",
                    "User-Agent": "flashcli-release",
                    "Content-Type": "application/x-www-form-urlencoded",
                },
                data=data,
                timeout=self.timeout,
                attempts=self.attempts,
                backoff=self.backoff,
            )
        except ReleaseHTTPError as exc:
            raise PolicyError(str(exc)) from None

    def list_releases(self) -> list[Release]:
        rows: list[dict] = []
        for page in range(1, 100):
            batch = self._json_request("GET", "/releases", page=page, per_page=100)
            if not batch:
                break
            rows.extend(item for item in batch if isinstance(item, dict))
            if len(batch) < 100:
                break
        result = []
        for row in rows:
            if "id" not in row or not isinstance(row.get("tag_name"), str):
                continue
            result.append(
                Release(
                    int(row["id"]),
                    row["tag_name"],
                    self.list_attachments(int(row["id"])),
                )
            )
        return result

    def list_tags(self) -> list[str]:
        names: list[str] = []
        for page in range(1, 100):
            batch = self._json_request("GET", "/tags", page=page, per_page=100)
            if not batch:
                break
            names.extend(
                str(row["name"])
                for row in batch
                if isinstance(row, dict) and row.get("name")
            )
            if len(batch) < 100:
                break
        return names

    def list_attachments(self, release_id: int) -> tuple[Attachment, ...]:
        rows = self._json_request("GET", f"/releases/{release_id}/attach_files") or []
        return tuple(
            Attachment(int(row["id"]), str(row["name"]), int(row["size"]))
            for row in rows
            if isinstance(row, dict) and all(key in row for key in ("id", "name", "size"))
        )

    def get_release_by_tag(self, tag: str) -> dict | None:
        try:
            row = self._json_request(
                "GET",
                f"/releases/tags/{urllib.parse.quote(tag, safe='')}",
            )
        except PolicyError as exc:
            if "HTTP 404" in str(exc) or "HTTP 404" in str(exc.__cause__ or ""):
                return None
            raise
        return row if isinstance(row, dict) else None

    def create_release(
        self,
        *,
        tag: str,
        name: str,
        body: str,
        target_commitish: str,
    ) -> dict:
        row = self._post_form(
            "/releases",
            {
                "tag_name": tag,
                "name": name,
                "body": body,
                "target_commitish": target_commitish,
            },
        )
        if not isinstance(row, dict) or not row.get("id"):
            raise PolicyError("Gitee create release response did not include an id")
        return row

    def download(self, url: str) -> bytes:
        try:
            return request_bytes(
                url,
                headers={"User-Agent": "flashcli-release"},
                timeout=self.timeout,
                attempts=self.attempts,
                backoff=self.backoff,
            )
        except ReleaseHTTPError as exc:
            raise PolicyError(str(exc)) from None

    def download_digest(self, release: Release, attachment: Attachment) -> str:
        repo_path = self.base.removeprefix(API_ROOT).strip("/")
        url = (
            f"https://gitee.com/{repo_path}/releases/download/"
            f"{release.tag}/{urllib.parse.quote(attachment.name)}"
        )
        try:
            return download_digest(
                url,
                headers={"User-Agent": "flashcli-release"},
                timeout=self.timeout,
                attempts=self.attempts,
                backoff=self.backoff,
            )
        except ReleaseHTTPError as exc:
            raise PolicyError(str(exc)) from None

    def delete_release(self, release_id: int) -> bool:
        try:
            self._json_request("DELETE", f"/releases/{release_id}")
        except PolicyError as exc:
            if "HTTP 404" in str(exc):
                return False
            raise
        return True

    def upload_attachment(self, release_id: int, path: Path) -> dict:
        boundary = f"----flashcli{os.urandom(12).hex()}"
        parts = [
            (
                f"--{boundary}\r\n"
                'Content-Disposition: form-data; name="access_token"\r\n\r\n'
                f"{self.token}\r\n"
            ).encode("utf-8"),
            (
                f"--{boundary}\r\n"
                f'Content-Disposition: form-data; name="file"; filename="{path.name}"\r\n'
                "Content-Type: application/octet-stream\r\n\r\n"
            ).encode("utf-8"),
            path.read_bytes(),
            f"\r\n--{boundary}--\r\n".encode("utf-8"),
        ]
        body = b"".join(parts)
        try:
            row = request_json(
                f"{self.base}/releases/{release_id}/attach_files",
                method="POST",
                headers={
                    "Accept": "application/json",
                    "User-Agent": "flashcli-release",
                    "Content-Type": f"multipart/form-data; boundary={boundary}",
                },
                data=body,
                timeout=max(self.timeout, 120.0),
                attempts=self.attempts,
                backoff=self.backoff,
            )
        except ReleaseHTTPError as exc:
            raise PolicyError(f"Gitee upload failed for {path.name}: {exc}") from None
        if not isinstance(row, dict):
            raise PolicyError(f"Gitee upload for {path.name} returned an invalid response")
        return row


class GitHubClient:
    def __init__(
        self,
        repo: str,
        token: str = "",
        *,
        timeout: float = 30.0,
        attempts: int = 4,
        backoff: float = 0.5,
    ):
        self.repo = repo
        self.token = token
        self.timeout = timeout
        self.attempts = attempts
        self.backoff = backoff

    def _headers(self) -> dict[str, str]:
        return {
            "Accept": "application/vnd.github+json",
            "User-Agent": "flashcli-release",
            **({"Authorization": f"Bearer {self.token}"} if self.token else {}),
        }

    def list_assets(self) -> dict[str, dict[str, tuple[int, str]]]:
        def download(url: str) -> bytes:
            try:
                return request_bytes(
                    url,
                    # Public release asset download; never forward the API token.
                    headers={"User-Agent": "flashcli-release"},
                    timeout=self.timeout,
                    attempts=self.attempts,
                    backoff=self.backoff,
                )
            except ReleaseHTTPError as exc:
                raise PolicyError(f"cannot download GitHub checksum asset: {exc}") from None

        result: dict[str, dict[str, tuple[int, str]]] = {}
        for page in range(1, 100):
            try:
                rows = request_json(
                    f"https://api.github.com/repos/{self.repo}/releases?per_page=100&page={page}",
                    headers=self._headers(),
                    timeout=self.timeout,
                    attempts=self.attempts,
                    backoff=self.backoff,
                )
            except ReleaseHTTPError as exc:
                raise PolicyError(f"cannot read GitHub release manifest: {exc}") from None
            if rows is None:
                rows = []
            if not isinstance(rows, list):
                raise PolicyError("GitHub release manifest is not a list")
            for row in rows:
                if not isinstance(row, dict) or not is_host_release(str(row.get("tag_name") or "")):
                    continue
                raw_assets: dict[str, tuple[int, str, str]] = {}
                for asset in row.get("assets") or []:
                    if not isinstance(asset, dict):
                        continue
                    name = str(asset.get("name") or "")
                    if name in raw_assets:
                        raise PolicyError(
                            f"GitHub release {row['tag_name']} has duplicate asset {name!r}"
                        )
                    digest = normalize_sha256(str(asset.get("digest") or ""))
                    raw_assets[name] = (
                        int(asset.get("size") or 0),
                        digest,
                        str(asset.get("browser_download_url") or ""),
                    )
                checksum_digest = raw_assets.get("sha256sums.txt", (0, "", ""))[1]
                checksum_hashes: dict[str, str] = {}
                if any(not value[1] for value in raw_assets.values()):
                    checksum_url = raw_assets.get("sha256sums.txt", (0, "", ""))[2]
                    if not checksum_url:
                        checksum_url = (
                            f"https://github.com/{self.repo}/releases/download/"
                            f"{row['tag_name']}/sha256sums.txt"
                        )
                    content = download(checksum_url)
                    checksum_digest = hashlib.sha256(content).hexdigest()
                    parsed = _checksum_hashes(content)
                    if parsed is None:
                        raise PolicyError(f"invalid GitHub checksum manifest for {row['tag_name']}")
                    checksum_hashes = parsed
                assets: dict[str, tuple[int, str]] = {}
                for name, (size, digest, _url) in raw_assets.items():
                    if not digest:
                        digest = (
                            checksum_digest
                            if name == "sha256sums.txt"
                            else checksum_hashes.get(name, "")
                        )
                    assets[name] = (size, digest)
                result[str(row["tag_name"])] = assets
            if len(rows) < 100:
                break
        return result


def _staged_expectations(directory: Path) -> dict[str, tuple[int, str]]:
    result: dict[str, tuple[int, str]] = {}
    for path in sorted(directory.iterdir()):
        if not path.is_file() or path.name == "release.json":
            continue
        digest = hashlib.sha256()
        with path.open("rb") as handle:
            for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                digest.update(chunk)
        result[path.name] = (path.stat().st_size, digest.hexdigest())
    return result


def _load_verification_cache(path: Path) -> dict[str, str]:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return {str(key): str(value) for key, value in value.items()} if isinstance(value, dict) else {}


def _save_verification_cache(path: Path, value: dict[str, str]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def _remote_sha256(
    client: GiteeClient,
    release: Release,
    attachment: Attachment,
    cache: dict[str, str],
) -> str:
    key = f"{release.id}:{attachment.id}:{attachment.name}:{attachment.size}"
    if key in cache and re.fullmatch(r"[0-9a-f]{64}", cache[key]):
        return cache[key]
    actual = client.download_digest(release, attachment)
    cache[key] = actual
    return actual


def _verified_remote_release(
    client: GiteeClient,
    release: Release,
    expected: dict[str, tuple[int, str]],
    checksum_content: bytes | None,
    cache: dict[str, str],
) -> Release | None:
    if not release_is_complete(release, checksum_content, expected):
        return None
    attachments = []
    for item in release.attachments:
        want_size, want_sha = expected[item.name]
        if item.size != want_size:
            return None
        if item.name == "sha256sums.txt":
            actual = hashlib.sha256(checksum_content or b"").hexdigest()
        else:
            actual = _remote_sha256(client, release, item, cache)
        if actual != want_sha:
            return None
        attachments.append(Attachment(item.id, item.name, item.size, actual))
    return Release(release.id, release.tag, tuple(attachments))


def _checksum_bytes(client: GiteeClient, release: Release) -> bytes | None:
    # browser_download_url is not included by list_attachments; the stable URL is
    # derived from the public release path and attachment name.
    if not any(item.name == "sha256sums.txt" for item in release.attachments):
        return None
    repo_path = client.base.removeprefix(API_ROOT).strip("/")
    url = f"https://gitee.com/{repo_path}/releases/download/{release.tag}/sha256sums.txt"
    try:
        return client.download(url)
    except PolicyError as exc:
        # A listed but missing checksum attachment is incomplete; a transient
        # download/API failure must fail closed instead of deleting history.
        if "HTTP 404" in str(exc):
            return None
        raise PolicyError(str(exc)) from None


def _save_cache_best_effort(path: Path, cache: dict[str, str]) -> None:
    try:
        _save_verification_cache(path, cache)
    except OSError:
        pass


def apply_retention(
    client: GiteeClient,
    *,
    current_tag: str,
    assets_dir: Path,
    quota: int,
    safety: int,
    dry_run: bool,
    github_repo: str = "",
    github_token: str = "",
    verify_cache_path: Path | None = None,
    gitee_tags: GiteeTagStore | None = None,
) -> dict:
    releases = client.list_releases()
    checksums = {item.id: _checksum_bytes(client, item) for item in releases}
    staged = _staged_expectations(assets_dir)
    expected_assets: dict[str, dict[str, tuple[int, str]]] | None = None
    if github_repo:
        expected_assets = GitHubClient(github_repo, github_token).list_assets()
        if current_tag not in expected_assets:
            raise PolicyError(f"GitHub release {current_tag} is missing; publish GitHub before Gitee")
        if expected_assets[current_tag] != staged:
            raise PolicyError("GitHub release asset sizes/hashes differ from the staged release")
    if verify_cache_path is None:
        verify_cache_path = default_cache_root(ROOT) / "gitee-verification.json"
    cache = _load_verification_cache(verify_cache_path)

    # Retrying a partially uploaded current version must prove every existing
    # attachment matches the staged file before any retention deletion/upload.
    current = next((item for item in releases if item.tag == current_tag), None)
    if current is not None:
        current_names = [item.name for item in current.attachments]
        if len(current_names) != len(set(current_names)):
            raise PolicyError(
                f"current Gitee release {current_tag} has duplicate attachment names"
            )
        for attachment in current.attachments:
            expected = staged.get(attachment.name)
            if expected is None:
                raise PolicyError(
                    f"current Gitee attachment {attachment.name!r} is not present in the staged release"
                )
            if attachment.size != expected[0]:
                raise PolicyError(
                    f"current Gitee attachment {attachment.name!r} conflicts with staged size"
                )
            actual = (
                hashlib.sha256(checksums.get(current.id) or b"").hexdigest()
                if attachment.name == "sha256sums.txt"
                else _remote_sha256(client, current, attachment, cache)
            )
            if actual != expected[1]:
                raise PolicyError(
                    f"current Gitee attachment {attachment.name!r} differs from the staged hash"
                )
        _save_cache_best_effort(verify_cache_path, cache)

    if expected_assets is not None:
        verified: list[Release] = []
        for release in releases:
            if not is_host_release(release.tag) or release.tag == current_tag:
                verified.append(release)
                continue
            expected = expected_assets.get(release.tag)
            if expected is None:
                verified.append(release)
                continue
            checked = _verified_remote_release(
                client,
                release,
                expected,
                checksums.get(release.id),
                cache,
            )
            # A release that failed content verification is deliberately kept
            # in the incomplete set without a hash so retention removes it.
            if checked is not None:
                verified.append(checked)
            else:
                verified.append(
                    Release(
                        release.id,
                        release.tag,
                        tuple(
                            item
                            if item.name == "sha256sums.txt"
                            else Attachment(item.id, item.name, item.size, "0" * 64)
                            for item in release.attachments
                        ),
                    )
                )
            _save_cache_best_effort(verify_cache_path, cache)
        releases = verified

    plan = plan_retention(
        releases,
        checksums,
        current_tag=current_tag,
        current_assets={name: size for name, (size, _) in staged.items()},
        quota_bytes=quota,
        safety_bytes=safety,
        expected_assets=expected_assets,
    )
    by_tag = {item.tag: item for item in releases}
    remaining_release_tags = {
        item.tag for item in releases if item.tag not in set(plan.delete)
    }
    all_tags = client.list_tags() if hasattr(client, "list_tags") else []
    orphan_tags = sorted(
        tag
        for tag in all_tags
        if is_host_release(tag)
        and tag != current_tag
        and tag not in remaining_release_tags
        and tag not in set(plan.protected)
        and tag not in set(plan.delete)
    )
    if dry_run:
        for tag in plan.delete:
            release = by_tag[tag]
            print(
                f"[gitee-retention] would delete {tag} ({release.total_bytes} bytes)"
            )
        for tag in orphan_tags:
            print(f"[gitee-retention] would delete orphan tag {tag}")
    else:
        if plan.delete or orphan_tags:
            if gitee_tags is None:
                raise PolicyError(
                    "Gitee tag deletion requires a GiteeTagStore backed by Git refs"
                )
        for tag in plan.delete:
            release = by_tag[tag]
            print(f"[gitee-retention] deleting {tag} ({release.total_bytes} bytes)")
            client.delete_release(release.id)
            gitee_tags.delete_tag(tag)  # type: ignore[union-attr]
        for tag in orphan_tags:
            print(f"[gitee-retention] deleting orphan tag {tag}")
            gitee_tags.delete_tag(tag)  # type: ignore[union-attr]
    return {
        "protected": list(plan.protected),
        "incomplete": list(plan.incomplete),
        "delete": list(plan.delete),
        "orphan_tags": orphan_tags,
        "projected_bytes": plan.projected_bytes,
        "quota_bytes": plan.quota_bytes,
        "dry_run": dry_run,
    }


def _validate_gitee_release_row(
    row: dict,
    *,
    tag: str,
    version: str,
    target: str,
    commit: str,
    notes: str,
) -> None:
    problems: list[str] = []
    tag_name = str(row.get("tag_name") or "")
    name = str(row.get("name") or "")
    body = str(row.get("body") or "")
    expected_title = f"flashcli {version}"
    if tag_name != tag:
        problems.append(f"tag_name={tag_name!r} != {tag!r}")
    if name != expected_title:
        problems.append(f"name={name!r} != {expected_title!r}")
    if normalize_notes(body) != normalize_notes(notes):
        problems.append("release notes differ from the approved notes")
    if row.get("draft") is True or row.get("prerelease") is True:
        problems.append("release is draft/prerelease")
    target_commitish = str(row.get("target_commitish") or "")
    if target_commitish:
        allowed = {target, commit, f"refs/heads/{target}"}
        if target_commitish not in allowed:
            problems.append(
                f"target_commitish={target_commitish!r} not in {sorted(allowed)}"
            )
    if problems:
        raise PolicyError(
            "existing Gitee release metadata conflicts with the approved release: "
            + "; ".join(problems)
        )


def _verify_staged_attachments(
    client: GiteeClient,
    release: Release,
    assets_dir: Path,
    cache: dict[str, str],
    cache_path: Path,
) -> None:
    expected = {
        name: (asset.size, asset.sha256)
        for name, asset in staged_assets(assets_dir).items()
    }
    names = [item.name for item in release.attachments]
    if len(names) != len(set(names)):
        raise PolicyError("Gitee release has duplicate attachment names")
    actual = {
        item.name: (item.size, _remote_sha256(client, release, item, cache))
        for item in release.attachments
    }
    missing = sorted(set(expected) - set(actual))
    extra = sorted(set(actual) - set(expected))
    wrong = sorted(
        name
        for name in set(expected) & set(actual)
        if expected[name] != actual[name]
    )
    _save_cache_best_effort(cache_path, cache)
    if missing or extra or wrong:
        raise PolicyError(
            "Gitee attachment verification failed: "
            f"missing={missing} extra={extra} mismatch={wrong}"
        )


def publish_release(
    client: GiteeClient,
    *,
    repo: str,
    github_repo: str,
    github_token: str,
    current_tag: str,
    version: str,
    target: str,
    commit: str,
    assets_dir: Path,
    notes: str,
    git_root: Path,
    gitee_remote: str,
    token: str,
    verify_cache_path: Path,
    quota: int,
    safety: int,
) -> dict:
    if not token:
        raise PolicyError("GITEE_TOKEN is required to publish the Gitee release")
    if not github_repo:
        raise PolicyError("GitHub repository is required for Gitee retention preflight")
    expected = staged_assets(assets_dir)
    tag_store = GiteeTagStore(git_root, gitee_remote, token)

    # Validate an existing current release before any retention deletion so a
    # metadata conflict fails closed without changing remote history.
    current_row = client.get_release_by_tag(current_tag)
    if current_row is not None:
        _validate_gitee_release_row(
            current_row,
            tag=current_tag,
            version=version,
            target=target,
            commit=commit,
            notes=notes,
        )
    # Verify/synchronize the annotated tag before any destructive retention so
    # a tag conflict fails closed without deleting remote history.
    tag_store.ensure_tag(current_tag, commit, notes)
    print(f"[ok] Gitee tag {current_tag} verified")
    print(f"Gitee: planning dynamic retention for {current_tag} ...")
    retention = apply_retention(
        client,
        current_tag=current_tag,
        assets_dir=assets_dir,
        quota=quota,
        safety=safety,
        dry_run=False,
        github_repo=github_repo,
        github_token=github_token,
        verify_cache_path=verify_cache_path,
        gitee_tags=tag_store,
    )

    row = client.get_release_by_tag(current_tag)
    if row is None:
        print(f"Gitee: creating release {current_tag} ...")
        client.create_release(
            tag=current_tag,
            name=f"flashcli {version}",
            body=notes,
            target_commitish=target,
        )
        row = client.get_release_by_tag(current_tag)
        if row is None:
            raise PolicyError(f"Gitee release {current_tag} missing after creation")
    _validate_gitee_release_row(
        row,
        tag=current_tag,
        version=version,
        target=target,
        commit=commit,
        notes=notes,
    )
    release_id = int(row["id"])
    existing = {}
    for attachment in client.list_attachments(release_id):
        if attachment.name in existing:
            raise PolicyError(
                f"Gitee release {current_tag} has duplicate attachment {attachment.name!r}"
            )
        existing[attachment.name] = attachment
    for name in sorted(expected):
        attachment = existing.get(name)
        path = assets_dir / name
        if attachment is not None:
            if attachment.size != expected[name].size:
                raise PolicyError(
                    f"Gitee attachment {name!r} has size {attachment.size}, "
                    f"expected {expected[name].size}; refusing to overwrite published history"
                )
            print(f"  [ok] gitee <= {name} (already present)")
            continue
        client.upload_attachment(release_id, path)
        print(f"  [ok] gitee <= {name}")

    final_row = client.get_release_by_tag(current_tag)
    if final_row is None:
        raise PolicyError(f"Gitee release {current_tag} disappeared during verification")
    _validate_gitee_release_row(
        final_row,
        tag=current_tag,
        version=version,
        target=target,
        commit=commit,
        notes=notes,
    )
    final_release = Release(release_id, current_tag, client.list_attachments(release_id))
    cache = _load_verification_cache(verify_cache_path)
    _verify_staged_attachments(client, final_release, assets_dir, cache, verify_cache_path)
    print(f"[ok] Gitee {current_tag} ({repo})")
    return {
        "retention": retention,
        "release_id": release_id,
        "tag": current_tag,
    }


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    if argv and argv[0] == "verify-attachments":
        parser = argparse.ArgumentParser()
        parser.add_argument("command")
        parser.add_argument("--repo", required=True)
        parser.add_argument("--release-id", required=True, type=int)
        parser.add_argument("--assets-dir", required=True, type=Path)
        parser.add_argument("--verify-cache", type=Path)
        args = parser.parse_args(argv)
        token = os.environ.get("GITEE_TOKEN", "").strip()
        if not token:
            print("error: GITEE_TOKEN is required", file=sys.stderr)
            return 1
        try:
            client = GiteeClient(args.repo, token)
            release = next(
                (item for item in client.list_releases() if item.id == args.release_id),
                None,
            )
            if release is None:
                raise PolicyError("Gitee release disappeared during verification")
            cache_path = args.verify_cache or (
                default_cache_root(ROOT) / "gitee-verification.json"
            )
            cache = _load_verification_cache(cache_path)
            _verify_staged_attachments(
                client, release, args.assets_dir, cache, cache_path
            )
        except (PolicyError, PublishError, TagError, ReleaseHTTPError, OSError, ValueError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 1
        print("Gitee release attachments: complete")
        return 0
    if argv and argv[0] == "list-attachments":
        parser = argparse.ArgumentParser()
        parser.add_argument("command")
        parser.add_argument("--repo", required=True)
        parser.add_argument("--release-id", required=True, type=int)
        args = parser.parse_args(argv)
        token = os.environ.get("GITEE_TOKEN", "").strip()
        if not token:
            print("error: GITEE_TOKEN is required", file=sys.stderr)
            return 1
        try:
            rows = GiteeClient(args.repo, token).list_attachments(args.release_id)
        except (PolicyError, PublishError, TagError, ReleaseHTTPError, OSError, ValueError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 1
        for item in sorted(rows, key=lambda row: row.name):
            print(f"{item.name}\t{item.size}")
        return 0
    if argv and argv[0] == "publish":
        parser = argparse.ArgumentParser()
        parser.add_argument("command")
        parser.add_argument("--repo", required=True)
        parser.add_argument("--github-repo", required=True)
        parser.add_argument("--current-tag", required=True)
        parser.add_argument("--version", required=True)
        parser.add_argument("--target", required=True)
        parser.add_argument("--commit", required=True)
        parser.add_argument("--assets-dir", required=True, type=Path)
        parser.add_argument("--git-root", required=True, type=Path)
        parser.add_argument("--gitee-remote", default="")
        parser.add_argument("--notes-file", default="")
        parser.add_argument("--notes-body", default="")
        parser.add_argument(
            "--quota-bytes",
            type=int,
            default=int(os.environ.get("GITEE_QUOTA_BYTES", DEFAULT_QUOTA)),
        )
        parser.add_argument(
            "--safety-bytes",
            type=int,
            default=int(os.environ.get("GITEE_QUOTA_SAFETY_BYTES", DEFAULT_SAFETY)),
        )
        parser.add_argument("--verify-cache", type=Path)
        args = parser.parse_args(argv)
        token = os.environ.get("GITEE_TOKEN", "").strip()
        if not token:
            print("error: GITEE_TOKEN is required", file=sys.stderr)
            return 1
        notes = args.notes_body
        if args.notes_file:
            notes = Path(args.notes_file).read_text(encoding="utf-8")
        try:
            remote = args.gitee_remote or gitee_remote_url(args.repo)
            cache_path = args.verify_cache or (
                default_cache_root(ROOT) / "gitee-verification.json"
            )
            client = GiteeClient(args.repo, token)
            result = publish_release(
                client,
                repo=args.repo,
                github_repo=args.github_repo,
                github_token=os.environ.get("GITHUB_TOKEN")
                or os.environ.get("GH_TOKEN")
                or "",
                current_tag=args.current_tag,
                version=args.version,
                target=args.target,
                commit=args.commit,
                assets_dir=args.assets_dir,
                notes=notes,
                git_root=args.git_root,
                gitee_remote=remote,
                token=token,
                verify_cache_path=cache_path,
                quota=args.quota_bytes,
                safety=args.safety_bytes,
            )
        except (PolicyError, PublishError, TagError, ReleaseHTTPError, OSError, ValueError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 1
        print(json.dumps(result, sort_keys=True))
        return 0
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--current-tag", required=True)
    parser.add_argument("--assets-dir", type=Path, required=True)
    parser.add_argument("--quota-bytes", type=int, default=int(os.environ.get("GITEE_QUOTA_BYTES", DEFAULT_QUOTA)))
    parser.add_argument("--safety-bytes", type=int, default=int(os.environ.get("GITEE_QUOTA_SAFETY_BYTES", DEFAULT_SAFETY)))
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--github-repo", default=os.environ.get("GH_REPO", ""))
    parser.add_argument("--verify-cache", type=Path)
    parser.add_argument("--git-root", type=Path, default=ROOT)
    parser.add_argument("--gitee-remote", default="")
    args = parser.parse_args(argv)
    token = os.environ.get("GITEE_TOKEN", "").strip()
    if not token:
        print("error: GITEE_TOKEN is required", file=sys.stderr)
        return 1
    if not args.github_repo:
        print(
            "error: --github-repo (or GH_REPO) is required to verify retention against "
            "the GitHub release manifest",
            file=sys.stderr,
        )
        return 1
    try:
        remote = args.gitee_remote or gitee_remote_url(args.repo)
        gitee_tags = None if args.dry_run else GiteeTagStore(args.git_root, remote, token)
        result = apply_retention(
            GiteeClient(args.repo, token),
            current_tag=args.current_tag,
            assets_dir=args.assets_dir,
            quota=args.quota_bytes,
            safety=args.safety_bytes,
            dry_run=args.dry_run,
            github_repo=args.github_repo,
            github_token=os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN") or "",
            verify_cache_path=args.verify_cache,
            gitee_tags=gitee_tags,
        )
    except (PolicyError, PublishError, TagError, ReleaseHTTPError, OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
