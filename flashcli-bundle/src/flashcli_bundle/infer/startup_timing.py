"""Startup phase timing for the serve log.

The host (`flashcli serve`) logs its own preparation as one
``startup phase=host_prepare ...`` line and passes its start time in
``FLASHCLI_STARTUP_T0_MS``. The infer process records its phases here and logs
one ``startup phase=infer_prepare ...`` line before the HTTP server starts, so a
slow start can be attributed to a phase from the serve log alone.
"""

from __future__ import annotations

import os
import time

STARTUP_T0_ENV = "FLASHCLI_STARTUP_T0_MS"


class StartupPhases:
    """Records consecutive named phases (monotonic clock)."""

    def __init__(self) -> None:
        self._start = time.monotonic()
        self._last = self._start
        self._phases: list[tuple[str, int]] = []

    def mark(self, name: str) -> None:
        now = time.monotonic()
        self._phases.append((name, int((now - self._last) * 1000)))
        self._last = now

    def line(self) -> str:
        parts = [
            "startup phase=infer_prepare",
            f"elapsed_ms={int((self._last - self._start) * 1000)}",
        ]
        parts += [f"{name}_ms={ms}" for name, ms in self._phases]
        total = _total_ms_since_host_start()
        if total is not None:
            parts.append(f"total_ms={total}")
        return " ".join(parts)


def _total_ms_since_host_start() -> int | None:
    raw = os.environ.get(STARTUP_T0_ENV, "").strip()
    if not raw.isdigit():
        return None
    total = int(time.time() * 1000) - int(raw)
    return total if total >= 0 else None
