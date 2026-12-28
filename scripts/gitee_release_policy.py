#!/usr/bin/env python3
"""Dynamic Gitee FlashCLI release retention based on complete versions and quota."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from pathlib import Path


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
        if name != "sha256sums.txt" and checksum_hashes.get(name) != expected_sha:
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
    def __init__(self, repo: str, token: str, *, timeout: float = 30.0):
        self.base = f"{API_ROOT}/{repo}"
        self.token = token
        self.timeout = timeout

    def _request(self, method: str, path: str, **params: object):
        query = urllib.parse.urlencode({**params, "access_token": self.token})
        request = urllib.request.Request(
            f"{self.base}{path}?{query}",
            method=method,
            headers={"Accept": "application/json", "User-Agent": "flashcli-release"},
        )
        for attempt in range(4):
            try:
                with urllib.request.urlopen(request, timeout=self.timeout) as response:
                    raw = response.read()
                return json.loads(raw.decode("utf-8")) if raw else None
            except urllib.error.HTTPError as exc:
                raw = exc.read()
                message = ""
                try:
                    body = json.loads(raw.decode("utf-8", "replace"))
                    message = str(body.get("message", "")) if isinstance(body, dict) else ""
                except ValueError:
                    pass
                retryable = exc.code == 429 or exc.code >= 500 or (
                    exc.code == 403 and ("rate" in message.lower() or "limit" in message.lower())
                )
                if retryable and attempt < 3:
                    time.sleep(2**attempt)
                    continue
                detail = f": {message}" if message else ""
                raise PolicyError(f"Gitee {method} {path}: HTTP {exc.code}{detail}") from None
            except (urllib.error.URLError, TimeoutError) as exc:
                if attempt < 3:
                    time.sleep(2**attempt)
                    continue
                raise PolicyError(f"Gitee {method} {path}: {exc}") from None
        raise AssertionError("unreachable")

    def list_releases(self) -> list[Release]:
        rows: list[dict] = []
        for page in range(1, 100):
            batch = self._request("GET", "/releases", page=page, per_page=100)
            if not batch:
                break
            rows.extend(item for item in batch if isinstance(item, dict))
            if len(batch) < 100:
                break
        result = []
        for row in rows:
            if "id" not in row or not isinstance(row.get("tag_name"), str):
                continue
            result.append(Release(int(row["id"]), row["tag_name"], self.list_attachments(int(row["id"]))))
        return result

    def list_attachments(self, release_id: int) -> tuple[Attachment, ...]:
        rows = self._request("GET", f"/releases/{release_id}/attach_files") or []
        return tuple(
            Attachment(int(row["id"]), str(row["name"]), int(row["size"]))
            for row in rows
            if isinstance(row, dict) and all(key in row for key in ("id", "name", "size"))
        )

    def download(self, url: str) -> bytes:
        request = urllib.request.Request(url, headers={"User-Agent": "flashcli-release"})
        with urllib.request.urlopen(request, timeout=self.timeout) as response:
            return response.read()

    def download_digest(self, release: Release, attachment: Attachment) -> str:
        repo_path = self.base.removeprefix(API_ROOT).strip("/")
        url = (
            f"https://gitee.com/{repo_path}/releases/download/"
            f"{release.tag}/{urllib.parse.quote(attachment.name)}"
        )
        digest = hashlib.sha256()
        request = urllib.request.Request(url, headers={"User-Agent": "flashcli-release"})
        with urllib.request.urlopen(request, timeout=self.timeout) as response:
            while True:
                chunk = response.read(1024 * 1024)
                if not chunk:
                    break
                digest.update(chunk)
        return digest.hexdigest()

    def delete_release(self, release_id: int) -> None:
        self._request("DELETE", f"/releases/{release_id}")

    def delete_tag(self, tag: str) -> None:
        self._request("DELETE", f"/tags/{urllib.parse.quote(tag, safe='')}")


class GitHubClient:
    def __init__(self, repo: str, token: str = "", *, timeout: float = 30.0):
        self.repo = repo
        self.token = token
        self.timeout = timeout

    def list_assets(self) -> dict[str, dict[str, tuple[int, str]]]:
        def download(url: str) -> bytes:
            request = urllib.request.Request(
                url,
                headers={
                    "User-Agent": "flashcli-release",
                    **({"Authorization": f"Bearer {self.token}"} if self.token else {}),
                },
            )
            try:
                with urllib.request.urlopen(request, timeout=self.timeout) as response:
                    return response.read()
            except (urllib.error.URLError, TimeoutError) as exc:
                raise PolicyError(f"cannot download GitHub checksum asset: {exc}") from exc

        result: dict[str, dict[str, tuple[int, str]]] = {}
        for page in range(1, 100):
            request = urllib.request.Request(
                f"https://api.github.com/repos/{self.repo}/releases?per_page=100&page={page}",
                headers={
                    "Accept": "application/vnd.github+json",
                    "User-Agent": "flashcli-release",
                    **({"Authorization": f"Bearer {self.token}"} if self.token else {}),
                },
            )
            try:
                with urllib.request.urlopen(request, timeout=self.timeout) as response:
                    rows = json.loads(response.read().decode("utf-8"))
            except (urllib.error.URLError, TimeoutError, ValueError) as exc:
                raise PolicyError(f"cannot read GitHub release manifest: {exc}") from exc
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
                    digest = str(asset.get("digest") or "")
                    if digest.startswith("sha256:"):
                        digest = digest.split(":", 1)[1]
                    raw_assets[name] = (
                        int(asset.get("size") or 0),
                        digest.lower(),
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
                        digest = checksum_digest if name == "sha256sums.txt" else checksum_hashes.get(name, "")
                    assets[name] = (size, digest)
                result[str(row["tag_name"])] = assets
            if len(rows) < 100:
                break
        return result


def _asset_sizes(directory: Path) -> dict[str, int]:
    return {
        path.name: path.stat().st_size
        for path in sorted(directory.iterdir())
        if path.is_file() and path.name != "release.json"
    }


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
    except (urllib.error.URLError, TimeoutError):
        return None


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
        cache_override = os.environ.get("FLASHCLI_RELEASE_CACHE", "").strip()
        if cache_override:
            cache_root = Path(cache_override).expanduser()
        elif os.name == "nt":
            cache_root = (
                Path(os.environ.get("LOCALAPPDATA") or Path.home() / "AppData" / "Local")
                / "flashcli"
                / "release-cache"
            )
        else:
            cache_root = (
                Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")
                / "flashcli"
                / "release-cache"
            )
        verify_cache_path = cache_root / "gitee-verification.json"
    cache = _load_verification_cache(verify_cache_path)

    # Retrying a partially uploaded current version must prove every existing
    # attachment matches the staged file before any retention deletion/upload.
    current = next((item for item in releases if item.tag == current_tag), None)
    if current is not None:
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
        releases = verified
        _save_verification_cache(verify_cache_path, cache)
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
    for tag in plan.delete:
        release = by_tag[tag]
        print(f"[gitee-retention] {'would delete' if dry_run else 'deleting'} {tag} ({release.total_bytes} bytes)")
        if not dry_run:
            client.delete_release(release.id)
            client.delete_tag(tag)
    return {
        "protected": list(plan.protected),
        "incomplete": list(plan.incomplete),
        "delete": list(plan.delete),
        "projected_bytes": plan.projected_bytes,
        "quota_bytes": plan.quota_bytes,
        "dry_run": dry_run,
    }


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    if argv and argv[0] == "verify-attachments":
        parser = argparse.ArgumentParser()
        parser.add_argument("command")
        parser.add_argument("--repo", required=True)
        parser.add_argument("--release-id", required=True, type=int)
        parser.add_argument("--assets-dir", required=True, type=Path)
        args = parser.parse_args(argv)
        token = os.environ.get("GITEE_TOKEN", "").strip()
        if not token:
            print("error: GITEE_TOKEN is required", file=sys.stderr)
            return 1
        try:
            client = GiteeClient(args.repo, token)
            remote = {item.name: item.size for item in client.list_attachments(args.release_id)}
            local = _asset_sizes(args.assets_dir)
            if remote != local:
                missing = sorted(set(local) - set(remote))
                extra = sorted(set(remote) - set(local))
                wrong = sorted(name for name in set(local) & set(remote) if local[name] != remote[name])
                raise PolicyError(
                    f"Gitee attachment set is incomplete: missing={missing} extra={extra} size_mismatch={wrong}"
                )
            release = next((item for item in client.list_releases() if item.id == args.release_id), None)
            if release is None:
                raise PolicyError("Gitee release disappeared during verification")
            checksum_attachment = next(item for item in release.attachments if item.name == "sha256sums.txt")
            actual_sum = client.download_digest(release, checksum_attachment)
            expected_sum = hashlib.sha256((args.assets_dir / "sha256sums.txt").read_bytes()).hexdigest()
            if actual_sum != expected_sum:
                raise PolicyError("Gitee sha256sums.txt differs from the staged checksum manifest")
        except (PolicyError, OSError, ValueError) as exc:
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
        except (PolicyError, OSError, ValueError) as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 1
        for item in sorted(rows, key=lambda row: row.name):
            print(f"{item.name}\t{item.size}")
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
    args = parser.parse_args(argv)
    token = os.environ.get("GITEE_TOKEN", "").strip()
    if not token:
        print("error: GITEE_TOKEN is required", file=sys.stderr)
        return 1
    try:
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
        )
    except (PolicyError, OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
