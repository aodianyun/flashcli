#!/usr/bin/env python3
"""Contract test for the desktop button coverage manifest.

Every button rendered by desktop/src/main.rs must be listed in
button_coverage.json with the test that proves it works. A new or renamed
button cannot be merged without declaring its coverage, and a manifest entry
cannot point at a check or test that does not exist.
"""

from __future__ import annotations

import json
from pathlib import Path

import button_coverage

ROOT = Path(__file__).resolve().parents[3]
VALID_SCOPES = {"ui", "dialog", "external", "system", "backend", "unit", "not-reachable"}


def manifest() -> dict:
    return button_coverage.load_manifest()


def source_sites() -> tuple[set[str], set[str]]:
    literal, dynamic = button_coverage.scan()
    literal_sites = {f"{item['fn']}#{item['label']}" for item in literal}
    dynamic_sites = {
        f"{item['fn']}#<{item['helper']}:{item['arg'][:60].replace(chr(10), ' ')}>"
        for item in dynamic
    }
    return literal_sites, dynamic_sites


def test_manifest_declares_every_button_site() -> None:
    data = manifest()
    literal_sites, dynamic_sites = source_sites()
    declared = {entry["site"] for entry in data["buttons"]}
    manual = {entry["site"] for entry in data["buttons"] if entry.get("dynamic")}

    missing_literal = literal_sites - declared
    missing_dynamic = dynamic_sites - declared
    stale = (declared - manual) - literal_sites - dynamic_sites

    assert not missing_literal, "buttons without declared coverage: " + ", ".join(
        sorted(missing_literal)
    )
    assert not missing_dynamic, "dynamic buttons without declared coverage: " + ", ".join(
        sorted(missing_dynamic)
    )
    assert not stale, "manifest entries that no longer exist in main.rs: " + ", ".join(
        sorted(stale)
    )


def test_manifest_has_no_duplicate_sites() -> None:
    sites = [entry["site"] for entry in manifest()["buttons"]]
    duplicates = sorted({site for site in sites if sites.count(site) > 1})
    assert not duplicates, "duplicate manifest sites: " + ", ".join(duplicates)


def test_manifest_scopes_and_gaps_are_explicit() -> None:
    for entry in manifest()["buttons"]:
        assert entry["scope"] in VALID_SCOPES, entry
        if entry["scope"] == "not-reachable":
            assert len(entry.get("reason", "")) >= 20, entry
        else:
            assert entry.get("covered_by"), entry
            assert entry.get("check"), entry


def test_manifest_checks_exist_in_their_test_file() -> None:
    missing: list[str] = []
    for entry in manifest()["buttons"]:
        if entry["scope"] == "not-reachable":
            continue
        path = ROOT / entry["covered_by"]
        if not path.is_file():
            missing.append(f"{entry['site']}: missing file {entry['covered_by']}")
            continue
        text = path.read_text(encoding="utf-8")
        if entry["check"] not in text:
            missing.append(
                f"{entry['site']}: {entry['check']!r} not found in {entry['covered_by']}"
            )
    assert not missing, "\n".join(missing)


def test_manifest_uses_literal_labels_from_the_source() -> None:
    data = json.loads(Path(button_coverage.MANIFEST).read_text(encoding="utf-8"))
    labels = {entry["site"].split("#", 1)[1] for entry in data["buttons"]}
    assert "关闭提示" in labels
    assert "使用" in labels
    assert "确认" in labels
