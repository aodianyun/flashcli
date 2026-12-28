#!/usr/bin/env python3
"""Check/reflow Markdown prose so source wrapping cannot break rendered paragraphs."""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
MATERIALIZED_MANIFEST = ".flashcli-materialized-source.json"
LIST_RE = re.compile(r"^(\s*)([-+*]|\d+[.)])\s+(.*)$")
HEADING_RE = re.compile(r"^\s{0,3}#{1,6}\s")
FENCE_RE = re.compile(r"^\s*(`{3,}|~{3,})")
HTML_RE = re.compile(r"^\s{0,3}<")
REF_RE = re.compile(r"^\s{0,3}\[[^]]+\]:")
RULE_RE = re.compile(r"^\s{0,3}([-*_])(?:\s*\1){2,}\s*$")
TABLE_RE = re.compile(r"^\s*\|")
EN_NAV_RE = re.compile(
    r'^<p align="right"><strong>English</strong> · <a href="([^"]+)">简体中文</a></p>$'
)
ZH_NAV_RE = re.compile(
    r'^<p align="right"><a href="([^"]+)">English</a> · <strong>简体中文</strong></p>$'
)
ZH_NAV_ALT_RE = re.compile(
    r'^<p align="right"><strong>简体中文</strong> · <a href="([^"]+)">English</a></p>$'
)


def _is_cjk(char: str) -> bool:
    if not char:
        return False
    point = ord(char)
    return (
        0x2E80 <= point <= 0x9FFF
        or 0xF900 <= point <= 0xFAFF
        or 0xFE30 <= point <= 0xFE4F
        or 0xFF00 <= point <= 0xFFEF
        or 0x20000 <= point <= 0x2FA1F
    )


def _is_fullwidth_punctuation(char: str) -> bool:
    if not char:
        return False
    point = ord(char)
    return (
        0x3000 <= point <= 0x303F
        or 0xFF01 <= point <= 0xFF0F
        or 0xFF1A <= point <= 0xFF20
        or 0xFF3B <= point <= 0xFF40
        or 0xFF5B <= point <= 0xFF65
    )


def _edge_chars(left: str, right: str) -> tuple[str, str]:
    left_edge = left.rstrip().rstrip("*_`")
    right_edge = right.lstrip().lstrip("*_`")
    return (left_edge[-1] if left_edge else left[-1], right_edge[0] if right_edge else right[0])


def _join(left: str, right: str) -> str:
    stripped = right.strip()
    if not stripped:
        return left
    if left.endswith("\\") or left.endswith("  "):
        return left + "\n" + stripped
    left_char, right_char = _edge_chars(left, stripped)
    left_tail = left.rstrip()
    if left_char in {"/", "\\"} and len(left_tail) >= 2 and _is_cjk(left_tail[-2]):
        return left + stripped
    if _is_fullwidth_punctuation(left_char) or _is_fullwidth_punctuation(right_char):
        return left + stripped
    if _is_cjk(left_char) and _is_cjk(right_char):
        return left + stripped
    return left + " " + stripped


def _normalize_prose(line: str) -> str:
    # Rejoined prose uses spaces around a slash separator before inline code.
    return re.sub(r" /(?=`)", " / ", line)


def _structural(line: str) -> bool:
    if not line.strip():
        return True
    return bool(
        HEADING_RE.match(line)
        or FENCE_RE.match(line)
        or HTML_RE.match(line)
        or REF_RE.match(line)
        or RULE_RE.match(line)
        or TABLE_RE.match(line)
        or line.lstrip().startswith("<!--")
    )


def reflow_markdown(text: str) -> str:
    lines = text.replace("\r\n", "\n").replace("\r", "\n").splitlines()
    output: list[str] = []
    pending: str = ""
    pending_kind = ""
    pending_indent = ""
    fence: tuple[str, int] | None = None
    in_comment = False
    previous_blank = True

    def flush() -> None:
        nonlocal pending, pending_kind, pending_indent
        if pending:
            output.append(_normalize_prose(pending))
        pending = ""
        pending_kind = ""
        pending_indent = ""

    for line in lines:
        if fence is not None:
            flush()
            output.append(line)
            match = re.match(r"^\s*(`{3,}|~{3,})\s*$", line)
            if match and match.group(1)[0] == fence[0] and len(match.group(1)) >= fence[1]:
                fence = None
            previous_blank = False
            continue
        fence_match = FENCE_RE.match(line)
        if fence_match:
            flush()
            marker = fence_match.group(1)
            fence = (marker[0], len(marker))
            output.append(line)
            previous_blank = False
            continue
        en_nav = EN_NAV_RE.match(line)
        if en_nav:
            flush()
            output.append(f"**English** · [简体中文]({en_nav.group(1)})")
            previous_blank = False
            continue
        zh_nav = ZH_NAV_RE.match(line)
        if zh_nav:
            flush()
            output.append(f"[English]({zh_nav.group(1)}) · **简体中文**")
            previous_blank = False
            continue
        zh_alt = ZH_NAV_ALT_RE.match(line)
        if zh_alt:
            flush()
            output.append(f"[English]({zh_alt.group(1)}) · **简体中文**")
            previous_blank = False
            continue
        if in_comment:
            flush()
            output.append(line)
            if "-->" in line:
                in_comment = False
            previous_blank = False
            continue
        if line.lstrip().startswith("<!--") and "-->" not in line:
            flush()
            output.append(line)
            in_comment = True
            previous_blank = False
            continue
        if not line.strip():
            flush()
            output.append("")
            previous_blank = True
            continue
        list_match = LIST_RE.match(line)
        if list_match:
            flush()
            indent, marker, body = list_match.groups()
            pending = f"{indent}{marker} {body.strip()}"
            pending_kind = "list"
            pending_indent = indent
            previous_blank = False
            continue
        if pending and not _structural(line):
            pending = _join(pending, line)
            previous_blank = False
            continue
        flush()
        if _structural(line):
            output.append(line.rstrip())
        else:
            pending = line.strip()
            pending_kind = "paragraph"
        previous_blank = False
    flush()
    result = "\n".join(output)
    if text.endswith("\n"):
        result += "\n"
    return result


def markdown_files() -> list[Path]:
    manifest_path = ROOT / MATERIALIZED_MANIFEST
    if manifest_path.is_file():
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        records = manifest.get("files") if isinstance(manifest, dict) else None
        if not isinstance(records, list):
            raise ValueError("materialized source manifest has no file list")
        return sorted(
            path
            for record in records
            if isinstance(record, dict)
            and record.get("kind") == "file"
            and str(record.get("path", "")).endswith(".md")
            and (path := ROOT / str(record["path"])).is_file()
        )
    listed = subprocess.check_output(
        ["git", "ls-files", "-co", "--exclude-standard", "--", "*.md"],
        cwd=ROOT,
        text=True,
        encoding="utf-8",
    )
    return [ROOT / line for line in listed.splitlines() if line and (ROOT / line).is_file()]


def changed_files() -> list[Path]:
    changed: list[Path] = []
    for path in markdown_files():
        original = path.read_text(encoding="utf-8")
        if reflow_markdown(original) != original:
            changed.append(path)
    return changed


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--write", action="store_true", help="rewrite files in canonical paragraph form")
    args = parser.parse_args(argv)
    changed: list[Path] = []
    for path in markdown_files():
        original = path.read_text(encoding="utf-8")
        formatted = reflow_markdown(original)
        if formatted == original:
            continue
        changed.append(path)
        if args.write:
            path.write_text(formatted, encoding="utf-8", newline="\n")
    if args.write:
        print(f"[markdown-layout] reflowed {len(changed)} file(s)")
        return 0
    for path in changed:
        print(f"[markdown-layout] manual prose wrap: {path.relative_to(ROOT).as_posix()}")
    if changed:
        print(
            "[markdown-layout] run `python scripts/test_markdown_layout.py --write`",
            file=sys.stderr,
        )
        return 1
    print("[markdown-layout] PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
