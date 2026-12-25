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

from test_env_requirements import host_os, requirements_for  # noqa: E402
from test_environment import (  # noqa: E402
    TEST_EXTRAS_MODULES,
    environment_python,
    environment_root,
    probe_python_environment,
)


def _run(argv: list[str], *, cwd: Path = ROOT) -> None:
    print("[env-prepare] $", " ".join(argv), flush=True)
    subprocess.run(argv, cwd=cwd, check=True)


def prepare_python_test_environment(
    *,
    recreate: bool,
    dry_run: bool = False,
    spec: str | None = None,
    modules: tuple[str, ...] = TEST_EXTRAS_MODULES,
) -> tuple[Path, str]:
    """Create a dedicated venv and install declared repository test extras."""
    root = environment_root()
    target_python = environment_python(root)
    uv = shutil.which("uv")
    probe = probe_python_environment(target_python, modules)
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
            _run(argv)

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
            _run(argv)

    interpreter_missing = not target_python.is_file()
    rebuilt = recreate or interpreter_missing or (
        target_python.is_file() and not probe.interpreter_ok
    )
    if rebuilt:
        create(True)
    if dry_run:
        install()
        return target_python, "planned"

    install(fresh=rebuilt)
    post_install = probe_python_environment(target_python, modules)
    if not post_install.ok and not recreate:
        print(
            "[env-prepare] existing environment is still unhealthy after installation; "
            f"rebuilding: {post_install.detail}",
            flush=True,
        )
        create(True)
        install(fresh=True)
        post_install = probe_python_environment(target_python, modules)
    if not post_install.ok:
        raise RuntimeError(
            "dedicated test environment is still incomplete after preparation: "
            + post_install.detail
        )
    return target_python, "prepared"


def prepare_shared_wsl(
    kind: str, profiles: list[str], *, recreate: bool = False, dry_run: bool = False
) -> str:
    """Reuse a healthy shared WSL environment or recreate an incomplete one."""
    if dry_run:
        print(f"[env-prepare] would prepare shared WSL environment: {kind}")
        return kind
    from test_env_check import _check_wsl_kind  # noqa: PLC0415
    from test_wsl_support import (  # noqa: PLC0415
        cleanup_prepared_wsl,
        ensure_package_wsl,
        ensure_test_wsl,
        prepare_wsl_workspace,
    )

    previous_reset = os.environ.get("FLASHCLI_TEST_WSL_RESET")

    def ensure_with_reset(reset: bool) -> str:
        if reset:
            os.environ["FLASHCLI_TEST_WSL_RESET"] = "1"
        else:
            os.environ.pop("FLASHCLI_TEST_WSL_RESET", None)
        return ensure_package_wsl() if kind == "package" else ensure_test_wsl()

    try:
        if recreate:
            cleanup_prepared_wsl(kind)
        distro = ensure_with_reset(recreate)
        prepare_wsl_workspace(distro)
        checked = _check_wsl_kind(kind, profiles, False, False)
        if checked["ok"]:
            return distro

        print(
            f"[env-prepare] shared WSL environment {kind!r} is incomplete; recreating from prepared source",
            flush=True,
        )
        cleanup_prepared_wsl(kind)
        distro = ensure_with_reset(True)
        prepare_wsl_workspace(distro)
        checked = _check_wsl_kind(kind, profiles, False, False)
        if not checked["ok"]:
            raise RuntimeError(
                f"shared WSL environment {kind!r} is still incomplete after recreation: "
                + checked.get("output", "")
            )
        return distro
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
        help="replace the dedicated test virtual environment before installing dependencies",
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
    args = parser.parse_args(argv)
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

    if "test_extras" in requirements:
        try:
            target_python, _action = prepare_python_test_environment(
                recreate=args.recreate, dry_run=args.dry_run
            )
        except (OSError, RuntimeError, subprocess.CalledProcessError) as exc:
            print(f"[env-prepare] Python test dependency installation failed: {exc}", file=sys.stderr)
            return 1
        print(f"[env-prepare] dedicated test interpreter: {target_python}")

    if include_wsl:
        if args.dry_run:
            for kind in kinds:
                prepare_shared_wsl(kind, args.profiles, dry_run=True)
        else:
            for kind in kinds:
                try:
                    distro = prepare_shared_wsl(
                        kind, args.profiles, recreate=args.recreate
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
