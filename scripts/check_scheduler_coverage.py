#!/usr/bin/env python3
"""Enforce scheduler-critical Go coverage thresholds.

Run from the repository root (or via ``python scripts/test.py scheduler``).
Scheduler-critical files must stay at 100% statement coverage: an untested
branch here is exactly the failure this gate exists to catch. Any new branch
needs a deterministic test or a documented test seam.
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
GO = os.environ.get("GO", "go")

# Whole-file statement coverage for the scheduler implementation and its log
# contract. Scheduler-critical code has no "acceptable" uncovered branch.
FILE_MIN = {
    "scheduler.go": 100.0,
    "scheduler_log.go": 100.0,
}

# Function thresholds cover the decision paths that are hardest to diagnose in
# production. These are the core admission / drain / eviction / preemption
# transitions; every one must remain at 100%.
FUNC_MIN = {
    "Acquire": 100.0,
    "drainAndStop": 100.0,
    "beginStop": 100.0,
    "stopResident": 100.0,
    "evictIdle": 100.0,
    "reap": 100.0,
    "maybePreemptBusy": 100.0,
    "startResident": 100.0,
}


def run(cmd: list[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=ROOT / "go",
        text=True,
        encoding="utf-8",
        errors="replace",
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        check=False,
    )


def file_coverage(profile: Path) -> dict[str, float]:
    totals: dict[str, list[int]] = {}
    for line in profile.read_text(encoding="utf-8").splitlines():
        if not line or line.startswith("mode:"):
            continue
        path, rest = line.rsplit(":", 1)
        fields = rest.split()
        if len(fields) != 3:
            continue
        statements = int(fields[1])
        count = int(fields[2])
        name = Path(path).name
        if name not in ("scheduler.go", "scheduler_log.go"):
            continue
        covered, total = totals.setdefault(name, [0, 0])
        total += statements
        if count > 0:
            covered += statements
        totals[name] = [covered, total]
    return {
        name: (100.0 * covered / total) if total else 0.0
        for name, (covered, total) in totals.items()
    }


def function_coverage(func_output: str) -> dict[str, float]:
    values: dict[str, float] = {}
    for line in func_output.splitlines():
        if "scheduler.go:" not in line:
            continue
        parts = line.rsplit(None, 1)
        if len(parts) != 2 or not parts[1].endswith("%"):
            continue
        name = parts[0].split(":")[-1].strip().split()[-1]
        try:
            values[name] = float(parts[1].rstrip("%"))
        except ValueError:
            continue
    return values


def main() -> int:
    with tempfile.NamedTemporaryFile(suffix=".cover", delete=False) as handle:
        profile = Path(handle.name)
    try:
        tests = run(
            [
                GO,
                "test",
                "-count=1",
                f"-coverprofile={profile}",
                "./internal/server",
                "./internal/modelrun",
            ]
        )
        if tests.returncode != 0:
            print(tests.stdout, file=sys.stderr)
            print("scheduler coverage: tests failed", file=sys.stderr)
            return tests.returncode
        funcs = run([GO, "tool", "cover", f"-func={profile}"])
        if funcs.returncode != 0:
            print(funcs.stdout, file=sys.stderr)
            print("scheduler coverage: cannot read the coverage profile", file=sys.stderr)
            return funcs.returncode
        files = file_coverage(profile)
        functions = function_coverage(funcs.stdout)
    finally:
        profile.unlink(missing_ok=True)

    failures: list[str] = []
    for name, minimum in FILE_MIN.items():
        actual = files.get(name)
        if actual is None:
            failures.append(f"{name}: no coverage data")
        elif actual < minimum:
            failures.append(f"{name}: {actual:.1f}% < {minimum:.1f}%")
        else:
            print(f"[ok] {name}: {actual:.1f}%")
    for name, minimum in FUNC_MIN.items():
        actual = functions.get(name)
        if actual is None:
            failures.append(f"{name}: function not found")
        elif actual < minimum:
            failures.append(f"{name}: {actual:.1f}% < {minimum:.1f}%")
        else:
            print(f"[ok] {name}: {actual:.1f}%")
    if failures:
        print("\nScheduler coverage gate failed:", file=sys.stderr)
        for failure in failures:
            print(f"  - {failure}", file=sys.stderr)
        return 1
    print("Scheduler coverage gate passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
