#!/usr/bin/env python3
"""Validate the all-platform release evidence marker.

The marker must name the exact release commit and include strict, zero-skip
gate records for both Linux and Windows.
"""

from __future__ import annotations

import json
import sys
from pathlib import Path


def validate_marker(data: dict, head: str) -> list[str]:
    errors: list[str] = []
    if not isinstance(data, dict):
        return ["evidence marker is not a JSON object"]
    if data.get("commit") != head:
        errors.append(f"commit mismatch: marker={data.get('commit')!r} head={head!r}")
    for key in ("heavy", "network", "strict"):
        if data.get(key) is not True:
            errors.append(f"{key} must be true")
    if int(data.get("skipped", -1)) != 0:
        errors.append(f"skipped must be 0 (got {data.get('skipped')!r})")
    platforms = data.get("platforms") if isinstance(data.get("platforms"), dict) else {}
    for name in ("linux", "windows"):
        record = platforms.get(name)
        if not isinstance(record, dict):
            errors.append(f"missing {name} platform evidence")
            continue
        if record.get("ok") is not True:
            errors.append(f"{name} gate not ok")
        if record.get("strict") is not True:
            errors.append(f"{name} gate not strict")
        if int(record.get("skipped", -1)) != 0:
            errors.append(f"{name} gate skipped must be 0 (got {record.get('skipped')!r})")
    return errors


def main(argv: list[str]) -> int:
    if len(argv) != 3:
        print("usage: release_gate_evidence.py MARKER HEAD", file=sys.stderr)
        return 2
    marker, head = Path(argv[1]), argv[2]
    try:
        data = json.loads(marker.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        print(f"cannot read evidence marker {marker}: {exc}", file=sys.stderr)
        return 1
    errors = validate_marker(data, head)
    if errors:
        for error in errors:
            print(f"evidence: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
