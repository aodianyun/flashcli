#!/usr/bin/env python3
"""Annotated tag verification and Gitee tag synchronization through Git refs."""

from __future__ import annotations

import argparse
import os
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path


class TagError(RuntimeError):
    pass


@dataclass(frozen=True)
class LocalTag:
    name: str
    object_type: str
    object_sha: str
    commit_sha: str
    message: str


@dataclass(frozen=True)
class RemoteTag:
    object_sha: str
    peeled_sha: str


def normalize_tag_message(value: str) -> str:
    return value.replace("\r\n", "\n").replace("\r", "\n").strip()


def _git(
    root: Path,
    args: list[str],
    *,
    env: dict[str, str] | None = None,
    input_text: str | None = None,
    timeout: float = 120.0,
) -> subprocess.CompletedProcess[str]:
    run_env = dict(os.environ)
    run_env["GIT_TERMINAL_PROMPT"] = "0"
    if env:
        run_env.update(env)
    return subprocess.run(
        ["git", "-C", str(root), *args],
        input=input_text,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=run_env,
        timeout=timeout,
    )


def _checked_git(
    root: Path,
    args: list[str],
    *,
    env: dict[str, str] | None = None,
    input_text: str | None = None,
    timeout: float = 120.0,
) -> str:
    proc = _git(root, args, env=env, input_text=input_text, timeout=timeout)
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise TagError(f"git {' '.join(args[:2])} failed: {detail[:300]}")
    return proc.stdout


def local_tag(root: Path, tag: str) -> LocalTag | None:
    ref = f"refs/tags/{tag}"
    verify = _git(root, ["rev-parse", "-q", "--verify", ref])
    if verify.returncode != 0:
        return None
    object_sha = verify.stdout.strip()
    object_type = _checked_git(root, ["cat-file", "-t", ref]).strip()
    commit_sha = _checked_git(root, ["rev-parse", f"{ref}^{{}}"]).strip()
    message = ""
    if object_type == "tag":
        message = _checked_git(
            root, ["for-each-ref", ref, "--format=%(contents)"]
        )
    return LocalTag(tag, object_type, object_sha, commit_sha, message)


def ensure_local_tag(
    root: Path,
    tag: str,
    commit: str,
    expected_message: str,
) -> tuple[LocalTag, bool]:
    existing = local_tag(root, tag)
    expected = normalize_tag_message(expected_message)
    if existing is None:
        proc = _git(
            root,
            ["tag", "-a", tag, commit, "-F", "-", "--cleanup=verbatim"],
            input_text=expected_message,
        )
        if proc.returncode != 0:
            detail = (proc.stderr or proc.stdout).strip()
            raise TagError(f"cannot create annotated tag {tag}: {detail[:300]}")
        created = local_tag(root, tag)
        if created is None:
            raise TagError(f"tag {tag} was not created")
        existing = created
        changed = True
    else:
        changed = False
        if existing.object_type != "tag":
            raise TagError(f"local tag {tag} is not an annotated tag")
        if existing.commit_sha != commit:
            raise TagError(
                f"local tag {tag} points to {existing.commit_sha}, not {commit}"
            )
        if normalize_tag_message(existing.message) != expected:
            raise TagError(
                f"local annotated tag {tag} message differs from the release notes"
            )
    if existing.object_type != "tag":
        raise TagError(f"local tag {tag} is not an annotated tag")
    if existing.commit_sha != commit:
        raise TagError(
            f"local tag {tag} points to {existing.commit_sha}, not {commit}"
        )
    if normalize_tag_message(existing.message) != expected:
        raise TagError(
            f"local annotated tag {tag} message differs from the release notes"
        )
    return existing, changed


def _parse_ls_remote(output: str, tag: str) -> RemoteTag | None:
    direct = ""
    peeled = ""
    direct_ref = f"refs/tags/{tag}"
    peeled_ref = f"refs/tags/{tag}^{{}}"
    for line in output.splitlines():
        fields = line.split("\t", 1)
        if len(fields) != 2:
            continue
        sha, ref = fields[0].strip(), fields[1].strip()
        if ref == direct_ref:
            direct = sha
        elif ref == peeled_ref:
            peeled = sha
    if not direct:
        return None
    return RemoteTag(direct, peeled or direct)


def _auth_config(remote: str, token: str) -> tuple[list[str], dict[str, str]]:
    if not token or not remote.startswith(("http://", "https://")):
        return [], {}
    helper = (
        "!f() { test \"$1\" = get || return 0; "
        "printf '%s\\n' 'username=oauth2' \"password=$GITEE_TOKEN\"; }; f"
    )
    return (
        ["-c", "credential.helper=", "-c", f"credential.helper={helper}"],
        {"GITEE_TOKEN": token},
    )


def remote_tag(
    root: Path,
    remote: str,
    tag: str,
    *,
    token: str = "",
) -> RemoteTag | None:
    auth_args, auth_env = _auth_config(remote, token)
    proc = _git(
        root,
        [*auth_args, "ls-remote", "--tags", remote, f"refs/tags/{tag}", f"refs/tags/{tag}^{{}}"],
        env=auth_env,
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise TagError(f"cannot read tags from {remote}: {detail[:300]}")
    return _parse_ls_remote(proc.stdout, tag)


def _verify_remote_matches(local: LocalTag, remote_state: RemoteTag, remote_name: str) -> None:
    if remote_state.object_sha != local.object_sha or remote_state.peeled_sha != local.commit_sha:
        raise TagError(
            f"{remote_name} tag {local.name} differs from the local annotated tag "
            f"(remote object={remote_state.object_sha}, commit={remote_state.peeled_sha}; "
            f"local object={local.object_sha}, commit={local.commit_sha})"
        )


def ensure_remote_tag(
    root: Path,
    remote: str,
    local: LocalTag,
    *,
    token: str = "",
    label: str | None = None,
) -> bool:
    remote_state = remote_tag(root, remote, local.name, token=token)
    name = label or remote
    if remote_state is not None:
        _verify_remote_matches(local, remote_state, name)
        return False
    auth_args, auth_env = _auth_config(remote, token)
    proc = _git(
        root,
        [*auth_args, "push", remote, f"refs/tags/{local.name}"],
        env=auth_env,
        timeout=180.0,
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise TagError(f"failed to push tag {local.name} to {name}: {detail[:300]}")
    pushed = remote_tag(root, remote, local.name, token=token)
    if pushed is None:
        raise TagError(f"tag {local.name} missing on {name} after push")
    _verify_remote_matches(local, pushed, name)
    return True


def ensure_gitee_tag(
    root: Path,
    remote: str,
    tag: str,
    commit: str,
    expected_message: str,
    *,
    token: str,
) -> LocalTag:
    if not token:
        raise TagError("GITEE_TOKEN is required to synchronize Gitee tags")
    local, _ = ensure_local_tag(root, tag, commit, expected_message)
    ensure_remote_tag(root, remote, local, token=token, label="Gitee")
    return local


def delete_remote_tag(
    root: Path,
    remote: str,
    tag: str,
    *,
    token: str = "",
) -> bool:
    remote_state = remote_tag(root, remote, tag, token=token)
    if remote_state is None:
        return False
    auth_args, auth_env = _auth_config(remote, token)
    proc = _git(
        root,
        [*auth_args, "push", remote, f":refs/tags/{tag}"],
        env=auth_env,
        timeout=180.0,
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise TagError(f"failed to delete tag {tag} on {remote}: {detail[:300]}")
    if remote_tag(root, remote, tag, token=token) is not None:
        raise TagError(f"tag {tag} still exists on {remote} after deletion")
    return True


def gitee_remote_url(repo: str) -> str:
    return f"https://gitee.com/{repo}.git"


class GiteeTagStore:
    """Gitee tag operations backed by Git refs instead of unsupported API calls."""

    def __init__(self, root: Path, remote: str, token: str) -> None:
        self.root = Path(root).resolve()
        self.remote = remote
        self.token = token

    def ensure_tag(self, tag: str, commit: str, expected_message: str) -> LocalTag:
        return ensure_gitee_tag(
            self.root,
            self.remote,
            tag,
            commit,
            expected_message,
            token=self.token,
        )

    def delete_tag(self, tag: str) -> bool:
        return delete_remote_tag(self.root, self.remote, tag, token=self.token)


def _command_ensure_local_origin(args: argparse.Namespace) -> int:
    message = args.message
    if args.notes_file:
        message = Path(args.notes_file).read_text(encoding="utf-8")
    root = Path(args.root).resolve()
    local, created = ensure_local_tag(root, args.tag, args.commit, message)
    if created:
        print(f"[i] created local annotated tag {args.tag}")
    pushed = ensure_remote_tag(root, args.remote, local)
    if pushed:
        print(f"[ok] pushed tag {args.tag} to {args.remote}")
    else:
        print(f"[i] tag {args.tag} already on {args.remote}")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    ensure = sub.add_parser("ensure-local-origin")
    ensure.add_argument("--root", required=True)
    ensure.add_argument("--tag", required=True)
    ensure.add_argument("--commit", required=True)
    ensure.add_argument("--message", default="")
    ensure.add_argument("--notes-file", default="")
    ensure.add_argument("--remote", default="origin")
    args = parser.parse_args(argv)
    try:
        if args.command == "ensure-local-origin":
            return _command_ensure_local_origin(args)
    except (TagError, OSError, subprocess.SubprocessError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
