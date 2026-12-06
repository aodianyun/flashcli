#!/usr/bin/env python3
"""Profile-based test runner.

Profiles select (tier, module) paths and an environment contract. The runner
preflights required capabilities, runs pytest/go/cargo/commands, and fails when
a selected test is skipped. The `release` profile is one profile with
`--target gate|linux|linux-arm64|windows` and `--gpu`. Without `--target` it
runs every target applicable to the current host: Linux runs gate + linux +
linux-arm64; Windows runs the Linux targets inside WSL, then the native windows
package. `--target` narrows the run to exactly the named targets.
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import platform
import shlex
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


def host_arch() -> str:
    raw = platform.machine().lower()
    if raw in {"x86_64", "amd64"}:
        return "amd64"
    if raw in {"aarch64", "arm64"}:
        return "arm64"
    return raw


def resolve_profiles(
    names: list[str], data: dict, targets: list[str], gpu: bool
) -> tuple[list[dict], list[str]]:
    profiles = data["profiles"]
    resolved: list[dict] = []
    selected_targets: list[str] = []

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

    def target_profile(name: str, raw: dict) -> dict:
        nonlocal selected_targets
        if targets:
            unknown = [t for t in targets if t not in raw["targets"]]
            if unknown:
                raise ProfileError(
                    f"unknown release target(s): {', '.join(unknown)}; "
                    f"choose from {', '.join(raw['targets'])}"
                )
            chosen = list(targets)
        else:
            current = platform.system().lower()
            arch = host_arch()
            chosen = [
                target
                for target, block in raw["targets"].items()
                if (not block.get("platform") or block["platform"] == current)
                and (not block.get("host_arch") or block["host_arch"] == arch)
            ]
            if not chosen:
                raise ProfileError(
                    f"the release profile has no target for host {current!r}; "
                    f"targets: {', '.join(raw['targets'])}"
                )
        if gpu and "gate" not in chosen:
            raise ProfileError("--gpu requires the release `gate` target")
        merged: dict = {"budget_s": 0}
        for target in chosen:
            merged = merge(merged, raw["targets"][target])
        merged["budget_s"] = max(
            int(raw["targets"][target].get("budget_s", 0)) for target in chosen
        )
        merged["targets"] = chosen
        platforms = {
            raw["targets"][target].get("platform")
            for target in chosen
            if raw["targets"][target].get("platform")
        }
        if len(platforms) > 1:
            raise ProfileError(
                "cannot mix release targets for different platforms: "
                + ", ".join(sorted(platforms))
            )
        arches = {
            raw["targets"][target].get("host_arch")
            for target in chosen
            if raw["targets"][target].get("host_arch")
        }
        if len(arches) > 1:
            raise ProfileError(
                "cannot mix release targets for different host architectures: "
                + ", ".join(sorted(arches))
            )
        if gpu:
            merged["requires"] = list(
                dict.fromkeys([*merged.get("requires", []), "gpu", "native_host_abi"])
            )
            merged["gpu_required"] = True
        selected_targets = chosen
        return merged

    for name in names:
        raw = profiles[name]
        if "targets" in raw:
            resolved.append(target_profile(name, raw))
        else:
            if targets:
                raise ProfileError("--target is only valid for the release profile")
            if gpu:
                raise ProfileError("--gpu is only valid for the release gate")
            resolved.append(one(name, set()))
    return resolved, selected_targets


def release_target_plan(
    data: dict, requested: list[str], gpu: bool, host: str
) -> tuple[list[str], list[str], list[str]]:
    """Split release targets for a Windows host.

    On Windows the Linux targets must run inside WSL; the windows target runs
    natively. Linux hosts use the normal single-host resolution path.
    """
    raw = data["profiles"]["release"]["targets"]
    if requested:
        chosen = list(requested)
        unknown = [t for t in chosen if t not in raw]
        if unknown:
            raise ProfileError(
                f"unknown release target(s): {', '.join(unknown)}; "
                f"choose from {', '.join(raw)}"
            )
    elif host == "windows":
        # A Windows release host is expected to have WSL: run the complete
        # Linux gate/package set there, then the native Windows package.
        arch = host_arch()
        chosen = [
            target
            for target, block in raw.items()
            if not block.get("host_arch") or block["host_arch"] == arch
        ]
    else:
        chosen = [
            target
            for target, block in raw.items()
            if not block.get("platform") or block["platform"] == host
        ]
    if gpu and "gate" not in chosen:
        raise ProfileError("--gpu requires the release `gate` target")
    linux_targets = [t for t in chosen if raw[t].get("platform") == "linux"]
    windows_targets = [t for t in chosen if raw[t].get("platform") == "windows"]
    other = [t for t in chosen if not raw[t].get("platform")]
    if other:
        raise ProfileError(
            "release target(s) without a platform cannot be split on Windows: "
            + ", ".join(other)
        )
    return chosen, linux_targets, windows_targets


def dedupe_commands(commands: list[list[str]]) -> list[list[str]]:
    """Run an identical command only once when merged targets share a step."""
    out: list[list[str]] = []
    seen: set[tuple[str, ...]] = set()
    for argv in commands:
        key = tuple(str(item) for item in argv)
        if key in seen:
            continue
        seen.add(key)
        out.append(argv)
    return out


def _preferred_wsl_distro(exe: str) -> str:
    """Pick the release distro, preferring Ubuntu 24.04 when available."""
    try:
        proc = subprocess.run(
            [exe, "-l", "-q"], capture_output=True, timeout=20
        )
    except (OSError, subprocess.SubprocessError):
        return ""
    text = (proc.stdout or b"").decode("utf-16-le", errors="ignore")
    names = [
        line.replace("\ufeff", "").strip().strip("\x00")
        for line in text.splitlines()
    ]
    names = [name for name in names if name]
    for preferred in ("Ubuntu-24.04", "Ubuntu-22.04"):
        if preferred in names:
            return preferred
    return ""


def _wsl_base() -> list[str]:
    exe = shutil.which("wsl.exe") or shutil.which("wsl")
    if not exe:
        raise ProfileError(
            "Windows release requires WSL; install/enable WSL and retry "
            "(optionally set FLASHCLI_WSL_DISTRO)"
        )
    cmd = [exe]
    distro = os.environ.get("FLASHCLI_WSL_DISTRO", "").strip()
    if not distro:
        # The Windows default WSL distro may be unrelated (for example a
        # CentOS image); release needs the Ubuntu ABI used by the scheduler
        # bundles. Prefer Ubuntu 24.04 when it is installed.
        distro = _preferred_wsl_distro(exe)
    if distro:
        cmd.extend(["-d", distro])
    # Linux package release smoke needs root (dpkg/systemctl). Default the
    # delegated release child to root; FLASHCLI_WSL_USER can override for a
    # custom image, but install smoke will then fail unless that user can
    # install packages.
    user = os.environ.get("FLASHCLI_WSL_USER", "root").strip()
    if user:
        cmd.extend(["-u", user])
    return cmd


def _wsl_path() -> str:
    cmd = [*_wsl_base(), "-e", "wslpath", "-a", str(ROOT)]
    proc = subprocess.run(cmd, capture_output=True, text=True)
    if proc.returncode != 0 or not proc.stdout.strip():
        raise ProfileError(
            "cannot translate the repository path for WSL: "
            + (proc.stderr.strip() or "wslpath failed")
        )
    return proc.stdout.strip().splitlines()[-1]


def run_release_in_wsl(args, targets: list[str]) -> int:
    root = _wsl_path()
    child = (
        f"cd {shlex.quote(root)} && export PATH=/usr/lib/wsl/lib:$PATH"
        f" && python3 scripts/test.py release --target {shlex.quote(','.join(targets))}"
    )
    if args.gpu:
        child += " --gpu"
    if args.no_build:
        child += " --no-build"
    if args.allow_skips:
        child += " --allow-skips"
    for module in args.module:
        child += " --module " + shlex.quote(module)
    cmd = [*_wsl_base(), "-e", "bash", "-lc", child]
    print("[release] Windows host: delegating Linux targets to WSL: " + ", ".join(targets), flush=True)
    print("+ " + " ".join(cmd), flush=True)
    return subprocess.run(cmd, cwd=ROOT).returncode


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
        "profile": report.get("label") or "-".join(report.get("profile") or []),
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


def command_phase(argv: list[str]) -> str:
    """Name a command phase by its script, not the shell it runs under."""
    script = next((x for x in argv[1:] if x and not x.startswith("-")), "")
    return "command:" + Path(script or argv[0]).stem


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="*", help="profile name(s), e.g. pr, gateway scheduler")
    parser.add_argument("--module", action="append", default=[], help="intersect with module globs")
    parser.add_argument(
        "--target",
        action="append",
        default=[],
        help="release target: gate, linux, linux-arm64, windows; default is every host-applicable target; repeat or comma-separate",
    )
    parser.add_argument(
        "--gpu",
        action="store_true",
        help="require the real GPU scheduler matrix for the release gate",
    )
    parser.add_argument("--no-build", action="store_true", help="reuse existing dist/go binaries")
    parser.add_argument("--allow-skips", action="store_true", help="do not fail on skipped tests")
    parser.add_argument("--list", action="store_true", help="print selected files and exit")
    parser.add_argument("--timings", action="store_true", help="print recent profile timings and exit")
    args = parser.parse_args()
    if args.module and "release" in args.profiles and not args.list:
        parser.error(
            "--module cannot be combined with the release profile; the release gate must run every selected test"
        )

    if args.timings:
        return show_timing_history()
    if not args.profiles:
        parser.error("at least one profile is required (or use --timings)")

    raw_targets = list(
        dict.fromkeys(
            item.strip()
            for value in args.target
            for item in value.split(",")
            if item.strip()
        )
    )
    data = load_data()

    # Windows release hosts run the Linux gate/packages inside WSL and the
    # Windows package natively. Linux hosts never attempt Windows targets.
    local_gpu = args.gpu
    if (
        args.profiles == ["release"]
        and platform.system().lower() == "windows"
        and not args.list
    ):
        _, linux_targets, windows_targets = release_target_plan(
            data, raw_targets, args.gpu, "windows"
        )
        if windows_targets:
            # Fail before the expensive WSL run when the native Windows
            # prerequisites (for example an elevated shell) are missing.
            local_profiles, _ = resolve_profiles(
                ["release"], data, windows_targets, False
            )
            local_missing = missing_requirements(
                local_profiles[0].get("requires", [])
            )
            if local_missing:
                raise ProfileError("missing requirements: " + "; ".join(local_missing))
        if linux_targets:
            code = run_release_in_wsl(args, linux_targets)
            if code != 0:
                return code
        if not windows_targets:
            return 0
        raw_targets = windows_targets
        local_gpu = False

    profiles, release_targets = resolve_profiles(args.profiles, data, raw_targets, local_gpu)
    label = "-".join(args.profiles)
    if release_targets:
        if not raw_targets or release_targets == ["gate"]:
            label = "release"
        else:
            label = "release-" + "-".join(release_targets)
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
    commands = dedupe_commands(commands)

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
    # WSL exposes the Windows NVIDIA driver here, not always on PATH. Keep the
    # capability probe and the scheduler/E2E children on the same PATH.
    env["PATH"] = "/usr/lib/wsl/lib:" + env.get("PATH", "")
    env["FLASHCLI_TEST_PROFILE"] = ",".join(args.profiles)
    if release_targets:
        env["FLASHCLI_TEST_TARGET"] = ",".join(release_targets)
    env["FLASHCLI_TEST_STRICT"] = "0" if args.allow_skips else "1"
    env.setdefault("FLASHCLI_ACCEPTANCE_HOME", "/tmp/flashcli-acceptance")
    env.setdefault("PYTHONUNBUFFERED", "1")

    release_gate = "gate" in release_targets
    report: dict = {
        "profile": args.profiles,
        "label": label,
        "targets": release_targets,
        "gpu_required": bool(args.gpu),
        "release_gate": release_gate,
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

    if build_bins and not args.no_build:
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
        phase_name = command_phase(argv)
        phase(phase_name, at)
        report["commands"].append({"argv": argv, "exit": proc.returncode, "duration_s": elapsed})
        if proc.returncode != 0:
            return finish(proc.returncode, phase_name)

    if release_gate and not args.allow_skips:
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
                    "profile": "release",
                    "targets": release_targets,
                    "gpu_required": bool(args.gpu),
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
