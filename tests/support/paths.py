"""Filesystem anchors shared by the test suites."""

from __future__ import annotations

from pathlib import Path

TESTS_DIR = Path(__file__).resolve().parents[1]
ROOT = TESTS_DIR.parent
SUPPORT_DIR = TESTS_DIR / "support"
CONFORMANCE_DIR = TESTS_DIR / "contract" / "conformance"
CONFORMANCE_FIXTURES = CONFORMANCE_DIR / "fixtures"
