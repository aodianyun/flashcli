#!/usr/bin/env python3
"""Profile-based test runner.

Profiles select (tier, module) paths and an environment contract. The runner
preflights required capabilities, runs pytest/go/cargo/commands, and fails when
a selected test is skipped.
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import platform
import shutil
import subprocess
import sys
import time
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TESTS = ROOT / "tests"
PROFILES_PATH = TESTS / "profiles.json"
REPORTS = ROOT / "dist" / "test-reports"
TIMINGS = REPORTS / "timings.jsonl"
TIMING_HISTORY = 20

sys.path.insert(0, str(TESTS))
from support.capabilities import missing_requirements  # noqa: E402


class ProfileError(RuntimeError):
    pass


def load_data() -> dict:
    return json.loads(PROFILES_PATH.read_text(encoding="utf-8"))


def resolve_profiles(names: list[str], data: dict) -> list[dict]:
    profiles = data["profiles"]
    resolved: list[dict] = []

    def merge(base: dict, child: dict) -> dict:
        out = dict(base)
        for key, value in child.items():
            if key in {"include", "modules", "requires", "commands", "go_packages", "go_tags", "optional"}:
                out[key] = list(out.get(key, [])) + list(value)
            else:
                out[key] = value
        return out

    def one(name: str, seen: set[str]) -> dict:
        if name in seen:
            raise ProfileError(f"profile extends cycle: {name}")
        if name not in profiles:
            raise ProfileError(f"unknown profile: {name}")
        raw = profiles[name]
        if "extends" in raw:
            base = one(raw["extends"], seen | {name})
            merged = merge(base, raw)
            merged.pop("extends", None)
            return merged
        return dict(raw)

    for name in names:
        resolved.append(one(name, set()))
    return resolved


def expand_patterns(patterns: list[str], modules: dict, module_names: list[str]) -> set[Path]:
    selected: set[Path] = set()
    for pattern in patterns:
        for raw in glob.glob(str(TESTS / pattern), recursive=True):
            path = Path(raw)
            if path.is_file() and path.suffix == ".py" and (path.name.startswith("test_") or path.name.endswith("_test.py")):
                selected.add(path)
    if module_names:
        module_paths: set[Path] = set()
        for name in module_names:
            if name not in modules:
                raise ProfileError(f"unknown module: {name}")
            for pattern in modules[name]:
                for raw in glob.glob(str(TESTS / pattern), recursive=True):
                    path = Path(raw)
                    if path.is_file() and path.suffix == ".py" and (path.name.startswith("test_") or path.name.endswith("_test.py")):
                        module_paths.add(path)
        selected &= module_paths
    return selected


def run(cmd: list[str], env: dict[str, str], cwd: Path | None = None, stream: bool = False) -> subprocess.CompletedProcess:
    print("+ " + " ".join(str(x) for x in cmd), flush=True)
    if stream:
        return subprocess.run(cmd, cwd=cwd or ROOT, env=env)
    return subprocess.run(cmd, cwd=cwd or ROOT, env=env, capture_output=True, text=True)


def parse_junit(path: Path) -> dict:
    result = {"tests": 0, "failures": 0, "errors": 0, "skipped": 0, "skipped_tests": []}
    if not path.is_file():
        return result
    tree = ET.parse(path)
    root = tree.getroot()
    suites = [root] if root.tag == "testsuite" else root.findall("testsuite")
    for suite in suites:
        result["tests"] += int(suite.attrib.get("tests", 0))
        result["failures"] += int(suite.attrib.get("failures", 0))
        result["errors"] += int(suite.attrib.get("errors", 0))
        result["skipped"] += int(suite.attrib.get("skipped", 0))
        for case in suite.findall("testcase"):
            if case.find("skipped") is not None:
                result["skipped_tests"].append(case.attrib.get("name", "?"))
    return result


def parse_go_json(output: str) -> dict:
    result = {"passed": 0, "failed": 0, "skipped": 0, "skipped_tests": [], "failed_tests": []}
    for line in output.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        test = event.get("Test")
        action = event.get("Action")
        if not test:
            continue
        if action == "pass":
            result["passed"] += 1
        elif action == "fail":
            result["failed"] += 1
            result["failed_tests"].append(test)
        elif action == "skip":
            result["skipped"] += 1
            result["skipped_tests"].append(test)
    return result


def write_report(name: str, report: dict) -> Path:
    REPORTS.mkdir(parents=True, exist_ok=True)
    path = REPORTS / f"{name}.json"
    path.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    return path


def append_timing(report: dict) -> None:
    """Append one line per run so slow phases are visible without rerunning."""
    REPORTS.mkdir(parents=True, exist_ok=True)
    record = {
        "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "commit": report.get("commit", ""),
        "profile": "-".join(report.get("profile") or []),
        "modules": report.get("modules") or [],
        "ok": report.get("ok", False),
        "failed_phase": report.get("failed_phase"),
        "duration_s": report.get("duration_s"),
        "phases": report.get("phases", []),
    }
    with TIMINGS.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(record, ensure_ascii=False) + "\n")


def show_timing_history(limit: int = TIMING_HISTORY) -> int:
    if not TIMINGS.is_file():
        print(f"[test-profile] no timing history at {TIMINGS}")
        return 0
    lines = TIMINGS.read_text(encoding="utf-8").splitlines()[-limit:]
    for line in lines:
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        slow = sorted(record.get("phases", []), key=lambda p: p.get("duration_s", 0), reverse=True)[:2]
        detail = ", ".join(f"{p.get('phase')}={p.get('duration_s')}s" for p in slow)
        state = "ok" if record.get("ok") else f"FAIL({record.get('failed_phase') or '?'})"
        print(
            f"{record.get('at')}  {record.get('profile'):<24} {state:<18} "
            f"{record.get('duration_s')}s  {detail}"
        )
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="*", help="profile name(s), e.g. pr, gateway scheduler")
    parser.add_argument("--module", action="append", default=[], help="intersect with module globs")
    parser.add_argument("--no-build", action="store_true", help="reuse existing dist/go binaries")
    parser.add_argument("--allow-skips", action="store_true", help="do not fail on skipped tests")
    parser.add_argument("--list", action="store_true", help="print selected files and exit")
    parser.add_argument("--timings", action="store_true", help="print recent profile timings and exit")
    args = parser.parse_args()

    if args.timings:
        return show_timing_history()
    if not args.profiles:
        parser.error("at least one profile is required (or use --timings)")

    data = load_data()
    profiles = resolve_profiles(args.profiles, data)
    label = "-".join(args.profiles)
    if args.module:
        label += "-" + "-".join(args.module)

    requires: list[str] = []
    include: list[str] = []
    modules: list[str] = []
    commands: list[list[str]] = []
    optional_blocks: list[dict] = []
    go_packages: list[str] = []
    go_tags: list[str] = []
    go = False
    go_coverage = False
    gofmt = False
    build_bins = False
    want_platform = None
    for profile in profiles:
        requires.extend(profile.get("requires", []))
        include.extend(profile.get("include", []))
        modules.extend(profile.get("modules", []))
        commands.extend(profile.get("commands", []))
        optional_blocks.extend(profile.get("optional", []))
        go_packages.extend(profile.get("go_packages", []))
        go_tags.extend(profile.get("go_tags", []))
        go = go or bool(profile.get("go"))
        go_coverage = go_coverage or bool(profile.get("go_coverage"))
        gofmt = gofmt or bool(profile.get("gofmt"))
        build_bins = build_bins or bool(profile.get("build_dev_bins"))
        if profile.get("platform"):
            if want_platform and want_platform != profile["platform"]:
                raise ProfileError(f"conflicting platforms: {want_platform} vs {profile['platform']}")
            want_platform = profile["platform"]

    budgets = [p["budget_s"] for p in profiles if p.get("budget_s")]
    budget_s = min(budgets) if budgets else None

    requires = list(dict.fromkeys(requires))

    current = platform.system().lower()
    if want_platform and want_platform != current:
        raise ProfileError(f"profile requires {want_platform}, current host is {current}")
    missing = missing_requirements(requires)
    if missing:
        raise ProfileError("missing requirements: " + "; ".join(missing))

    # Optional blocks add work only when their own capabilities are present. A
    # missing optional capability prints a hint and keeps the base profile
    # (for example, release without a GPU). Hard requirements still fail above.
    optional_ran: list[dict] = []
    optional_skipped: list[dict] = []
    optional_budgets: list[int] = []
    for block in optional_blocks:
        want = list(block.get("requires", []))
        unmet = missing_requirements(want)
        record = {"requires": want, "description": block.get("description", "")}
        if unmet:
            hint = block.get("hint") or ("optional requirements not met: " + "; ".join(unmet))
            print(f"[i] {hint}", flush=True)
            record["ran"] = False
            record["missing"] = unmet
            optional_skipped.append(record)
            continue
        include.extend(block.get("include", []))
        modules.extend(block.get("modules", []))
        commands.extend(block.get("commands", []))
        go_packages.extend(block.get("go_packages", []))
        go_tags.extend(block.get("go_tags", []))
        if block.get("budget_s"):
            optional_budgets.append(int(block["budget_s"]))
        record["ran"] = True
        optional_ran.append(record)
    if optional_budgets:
        budget_s = max([budget_s or 0, *optional_budgets])

    include = list(dict.fromkeys(include))
    modules = list(dict.fromkeys(modules))
    go_packages = list(dict.fromkeys(go_packages)) or ["./..."]
    go_tags = list(dict.fromkeys(go_tags))

    profile_module_paths: list[str] = []
    for name in modules:
        if name not in data["modules"]:
            raise ProfileError(f"unknown module: {name}")
        profile_module_paths.extend(data["modules"][name])
    selected = expand_patterns(include + profile_module_paths, data["modules"], args.module)
    selected = sorted(selected)

    if args.list:
        for path in selected:
            print(path.relative_to(TESTS))
        return 0

    if not selected and not commands and not go:
        raise ProfileError("profile selected no tests or commands")

    env = dict(os.environ)
    env["FLASHCLI_TEST_PROFILE"] = ",".join(args.profiles)
    env["FLASHCLI_TEST_STRICT"] = "0" if args.allow_skips else "1"
    env.setdefault("FLASHCLI_ACCEPTANCE_HOME", "/tmp/flashcli-acceptance")
    env.setdefault("PYTHONUNBUFFERED", "1")

    report: dict = {
        "profile": args.profiles,
        "modules": args.module,
        "commit": subprocess.run(["git", "-C", str(ROOT), "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip(),
        "platform": platform.platform(),
        "requires": requires,
        "optional": {"ran": optional_ran, "skipped": optional_skipped},
        "pytest": None,
        "go": None,
        "commands": [],
        "ok": False,
    }
    started = time.time()
    phases: list[dict] = []

    def phase(name: str, at: float) -> None:
        phases.append({"phase": name, "duration_s": round(time.time() - at, 2)})

    def finish(code: int, failed_phase: str | None = None) -> int:
        report["ok"] = code == 0
        report["duration_s"] = round(time.time() - started, 2)
        report["phases"] = phases
        if failed_phase:
            report["failed_phase"] = failed_phase
        path = write_report(label, report)
        append_timing(report)
        state = "PASS" if code == 0 else "FAIL"
        print(f"[test-profile] {state} {label} in {report['duration_s']}s -> {path.relative_to(ROOT)}")
        slowest = sorted(phases, key=lambda p: p["duration_s"], reverse=True)[:3]
        if slowest:
            print(
                "[test-profile] phases: "
                + ", ".join(f"{p['phase']}={p['duration_s']}s" for p in slowest)
            )
        if code == 0 and budget_s and report["duration_s"] > budget_s:
            print(
                f"[test-profile] WARN: {label} took {report['duration_s']}s, "
                f"budget {budget_s}s. Inspect the slowest phase above and compare with "
                f"`python scripts/test.py --timings`."
            )
        return code

    if build_bins and not args.no_build:
        at = time.time()
        proc = run(["bash", str(ROOT / "scripts" / "build_dev_bins.sh"), str(ROOT / "dist" / "go")], env)
        phase("build", at)
        if proc.returncode != 0:
            print(proc.stdout + proc.stderr, file=sys.stderr)
            return finish(proc.returncode, "build")

    if build_bins:
        env.setdefault("FLASHCLI_GO_BIN", str(ROOT / "dist" / "go" / "flashcli-linux-amd64"))
        env.setdefault("FLASHSERVER_BIN", str(ROOT / "dist" / "go" / "flashserver-linux-amd64"))

    if gofmt:
        at = time.time()
        proc = run(["gofmt", "-l", "."], env, cwd=ROOT / "go")
        phase("gofmt", at)
        if proc.returncode != 0 or proc.stdout.strip():
            print(proc.stdout + proc.stderr, file=sys.stderr)
            print("[test-profile] FAIL: gofmt reported files", file=sys.stderr)
            return finish(1, "gofmt")

    if selected:
        junit = REPORTS / f"{label}.xml"
        REPORTS.mkdir(parents=True, exist_ok=True)
        cmd = [sys.executable, "-m", "pytest", *[str(p) for p in selected], "-q", f"--junitxml={junit}"]
        at = time.time()
        proc = run(cmd, env, stream=True)
        phase("pytest", at)
        pytest_result = parse_junit(junit)
        pytest_result["exit"] = proc.returncode
        report["pytest"] = pytest_result
        if pytest_result["skipped"] and not args.allow_skips:
            print(
                f"[test-profile] FAIL: {pytest_result['skipped']} skipped pytest test(s): "
                + ", ".join(pytest_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "pytest")
        if proc.returncode != 0:
            return finish(proc.returncode, "pytest")

    if go:
        cmd = ["go", "test", "-json", "-count=1"]
        cover_out = ""
        if go_coverage:
            REPORTS.mkdir(parents=True, exist_ok=True)
            cover_out = str(REPORTS / "go-cover.out")
            cmd.extend(["-coverprofile=" + cover_out, "-covermode=atomic"])
        if go_tags:
            cmd.append("-tags=" + ",".join(go_tags))
        cmd.extend(go_packages)
        at = time.time()
        proc = run(cmd, env, cwd=ROOT / "go")
        phase("go", at)
        go_result = parse_go_json(proc.stdout)
        go_result["exit"] = proc.returncode
        report["go"] = go_result
        if cover_out:
            report["go_coverprofile"] = str(Path(cover_out).relative_to(ROOT))
            cov = run(["go", "tool", "cover", "-func=" + cover_out], env, cwd=ROOT / "go")
            if cov.returncode == 0:
                report["go_coverage"] = cov.stdout.strip().splitlines()[-1]
        if proc.returncode != 0:
            print(proc.stdout[-8000:], file=sys.stderr)
            print(proc.stderr[-4000:], file=sys.stderr)
            return finish(proc.returncode, "go")
        if go_result["skipped"] and not args.allow_skips:
            print(
                f"[test-profile] FAIL: {go_result['skipped']} skipped Go test(s): "
                + ", ".join(go_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "go")

    for argv in commands:
        argv = [str(ROOT / "tests" / "e2e" / "desktop" / "run_desktop_acceptance.ps1") if x == "{desktop_wrapper}" else x for x in argv]
        argv = [x.replace("{python}", sys.executable).replace("{root}", str(ROOT)) for x in argv]
        at = time.time()
        proc = run(argv, env, stream=True)
        elapsed = round(time.time() - at, 2)
        phase("command:" + Path(argv[0]).stem, at)
        report["commands"].append({"argv": argv, "exit": proc.returncode, "duration_s": elapsed})
        if proc.returncode != 0:
            return finish(proc.returncode, "command:" + Path(argv[0]).stem)

    if ("release" in args.profiles or "release-gpu" in args.profiles) and not args.allow_skips:
        marker = ROOT / "dist" / "e2e-pass.json"
        marker.parent.mkdir(parents=True, exist_ok=True)
        pytest_skipped = (report.get("pytest") or {}).get("skipped", 0)
        go_skipped = (report.get("go") or {}).get("skipped", 0)
        marker.write_text(
            json.dumps(
                {
                    "commit": report["commit"],
                    "heavy": True,
                    "network": True,
                    "strict": True,
                    "skipped": pytest_skipped + go_skipped,
                    "profile": label,
                    "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                },
                ensure_ascii=False,
            )
            + "\n",
            encoding="utf-8",
        )
        print(f"[test-profile] wrote {marker.relative_to(ROOT)}")
    return finish(0)


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except ProfileError as exc:
        print(f"[test-profile] ERROR: {exc}", file=sys.stderr)
        raise SystemExit(2)
