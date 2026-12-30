#!/usr/bin/env python3
"""Canonical release asset verification and idempotent GitHub publication."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import urllib.parse
from dataclasses import dataclass
from pathlib import Path

import release_http


class PublishError(RuntimeError):
    pass


@dataclass(frozen=True)
class Asset:
    name: str
    size: int
    sha256: str


def normalize_sha256(value: str) -> str:
    text = (value or "").strip().lower()
    if text.startswith("sha256:"):
        text = text[len("sha256:") :]
    return text


def _valid_sha256(value: str) -> bool:
    return len(value) == 64 and all(ch in "0123456789abcdef" for ch in value)


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def staged_assets(stage: Path) -> dict[str, Asset]:
    result: dict[str, Asset] = {}
    for path in sorted(stage.iterdir()):
        if not path.is_file() or path.name == "release.json":
            continue
        result[path.name] = Asset(path.name, path.stat().st_size, file_sha256(path))
    if not result:
        raise PublishError(f"no staged release assets found in {stage}")
    return result


def normalize_notes(value: str) -> str:
    return value.replace("\r\n", "\n").replace("\r", "\n").strip()


def asset_differences(
    expected: dict[str, Asset],
    actual: dict[str, Asset],
) -> tuple[list[str], list[str], list[str]]:
    missing = sorted(set(expected) - set(actual))
    extra = sorted(set(actual) - set(expected))
    mismatched: list[str] = []
    for name in sorted(set(expected) & set(actual)):
        want = expected[name]
        got = actual[name]
        if (
            want.size != got.size
            or not _valid_sha256(got.sha256)
            or want.sha256 != got.sha256
        ):
            mismatched.append(name)
    return missing, extra, mismatched


def _describe_assets(expected: dict[str, Asset], actual: dict[str, Asset]) -> str:
    missing, extra, mismatched = asset_differences(expected, actual)
    details: list[str] = []
    if missing:
        details.append(f"missing={missing}")
    if extra:
        details.append(f"extra={extra}")
    if mismatched:
        changed = []
        for name in mismatched:
            want = expected[name]
            got = actual[name]
            if not _valid_sha256(got.sha256):
                changed.append(f"{name}(missing-digest)")
            else:
                changed.append(f"{name}(size {want.size}->{got.size}, sha256 mismatch)")
        details.append(f"mismatched={changed}")
    return "; ".join(details)


def validate_release_metadata(
    *,
    tag: str,
    version: str,
    target: str,
    commit: str,
    notes: str,
    tag_name: str,
    target_commitish: str,
    draft: bool,
    prerelease: bool,
    name: str,
    body: str,
) -> None:
    expected_title = f"flashcli {version}"
    allowed_targets = {target, commit, f"refs/heads/{target}"}
    problems: list[str] = []
    if tag_name != tag:
        problems.append(f"tag={tag_name!r} != {tag!r}")
    if target_commitish not in allowed_targets:
        problems.append(
            f"target_commitish={target_commitish!r} not in {sorted(allowed_targets)}"
        )
    if draft:
        problems.append("release is a draft")
    if prerelease:
        problems.append("release is a prerelease")
    if name != expected_title:
        problems.append(f"title={name!r} != {expected_title!r}")
    if normalize_notes(body) != normalize_notes(notes):
        problems.append("release notes differ from the approved notes")
    if problems:
        raise PublishError(
            "existing release metadata conflicts with the approved release: "
            + "; ".join(problems)
        )


def _asset_from_mapping(name: str, size: object, digest: object) -> Asset:
    return Asset(
        name=name,
        size=int(size or 0),
        sha256=normalize_sha256(str(digest or "")),
    )


def _validate_existing_assets(expected: dict[str, Asset], actual: dict[str, Asset], *, label: str) -> list[str]:
    missing, extra, mismatched = asset_differences(expected, actual)
    if extra or mismatched:
        raise PublishError(
            f"{label} assets conflict with the staged release; refusing to overwrite "
            f"published history: {_describe_assets(expected, actual)}"
        )
    return missing


def _validate_final_assets(expected: dict[str, Asset], actual: dict[str, Asset], *, label: str) -> None:
    missing, extra, mismatched = asset_differences(expected, actual)
    if missing or extra or mismatched:
        raise PublishError(
            f"{label} release verification failed: {_describe_assets(expected, actual)}"
        )


# --- GitHub via gh CLI -----------------------------------------------------


def _gh_run(args: list[str], *, check: bool = True) -> subprocess.CompletedProcess[str]:
    proc = subprocess.run(
        ["gh", *args],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=600.0,
    )
    if check and proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise PublishError(f"gh {' '.join(args[:2])} failed: {detail[:500]}")
    return proc


def _gh_release_state(repo: str, tag: str) -> dict | None:
    proc = _gh_run(
        [
            "release",
            "view",
            tag,
            "--repo",
            repo,
            "--json",
            "tagName,targetCommitish,isDraft,isPrerelease,name,body,assets",
        ],
        check=False,
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        lowered = detail.lower()
        if "not found" in lowered or "404" in lowered or "release not found" in lowered:
            return None
        raise PublishError(f"cannot read GitHub release {tag}: {detail[:500]}")
    try:
        data = json.loads(proc.stdout)
    except ValueError as exc:
        raise PublishError(f"invalid GitHub release JSON for {tag}: {exc}") from None
    if not isinstance(data, dict):
        raise PublishError(f"unexpected GitHub release payload for {tag}")
    assets = {}
    for item in data.get("assets") or []:
        if not isinstance(item, dict) or not item.get("name"):
            continue
        name = str(item["name"])
        if name in assets:
            raise PublishError(f"GitHub release {tag} has duplicate asset {name!r}")
        digest = normalize_sha256(str(item.get("digest") or ""))
        if not digest and item.get("url"):
            try:
                digest = release_http.download_digest(
                    str(item["url"]),
                    headers={"User-Agent": "flashcli-release"},
                )
            except release_http.ReleaseHTTPError as exc:
                raise PublishError(f"cannot verify GitHub asset {name}: {exc}") from None
        assets[name] = _asset_from_mapping(name, item.get("size"), digest)
    return {
        "id": data.get("databaseId"),
        "tag_name": str(data.get("tagName") or ""),
        "target_commitish": str(data.get("targetCommitish") or ""),
        "draft": bool(data.get("isDraft")),
        "prerelease": bool(data.get("isPrerelease")),
        "name": str(data.get("name") or ""),
        "body": str(data.get("body") or ""),
        "assets": assets,
    }


def _validate_github_state(
    state: dict,
    *,
    repo: str,
    tag: str,
    version: str,
    target: str,
    commit: str,
    notes: str,
    expected: dict[str, Asset],
    final: bool,
) -> list[str]:
    validate_release_metadata(
        tag=tag,
        version=version,
        target=target,
        commit=commit,
        notes=notes,
        tag_name=state["tag_name"],
        target_commitish=state["target_commitish"],
        draft=state["draft"],
        prerelease=state["prerelease"],
        name=state["name"],
        body=state["body"],
    )
    if final:
        _validate_final_assets(expected, state["assets"], label="GitHub")
        return []
    return _validate_existing_assets(expected, state["assets"], label="GitHub")


def _publish_github_gh(
    *,
    repo: str,
    tag: str,
    version: str,
    target: str,
    commit: str,
    stage: Path,
    notes: str,
    notes_file: Path | None,
    expected: dict[str, Asset],
) -> None:
    state = _gh_release_state(repo, tag)
    asset_paths = {path.name: path for path in sorted(stage.iterdir()) if path.is_file() and path.name != "release.json"}
    if state is None:
        print(f"GitHub: gh release {tag} ...")
        args = ["release", "create", tag, *[str(asset_paths[name]) for name in sorted(asset_paths)]]
        args += ["--repo", repo, "--title", f"flashcli {version}"]
        if notes_file is not None:
            args += ["--notes-file", str(notes_file)]
        else:
            args += ["--notes", notes]
        _gh_run(args)
        for name in sorted(asset_paths):
            print(f"  [ok] github <= {name}")
    else:
        missing = _validate_github_state(
            state,
            repo=repo,
            tag=tag,
            version=version,
            target=target,
            commit=commit,
            notes=notes,
            expected=expected,
            final=False,
        )
        for name in sorted(set(expected) - set(missing)):
            print(f"  [ok] github <= {name} (already present)")
        for name in missing:
            _gh_run(["release", "upload", tag, str(asset_paths[name]), "--repo", repo])
            print(f"  [ok] github <= {name}")
    final_state = _gh_release_state(repo, tag)
    if final_state is None:
        raise PublishError(f"GitHub release {tag} disappeared during verification")
    _validate_github_state(
        final_state,
        repo=repo,
        tag=tag,
        version=version,
        target=target,
        commit=commit,
        notes=notes,
        expected=expected,
        final=True,
    )
    print(f"[ok] GitHub {tag}")


# --- GitHub via REST API ---------------------------------------------------


def _github_api_headers(token: str) -> dict[str, str]:
    return {
        "Accept": "application/vnd.github+json",
        "User-Agent": "flashcli-release",
        "Authorization": f"Bearer {token}",
    }


def _github_api_state(
    repo: str,
    tag: str,
    token: str,
    *,
    allow_download: bool = True,
) -> dict | None:
    api = f"https://api.github.com/repos/{repo}"
    headers = _github_api_headers(token)
    try:
        data = release_http.request_json(
            f"{api}/releases/tags/{urllib.parse.quote(tag, safe='')}",
            headers=headers,
        )
    except release_http.ReleaseHTTPError as exc:
        if exc.status_code == 404:
            return None
        raise PublishError(str(exc)) from None
    if not isinstance(data, dict):
        raise PublishError(f"unexpected GitHub release payload for {tag}")
    assets: dict[str, Asset] = {}
    for item in data.get("assets") or []:
        if not isinstance(item, dict) or not item.get("name"):
            continue
        name = str(item["name"])
        if name in assets:
            raise PublishError(f"GitHub release {tag} has duplicate asset {name!r}")
        digest = normalize_sha256(str(item.get("digest") or ""))
        if not digest and allow_download and item.get("browser_download_url"):
            try:
                digest = release_http.download_digest(
                    str(item["browser_download_url"]),
                    # Release asset downloads are public and redirect to a CDN;
                    # never forward the API bearer token across that redirect.
                    headers={"User-Agent": "flashcli-release"},
                )
            except release_http.ReleaseHTTPError as exc:
                raise PublishError(f"cannot verify GitHub asset {name}: {exc}") from None
        assets[name] = Asset(name, int(item.get("size") or 0), digest)
    return {
        "id": int(data.get("id") or 0),
        "tag_name": str(data.get("tag_name") or ""),
        "target_commitish": str(data.get("target_commitish") or ""),
        "draft": bool(data.get("draft")),
        "prerelease": bool(data.get("prerelease")),
        "name": str(data.get("name") or ""),
        "body": str(data.get("body") or ""),
        "assets": assets,
    }


def _publish_github_api(
    *,
    repo: str,
    tag: str,
    version: str,
    target: str,
    commit: str,
    stage: Path,
    notes: str,
    expected: dict[str, Asset],
    token: str,
) -> None:
    api = f"https://api.github.com/repos/{repo}"
    headers = _github_api_headers(token)
    state = _github_api_state(repo, tag, token)
    asset_paths = {path.name: path for path in sorted(stage.iterdir()) if path.is_file() and path.name != "release.json"}
    if state is None:
        print(f"GitHub: API release {tag} ...")
        payload = json.dumps(
            {
                "tag_name": tag,
                "target_commitish": target,
                "name": f"flashcli {version}",
                "body": notes,
                "draft": False,
                "prerelease": False,
            }
        ).encode("utf-8")
        try:
            created = release_http.request_json(
                f"{api}/releases",
                method="POST",
                headers={**headers, "Content-Type": "application/json"},
                data=payload,
            )
        except release_http.ReleaseHTTPError as exc:
            raise PublishError(f"GitHub create release failed: {exc}") from None
        if not isinstance(created, dict) or not created.get("id"):
            raise PublishError("GitHub create release response did not include an id")
        release_id = int(created["id"])
    else:
        missing = _validate_github_state(
            state,
            repo=repo,
            tag=tag,
            version=version,
            target=target,
            commit=commit,
            notes=notes,
            expected=expected,
            final=False,
        )
        release_id = state["id"]
        for name in sorted(set(expected) - set(missing)):
            print(f"  [ok] github <= {name} (already present)")
        for name in missing:
            _upload_github_asset(repo, release_id, asset_paths[name], token)
            print(f"  [ok] github <= {name}")
    if state is None:
        for name in sorted(asset_paths):
            _upload_github_asset(repo, release_id, asset_paths[name], token)
            print(f"  [ok] github <= {name}")
    final_state = _github_api_state(repo, tag, token)
    if final_state is None:
        raise PublishError(f"GitHub release {tag} disappeared during verification")
    _validate_github_state(
        final_state,
        repo=repo,
        tag=tag,
        version=version,
        target=target,
        commit=commit,
        notes=notes,
        expected=expected,
        final=True,
    )
    print(f"[ok] GitHub {tag}")


def _upload_github_asset(repo: str, release_id: int, path: Path, token: str) -> None:
    # API fallback uses the standard uploads host and authenticates via header.
    params = urllib.parse.urlencode({"name": path.name})
    data = path.read_bytes()
    headers = {
        "Accept": "application/vnd.github+json",
        "User-Agent": "flashcli-release",
        "Authorization": f"Bearer {token}",
        "Content-Type": "application/octet-stream",
    }
    try:
        release_http.request_json(
            f"https://uploads.github.com/repos/{repo}/releases/{release_id}/assets?{params}",
            method="POST",
            headers=headers,
            data=data,
            timeout=120.0,
        )
    except release_http.ReleaseHTTPError as exc:
        raise PublishError(f"GitHub upload failed for {path.name}: {exc}") from None


def publish_github(
    *,
    repo: str,
    tag: str,
    version: str,
    target: str,
    commit: str,
    stage: Path,
    notes: str,
    notes_file: Path | None,
    allow_single_host: bool,
) -> int:
    expected = staged_assets(stage)
    if shutil.which("gh"):
        _publish_github_gh(
            repo=repo,
            tag=tag,
            version=version,
            target=target,
            commit=commit,
            stage=stage,
            notes=notes,
            notes_file=notes_file,
            expected=expected,
        )
        return 0
    token = (os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN") or "").strip()
    if not token:
        if allow_single_host:
            print("[i] GitHub credential unavailable; skipped by explicit --allow-single-host")
            return 0
        raise PublishError(
            "GitHub credential unavailable (install/authenticate gh or set GITHUB_TOKEN)"
        )
    _publish_github_api(
        repo=repo,
        tag=tag,
        version=version,
        target=target,
        commit=commit,
        stage=stage,
        notes=notes,
        expected=expected,
        token=token,
    )
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    github = sub.add_parser("github")
    github.add_argument("--repo", required=True)
    github.add_argument("--tag", required=True)
    github.add_argument("--version", required=True)
    github.add_argument("--target", required=True)
    github.add_argument("--commit", required=True)
    github.add_argument("--stage", required=True, type=Path)
    github.add_argument("--notes-file", default="")
    github.add_argument("--notes-body", default="")
    github.add_argument("--allow-single-host", action="store_true")
    args = parser.parse_args(argv)
    try:
        if args.command == "github":
            notes_file = Path(args.notes_file) if args.notes_file else None
            notes = notes_file.read_text(encoding="utf-8") if notes_file else args.notes_body
            if not notes:
                notes = f"flashcli-go {args.version} (static binaries + sha256sums)"
            return publish_github(
                repo=args.repo,
                tag=args.tag,
                version=args.version,
                target=args.target,
                commit=args.commit,
                stage=args.stage,
                notes=notes,
                notes_file=notes_file,
                allow_single_host=args.allow_single_host,
            )
    except (PublishError, OSError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
