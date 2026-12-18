#!/usr/bin/env python3
"""Extract every user-visible button label from desktop/src/main.rs.

The desktop button coverage manifest (button_coverage.json) is checked against
this scanner: a new button must declare how it is covered, and a renamed button
cannot silently keep a stale manifest entry.

Run it directly to print the current inventory:

    python tests/e2e/desktop/button_coverage.py --list
"""

from __future__ import annotations

import argparse
import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
SOURCE = ROOT / "desktop" / "src" / "main.rs"
MANIFEST = Path(__file__).resolve().parent / "button_coverage.json"

# Helper -> the argument index that holds the visible label.
HELPERS = {
    "small_button": 0,
    "button": 1,
    "compact_button": 1,
    "compact_danger_button": 1,
    "primary_button": 1,
    "danger_button": 1,
    "destructive_button": 1,
    "table_button": 1,
    "table_danger_button": 1,
    "nav_item": 2,
    "menu_button": 0,
    "copy_button": 2,
    "copy_button_sized": 2,
    "copy_button_custom": 2,
    "table_copy_button": 2,
}

CALL_RE = re.compile(r"(?<![A-Za-z0-9_])([A-Za-z_][A-Za-z0-9_]*)\s*\(")
STRING_RE = re.compile(r'"((?:[^"\\]|\\.)*)"')
RICH_RE = re.compile(r'RichText::new\(\s*"((?:[^"\\]|\\.)*)"')


def _skip_string(text: str, i: int) -> int:
    quote = text[i]
    i += 1
    while i < len(text):
        ch = text[i]
        if ch == "\\":
            i += 2
            continue
        if ch == quote:
            return i + 1
        i += 1
    return i


def _matching_paren(text: str, start: int) -> int:
    depth = 0
    i = start
    while i < len(text):
        ch = text[i]
        if ch in ('"', "'"):
            i = _skip_string(text, i)
            continue
        if ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return i
        i += 1
    return -1


def _split_args(text: str, start: int, end: int) -> list[str]:
    args: list[str] = []
    depth = 0
    current_start = start
    i = start
    while i < end:
        ch = text[i]
        if ch in ('"', "'"):
            i = _skip_string(text, i)
            continue
        if ch in "([{":
            depth += 1
        elif ch in ")]}":
            depth -= 1
        elif ch == "," and depth == 0:
            args.append(text[current_start:i].strip())
            current_start = i + 1
        i += 1
    tail = text[current_start:end].strip()
    if tail:
        args.append(tail)
    return args


def _unquote(literal: str) -> str | None:
    literal = literal.strip()
    match = STRING_RE.fullmatch(literal)
    if not match:
        return None
    body = match.group(1)
    out: list[str] = []
    i = 0
    while i < len(body):
        ch = body[i]
        if ch == "\\" and i + 1 < len(body):
            nxt = body[i + 1]
            out.append({"n": "\n", "t": "\t", "r": "\r", '"': '"', "\\": "\\"}.get(nxt, nxt))
            i += 2
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def _label_from_arg(arg: str) -> str | None:
    label = _unquote(arg)
    if label is not None:
        return label
    rich = RICH_RE.search(arg)
    if rich:
        return _unquote('"' + rich.group(1) + '"')
    button_new = re.search(r'Button::new\(\s*"((?:[^"\\]|\\.)*)"', arg)
    if button_new:
        return _unquote('"' + button_new.group(1) + '"')
    return None


def _enclosing_fn(text: str, index: int) -> str:
    found = ""
    for match in re.finditer(r"(?m)^\s*(?:pub\s+)?fn\s+([A-Za-z0-9_]+)\s*\(", text[:index]):
        found = match.group(1)
    return found


def _is_fn_decl(text: str, index: int) -> bool:
    return re.search(r"\bfn\s+$", text[max(0, index - 16) : index]) is not None


def _label_index(name: str, args: list[str]) -> int:
    if name in {
        "button",
        "primary_button",
        "danger_button",
        "destructive_button",
        "table_button",
        "table_danger_button",
    }:
        first = args[0].strip() if args else ""
        return 1 if first in {"ui", "&ui", "&mut ui"} else 0
    return HELPERS[name]


def scan() -> tuple[list[dict], list[dict]]:
    """Return (literal buttons, dynamic button call sites)."""
    text = SOURCE.read_text(encoding="utf-8")
    literal: list[dict] = []
    dynamic: list[dict] = []
    seen: set[tuple[str, int]] = set()

    def line_of(index: int) -> int:
        return text.count("\n", 0, index) + 1

    for match in CALL_RE.finditer(text):
        name = match.group(1)
        if name not in HELPERS:
            continue
        if _is_fn_decl(text, match.start()) or _enclosing_fn(text, match.start()) in HELPERS:
            continue
        open_paren = match.end() - 1
        close = _matching_paren(text, open_paren)
        if close < 0:
            continue
        args = _split_args(text, open_paren + 1, close)
        index = _label_index(name, args)
        if index >= len(args):
            continue
        label = _label_from_arg(args[index])
        fn = _enclosing_fn(text, match.start())
        if label is None:
            dynamic.append({"helper": name, "arg": args[index], "fn": fn, "line": line_of(match.start())})
            continue
        key = (label, line_of(match.start()))
        if key in seen:
            continue
        seen.add(key)
        literal.append({"label": label, "helper": name, "fn": fn, "line": key[1]})

    # egui::Button::new("...") and RichText-based buttons outside the helpers.
    for match in re.finditer(r"egui::Button::new\s*\(", text):
        if _enclosing_fn(text, match.start()) in HELPERS:
            continue
        open_paren = match.end() - 1
        close = _matching_paren(text, open_paren)
        if close < 0:
            continue
        args = _split_args(text, open_paren + 1, close)
        if not args:
            continue
        label = _label_from_arg(args[0])
        line = line_of(match.start())
        fn = _enclosing_fn(text, match.start())
        if label is None:
            dynamic.append({"helper": "Button::new", "arg": args[0], "fn": fn, "line": line})
            continue
        if (label, line) in seen:
            continue
        seen.add((label, line))
        literal.append({"label": label, "helper": "Button::new", "fn": fn, "line": line})

    literal.sort(key=lambda item: item["line"])
    dynamic.sort(key=lambda item: item["line"])
    return literal, dynamic


def load_manifest() -> dict:
    return json.loads(MANIFEST.read_text(encoding="utf-8"))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--list", action="store_true", help="print the inventory as JSON")
    args = parser.parse_args()
    literal, dynamic = scan()
    if args.list:
        print(json.dumps({"literal": literal, "dynamic": dynamic}, indent=2, ensure_ascii=False))
        return 0
    labels = sorted({item["label"] for item in literal})
    for label in labels:
        print(label)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
