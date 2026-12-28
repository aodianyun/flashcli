#!/usr/bin/env python3
"""Profile-based test runner.

Profiles are scenarios with explicit `platforms.linux` / `platforms.windows`
variants. The runner selects the current host's variant, automatically runs the
shared fast environment check once (it never prepares or repairs the
environment), runs pytest/go/cargo/commands, and fails when a selected test is
skipped. Shared tests run natively on each platform; Linux passing is never
substituted for Windows evidence.

On Windows, `--with-wsl` explicitly adds the Linux variant in the shared
dedicated `flashserver_test_ubuntu24` WSL environment; ordinary profiles never fall back to WSL.
`gate` and `install_smoke` are standalone profiles; `release` composes both and
defaults to all platforms (Windows native + WSL Linux on Windows; fail-closed on
Linux with a `--platform linux` hint). GPU blocks are required by default and are
waived only by the explicit, recorded `--skip-gpu` flag.

Only explicit command steps that declare reusable outputs may be restored after
an interrupted command run.  Go and pytest results are owned by those tools;
the runner does not duplicate their build or test caches.  The composed
`release` profile additionally reuses complete tree/environment-bound
`gate`/`install_smoke` component evidence independently for each platform and
finalizes the marker for the current commit.  `--fresh` bypasses command-step
state, component-evidence reuse, and Go's result cache.

Windows steps that explicitly declare `requires: ["admin"]` run directly when
already elevated; otherwise only that step is submitted to one persistent
elevation broker for this checkout (UAC once, reused across failures, fixes and
later administrator steps; manage it with `scripts/elevated_runner.py`). Ordinary builds, tests,
package steps and uploads stay in the normal-privilege parent process.
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import platform
import shlex
import subprocess
import sys
import time
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))


def _bind_materialized_bundle_source(root: Path = ROOT) -> Path | None:
    """Resolve protocol imports from the archived source during formal runs.

    The shared prepared environment keeps its editable install pointed at the
    developer checkout. A formal run must instead exercise the materialized
    Git tree. Child host interpreters receive a generated ``sitecustomize``
    directory; its prefix check deliberately leaves bundle venvs and other
    interpreters on their real installed packages.
    """
    if not (root / ".flashcli-materialized-source.json").is_file():
        return None
    source = (root / "flashcli-bundle" / "src").resolve()
    if not source.is_dir():
        raise RuntimeError("materialized flashcli-bundle source is missing")
    entry = str(source)
    if entry not in sys.path:
        sys.path.insert(0, entry)
    prefix = str(Path(sys.prefix).resolve())
    key = hashlib.sha256(os.path.normcase(prefix).encode("utf-8")).hexdigest()[:12]
    bootstrap = root / "dist" / "test-harness" / f"materialized-source-{key}"
    bootstrap.mkdir(parents=True, exist_ok=True)
    script = (
        "# Generated for one materialized formal test session.\n"
        "import os\nimport sys\n"
        f"if os.path.normcase(os.path.realpath(sys.prefix)) == os.path.normcase({prefix!r}):\n"
        f"    source = {entry!r}\n"
        "    if source in sys.path:\n"
        "        sys.path.remove(source)\n"
        "    sys.path.insert(0, source)\n"
    )
    target = bootstrap / "sitecustomize.py"
    if not target.is_file() or target.read_text(encoding="utf-8") != script:
        target.write_text(script, encoding="utf-8")
    current = os.environ.get("PYTHONPATH", "")
    parts = [part for part in current.split(os.pathsep) if part]
    parts = [part for part in parts if os.path.normcase(part) != os.path.normcase(str(bootstrap))]
    os.environ["PYTHONPATH"] = os.pathsep.join([str(bootstrap), *parts])
    return source


_bind_materialized_bundle_source()
from tests.support.shell import resolve_bash  # noqa: E402
TESTS = ROOT / "tests"
PROFILES_PATH = TESTS / "profiles.json"
DIST = ROOT / "dist"
REPORTS = DIST / "test-reports"
TIMINGS = REPORTS / "timings.jsonl"
STATE_DIR = DIST / "test-state"
TIMING_HISTORY = 20
STATE_VERSION = 2
# Values forwarded from the Windows runner into the WSL child. Path-valued
# variables must already be WSL paths; Windows paths are not forwarded.
WSL_FORWARD_ENV = (
    "FLASHCLI_RELEASE_INNER",
    "FLASHCLI_RELEASE_ENVIRONMENT_DIGEST",
    "FLASHCLI_TEST_ENV_CHECKED",
    "PIP_INDEX_URL",
    "PIP_TRUSTED_HOST",
    "UV_INDEX_URL",
    "UV_DEFAULT_INDEX",
    "HF_ENDPOINT",
    "HF_HUB_ENDPOINT",
    "GOPROXY",
    "GOSUMDB",
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "NO_PROXY",
    "FLASHCLI_SCHEDULER_PORT",
    "FLASHCLI_TEST_HEARTBEAT_S",
    "FLASHCLI_TEST_PROBE_TIMEOUT_S",
    "FLASHCLI_TEST_INDEX_TIMEOUT_S",
    "FLASHCLI_TEST_SLOW_PROBE_S",
    "FLASHCLI_ACCEPTANCE_HOME",
    "FLASHCLI_SCHEDULER_HOME",
    "FLASHCLI_TEST_PY312",
    "FLASHRT_INCLUDE_DIRS",
)
WSL_PATH_ENV = {
    "FLASHCLI_ACCEPTANCE_HOME",
    "FLASHCLI_SCHEDULER_HOME",
    "FLASHCLI_TEST_PY312",
    "FLASHRT_INCLUDE_DIRS",
}

sys.path.insert(0, str(TESTS))
sys.path.insert(0, str(ROOT / "scripts"))
from release_identity import source_identity  # noqa: E402
from test_environment import activate_if_prepared  # noqa: E402
from workspace_paths import apply_saved_env, apply_work_env  # noqa: E402
from test_errors import ProfileError  # noqa: E402
from test_plan import (  # noqa: E402
    Step,
    _resolve_argv,
    command_phase,
    dedupe_steps,
    host_arch,
    host_os,
    profile_has_variant,
    profile_variants,
    release_components,
    resolve_profiles,
    step_entries_to_steps,
)
from test_wsl_support import (  # noqa: E402
    _artifact_cache_valid,
    _cleanup_import_image,
    _clone_template_image,
    _configure_test_distro,
    _download_rootfs,
    _ensure_disposable_wsl,
    _record_artifact_sha,
    _reject_daily_or_host_distro,
    _release_wsl_distro,
    _rollback_failed_distro_import,
    _sanitize_cloned_distro,
    _sha256_file,
    _test_wsl_root,
    _test_wsl_rootfs_for,
    _wsl_base,
    _wsl_distro_names,
    _wsl_distro_version,
    _wsl_exe,
    _wsl_path,
    ensure_package_wsl,
    ensure_test_wsl,
    require_prepared_wsl,
    require_disposable_wsl,
    test_wsl_rootfs,
)
from test_process import (  # noqa: E402
    StepResult,
    _kill_tree,
    _resolve_exec_argv,
    _resolve_windows_bash,
    run_process,
)
from support.capabilities import (  # noqa: E402
    _has_admin,
    stale_dev_bins,
)


def load_data() -> dict:
    return json.loads(PROFILES_PATH.read_text(encoding="utf-8"))


def _requested_platforms(args) -> list[str]:
    """Platform variants requested by this invocation, for report provenance."""
    explicit = getattr(args, "requested_platforms", None)
    if explicit:
        return [item.strip() for item in str(explicit).split(",") if item.strip()]
    profiles = list(getattr(args, "profiles", []) or [])
    if profiles == ["release"]:
        requested = getattr(args, "platform", None) or "all"
        return ["linux", "windows"] if requested == "all" else [requested]
    current = host_os()
    if getattr(args, "with_wsl", False) and current == "windows":
        return ["windows", "linux"]
    return [current]


def _require_environment_evidence(args, data: dict) -> None:
    """Run the fast environment gate once before this top-level execution."""
    if os.environ.get("FLASHCLI_TEST_ENV_CHECKED") == "1":
        return
    if os.environ.get("FLASHCLI_TEST_WSL") != "1":
        try:
            activate_if_prepared(required=True)
        except RuntimeError as exc:
            raise ProfileError(str(exc)) from exc
    from test_env_check import check_environment, render_result  # noqa: PLC0415

    requested = getattr(args, "platform", None) or "all"
    with_wsl = bool(getattr(args, "with_wsl", False)) or (
        host_os() == "windows"
        and args.profiles == ["release"]
        and requested in {"all", "linux"}
    )
    result = check_environment(
        list(args.profiles),
        platform=host_os(),
        skip_gpu=bool(getattr(args, "skip_gpu", False)),
        with_wsl=with_wsl,
        network=False,
        no_build=bool(getattr(args, "no_build", False)),
    )
    render_result(result)
    if not result["ok"]:
        prepare = " ".join(args.profiles) + (" --with-wsl" if with_wsl else "")
        raise ProfileError(
            "environment check failed; no tests were executed. Prepare with "
            f"`python scripts/test_env_prepare.py {prepare}` then rerun this command"
        )
    os.environ["FLASHCLI_TEST_ENV_CHECKED"] = "1"









def release_commit_on_origin_dev(root: Path = ROOT) -> tuple[bool, str]:
    """Check that HEAD is reachable from origin/dev after fetching it.

    A release is only valid for a commit that is already merged into ``dev``:
    ``dev`` is PR-only, so a local or unpushed commit has no reviewed history
    and cannot be the released tip. The caller turns a False result into a hard
    profile error; tests call this directly with a temporary repository.
    """

    # The outer formal-profile runner validates origin/dev before creating a
    # materialized Git-archive tree. Inside that tree there is intentionally no
    # .git metadata, so trust only the verified materialization identity.
    try:
        from release_materialization import MANIFEST_NAME, materialized_identity

        if (root / MANIFEST_NAME).is_file():
            identity = materialized_identity(root)
            if identity is not None:
                return True, identity.commit
            return False, "materialized source identity is invalid or was modified"
    except ImportError:
        pass

    def run_git(*args: str, timeout: float = 120) -> subprocess.CompletedProcess:
        return subprocess.run(
            ["git", "-C", str(root), *args],
            capture_output=True,
            text=True,
            timeout=timeout,
        )

    head = run_git("rev-parse", "HEAD", timeout=30)
    if head.returncode != 0:
        return False, "cannot read HEAD: " + (head.stderr.strip() or "git rev-parse failed")
    sha = head.stdout.strip()
    fetch = run_git(
        "fetch",
        "--quiet",
        "origin",
        "+refs/heads/dev:refs/remotes/origin/dev",
    )
    if fetch.returncode != 0:
        detail = fetch.stderr.strip() or fetch.stdout.strip() or "git fetch failed"
        return False, (
            f"cannot verify release commit {sha[:12]} against origin/dev: {detail}. "
            "Configure read access to origin and retry."
        )
    ancestor = run_git("merge-base", "--is-ancestor", "HEAD", "origin/dev", timeout=60)
    if ancestor.returncode != 0:
        return False, (
            f"release commit {sha[:12]} is not on origin/dev. dev is PR-only: "
            "merge the change through a pull request before running the release "
            "gate (see CONTRIBUTING.md -> Git workflow)."
        )
    return True, sha


def require_release_commit_on_dev(root: Path = ROOT) -> None:
    """Refuse the release profile unless HEAD is on origin/dev."""

    ok, detail = release_commit_on_origin_dev(root)
    if not ok:
        raise ProfileError(detail)
    print(f"[ok] release commit {detail[:12]} is on origin/dev", flush=True)




































def run_profiles_in_wsl(
    args,
    profiles: list[str],
    check_only: bool = False,
) -> int:
    require_disposable_wsl()
    distro = _release_wsl_distro()
    root = _wsl_path()
    profile_args = " ".join(shlex.quote(name) for name in profiles)
    requested = shlex.quote(",".join(_requested_platforms(args)))
    child = (
        f"cd {shlex.quote(root)} && "
        "export PATH=/usr/local/go/bin:$HOME/.cargo/bin:/usr/lib/wsl/lib:$PATH && "
        "export FLASHCLI_TEST_WSL=1"
    )
    for key in WSL_FORWARD_ENV:
        value = os.environ.get(key, "")
        if not value:
            continue
        if key in WSL_PATH_ENV and not value.startswith("/"):
            continue
        child += f" && export {key}={shlex.quote(value)}"
    child += f" && python3 scripts/test.py {profile_args} --requested-platforms {requested}"
    if getattr(args, "skip_gpu", False):
        child += " --skip-gpu"
    if getattr(args, "no_build", False):
        child += " --no-build"
    if getattr(args, "allow_skips", False):
        child += " --allow-skips"
    if getattr(args, "list", False):
        child += " --list"
    if getattr(args, "list_steps", False):
        child += " --list-steps"
    if getattr(args, "fresh", False):
        child += " --fresh"
    if getattr(args, "last_failed", False):
        child += " --last-failed"
    for module in getattr(args, "module", []):
        child += " --module " + shlex.quote(module)
    cmd = [*_wsl_base(), "-e", "bash", "-lc", child]
    print(
        f"[wsl] delegating {'run' if not check_only else 'check'} "
        f"{','.join(profiles)} to shared prepared environment {distro}",
        flush=True,
    )
    result = run_process(cmd, dict(os.environ), cwd=ROOT, stream=True)
    return result.returncode


def _forward_child_flags(args) -> list[str]:
    flags: list[str] = []
    if getattr(args, "skip_gpu", False):
        flags.append("--skip-gpu")
    if getattr(args, "no_build", False):
        flags.append("--no-build")
    if getattr(args, "allow_skips", False):
        flags.append("--allow-skips")
    if getattr(args, "list", False):
        flags.append("--list")
    if getattr(args, "list_steps", False):
        flags.append("--list-steps")
    if getattr(args, "fresh", False):
        flags.append("--fresh")
    if getattr(args, "last_failed", False):
        flags.append("--last-failed")
    for module in getattr(args, "module", []):
        flags.extend(["--module", module])
    return flags


def _invoke_profile(name: str, args, extra_env: dict[str, str] | None = None) -> int:
    """Run one component profile in a child process on the current host."""
    cmd = [
        sys.executable,
        str(Path(__file__).resolve()),
        name,
        "--requested-platforms",
        ",".join(_requested_platforms(args)),
        *_forward_child_flags(args),
    ]
    env = dict(os.environ)
    if extra_env:
        env.update(extra_env)
    print(f"[profile] -> {' '.join(cmd)}", flush=True)
    proc = subprocess.run(cmd, cwd=ROOT, env=env)
    return proc.returncode


def _combine_variant_reports(base_label: str, platform_names: list[str], profile_names: list[str]) -> None:
    """Write an aggregate report from per-platform variant reports."""
    summaries: dict[str, dict] = {}
    total_duration = 0.0
    all_ok = True
    failed_phase = None
    for profile_name in profile_names:
        for platform_name in platform_names:
            path = REPORTS / f"{profile_name}-{platform_name}.json"
            if not path.is_file():
                continue
            try:
                data = json.loads(path.read_text(encoding="utf-8"))
            except (OSError, json.JSONDecodeError):
                continue
            total_duration += float(data.get("duration_s") or 0)
            ok = bool(data.get("ok"))
            all_ok = all_ok and ok
            if not ok and failed_phase is None:
                failed_phase = data.get("failed_phase") or "failed"
            summaries[f"{profile_name}.{platform_name}"] = {
                "ok": ok,
                "duration_s": data.get("duration_s"),
                "failed_phase": data.get("failed_phase"),
                "requested_platforms": data.get("requested_platforms", []),
                "waivers": data.get("waivers", {}),
                "cleanup": data.get("cleanup", {"status": "not-required"}),
                "wsl": data.get("wsl", False),
                "report": path.name,
            }
    if not summaries:
        return
    all_requested_platforms: list[str] = []
    for summary in summaries.values():
        for item in summary.get("requested_platforms", []):
            if item not in all_requested_platforms:
                all_requested_platforms.append(item)
    aggregate = {
        "profile": profile_names,
        "label": base_label,
        "ok": all_ok,
        "duration_s": round(total_duration, 2),
        "requested_platforms": all_requested_platforms,
        "variants": summaries,
        "failed_phase": failed_phase,
    }
    if len(summaries) == 1:
        only = next(iter(summaries.values()))
        only_path = REPORTS / str(only["report"])
        try:
            report = json.loads(only_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            report = {}
        report = dict(report)
        report["label"] = base_label
        report["variant_report"] = only_path.name
        report["variants"] = summaries
        write_report(base_label, report)
    else:
        write_report(base_label, aggregate)
        if len(profile_names) > 1:
            for platform_name in platform_names:
                platform_summary = {
                    key: value
                    for key, value in summaries.items()
                    if key.endswith("." + platform_name)
                }
                if not platform_summary:
                    continue
                platform_ok = all(value.get("ok") for value in platform_summary.values())
                platform_failed = next(
                    (value.get("failed_phase") for value in platform_summary.values() if not value.get("ok")),
                    None,
                )
                write_report(
                    f"{base_label}-{platform_name}",
                    {
                        "profile": profile_names,
                        "label": f"{base_label}-{platform_name}",
                        "platform": platform_name,
                        "requested_platforms": all_requested_platforms,
                        "ok": platform_ok,
                        "duration_s": round(
                            sum(float(value.get("duration_s") or 0) for value in platform_summary.values()),
                            2,
                        ),
                        "variants": platform_summary,
                        "failed_phase": platform_failed,
                    },
                )


def _run_component_in_wsl(
    args, name: str, check_only: bool = False
) -> int:
    """Run one component in its dedicated distro without leaking env to siblings."""
    previous = os.environ.get("FLASHCLI_WSL_DISTRO")
    try:
        kind = "package" if name == "install_smoke" else "gate"
        distro = require_prepared_wsl(kind)
        os.environ["FLASHCLI_WSL_DISTRO"] = distro
        return run_profiles_in_wsl(args, [name], check_only=check_only)
    finally:
        if previous is None:
            os.environ.pop("FLASHCLI_WSL_DISTRO", None)
        else:
            os.environ["FLASHCLI_WSL_DISTRO"] = previous


def _run_release_in_wsl(args, components: list[str], check_only: bool = False) -> int:
    for name in components:
        code = _run_component_in_wsl(args, name, check_only=check_only)
        if code != 0:
            return code
    return 0


def _read_report_json(path: Path) -> dict | None:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def _report_evidence_valid(
    report: dict | None,
    component: str,
    identity,
    environment_digest: str,
) -> bool:
    if report is None or report.get("ok") is not True:
        return False
    if report.get("git_tree") != identity.git_tree or report.get("clean") is not True:
        return False
    report_environment = report.get("environment")
    if (
        not isinstance(report_environment, dict)
        or report_environment.get("digest") != environment_digest
    ):
        return False
    report_profiles = report.get("profile")
    if isinstance(report_profiles, str):
        report_profiles = [report_profiles]
    if component not in (report_profiles or []):
        return False
    if report.get("waivers") not in ({}, None):
        return False
    cleanup = report.get("cleanup")
    if cleanup is not None and (
        not isinstance(cleanup, dict)
        or cleanup.get("status") not in {"ok", "not-required", "persistent-shared"}
    ):
        return False
    return True


def _gate_evidence_reusable(identity, environment_digest: str, platform: str) -> bool:
    marker = _read_report_json(DIST / "e2e-pass.json")
    if marker is None:
        return False
    if marker.get("tree") != identity.fingerprint:
        return False
    if marker.get("git_tree") != identity.git_tree or marker.get("clean") is not True:
        return False
    marker_environment = marker.get("environment")
    if (
        not isinstance(marker_environment, dict)
        or marker_environment.get("digest") != environment_digest
    ):
        return False
    from release_gate_evidence import validate_marker  # noqa: PLC0415

    if validate_marker(
        marker,
        identity.commit,
        identity.git_tree,
        platforms=(platform,),
    ):
        return False
    report = _read_report_json(REPORTS / f"gate-{platform}.json")
    return _report_evidence_valid(report, "gate", identity, environment_digest)


def _install_smoke_evidence_reusable(
    identity, environment_digest: str, platform: str
) -> bool:
    report = _read_report_json(REPORTS / f"install_smoke-{platform}.json")
    return _report_evidence_valid(report, "install_smoke", identity, environment_digest)


def _reuse_release_component(args, component: str, platform: str) -> bool:
    """Reuse a verified component for the same clean tree and environment.

    Rebase-and-merge preserves ``HEAD^{tree}``; each component is skipped
    independently when its own tree/environment-bound evidence is complete.
    ``--fresh`` explicitly forces execution again.
    """
    if getattr(args, "fresh", False) or getattr(args, "list", False) or getattr(
        args, "list_steps", False
    ):
        return False
    if (
        os.environ.get("FLASHCLI_RELEASE_INNER") != "1"
        or os.environ.get("FLASHCLI_TEST_PROFILE")
    ):
        return False
    environment_digest = os.environ.get("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "").strip()
    identity = source_identity(ROOT)
    if identity is None or not identity.clean or not environment_digest:
        return False
    if component == "gate":
        reusable = _gate_evidence_reusable(identity, environment_digest, platform)
    elif component == "install_smoke":
        reusable = _install_smoke_evidence_reusable(identity, environment_digest, platform)
    else:
        reusable = False
    if not reusable:
        return False
    report_path = REPORTS / f"{component}-{platform}.json"
    report = _read_report_json(report_path)
    if report is not None and report.get("commit") != identity.commit:
        report["commit"] = identity.commit
        report_path.write_text(
            json.dumps(report, indent=2, ensure_ascii=False) + "\n",
            encoding="utf-8",
        )
    if component == "gate":
        marker_path = DIST / "e2e-pass.json"
        marker = _read_report_json(marker_path)
        if marker is not None:
            marker["commit"] = identity.commit
            marker["at"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
            marker_path.write_text(
                json.dumps(marker, ensure_ascii=False) + "\n", encoding="utf-8"
            )
    print(
        f"[reuse] {component}/{platform}: matching tree-bound evidence for "
        f"tree {identity.git_tree[:12]}, environment {environment_digest[:12]}; skipping",
        flush=True,
    )
    return True


def _run_release(args, data: dict) -> int:
    components = release_components(data)
    requested = getattr(args, "platform", None) or "all"
    host = host_os()
    if args.with_wsl:
        raise ProfileError(
            "release uses --platform linux|windows|all; --with-wsl is for ordinary profiles"
        )
    if args.module:
        raise ProfileError(
            "--module cannot be combined with the release profile; the release gate must run every selected test"
        )
    if host == "linux":
        if requested == "windows":
            raise ProfileError(
                "release --platform windows requires a Windows host; full release of all platforms "
                "requires native Windows evidence"
            )
        if requested != "linux":
            raise ProfileError(
                "release requires all platforms by default; the current Linux host cannot "
                "provide native Windows evidence. Run the explicit Linux-only partial release with:\n"
                "  python scripts/test.py release --platform linux"
            )
        if not args.list and not args.list_steps:
            require_release_commit_on_dev()
        for name in components:
            if _reuse_release_component(args, name, "linux"):
                continue
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        if not args.list and not args.list_steps:
            _combine_variant_reports("release", ["linux"], components)
        return 0

    if requested == "windows":
        if not args.list and not args.list_steps:
            require_release_commit_on_dev()
        for name in components:
            if _reuse_release_component(args, name, "windows"):
                continue
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        if not args.list and not args.list_steps:
            _combine_variant_reports("release", ["windows"], components)
        return 0

    if not args.list and not args.list_steps:
        require_release_commit_on_dev()

    platform_names: list[str] = []
    if requested in {"linux", "all"}:
        if args.list or args.list_steps:
            print(
                "[i] Linux variants run in WSL on Windows; inspect them on a Linux host "
                "or with `python scripts/test.py gate --with-wsl --list-steps` from WSL",
                flush=True,
            )
        else:
            pending = [
                name
                for name in components
                if not _reuse_release_component(args, name, "linux")
            ]
            if pending:
                code = _run_release_in_wsl(args, pending)
                if code != 0:
                    return code
        platform_names.append("linux")
    if requested in {"windows", "all"}:
        for name in components:
            if _reuse_release_component(args, name, "windows"):
                continue
            extra = (
                {"FLASHCLI_RELEASE_PLATFORM_COMPONENT": "windows"}
                if requested == "all"
                else None
            )
            code = _invoke_profile(name, args, extra_env=extra)
            if code != 0:
                return code
        platform_names.append("windows")
    if not args.list and not args.list_steps:
        _combine_variant_reports("release", platform_names, components)
    return 0


def _run_with_wsl(args, data: dict) -> int:
    if host_os() != "windows":
        raise ProfileError("--with-wsl is only valid on Windows")
    names = list(args.profiles)
    local_names = [name for name in names if profile_has_variant(name, data, "windows")]
    missing_local = [name for name in names if name not in local_names]
    if missing_local:
        print(
            "[i] no native Windows variant for "
            + ", ".join(missing_local)
            + "; running their Linux variants in WSL only (not native Windows evidence)",
            flush=True,
        )
    def run_local() -> int:
        if not local_names:
            return 0
        code = _invoke_profile(local_names[0], args)
        if code != 0 or len(local_names) == 1:
            return code
        # Multiple local profiles are run one by one so each gets its own
        # platform-variant report and state.
        for name in local_names[1:]:
            code = _invoke_profile(name, args)
            if code != 0:
                return code
        return 0

    if local_names and not (args.list or args.list_steps):
        code = run_local()
        if code != 0:
            return code
    if args.list or args.list_steps:
        # Inspect without creating a WSL distro: report the local variant plan
        # and note the explicit Linux/WSL addition.
        if local_names:
            code = run_local()
            if code != 0:
                return code
        if missing_local:
            print("[i] Linux/WSL variants available via --with-wsl: " + ", ".join(missing_local))
        return 0
    for name in names:
        code = _run_component_in_wsl(args, name, check_only=False)
        if code != 0:
            return code
    for name in names:
        _combine_variant_reports(name, ["windows", "linux"], [name])
    return 0


def expand_patterns(patterns: list[str], modules: dict, module_names: list[str]) -> set[Path]:
    selected: set[Path] = set()

    def matches(pattern: str) -> set[Path]:
        found: set[Path] = set()
        for raw in glob.glob(str(TESTS / pattern), recursive=True):
            path = Path(raw)
            if path.is_file() and path.suffix == ".py" and (
                path.name.startswith("test_") or path.name.endswith("_test.py")
            ):
                found.add(path)
        return found

    for pattern in patterns:
        selected |= matches(pattern)
    if module_names:
        module_paths: set[Path] = set()
        for name in module_names:
            if name not in modules:
                raise ProfileError(f"unknown module: {name}")
            for pattern in modules[name]:
                module_paths |= matches(pattern)
        selected &= module_paths
    return selected










def _git(root: Path, *args: str) -> str | None:
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), *args], capture_output=True, text=True, timeout=60
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return proc.stdout if proc.returncode == 0 else None


def tree_fingerprint(root: Path = ROOT) -> str | None:
    """Stable source fingerprint: Git tree for clean trees, content digest when dirty."""
    identity = source_identity(root)
    return identity.fingerprint if identity else None


def step_key(step: Step) -> str:
    material = json.dumps([step.name, step.argv], ensure_ascii=False)
    return hashlib.sha256(material.encode("utf-8")).hexdigest()[:16]


def step_fingerprint(step: Step, tree: str, env: dict[str, str]) -> str:
    relevant_env = {
        key: value
        for key, value in sorted(env.items())
        if key.startswith("FLASHCLI_") and not key.startswith("FLASHCLI_TEST_")
    }
    payload = {
        "version": STATE_VERSION,
        "tree": tree,
        "name": step.name,
        "argv": step.argv,
        "outputs": step.outputs,
        "timeout_s": step.timeout_s,
        "expected_s": step.expected_s,
        "platform": platform.platform(),
        "profile": env.get("FLASHCLI_TEST_PROFILE", ""),
        "platform_variant": env.get("FLASHCLI_TEST_PLATFORM", ""),
        "env": relevant_env,
        "extra": step.extra,
    }
    return hashlib.sha256(
        json.dumps(payload, ensure_ascii=False, sort_keys=True).encode("utf-8")
    ).hexdigest()


class StepState:
    """Persisted step outcomes for resumable release runs."""

    def __init__(self, path: Path, enabled: bool):
        self.path = path
        self.enabled = enabled
        self.data: dict = {"version": STATE_VERSION, "steps": {}}

    def load(self) -> None:
        if not self.enabled or not self.path.is_file():
            return
        try:
            data = json.loads(self.path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            print(f"[i] ignoring unreadable step state {self.path}: {exc}", flush=True)
            return
        if not isinstance(data, dict) or data.get("version") != STATE_VERSION:
            print(f"[i] ignoring step state with an unknown version: {self.path}", flush=True)
            return
        if isinstance(data.get("steps"), dict):
            self.data["steps"] = data["steps"]

    def clear(self) -> None:
        if not self.enabled:
            return
        self.data["steps"] = {}
        self.save()

    def record(self, key: str) -> dict | None:
        value = self.data["steps"].get(key)
        return value if isinstance(value, dict) else None

    def forget(self, key: str) -> None:
        if not self.enabled:
            return
        if self.data["steps"].pop(key, None) is not None:
            self.save()

    def remember(self, key: str, record: dict) -> None:
        if not self.enabled:
            return
        self.data["steps"][key] = record
        self.save()

    def save(self) -> None:
        if not self.enabled:
            return
        try:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            tmp = self.path.with_suffix(self.path.suffix + ".tmp")
            tmp.write_text(
                json.dumps(self.data, indent=2, ensure_ascii=False) + "\n",
                encoding="utf-8",
            )
            os.replace(tmp, self.path)
        except OSError as exc:
            print(f"[i] cannot write step state {self.path}: {exc}", flush=True)


def _outputs_present(step: Step, root: Path = ROOT) -> list[str]:
    return [name for name in step.outputs if not (root / name).exists()]


def _output_digest(path: Path) -> str | None:
    if not path.exists():
        return None
    digest = hashlib.sha256()
    if path.is_file():
        digest.update(b"file\0")
        try:
            with path.open("rb") as handle:
                for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                    digest.update(chunk)
        except OSError:
            return None
        return digest.hexdigest()
    if path.is_dir():
        digest.update(b"dir\0")
        try:
            for item in sorted(path.rglob("*")):
                rel = item.relative_to(path).as_posix().encode("utf-8", "surrogateescape")
                digest.update(rel + b"\0")
                if item.is_symlink():
                    digest.update(b"link\0" + os.readlink(item).encode("utf-8", "surrogateescape"))
                elif item.is_file():
                    digest.update(b"file\0")
                    with item.open("rb") as handle:
                        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                            digest.update(chunk)
                elif item.is_dir():
                    digest.update(b"dir\0")
                digest.update(b"\0")
        except OSError:
            return None
        return digest.hexdigest()
    return None


def _output_hashes(step: Step, root: Path = ROOT) -> dict[str, str]:
    result: dict[str, str] = {}
    for name in step.outputs:
        digest = _output_digest(root / name)
        if digest is None:
            return {}
        result[name] = digest
    return result


def can_resume(
    record: dict | None, fingerprint: str, step: Step, root: Path = ROOT
) -> bool:
    if not step.reusable or not record or not record.get("ok"):
        return False
    if record.get("fingerprint") != fingerprint:
        return False
    if _outputs_present(step, root):
        return False
    saved_hashes = record.get("output_hashes")
    if not isinstance(saved_hashes, dict):
        return False
    return saved_hashes == _output_hashes(step, root)


def run_step(
    step: Step,
    env: dict[str, str],
    state: StepState,
    fingerprint: str,
    resume: bool,
    report: dict,
) -> StepResult:
    key = step_key(step)
    record = state.record(key) if resume else None
    if resume and can_resume(record, fingerprint, step):
        saved = float(record.get("duration_s") or 0)
        print(
            f"[skip] {step.name} (same commit/tree/command; saved {saved:.1f}s)",
            flush=True,
        )
        report["steps"].append(
            {
                "name": step.name,
                "status": "resumed",
                "exit": 0,
                "duration_s": 0,
                "saved_s": saved,
                "outputs": step.outputs,
            }
        )
        return StepResult(0, "", "", 0.0, resumed=True)

    # Invalidate before executing: an interrupted step must never be reused.
    state.forget(key)
    limits = []
    if step.timeout_s:
        limits.append(f"timeout {step.timeout_s:.0f}s")
    if step.expected_s:
        limits.append(f"expected <={step.expected_s:.0f}s")
    suffix = f" ({', '.join(limits)})" if limits else ""
    print(f"[step] {step.name}{suffix}", flush=True)
    admin_required = "admin" in step.extra.get("requires", [])
    if admin_required and os.environ.get("FLASHCLI_ADMIN_SESSION") and not _has_admin():
        result = StepResult(
            returncode=1,
            stdout="",
            stderr="administrator session was lost; nested elevation is forbidden",
            duration_s=0.0,
        )
    elif admin_required and host_os() == "windows" and not _has_admin():
        workflow = str(step.extra.get("workflow") or step.name)
        try:
            broker = _elevated_runner().submit_workflow(
                workflow,
                source=ROOT,
                env=env,
                timeout_s=float(step.timeout_s or 1800),
                follow=step.stream,
                extra=(
                    {"flavor": step.extra["workflow_flavor"]}
                    if step.extra.get("workflow_flavor")
                    else None
                ),
            )
            result = StepResult(
                returncode=int(broker.get("returncode", 1)),
                stdout=str(broker.get("stdout") or ""),
                stderr=str(broker.get("stderr") or ""),
                duration_s=float(broker.get("duration_s") or 0),
                timed_out=bool(broker.get("timed_out")),
            )
            report.setdefault("broker_workflows", []).append(
                {
                    "workflow": workflow,
                    "request_id": broker.get("request_id"),
                    "session_id": broker.get("session_id"),
                    "uac_count": 1,
                }
            )
        except Exception as exc:  # noqa: BLE001 - make broker failure a normal step failure
            result = StepResult(1, "", str(exc), 0.0)
    else:
        result = run_process(
            step.argv,
            env,
            cwd=Path(step.cwd) if step.cwd else None,
            timeout=step.timeout_s,
            stream=step.stream,
        )
    entry = {
        "name": step.name,
        "status": "executed",
        "exit": result.returncode,
        "duration_s": result.duration_s,
        "timed_out": result.timed_out,
        "stalled": result.stalled,
        "outputs": step.outputs,
    }
    if result.stalled:
        entry["status"] = "stalled"
        report["steps"].append(entry)
        return result
    if result.timed_out:
        entry["status"] = "timeout"
        report["steps"].append(entry)
        return result
    if result.returncode != 0:
        if result.stderr:
            print(result.stderr, file=sys.stderr)
        entry["status"] = "failed"
        report["steps"].append(entry)
        return result
    if step.save_output:
        target = ROOT / step.save_output
        try:
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(result.stdout, encoding="utf-8")
        except OSError as exc:
            print(
                f"[test-profile] FAIL: cannot write {step.save_output}: {exc}",
                file=sys.stderr,
            )
            result.returncode = 1
            entry["status"] = "output-write-failed"
            report["steps"].append(entry)
            return result
    missing = _outputs_present(step)
    if missing:
        print(
            "[test-profile] FAIL: step produced no declared output: " + ", ".join(missing),
            file=sys.stderr,
        )
        result.returncode = 1
        entry["status"] = "missing-output"
        entry["missing_outputs"] = missing
        report["steps"].append(entry)
        return result
    if step.reusable:
        state.remember(
            key,
            {
                "name": step.name,
                "ok": True,
                "fingerprint": fingerprint,
                "duration_s": result.duration_s,
                "outputs": step.outputs,
                "output_hashes": _output_hashes(step),
                "finished_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            },
        )
    entry["status"] = "passed"
    report["steps"].append(entry)
    message = f"[ok] {step.name} {result.duration_s:.1f}s"
    if step.expected_s and result.duration_s > step.expected_s:
        message += (
            f"  WARN: exceeded expected {step.expected_s:.0f}s by "
            f"{result.duration_s - step.expected_s:.0f}s; inspect this step before merging"
        )
    print(message, flush=True)
    return result


def parse_junit(path: Path) -> dict:
    result = {
        "tests": 0,
        "failures": 0,
        "errors": 0,
        "skipped": 0,
        "skipped_tests": [],
        "slowest": [],
    }
    if not path.is_file():
        return result
    tree = ET.parse(path)
    root = tree.getroot()
    suites = [root] if root.tag == "testsuite" else root.findall("testsuite")
    slowest: list[tuple[float, str]] = []
    for suite in suites:
        result["tests"] += int(suite.attrib.get("tests", 0))
        result["failures"] += int(suite.attrib.get("failures", 0))
        result["errors"] += int(suite.attrib.get("errors", 0))
        result["skipped"] += int(suite.attrib.get("skipped", 0))
        for case in suite.findall("testcase"):
            name = case.attrib.get("name", "?")
            if case.find("skipped") is not None:
                result["skipped_tests"].append(name)
            try:
                slowest.append((float(case.attrib.get("time", 0)), name))
            except ValueError:
                pass
    result["slowest"] = [
        {"test": name, "duration_s": round(seconds, 2)}
        for seconds, name in sorted(slowest, reverse=True)[:10]
        if seconds > 0
    ]
    return result


def parse_go_json(output: str) -> dict:
    result = {
        "passed": 0,
        "failed": 0,
        "skipped": 0,
        "skipped_tests": [],
        "failed_tests": [],
        "slowest": [],
    }
    slowest: list[tuple[float, str]] = []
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
            try:
                slowest.append((float(event.get("Elapsed", 0)), test))
            except (TypeError, ValueError):
                pass
        elif action == "fail":
            result["failed"] += 1
            result["failed_tests"].append(test)
        elif action == "skip":
            result["skipped"] += 1
            result["skipped_tests"].append(test)
    result["slowest"] = [
        {"test": name, "duration_s": round(seconds, 2)}
        for seconds, name in sorted(slowest, reverse=True)[:10]
        if seconds > 0
    ]
    return result


def write_report(name: str, report: dict) -> Path:
    REPORTS.mkdir(parents=True, exist_ok=True)
    path = REPORTS / f"{name}.json"
    path.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    return path


def _env_waivers() -> dict:
    """Record explicit host-environment overrides as non-clean evidence."""
    waivers: dict = {}
    for env_key, key, description in (
        (
            "FLASHCLI_ALLOW_HOST_WSL",
            "host_wsl",
            "allow non-disposable/host-runtime WSL distro (not clean release evidence)",
        ),
        (
            "FLASHCLI_ALLOW_HOST_INSTALL_SMOKE",
            "host_install_smoke",
            "run Windows installer smoke on the host instead of a disposable VM (not clean evidence)",
        ),
        (
            "FLASHCLI_ALLOW_HOST_DESKTOP",
            "host_desktop",
            "target the host desktop daemon/runtime instead of a disposable daemon (not clean evidence)",
        ),
        (
            "FLASHCLI_DISPOSABLE_HOST",
            "disposable_host",
            "explicitly assert a disposable Linux host/VM/container for install smoke",
        ),
    ):
        if os.environ.get(env_key) == "1":
            waivers[key] = {
                "env": env_key,
                "value": "1",
                "description": description,
                "clean_evidence": False,
            }
            print(
                f"[preflight] WARN: {env_key}=1 is recorded as a non-clean-evidence waiver: "
                f"{description}",
                flush=True,
            )
    return waivers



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
        "steps_resumed": report.get("steps_resumed", 0),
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
        slow = sorted(
            record.get("phases", []), key=lambda p: p.get("duration_s", 0), reverse=True
        )[:3]
        detail = ", ".join(f"{p.get('phase')}={p.get('duration_s')}s" for p in slow)
        state = "ok" if record.get("ok") else f"FAIL({record.get('failed_phase') or '?'})"
        resumed = record.get("steps_resumed") or 0
        suffix = f"  resumed={resumed}" if resumed else ""
        print(
            f"{record.get('at')}  {record.get('profile'):<24} {state:<18} "
            f"{record.get('duration_s')}s  {detail}{suffix}"
        )
    return 0




def _elevated_runner():
    scripts_dir = str(ROOT / "scripts")
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
    import elevated_runner  # noqa: PLC0415 - optional Windows elevation helper

    return elevated_runner


def should_materialize_formal_run(args) -> bool:
    if os.environ.get("FLASHCLI_RELEASE_INNER") == "1":
        return False
    # Unit tests replace these module globals with an isolated profile fixture;
    # only the real checked-in release profiles use the formal materializer.
    if PROFILES_PATH.resolve() != (TESTS / "profiles.json").resolve():
        return False
    if any(
        getattr(args, flag, False)
        for flag in ("list", "list_steps", "timings")
    ):
        return False
    names = set(getattr(args, "profiles", []) or [])
    # Keep every cheap argument error on the normal non-materialized path so a
    # malformed command cannot fetch/build a tree or trigger an administrator
    # workflow before it is rejected.
    if "release" in names and (
        getattr(args, "module", None)
        or getattr(args, "with_wsl", False)
        or len(names) != 1
    ):
        return False
    if "gate" in names and getattr(args, "module", None):
        return False
    if getattr(args, "platform", None) and "release" not in names:
        return False
    return bool(names & {"gate", "install_smoke", "release"})


def _run_materialized_formal(args) -> int:
    from release_session import ReleaseMaterializedRun, ReleaseSessionError

    names = list(args.profiles)
    if names == ["release"] and host_os() == "windows":
        # release is only valid for a reviewed commit on origin/dev. This check
        # runs against the outer checkout before any source materialization.
        require_release_commit_on_dev(ROOT)
    include_wsl = host_os() == "windows" and (
        bool(getattr(args, "with_wsl", False))
        or (names == ["release"] and getattr(args, "platform", None) in {None, "all"})
        or (names == ["install_smoke"] and getattr(args, "with_wsl", False))
    )
    try:
        session = ReleaseMaterializedRun(ROOT, include_wsl=include_wsl)
        return session.run([str(item) for item in sys.argv[1:]])
    except ReleaseSessionError as exc:
        raise ProfileError(str(exc)) from exc






def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profiles", nargs="*", help="profile name(s), e.g. pr, gateway scheduler")
    parser.add_argument("--module", action="append", default=[], help="intersect with module globs")
    parser.add_argument(
        "--with-wsl",
        action="store_true",
        help="Windows: additionally run the Linux variant in the disposable WSL test distro",
    )
    parser.add_argument(
        "--skip-gpu",
        action="store_true",
        help="explicitly waive the declared gpu_block (recorded in reports/evidence)",
    )
    parser.add_argument(
        "--platform",
        choices=("all", "linux", "windows"),
        default=None,
        help="release platform selection (default: all); Linux hosts require explicit --platform linux",
    )
    parser.add_argument(
        "--no-build",
        action="store_true",
        help="reuse existing snapshot outputs (normal dev profiles reuse dist/go)",
    )
    parser.add_argument("--allow-skips", action="store_true", help="do not fail on skipped tests")
    parser.add_argument(
        "--last-failed",
        action="store_true",
        help="use pytest's native cached last-failed selection",
    )
    parser.add_argument("--list", action="store_true", help="print selected files and exit")
    parser.add_argument("--list-steps", action="store_true", help="print the executable step plan and exit")
    parser.add_argument(
        "--fresh",
        action="store_true",
        help="bypass reusable command outputs and Go's native test-result cache",
    )
    parser.add_argument("--timings", action="store_true", help="print recent profile timings and exit")
    parser.add_argument("--requested-platforms", default=None, help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.allow_skips and set(args.profiles) & {"pr", "release", "heavy", "gate"}:
        parser.error(
            "--allow-skips is not allowed for pr/release/heavy/gate; move the test to the profile that owns its environment"
        )
    if args.timings:
        return show_timing_history()
    if not args.profiles:
        parser.error("at least one profile is required (or use --timings)")

    data = load_data()
    apply_saved_env(os.environ)
    if not (args.list or args.list_steps):
        _require_environment_evidence(args, data)
    if should_materialize_formal_run(args):
        return _run_materialized_formal(args)
    if args.profiles == ["release"]:
        if args.module:
            parser.error(
                "--module cannot be combined with the release profile; the release gate must run every selected test"
            )
        return _run_release(args, data)
    if args.module and "gate" in args.profiles:
        parser.error(
            "--module cannot be combined with gate; the release gate must run every selected test"
        )
    if "release" in args.profiles:
        parser.error("the release profile cannot be combined with other profiles")
    if args.platform:
        parser.error("--platform is only valid for the release profile")
    if args.with_wsl:
        if host_os() != "windows":
            raise ProfileError("--with-wsl is only valid on Windows")
        return _run_with_wsl(args, data)

    profiles = resolve_profiles(args.profiles, data, host_os(), args.skip_gpu)
    base_label = "-".join(args.profiles)
    if args.module:
        base_label += "-" + "-".join(args.module)
    current = host_os()
    label = f"{base_label}-{current}"

    requires: list[str] = []
    include: list[str] = []
    modules: list[str] = []
    entries: list = []
    go_packages: list[str] = []
    go_tags: list[str] = []
    go = False
    go_coverage = False
    gofmt = False
    early_compile = False
    build_bins = False
    gpu_block_info: list[dict] = []
    for profile in profiles:
        requires.extend(profile.get("requires", []))
        include.extend(profile.get("include", []))
        modules.extend(profile.get("modules", []))
        entries.extend(profile.get("commands", []))
        entries.extend(profile.get("steps", []))
        go_packages.extend(profile.get("go_packages", []))
        go_tags.extend(profile.get("go_tags", []))
        go = go or bool(profile.get("go"))
        go_coverage = go_coverage or bool(profile.get("go_coverage"))
        gofmt = gofmt or bool(profile.get("gofmt"))
        early_compile = early_compile or bool(profile.get("early_compile"))
        build_bins = build_bins or bool(profile.get("build_dev_bins"))
        if profile.get("_gpu_block", {}).get("present"):
            gpu_block_info.append(profile["_gpu_block"])

    budgets = [p["budget_s"] for p in profiles if p.get("budget_s")]
    budget_s = sum(budgets) if budgets else None
    default_timeout = max(300.0, float(budget_s or 1800) * 2)

    requires = list(dict.fromkeys(requires))
    waived_gpu = any(item.get("waived") for item in gpu_block_info)
    gpu_required = any(not item.get("waived") for item in gpu_block_info)
    waivers: dict = {}
    if waived_gpu and args.skip_gpu:
        waived_blocks = list(
            dict.fromkeys(
                block
                for item in gpu_block_info
                if item.get("waived")
                for block in item.get("blocks_skipped", [])
            )
        )
        waivers["gpu"] = {
            "flag": "--skip-gpu",
            "blocks_skipped": waived_blocks or ["gpu_block"],
        }
        print(
            "[preflight] WARN: --skip-gpu explicitly waives the declared gpu_block; "
            "required non-GPU checks continue and the waiver is recorded",
            flush=True,
        )
    waivers.update(_env_waivers())

    # Environment inspection is a separate, read-only command; the top-level
    # invocation already ran the shared fast check and no check receipt is stored.
    checks: list[dict] = []

    if not (args.list or args.list_steps) and "dev_bins" in requires and (
        args.no_build or not build_bins
    ):
        stale = stale_dev_bins(ROOT)
        if stale:
            raise ProfileError(
                "--no-build/reused dev binaries are older than go/ sources ("
                + ", ".join(stale)
                + "); run scripts/build_dev_bins.sh and retry"
            )

    include = list(dict.fromkeys(include))
    modules = list(dict.fromkeys(modules))
    go_packages = list(dict.fromkeys(go_packages)) or ["./..."]
    go_tags = list(dict.fromkeys(go_tags))
    steps = step_entries_to_steps(entries, default_timeout, arch=host_arch())

    profile_module_paths: list[str] = []
    for name in modules:
        if name not in data["modules"]:
            raise ProfileError(f"unknown module: {name}")
        profile_module_paths.extend(data["modules"][name])
    selected = expand_patterns(include + profile_module_paths, data["modules"], args.module)
    selected = sorted(selected)

    dev_bins_steps: list[Step] = []
    if build_bins and not args.no_build:
        if current == "windows":
            version = "0.0.0"
            pyproject = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
            for line in pyproject.splitlines():
                stripped = line.strip()
                if stripped.startswith("version") and "=" in stripped:
                    version = stripped.split("=", 1)[1].strip().strip('"')
                    break
            for name, cmd, output in (
                ("dev-bins", "flashcli", "flashcli-windows-amd64.exe"),
                ("dev-bins-server", "flashserver", "flashserver-windows-amd64.exe"),
            ):
                dev_bins_steps.append(
                    Step(
                        name=name,
                        argv=[
                            "go",
                            "build",
                            "-trimpath",
                            "-buildvcs=false",
                            "-ldflags",
                            f"-X github.com/aodianyun/flashcli/go/internal/version.Version={version}",
                            "-o",
                            str(DIST / "go" / output),
                            f"./cmd/{cmd}",
                        ],
                        timeout_s=600,
                        expected_s=120,
                        outputs=[f"dist/go/{output}"],
                        cwd=str(ROOT / "go"),
                    )
                )
        else:
            dev_bins_steps.append(
                Step(
                    name="dev-bins",
                    argv=["bash", str(ROOT / "scripts" / "build_dev_bins.sh"), str(DIST / "go")],
                    timeout_s=600,
                    expected_s=120,
                    outputs=[
                        "dist/go/flashcli-linux-amd64",
                        "dist/go/flashserver-linux-amd64",
                    ],
                )
            )

    if args.list:
        for path in selected:
            print(path.relative_to(TESTS))
        return 0
    if args.list_steps:
        plan: list[tuple[str, float | None, float | None, list[str]]] = []
        for dev_step in dev_bins_steps:
            plan.append(
                (dev_step.name, dev_step.timeout_s, dev_step.expected_s, dev_step.outputs)
            )
        if gofmt:
            plan.append(("gofmt", 120, 30, []))
        if early_compile and go:
            plan.append(("go-compile", 600, 120, []))
        if selected:
            plan.append(("pytest", default_timeout, float(budget_s or 0) or None, []))
        if go:
            plan.append(("go", default_timeout, float(budget_s or 0) or None, []))
        for step in steps:
            plan.append((step.name, step.timeout_s, step.expected_s, step.outputs))
        for name, timeout, expected, outputs in plan:
            print(
                f"{name}\ttimeout={timeout or '-'}s\texpected={expected or '-'}s"
                + (f"\toutputs={','.join(outputs)}" if outputs else "")
            )
        return 0

    if not selected and not steps and not go and not dev_bins_steps:
        if waived_gpu:
            raise ProfileError(
                "profile has no non-GPU tests after --skip-gpu; remove the waiver or select a non-GPU profile"
            )
        raise ProfileError("profile selected no tests or commands")

    env = dict(os.environ)
    # WSL exposes the Windows NVIDIA driver here, not always on PATH. Keep the
    # capability probe and the scheduler/E2E children on the same PATH.
    if os.name != "nt":
        env["PATH"] = "/usr/lib/wsl/lib:" + env.get("PATH", "")
    env["FLASHCLI_TEST_PROFILE"] = ",".join(args.profiles)
    env["FLASHCLI_TEST_PLATFORM"] = current
    env["FLASHCLI_TEST_STRICT"] = "0" if args.allow_skips else "1"
    if current == "windows" and os.name == "nt":
        apply_work_env(env)
    env.setdefault("FLASHCLI_ACCEPTANCE_HOME", str(DIST / "cache" / "acceptance"))
    env.setdefault("PYTHONUNBUFFERED", "1")
    if "dev_bins" in requires:
        # Keep the fingerprint stable across profile selections: a package-only
        # run sees the same binary pointers as a full gate run. The files are
        # produced by the dev-bins/go-assets step before any test consumes them.
        if current == "windows":
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-windows-amd64.exe"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-windows-amd64.exe"))
        else:
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-linux-amd64"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-linux-amd64"))

    gate_profile = any(item.get("profile") == "gate" for item in profiles)
    wsl_run = os.environ.get("FLASHCLI_TEST_WSL") == "1"
    if os.environ.get("FLASHCLI_ADMIN_SESSION"):
        elevation = {
            "mode": "broker_session",
            "uac_count": int(os.environ.get("FLASHCLI_ELEVATION_UAC_COUNT", "1")),
            "session_id": os.environ["FLASHCLI_ADMIN_SESSION"],
        }
    elif _has_admin():
        elevation = {"mode": "already_admin", "uac_count": 0}
    else:
        elevation = {"mode": "no_admin", "uac_count": 0}
    initial_source = source_identity(ROOT)
    environment_evidence = None
    if os.environ.get("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST"):
        from release_environment import environment_identity

        observed = environment_identity()
        environment_evidence = {
            "digest": os.environ["FLASHCLI_RELEASE_ENVIRONMENT_DIGEST"],
            "role": observed["role"],
            "components": observed["components"],
            "toolchain_lock_sha256": observed["toolchain_lock_sha256"],
            "vm_versions_lock_sha256": observed["vm_versions_lock_sha256"],
        }
    requested_platforms = _requested_platforms(args)
    report: dict = {
        "profile": args.profiles,
        "label": label,
        "base_label": base_label,
        "platform": current,
        "requested_platforms": requested_platforms,
        "platform_detail": platform.platform(),
        "wsl": wsl_run,
        "gpu_required": gpu_required,
        "gpu_waived": waived_gpu,
        "waivers": waivers,
        "cleanup": (
            {
                "status": "persistent-shared",
                "distro": os.environ.get("FLASHCLI_WSL_DISTRO", ""),
                "cleanup": "explicit-only",
            }
            if wsl_run
            else {"status": "not-required"}
        ),
        "elevation": elevation,
        "environment": environment_evidence,
        "release_gate": gate_profile,
        "modules": args.module,
        "commit": initial_source.commit if initial_source else "",
        "requires": requires,
        "preflight": checks,
        "pytest": None,
        "go": None,
        "steps": [],
        "commands": [],
        "ok": False,
    }
    started = time.time()
    phases: list[dict] = []

    def record_phase(name: str, duration: float) -> None:
        phases.append({"phase": name, "duration_s": round(duration, 2)})

    def finish(code: int, failed_phase: str | None = None) -> int:
        workflows = report.get("broker_workflows") or []
        if workflows and not os.environ.get("FLASHCLI_ADMIN_SESSION") and not _has_admin():
            report["elevation"] = {
                "mode": "broker_session",
                "uac_count": 1,
                "session_id": workflows[0].get("session_id", ""),
                "workflows": workflows,
            }
        report["ok"] = code == 0
        report["duration_s"] = round(time.time() - started, 2)
        report["phases"] = phases
        report["steps_resumed"] = sum(
            1 for item in report["steps"] if item.get("status") == "resumed"
        )
        if failed_phase:
            report["failed_phase"] = failed_phase
        path = write_report(label, report)
        aggregate = dict(report)
        aggregate["label"] = base_label
        aggregate["variant_report"] = path.name
        aggregate["variants"] = {
            current: {
                "ok": report["ok"],
                "duration_s": report.get("duration_s"),
                "failed_phase": report.get("failed_phase"),
                "waivers": report.get("waivers", {}),
                "cleanup": report.get("cleanup", {"status": "not-required"}),
                "wsl": report.get("wsl", False),
                "report": path.name,
            }
        }
        write_report(base_label, aggregate)
        append_timing(report)
        state = "PASS" if code == 0 else "FAIL"
        try:
            shown = path.relative_to(ROOT)
        except ValueError:
            shown = path
        print(f"[test-profile] {state} {label} in {report['duration_s']}s -> {shown}")
        slowest = sorted(phases, key=lambda p: p["duration_s"], reverse=True)[:3]
        if slowest:
            print(
                "[test-profile] phases: "
                + ", ".join(f"{p['phase']}={p['duration_s']}s" for p in slowest)
            )
        if report["steps_resumed"]:
            print(f"[test-profile] resumed {report['steps_resumed']} step(s)")
        if code == 0 and budget_s and report["duration_s"] > budget_s:
            print(
                f"[test-profile] WARN: {label} took {report['duration_s']}s, "
                f"budget {budget_s}s. Inspect the slowest phase above and compare with "
                f"`python scripts/test.py --timings`."
            )
        return code

    state_enabled = True
    use_resume = not args.fresh
    state_name = f"{base_label}-{current}.json"
    state = StepState(STATE_DIR / state_name, state_enabled)
    source = source_identity(ROOT)
    if source is not None:
        report["commit"] = source.commit
    tree = source.fingerprint if source else None
    git_tree_value = source.git_tree if source else ""
    report["git_tree"] = git_tree_value
    report["clean"] = bool(source and source.clean)
    if tree is None:
        print(
            "[i] cannot read git HEAD/status; step resume is disabled for this run",
            flush=True,
        )
        state.enabled = False
        use_resume = False
    if state.enabled:
        state.load()
        if args.fresh:
            state.clear()

    def fingerprint(step: Step) -> str:
        return step_fingerprint(step, tree or "", env)

    def execute(step: Step) -> StepResult:
        result = run_step(step, env, state, fingerprint(step), use_resume, report)
        if not result.resumed:
            record_phase(step.name, result.duration_s)
        return result

    if dev_bins_steps:
        for dev_step in dev_bins_steps:
            result = execute(dev_step)
            if result.returncode != 0:
                return finish(result.returncode, dev_step.name)
        if current == "windows":
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-windows-amd64.exe"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-windows-amd64.exe"))
        else:
            env.setdefault("FLASHCLI_GO_BIN", str(DIST / "go" / "flashcli-linux-amd64"))
            env.setdefault("FLASHSERVER_BIN", str(DIST / "go" / "flashserver-linux-amd64"))

    if gofmt:
        step = Step(
            name="gofmt",
            argv=["gofmt", "-l", "."],
            timeout_s=120,
            expected_s=30,
            stream=False,
            cwd=str(ROOT / "go"),
        )
        result = execute(step)
        if result.returncode != 0 or result.stdout.strip():
            # `gofmt -l` exits 0 even when it lists files; do not record that
            # run as a reusable success.
            state.forget(step_key(step))
            if report["steps"]:
                report["steps"][-1]["status"] = "failed"
            if result.timed_out:
                print("[test-profile] FAIL: gofmt timed out", file=sys.stderr)
            else:
                print(result.stdout + result.stderr, file=sys.stderr)
                print("[test-profile] FAIL: gofmt reported files", file=sys.stderr)
            return finish(1, "gofmt")

    if early_compile and go:
        compile_cmd = ["go", "test", "-run", "^$"]
        if go_tags:
            compile_cmd.append("-tags=" + ",".join(go_tags))
        compile_cmd.extend(go_packages)
        step = Step(
            name="go-compile",
            argv=compile_cmd,
            timeout_s=600,
            expected_s=120,
            stream=False,
            cwd=str(ROOT / "go"),
            extra={"packages": go_packages, "tags": go_tags},
            reusable=False,
        )
        result = execute(step)
        if result.returncode != 0:
            print(result.stdout[-8000:], file=sys.stderr)
            print(result.stderr[-4000:], file=sys.stderr)
            return finish(result.returncode, "go-compile")

    if selected:
        junit = REPORTS / f"{label}.xml"
        REPORTS.mkdir(parents=True, exist_ok=True)
        step = Step(
            name="pytest",
            argv=[
                sys.executable,
                "-m",
                "pytest",
                *[str(p) for p in selected],
                *(["--lf"] if args.last_failed else []),
                "-q",
                "--durations=10",
                f"--junitxml={junit}",
            ],
            timeout_s=default_timeout,
            expected_s=float(budget_s or 0) or None,
            outputs=[str(junit.relative_to(ROOT))],
            extra={"paths": [str(p.relative_to(TESTS)) for p in selected]},
            reusable=False,
        )
        result = execute(step)
        pytest_result = parse_junit(junit)
        pytest_result["exit"] = result.returncode
        report["pytest"] = pytest_result
        if pytest_result["slowest"]:
            print(
                "[pytest] slowest: "
                + ", ".join(
                    f"{item['test']}={item['duration_s']}s" for item in pytest_result["slowest"][:5]
                )
            )
        if pytest_result["skipped"] and not args.allow_skips:
            state.forget(step_key(step))
            print(
                f"[test-profile] FAIL: {pytest_result['skipped']} skipped pytest test(s): "
                + ", ".join(pytest_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "pytest")
        if result.returncode != 0:
            if result.timed_out:
                print(
                    f"[test-profile] pytest exceeded {step.timeout_s:.0f}s; "
                    "inspect the slowest tests above and fix the stalled environment",
                    file=sys.stderr,
                )
            return finish(result.returncode, "pytest")

    if go:
        # Go owns package-level reuse.  --fresh explicitly bypasses its
        # successful test-result cache for checks that must observe live state.
        cmd = ["go", "test", "-json"]
        if args.fresh:
            cmd.append("-count=1")
        cover_out = ""
        if go_coverage:
            REPORTS.mkdir(parents=True, exist_ok=True)
            cover_out = str(REPORTS / "go-cover.out")
            cmd.extend(["-coverprofile=" + cover_out, "-covermode=atomic"])
        if go_tags:
            cmd.append("-tags=" + ",".join(go_tags))
        cmd.extend(go_packages)
        go_log_path = REPORTS / f"go-test-{current}.jsonl"
        try:
            go_log = str(go_log_path.relative_to(ROOT))
        except ValueError:
            go_log = str(go_log_path)
        go_outputs = [go_log]
        if cover_out:
            go_outputs.append(str(Path(cover_out).relative_to(ROOT)))
        step = Step(
            name="go",
            argv=cmd,
            timeout_s=default_timeout,
            expected_s=float(budget_s or 0) or None,
            outputs=go_outputs,
            extra={"packages": go_packages, "tags": go_tags},
            stream=False,
            cwd=str(ROOT / "go"),
            save_output=go_log,
            reusable=False,
        )
        result = execute(step)
        raw = result.stdout
        if not raw and (ROOT / go_log).is_file():
            raw = (ROOT / go_log).read_text(encoding="utf-8")
        go_result = parse_go_json(raw)
        go_result["exit"] = result.returncode
        report["go"] = go_result
        if cover_out:
            report["go_coverprofile"] = str(Path(cover_out).relative_to(ROOT))
            cov = run_process(
                ["go", "tool", "cover", "-func=" + cover_out], env, cwd=ROOT / "go", timeout=120
            )
            if cov.returncode == 0:
                report["go_coverage"] = cov.stdout.strip().splitlines()[-1]
        if go_result["slowest"]:
            print(
                "[go] slowest: "
                + ", ".join(
                    f"{item['test']}={item['duration_s']}s" for item in go_result["slowest"][:5]
                )
            )
        if result.returncode != 0:
            failure_output = result.stdout[-8000:]
            if result.stderr:
                failure_output += "\n[stderr]\n" + result.stderr[-4000:]
            REPORTS.mkdir(parents=True, exist_ok=True)
            if raw:
                try:
                    log_path = ROOT / go_log
                    log_path.parent.mkdir(parents=True, exist_ok=True)
                    log_path.write_text(raw, encoding="utf-8")
                except OSError:
                    pass
            failure_path = REPORTS / f"{label}-go-failure.log"
            failure_path.write_text(failure_output, encoding="utf-8")
            go_result["failure_log"] = str(failure_path.relative_to(ROOT))
            print(result.stdout[-8000:], file=sys.stderr)
            return finish(result.returncode, "go")
        if go_result["skipped"] and not args.allow_skips:
            state.forget(step_key(step))
            print(
                f"[test-profile] FAIL: {go_result['skipped']} skipped Go test(s): "
                + ", ".join(go_result["skipped_tests"]),
                file=sys.stderr,
            )
            return finish(1, "go")

    for step in steps:
        result = execute(step)
        report["commands"].append(
            {
                "argv": step.argv,
                "name": step.name,
                "exit": result.returncode,
                "duration_s": result.duration_s,
                "timed_out": result.timed_out,
                "stalled": result.stalled,
            }
        )
        if result.returncode != 0:
            if result.stalled:
                print(
                    f"[test-profile] {step.name} produced no output for "
                    f"{os.environ.get('FLASHCLI_TEST_STALL_S', '?')}s; the process tree was killed. "
                    "Inspect the last output above; raise FLASHCLI_TEST_STALL_S only for a known slow step.",
                    file=sys.stderr,
                )
            elif result.timed_out:
                print(
                    f"[test-profile] {step.name} exceeded {step.timeout_s:.0f}s; "
                    "the process tree was killed. Check the mirror/network/tool it was waiting on.",
                    file=sys.stderr,
                )
            return finish(result.returncode, step.name)

    if gate_profile and not args.allow_skips:
        marker = DIST / "e2e-pass.json"
        marker.parent.mkdir(parents=True, exist_ok=True)
        clean_worktree = bool(source and source.clean)
        existing: dict = {}
        if marker.is_file():
            try:
                loaded = json.loads(marker.read_text(encoding="utf-8"))
                if (
                    isinstance(loaded, dict)
                    and loaded.get("git_tree") == git_tree_value
                    and loaded.get("tree") == (tree or "")
                    and loaded.get("clean") is clean_worktree
                    and (loaded.get("environment") or {}).get("digest")
                    == (report.get("environment") or {}).get("digest")
                ):
                    existing = loaded
            except (OSError, json.JSONDecodeError):
                existing = {}
        platforms = dict(existing.get("platforms") or {})
        pytest_skipped = (report.get("pytest") or {}).get("skipped", 0)
        go_skipped = (report.get("go") or {}).get("skipped", 0)
        platform_entry = {
            "ok": True,
            "strict": True,
            "skipped": pytest_skipped + go_skipped,
            "gpu_required": gpu_required,
            "gpu_waived": waived_gpu,
            "waivers": waivers,
            "cleanup": report.get("cleanup", {"status": "not-required"}),
            "elevation": report["elevation"],
            "environment": report.get("environment"),
            "profile": ",".join(args.profiles),
            "modules": sorted(set(args.module)),
            "wsl": wsl_run,
            "tree": tree or "",
            "git_tree": git_tree_value,
            "clean": clean_worktree,
            "steps_executed": sum(
                1 for item in report["steps"] if item.get("status") == "passed"
            ),
            "steps_resumed": sum(
                1 for item in report["steps"] if item.get("status") == "resumed"
            ),
            "report": f"{label}.json",
            "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        platforms[current] = platform_entry
        total_skipped = sum(int(item.get("skipped", 0)) for item in platforms.values())
        marker.write_text(
            json.dumps(
                {
                    "commit": report["commit"],
                    "tree": tree or "",
                    "git_tree": git_tree_value,
                    "clean": clean_worktree,
                    "modules": sorted(set(args.module)),
                    "heavy": True,
                    "network": True,
                    "strict": True,
                    "skipped": total_skipped,
                    "profile": "release",
                    "environment": report.get("environment"),
                    "platforms": platforms,
                    "gpu_required": any(
                        bool(item.get("gpu_required")) for item in platforms.values()
                    ),
                    "gpu_waived": any(
                        bool(item.get("gpu_waived")) for item in platforms.values()
                    ),
                    "steps_executed": sum(
                        1 for item in report["steps"] if item.get("status") == "passed"
                    ),
                    "steps_resumed": sum(
                        1 for item in report["steps"] if item.get("status") == "resumed"
                    ),
                    "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                },
                ensure_ascii=False,
            )
            + "\n",
            encoding="utf-8",
        )
        try:
            shown_marker = marker.relative_to(ROOT)
        except ValueError:
            shown_marker = marker
        print(f"[test-profile] wrote {shown_marker}")
    return finish(0)


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except ProfileError as exc:
        print(f"[test-profile] ERROR: {exc}", file=sys.stderr)
        raise SystemExit(2)
