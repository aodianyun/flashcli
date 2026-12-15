#!/usr/bin/env python3
"""Run and summarize scheduler/gateway hot-path Go benchmarks.

Examples:
  python scripts/bench_scheduler_hot_path.py
  python scripts/bench_scheduler_hot_path.py --count 7 --benchtime 300ms
  python scripts/bench_scheduler_hot_path.py --json dist/scheduler-hotpath.json
  python scripts/bench_scheduler_hot_path.py --baseline dist/baseline.json

The benchmark suite is opt-in (`-tags bench`) and is not part of correctness
gates. It reports median, min, max, standard deviation, and coefficient of
variation for each benchmark metric so stability is visible before and after
each optimization step.
"""

from __future__ import annotations

import argparse
import json
import re
import statistics
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
GO_DIR = ROOT / "go"
BENCH_PATTERN = "^BenchmarkSchedulerHotPath"
BENCH_LINE = re.compile(
    r"^(Benchmark\S+)\s+(\d+)\s+([0-9.]+)\s+ns/op"
    r"(?:\s+([0-9.]+)\s+B/op)?"
    r"(?:\s+(\d+)\s+allocs/op)?(.*)$"
)
EXTRA_METRIC = re.compile(r"([0-9.]+)\s+([A-Za-z0-9_./-]+)/op")


def parse_go_bench(output: str) -> list[dict]:
    samples: dict[str, list[dict]] = {}
    for line in output.splitlines():
        line = line.strip()
        if not line.startswith("Benchmark"):
            continue
        m = BENCH_LINE.match(line)
        if not m:
            continue
        name = m.group(1)
        ns = float(m.group(3))
        sample = {"ns": ns}
        if m.group(4):
            sample["B/op"] = float(m.group(4))
        if m.group(5):
            sample["allocs/op"] = float(m.group(5))
        for value, metric in EXTRA_METRIC.findall(m.group(6) or ""):
            sample[f"{metric}/op"] = float(value)
        samples.setdefault(name, []).append(sample)
    return [{"name": name, "samples": vals} for name, vals in sorted(samples.items())]


def summarize(samples: list[float]) -> dict:
    if len(samples) == 1:
        return {
            "n": 1,
            "min": samples[0],
            "median": samples[0],
            "max": samples[0],
            "stdev": 0.0,
            "cv_pct": 0.0,
        }
    return {
        "n": len(samples),
        "min": min(samples),
        "median": statistics.median(samples),
        "max": max(samples),
        "stdev": statistics.stdev(samples),
        "cv_pct": (statistics.stdev(samples) / statistics.median(samples) * 100.0)
        if statistics.median(samples)
        else 0.0,
    }


def build_report(parsed: list[dict]) -> dict:
    report = {}
    for item in parsed:
        name = item["name"]
        metrics = {}
        keys = sorted({k for s in item["samples"] for k in s})
        for key in keys:
            vals = [s[key] for s in item["samples"] if key in s]
            metrics[key] = summarize(vals)
        report[name] = metrics
    return report


def print_table(report: dict, baseline: dict | None) -> None:
    print(f"{'benchmark':<58} {'metric':<14} {'median':>12} {'min':>12} {'max':>12} {'cv%':>8}")
    print("-" * 132)
    for name in sorted(report):
        for metric in sorted(report[name], key=lambda k: (k != "ns/op", k)):
            s = report[name][metric]
            extra = ""
            if baseline and name in baseline and metric in baseline[name]:
                old = baseline[name][metric].get("median")
                if old:
                    delta = (s["median"] - old) / old * 100.0
                    extra = f" ({delta:+.1f}%)"
            print(
                f"{name:<58} {metric:<14} "
                f"{s['median']:>12.3f}{extra} "
                f"{s['min']:>12.3f} {s['max']:>12.3f} {s['cv_pct']:>8.2f}"
            )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--count", type=int, default=5, help="Go benchmark repetitions")
    parser.add_argument("--benchtime", default="200ms", help="Go -benchtime value")
    parser.add_argument("--bench", default=BENCH_PATTERN, help="Go -bench regexp")
    parser.add_argument("--json", default="", help="Write raw parsed report JSON here")
    parser.add_argument("--baseline", default="", help="Optional baseline JSON for deltas")
    parser.add_argument("--go", default="go", help="Go binary path")
    args = parser.parse_args()

    cmd = [
        args.go,
        "test",
        "-tags",
        "bench",
        "-run",
        "^$",
        "-bench",
        args.bench,
        "-benchmem",
        f"-benchtime={args.benchtime}",
        f"-count={args.count}",
        "./internal/server",
    ]
    print("+ " + " ".join(cmd))
    proc = subprocess.run(cmd, cwd=GO_DIR, text=True, capture_output=True)
    if proc.stdout:
        print(proc.stdout, end="" if proc.stdout.endswith("\n") else "\n")
    if proc.stderr:
        print(proc.stderr, file=sys.stderr, end="" if proc.stderr.endswith("\n") else "\n")
    if proc.returncode != 0:
        return proc.returncode

    parsed = parse_go_bench(proc.stdout)
    if not parsed:
        print("no benchmark samples parsed", file=sys.stderr)
        return 1
    report = build_report(parsed)
    baseline = None
    if args.baseline:
        baseline = json.loads(Path(args.baseline).read_text(encoding="utf-8"))
    print()
    print_table(report, baseline)
    if args.json:
        out = Path(args.json)
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(json.dumps(report, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        print(f"\nwrote {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
