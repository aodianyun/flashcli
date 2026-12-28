#!/usr/bin/env python3
"""Prepare the shared dedicated test environment.

Preparation intentionally delegates installation to the existing standard
tools.  Host compilers, GPU drivers, virtualisation features, and clean VM
images remain owned by their normal installers and platform tooling; missing
items are reported with the command that can prepare them instead of being
reimplemented here.
"""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
SCRIPTS = ROOT / "scripts"
if str(SCRIPTS) not in sys.path:
    sys.path.insert(0, str(SCRIPTS))
TESTS = ROOT / "tests"
if str(TESTS) not in sys.path:
    sys.path.insert(0, str(TESTS))

from test_env_requirements import host_os, requirements_for  # noqa: E402
from test_environment import (  # noqa: E402
    TEST_EXTRAS_MODULES,
    environment_python,
    environment_root,
    probe_python_environment,
)
from workspace_paths import (  # noqa: E402
    apply_saved_env,
    apply_work_env,
    save_saved_env,
)


COMMAND_TIMEOUT_S = 900


def _work_env() -> dict[str, str]:
    env = os.environ.copy()
    if os.name == "nt":
        apply_work_env(env)
    return env


def _run(
    argv: list[str],
    *,
    cwd: Path = ROOT,
    timeout: float = COMMAND_TIMEOUT_S,
    env: dict[str, str] | None = None,
) -> None:
    print("[env-prepare] $", " ".join(argv), flush=True)
    try:
        subprocess.run(argv, cwd=cwd, check=True, timeout=timeout, env=env)
    except subprocess.TimeoutExpired as exc:
        raise RuntimeError(
            f"environment preparation command timed out after {timeout:.0f}s: "
            + " ".join(argv)
        ) from exc


def prepare_python_test_environment(
    *,
    recreate: bool,
    dry_run: bool = False,
    spec: str | None = None,
    modules: tuple[str, ...] = TEST_EXTRAS_MODULES,
    minimum_versions: dict[str, str] | None = None,
) -> tuple[Path, str]:
    """Create a dedicated venv and install declared repository test extras."""
    root = environment_root()
    target_python = environment_python(root)
    uv = shutil.which("uv")
    probe = probe_python_environment(
        target_python, modules, minimum_versions=minimum_versions
    )
    if target_python.is_file() and not recreate and probe.ok:
        print(f"[env-prepare] dedicated test environment already complete; skip: {root}")
        return target_python, "skipped"

    def create(clear: bool) -> None:
        if uv:
            argv = [uv, "venv", "--python", sys.executable]
            if clear or root.exists():
                argv.append("--clear")
            argv.append(str(root))
        else:
            argv = [sys.executable, "-m", "venv"]
            if clear or root.exists():
                argv.append("--clear")
            argv.append(str(root))
        if dry_run:
            print("[env-prepare] would run:", " ".join(argv))
        else:
            _run(argv, env=_work_env())

    package_spec = spec or f"{ROOT / 'flashcli-bundle'}[infer,test]"

    def install(*, fresh: bool = False) -> None:
        extra_args = ["--editable", package_spec] if spec is None else [package_spec]
        if uv:
            argv = [
                uv,
                "pip",
                "install",
                "--python",
                str(target_python),
                "--link-mode",
                "copy",
                *(["--reinstall", "--no-cache"] if fresh else []),
                *extra_args,
            ]
        else:
            argv = [str(target_python), "-m", "pip", "install", *extra_args]
        if dry_run:
            print("[env-prepare] would run:", " ".join(argv))
        else:
            _run(argv, env=_work_env())

    if recreate:
        create(True)
    elif not root.exists():
        create(False)
    elif not target_python.is_file() or not probe.interpreter_ok:
        raise RuntimeError(
            f"existing test environment interpreter is unhealthy: {root}; "
            "rerun with --recreate to rebuild it explicitly"
        )
    if dry_run:
        install()
        return target_python, "planned"

    install(fresh=recreate)
    post_install = probe_python_environment(
        target_python, modules, minimum_versions=minimum_versions
    )
    if not post_install.ok:
        raise RuntimeError(
            "dedicated test environment is still incomplete after preparation: "
            + post_install.detail
            + ("; existing environments are never rebuilt automatically"
               if not recreate
               else "")
        )
    return target_python, "prepared"


def _failed_requirements(checked: dict) -> set[str]:
    raw = checked.get("failed_requirements")
    if isinstance(raw, (list, tuple, set)):
        return {str(item) for item in raw}
    output = str(checked.get("output", ""))
    found: set[str] = set()
    if "test_extras" in output:
        found.add("test_extras")
    return found


def prepare_shared_wsl(
    kind: str, profiles: list[str], *, recreate: bool = False, dry_run: bool = False
) -> str:
    """Reuse, incrementally repair, or only then recreate a shared WSL environment."""
    if dry_run:
        verb = "recreate" if recreate else "prepare"
        print(f"[env-prepare] would {verb} shared WSL environment: {kind}")
        return kind
    from test_env_check import _check_wsl_kind  # noqa: PLC0415
    from test_wsl_support import (  # noqa: PLC0415
        cleanup_prepared_wsl,
        ensure_package_wsl,
        ensure_test_wsl,
        prepare_wsl_workspace,
        repair_wsl_test_extras,
    )

    previous_reset = os.environ.get("FLASHCLI_TEST_WSL_RESET")

    def ensure_with_reset(reset: bool) -> str:
        if reset:
            os.environ["FLASHCLI_TEST_WSL_RESET"] = "1"
        else:
            os.environ.pop("FLASHCLI_TEST_WSL_RESET", None)
        return ensure_package_wsl() if kind == "package" else ensure_test_wsl()

    def prepare_and_check(distro: str) -> dict:
        prepare_wsl_workspace(distro)
        checked = _check_wsl_kind(kind, profiles, False, False)
        if not checked["ok"] and "test_extras" in _failed_requirements(checked):
            print(
                f"[env-prepare] shared WSL environment {kind!r} is missing or has "
                "outdated repository Python test extras; repairing incrementally",
                flush=True,
            )
            repair_wsl_test_extras(distro)
            checked = _check_wsl_kind(kind, profiles, False, False)
        return checked

    def failure(phase: str, checked: dict) -> RuntimeError:
        output = checked.get("output", "") or "unknown failure"
        message = (
            f"shared WSL environment {kind!r} is still incomplete after {phase}: "
            + output
        )
        if recreate:
            return RuntimeError(message)
        failed = _failed_requirements(checked)
        non_repository = sorted(failed - {"test_extras"})
        message += "; existing environments are never rebuilt automatically"
        if non_repository:
            message += (
                "; non-repository prerequisites failed ("
                + ", ".join(non_repository)
                + "): fix them with their standard installers; "
                "--recreate alone does not provide them"
            )
        else:
            message += "; rerun with --recreate only for an explicit rebuild"
        return RuntimeError(message)

    try:
        if recreate:
            cleanup_prepared_wsl(kind)
            distro = ensure_with_reset(True)
            checked = prepare_and_check(distro)
            if not checked["ok"]:
                raise failure("explicit recreation", checked)
            return distro

        distro = ensure_with_reset(False)
        checked = prepare_and_check(distro)
        if checked["ok"]:
            return distro
        raise failure("incremental repair", checked)
    finally:
        if previous_reset is None:
            os.environ.pop("FLASHCLI_TEST_WSL_RESET", None)
        else:
            os.environ["FLASHCLI_TEST_WSL_RESET"] = previous_reset


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "profiles",
        nargs="*",
        help="profiles whose declared repository-owned dependencies should be prepared",
    )
    parser.add_argument("--platform", choices=("linux", "windows"), default=None)
    parser.add_argument("--skip-gpu", action="store_true")
    parser.add_argument("--dry-run", action="store_true", help="print commands without running them")
    parser.add_argument(
        "--recreate",
        action="store_true",
        help=(
            "explicitly replace the dedicated test venv and every selected shared "
            "WSL environment before installing dependencies"
        ),
    )
    parser.add_argument(
        "--recreate-venv",
        action="store_true",
        help="explicitly replace only the dedicated test virtual environment",
    )
    parser.add_argument(
        "--recreate-wsl",
        action="append",
        choices=("gate", "package", "all"),
        default=[],
        metavar="KIND",
        help=(
            "explicitly rebuild one selected shared WSL environment "
            "(gate, package, or all); repeatable"
        ),
    )
    parser.add_argument(
        "--with-wsl",
        action="store_true",
        help="also prepare the shared dedicated WSL test environment(s)",
    )
    parser.add_argument(
        "--clean",
        action="store_true",
        help="explicitly remove the dedicated test venv and selected shared WSL environment(s)",
    )
    parser.add_argument(
        "--windows-install-smoke-vm",
        default="",
        metavar="NAME",
        help=(
            "explicitly select and save the clean Hyper-V VM for Windows "
            "install_smoke/release instead of discovering the unique clean VM"
        ),
    )
    args = parser.parse_args(argv)
    if args.windows_install_smoke_vm.strip():
        os.environ["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] = args.windows_install_smoke_vm.strip()
    apply_saved_env(os.environ)
    if args.recreate and (args.recreate_venv or args.recreate_wsl):
        parser.error("--recreate cannot be combined with --recreate-venv/--recreate-wsl")
    if args.clean and (args.recreate or args.recreate_venv or args.recreate_wsl):
        parser.error("--clean cannot be combined with recreate options")
    include_wsl = args.with_wsl or (
        bool(args.profiles) and host_os() == "windows" and "release" in args.profiles
    )
    if include_wsl and host_os() != "windows":
        print("[env-prepare] --with-wsl is only valid on Windows", file=sys.stderr)
        return 2
    kinds: list[str] = []
    if include_wsl:
        if not args.profiles:
            kinds = ["gate", "package"]
        else:
            if "install_smoke" in args.profiles or "release" in args.profiles:
                kinds.append("package")
            if any(name != "install_smoke" for name in args.profiles):
                kinds.append("gate")
    if args.recreate_wsl and not include_wsl:
        print(
            "[env-prepare] --recreate-wsl requires --with-wsl "
            "(or a release profile on Windows)",
            file=sys.stderr,
        )
        return 2
    recreate_venv = args.recreate or args.recreate_venv
    recreate_kinds: set[str] = set()
    if include_wsl:
        if args.recreate:
            recreate_kinds = set(kinds)
        elif "all" in args.recreate_wsl:
            recreate_kinds = set(kinds)
        else:
            recreate_kinds = set(args.recreate_wsl)
        unavailable = recreate_kinds - set(kinds)
        if unavailable:
            print(
                "[env-prepare] --recreate-wsl requested environment(s) not selected "
                "by these profiles: " + ", ".join(sorted(unavailable)),
                file=sys.stderr,
            )
            return 2

    if args.clean:
        root = environment_root()
        if root.exists():
            resolved = root.resolve()
            if resolved in {Path(resolved.anchor), ROOT.resolve(), Path.home().resolve()}:
                print(f"[env-prepare] refusing to clean unsafe path: {root}", file=sys.stderr)
                return 2
            if args.dry_run:
                print(f"[env-prepare] would remove dedicated venv: {root}")
            else:
                shutil.rmtree(root)
                print(f"[env-prepare] removed dedicated venv: {root}")
        if kinds:
            from test_wsl_support import cleanup_prepared_wsl  # noqa: PLC0415

            for kind in kinds:
                if args.dry_run:
                    print(f"[env-prepare] would remove shared WSL environment: {kind}")
                elif not cleanup_prepared_wsl(kind):
                    print(f"[env-prepare] failed to clean WSL environment {kind}", file=sys.stderr)
                    return 1
                else:
                    print(f"[env-prepare] removed shared WSL environment: {kind}")
        return 0
    if not args.profiles:
        parser.error("at least one profile is required unless --clean is used")
    try:
        _os_name, requirements, _variants = requirements_for(
            args.profiles, os_name=args.platform, skip_gpu=args.skip_gpu
        )
    except (OSError, ValueError) as exc:
        print(f"[env-prepare] {exc}", file=sys.stderr)
        return 2

    if "windows_install_smoke_vm" in requirements:
        if args.dry_run:
            print(
                "[env-prepare] would select/validate FLASHCLI_WINDOWS_INSTALL_SMOKE_VM and the "
                "local Hyper-V VM/checkpoints"
            )
        else:
            from support import capabilities  # noqa: PLC0415

            if not os.environ.get("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", "").strip():
                discovered, error = capabilities.discover_clean_vms()
                if discovered is None:
                    print(
                        "[env-prepare] clean-VM discovery failed: " + error,
                        file=sys.stderr,
                    )
                    print(
                        "[env-prepare] approve the broker UAC and retry, pass "
                        "--windows-install-smoke-vm NAME, or set FLASHCLI_WINDOWS_INSTALL_SMOKE_VM",
                        file=sys.stderr,
                    )
                    return 1
                candidates = [
                    str(item.get("name") or "")
                    for item in discovered.get("candidates", [])
                    if isinstance(item, dict) and item.get("name")
                ]
                if len(candidates) == 1:
                    os.environ["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] = candidates[0]
                    print(
                        "[env-prepare] auto-selected clean Hyper-V VM: " + candidates[0]
                    )
                elif not candidates:
                    vms = [
                        str(item.get("name") or "")
                        for item in discovered.get("vms", [])
                        if isinstance(item, dict) and item.get("name")
                    ]
                    detail = (
                        "no local Hyper-V VM has both required checkpoints"
                        + (f" (available VMs: {', '.join(vms)})" if vms else "")
                    )
                    print("[env-prepare] " + detail, file=sys.stderr)
                    print(
                        "[env-prepare] create the clean-no-wsl-v3 and wsl-ready-logon checkpoints "
                        "with tests/release/windows-vm/scripts/New-Environment.ps1, then rerun",
                        file=sys.stderr,
                    )
                    return 1
                else:
                    print(
                        "[env-prepare] multiple clean Hyper-V VMs match both checkpoints: "
                        + ", ".join(sorted(candidates)),
                        file=sys.stderr,
                    )
                    print(
                        "[env-prepare] rerun with --windows-install-smoke-vm NAME to choose one",
                        file=sys.stderr,
                    )
                    return 1

            probe = capabilities.evaluate_requirements(["windows_install_smoke_vm"])[0]
            if not probe["ok"]:
                print(
                    "[env-prepare] clean-VM resource is not ready: " + probe["detail"],
                    file=sys.stderr,
                )
                print(
                    "[env-prepare] set FLASHCLI_WINDOWS_INSTALL_SMOKE_VM or pass "
                    "--windows-install-smoke-vm NAME for a local clean Hyper-V VM with the "
                    "clean-no-wsl-v3 and wsl-ready-logon checkpoints",
                    file=sys.stderr,
                )
                return 1
            values = {
                "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM": os.environ[
                    "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"
                ].strip()
            }
            for key in (
                "FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT",
                "FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT",
            ):
                if os.environ.get(key, "").strip():
                    values[key] = os.environ[key].strip()
            saved_path = save_saved_env(values)
            print("[env-prepare] clean-VM resource: " + probe["detail"])
            print(f"[env-prepare] saved harness environment: {saved_path}")

    if "test_extras" in requirements:
        try:
            target_python, _action = prepare_python_test_environment(
                recreate=recreate_venv, dry_run=args.dry_run
            )
        except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
            print(f"[env-prepare] Python test dependency installation failed: {exc}", file=sys.stderr)
            return 1
        print(f"[env-prepare] dedicated test interpreter: {target_python}")

    if include_wsl:
        if args.dry_run:
            for kind in kinds:
                prepare_shared_wsl(
                    kind,
                    args.profiles,
                    recreate=kind in recreate_kinds,
                    dry_run=True,
                )
        else:
            for kind in kinds:
                try:
                    distro = prepare_shared_wsl(
                        kind,
                        args.profiles,
                        recreate=kind in recreate_kinds,
                    )
                except Exception as exc:  # noqa: BLE001 - report the preparation failure
                    print(f"[env-prepare] WSL environment {kind!r} failed: {exc}", file=sys.stderr)
                    return 1
                print(f"[env-prepare] shared WSL environment {kind}: {distro}")

    external = [
        item
        for item in requirements
        if item not in {
            "test_extras",
            "python",
            "linux",
            "windows",
            "python_index",
            "dev_bins",
            "windows_install_smoke_vm",
        }
    ]
    if external:
        print(
            "[env-prepare] platform resources are checked by external installers: "
            + ", ".join(external)
        )
        print(
            "[env-prepare] run `python scripts/test_env_check.py "
            + " ".join(args.profiles)
            + "` and use the reported standard tool or platform installer for missing items"
        )
    print("[env-prepare] repository-owned dependencies are ready; run scripts/test_env_check.py next")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
