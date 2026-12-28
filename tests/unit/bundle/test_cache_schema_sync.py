from __future__ import annotations

import re
from pathlib import Path

from flashcli_bundle.version import CACHE_SCHEMA_VERSION


ROOT = Path(__file__).resolve().parents[3]


def test_host_required_cache_schema_matches_bundle_protocol() -> None:
    source = (ROOT / "go" / "internal" / "venv" / "protocol.go").read_text(
        encoding="utf-8"
    )
    match = re.search(r"^const RequiredCacheSchema = (\d+)$", source, re.MULTILINE)
    assert match is not None
    required = int(match.group(1))
    assert required == CACHE_SCHEMA_VERSION
    # Existing runtimes created before the RECORD payload probe must refresh.
    assert CACHE_SCHEMA_VERSION >= 9
