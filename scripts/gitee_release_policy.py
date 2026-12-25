#!/usr/bin/env python3
"""Gitee Release attachment retention and idempotency helpers."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from typing import Callable, Iterable


API_ROOT = "https://gitee.com/api/v5/repos"
DEFAULT_KEEP = 3
HOST_TAG_RE = re.compile(r"^v(\d+)\.(\d+)\.(\d+)\.(\d{8})$")


class GiteeAPIError(RuntimeError):
    pass


def is_host_release(tag: str) -> bool:
    return HOST_TAG_RE.fullmatch(tag or "") is not None


def host_version_key(tag: str) -> tuple[int, int, int, int]:
    match = HOST_TAG_RE.fullmatch(tag)
    if match is None:
        raise ValueError(f"not a flashcli host release tag: {tag!r}")
    return tuple(int(part) for part in match.groups())


def retained_host_tags(tags: Iterable[str], current_tag: str, keep: int = DEFAULT_KEEP) -> set[str]:
    """Return the newest host tags, always keeping at least three and the current tag."""
    if not is_host_release(current_tag):
        raise ValueError(f"not a flashcli host release tag: {current_tag!r}")
    candidates = {tag for tag in tags if is_host_release(tag)}
    candidates.add(current_tag)
    limit = max(DEFAULT_KEEP, int(keep))
    return set(sorted(candidates, key=host_version_key, reverse=True)[:limit])


@dataclass(frozen=True)
class Attachment:
    id: int
    name: str
    size: int


class GiteeClient:
    def __init__(self, repo: str, token: str, *, timeout: float = 30.0):
        if not repo or "/" not in repo:
            raise ValueError("Gitee repo must be OWNER/REPO")
        if not token:
            raise ValueError("GITEE_TOKEN is required")
        self.base = f"{API_ROOT}/{repo}"
        self.token = token
        self.timeout = timeout

    def _request(self, method: str, path: str, **params: object):
        query = urllib.parse.urlencode({**params, "access_token": self.token})
        url = f"{self.base}{path}?{query}"
        request = urllib.request.Request(
            url,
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
                raise GiteeAPIError(f"Gitee {method} {path}: HTTP {exc.code}{detail}") from None
            except (urllib.error.URLError, TimeoutError) as exc:
                if attempt < 3:
                    time.sleep(2**attempt)
                    continue
                raise GiteeAPIError(f"Gitee {method} {path}: {exc}") from None
        raise AssertionError("unreachable")

    def list_releases(self) -> list[dict]:
        releases: list[dict] = []
        for page in range(1, 100):
            batch = self._request("GET", "/releases", page=page, per_page=100)
            if not batch:
                break
            if not isinstance(batch, list):
                raise GiteeAPIError("Gitee release list response is not an array")
            releases.extend(item for item in batch if isinstance(item, dict))
            if len(batch) < 100:
                break
        return releases

    def list_attachments(self, release_id: int) -> list[Attachment]:
        rows = self._request("GET", f"/releases/{release_id}/attach_files") or []
        if not isinstance(rows, list):
            raise GiteeAPIError("Gitee attachment list response is not an array")
        return [
            Attachment(id=int(row["id"]), name=str(row["name"]), size=int(row["size"]))
            for row in rows
            if isinstance(row, dict) and "id" in row and "name" in row and "size" in row
        ]

    def delete_attachment(self, release_id: int, attachment_id: int) -> None:
        self._request("DELETE", f"/releases/{release_id}/attach_files/{attachment_id}")


def prune_old_attachments(
    client: GiteeClient,
    current_tag: str,
    *,
    keep: int = DEFAULT_KEEP,
    emit: Callable[[str], None] = print,
) -> dict:
    """Delete attachments from older flashcli releases, preserving other release families."""
    releases = client.list_releases()
    host_releases = [
        release
        for release in releases
        if isinstance(release.get("tag_name"), str) and is_host_release(release["tag_name"])
    ]
    keep_tags = retained_host_tags(
        (str(release["tag_name"]) for release in host_releases), current_tag, keep
    )
    deleted = 0
    removed_tags: list[str] = []
    for release in host_releases:
        tag = str(release["tag_name"])
        if tag in keep_tags:
            continue
        release_id = int(release["id"])
        attachments = client.list_attachments(release_id)
        for attachment in attachments:
            client.delete_attachment(release_id, attachment.id)
            deleted += 1
        if attachments:
            removed_tags.append(tag)
            emit(f"[gitee-retention] {tag}: removed {len(attachments)} attachment(s)")
    kept = ", ".join(sorted(keep_tags, key=host_version_key, reverse=True))
    emit(
        f"[gitee-retention] kept host releases: {kept}; "
        f"pruned {len(removed_tags)} release(s), {deleted} attachment(s)"
    )
    return {"kept": sorted(keep_tags), "removed_tags": removed_tags, "removed_attachments": deleted}


def _token() -> str:
    token = os.environ.get("GITEE_TOKEN", "").strip()
    if not token:
        raise GiteeAPIError("GITEE_TOKEN is required")
    return token


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)

    prune = sub.add_parser("prune", help="remove attachments from old flashcli releases")
    prune.add_argument("--repo", required=True)
    prune.add_argument("--current-tag", required=True)
    prune.add_argument("--keep", type=int, default=DEFAULT_KEEP)

    listing = sub.add_parser("list-attachments", help="print NAME<TAB>SIZE for a release")
    listing.add_argument("--repo", required=True)
    listing.add_argument("--release-id", required=True, type=int)

    args = parser.parse_args(argv)
    try:
        client = GiteeClient(args.repo, _token())
        if args.command == "prune":
            prune_old_attachments(client, args.current_tag, keep=args.keep)
        else:
            for attachment in sorted(client.list_attachments(args.release_id), key=lambda item: item.name):
                print(f"{attachment.name}\t{attachment.size}")
    except (GiteeAPIError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
