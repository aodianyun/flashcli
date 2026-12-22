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
    if data.get("clean") is not True:
        errors.append("gate evidence was produced from a dirty working tree")
    if not str(data.get("tree") or "").strip():
        errors.append("missing gate tree fingerprint")
    if data.get("modules"):
        errors.append("gate evidence must not use a narrowed --module selection")
    if data.get("gpu_waived") is True:
        errors.append("GPU waiver recorded; full release requires a passed GPU block")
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
        if record.get("gpu_waived") is True:
            errors.append(f"{name} gate used --skip-gpu; not full GPU evidence")
        if record.get("tree") != data.get("tree"):
            errors.append(f"{name} gate tree fingerprint does not match the marker")
        if record.get("clean") is not True:
            errors.append(f"{name} gate was produced from a dirty working tree")
        cleanup = record.get("cleanup")
        if not isinstance(cleanup, dict):
            errors.append(f"{name} gate is missing cleanup evidence")
        elif cleanup.get("status") not in {"ok", "not-required"}:
            errors.append(f"{name} gate cleanup is not verified ({cleanup.get('status')!r})")
        waivers = record.get("waivers") if isinstance(record.get("waivers"), dict) else {}
        if "gpu" in waivers:
            errors.append(f"{name} gate used --skip-gpu; not full GPU evidence")
        for waiver_name, waiver in waivers.items():
            if waiver_name.startswith("host_") or (
                isinstance(waiver, dict) and waiver.get("clean_evidence") is False
            ):
                if waiver_name != "disposable_host":
                    errors.append(
                        f"{name} gate used non-clean host override waiver {waiver_name!r}"
                    )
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
