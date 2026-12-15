"""The infer startup summary line used to attribute slow serve starts."""

from __future__ import annotations

import re
import time

import pytest

from flashcli_bundle.infer.startup_timing import STARTUP_T0_ENV, StartupPhases


def test_line_lists_phases_in_order(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv(STARTUP_T0_ENV, raising=False)
    phases = StartupPhases()
    phases.mark("activate")
    phases.mark("load")
    assert re.fullmatch(
        r"startup phase=infer_prepare elapsed_ms=\d+ activate_ms=\d+ load_ms=\d+",
        phases.line(),
    )


def test_line_reports_total_since_host_start(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv(STARTUP_T0_ENV, str(int(time.time() * 1000) - 5000))
    phases = StartupPhases()
    phases.mark("load")
    total = int(re.search(r"total_ms=(\d+)", phases.line()).group(1))
    assert 5000 <= total < 60000


@pytest.mark.parametrize("raw", ["", "abc", str(int(time.time() * 1000) + 10**7)])
def test_line_omits_invalid_total(monkeypatch: pytest.MonkeyPatch, raw: str) -> None:
    monkeypatch.setenv(STARTUP_T0_ENV, raw)
    phases = StartupPhases()
    assert "total_ms" not in phases.line()
