#!/usr/bin/env python3
"""Offline state-machine test for environment preparation and checking."""

from __future__ import annotations

import argparse
import base64
import hashlib
import os
import shutil
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path


for _stream in (sys.stdout, sys.stderr):
    try:
        _stream.reconfigure(encoding="utf-8", errors="replace")
    except AttributeError:
        pass


ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / "scripts"
if str(SCRIPTS) not in sys.path:
    sys.path.insert(0, str(SCRIPTS))

import test_env_check  # noqa: E402
import test_env_prepare  # noqa: E402
from test_process import StepResult  # noqa: E402


def _expect(name: str, condition: bool, detail: str = "") -> None:
    if not condition:
        raise RuntimeError(f"{name} failed" + (f": {detail}" if detail else ""))
    print(f"[env-selftest] PASS {name}", flush=True)


def _record_line(path: str, data: bytes) -> str:
    digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).rstrip(b"=").decode("ascii")
    return f"{path},sha256={digest},{len(data)}\n"


def _make_probe_wheel(directory: Path) -> Path:
    """Create a valid dependency-free wheel so preparation is fully offline."""
    wheel = directory / "selftest_probe-0.0.1-py3-none-any.whl"
    files = {
        "selftest_probe/__init__.py": b"VALUE = 'ready'\n",
        "selftest_probe-0.0.1.dist-info/METADATA": (
            b"Metadata-Version: 2.1\nName: selftest-probe\nVersion: 0.0.1\n"
        ),
        "selftest_probe-0.0.1.dist-info/WHEEL": (
            b"Wheel-Version: 1.0\nGenerator: flashcli-selftest\nRoot-Is-Purelib: true\nTag: py3-none-any\n"
        ),
    }
    record = "".join(_record_line(path, data) for path, data in files.items())
    record += "selftest_probe-0.0.1.dist-info/RECORD,,\n"
    files["selftest_probe-0.0.1.dist-info/RECORD"] = record.encode("utf-8")
    with zipfile.ZipFile(wheel, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for path, data in files.items():
            archive.writestr(path, data)
    return wheel


def _run(argv: list[str], env: dict[str, str], timeout: float = 600) -> subprocess.CompletedProcess:
    print("\n[env-selftest] $", " ".join(argv), flush=True)
    proc = subprocess.run(
        argv,
        cwd=ROOT,
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
    )
    if proc.stdout:
        print(proc.stdout.rstrip())
    if proc.stderr:
        print(proc.stderr.rstrip(), file=sys.stderr)
    return proc


def _exercise_wsl_states(work: Path) -> None:
    """Exercise prepare/check state transitions without touching real WSL."""
    import test_wsl_support as wsl  # noqa: PLC0415

    state = {
        "distros": {"Ubuntu-24.04": "24.04", "Ubuntu-22.04": "22.04"},
        "unhealthy": set(),
        "missing_extras": set(),
        "missing_external": set(),
        "repairs": 0,
        "imports": 0,
    }
    saved_env = {
        key: os.environ.get(key)
        for key in (
            "FLASHCLI_TEST_WSL_SOURCE",
            "FLASHCLI_WSL_DISTRO",
            "FLASHCLI_TEST_WSL_DISTRO",
            "FLASHCLI_TEST_WSL_PACKAGE_DISTRO",
            "FLASHCLI_LINUX_PACKAGE_WSL_DISTRO",
        )
    }
    for key in saved_env:
        os.environ.pop(key, None)
    os.environ["FLASHCLI_TEST_WSL_SOURCE"] = "clone"
    names = (
        "_wsl_exe",
        "_wsl_distro_names",
        "_wsl_distro_version",
        "_clone_template_image",
        "_test_wsl_root",
        "run_process",
    )
    saved = {name: getattr(wsl, name) for name in names}
    saved_workspace_prepare = wsl.prepare_wsl_workspace
    saved_extras_repair = wsl.repair_wsl_test_extras
    saved_check = test_env_check._check_wsl_kind
    image = work / "template.tar"

    def fake_run(argv, env, **kwargs):
        argv = [str(item) for item in argv]
        if any("printf configured" in item for item in argv):
            return StepResult(0, "configured", "", 0.1)
        if argv[1:2] == ["--import"]:
            distro, target = argv[2], Path(argv[3])
            state["distros"][distro] = "24.04" if distro.endswith("24") else "22.04"
            state["unhealthy"].discard(distro)
            state["imports"] += 1
            target.mkdir(parents=True, exist_ok=True)
            (target / "ext4.vhdx").write_bytes(b"fake")
        elif argv[1:2] == ["--unregister"]:
            distro = argv[2]
            state["distros"].pop(distro, None)
            state["unhealthy"].discard(distro)
        return StepResult(0, "", "", 0.1)

    def fake_check(kind, profiles, skip_gpu, network):
        name = wsl.PACKAGE_TEST_WSL_DISTRO if kind == "package" else wsl.TEST_WSL_DISTRO
        expected = "22.04" if kind == "package" else "24.04"
        ok = (
            name in state["distros"]
            and state["distros"][name] == expected
            and name not in state["unhealthy"]
            and name not in state["missing_extras"]
            and name not in state["missing_external"]
        )
        failed_requirements: list[str] = []
        if name in state["missing_extras"]:
            output = "MISSING test_extras        Python test extras: uv: installed 0.13.13 is older than required 0.14.0"
            failed_requirements = ["test_extras"]
        elif name in state["missing_external"]:
            output = "MISSING go                 go>=1.24 (not on PATH)"
            failed_requirements = ["go"]
        else:
            output = "" if ok else "missing or incomplete"
        return {
            "kind": kind,
            "ok": ok,
            "output": output,
            "failed_requirements": failed_requirements,
        }

    def fake_repair_extras(distro):
        state["repairs"] += 1
        state["missing_extras"].discard(distro)

    try:
        wsl._wsl_exe = lambda: "fake-wsl.exe"
        wsl._wsl_distro_names = lambda exe: list(state["distros"])
        wsl._wsl_distro_version = lambda distro: state["distros"].get(distro, "")
        wsl._clone_template_image = lambda exe, template: image
        wsl._test_wsl_root = lambda: work / "wsl"
        wsl.run_process = fake_run
        wsl.prepare_wsl_workspace = lambda distro: None
        wsl.repair_wsl_test_extras = fake_repair_extras
        test_env_check._check_wsl_kind = fake_check

        print("\n[env-selftest] WSL case 1: no environment")
        try:
            wsl.require_prepared_wsl("gate")
        except wsl.ProfileError:
            missing_detected = True
        else:
            missing_detected = False
        _expect("missing shared WSL is detected", missing_detected)
        prepared = test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        _expect(
            "missing shared WSL is prepared and checked",
            prepared == wsl.TEST_WSL_DISTRO and fake_check("gate", ["dev"], False, False)["ok"],
        )

        print("\n[env-selftest] WSL case 2: complete existing environment")
        state["imports"] = 0
        reused = test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        _expect(
            "complete shared WSL is reused without recreation",
            reused == wsl.TEST_WSL_DISTRO and state["imports"] == 0,
        )

        print("\n[env-selftest] WSL case 3: existing environment missing/outdated Python test extras")
        state["imports"] = 0
        state["repairs"] = 0
        state["missing_extras"].add(wsl.TEST_WSL_DISTRO)
        _expect("missing WSL test extras are detected", not fake_check("gate", ["dev"], False, False)["ok"])
        repaired = test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        _expect(
            "missing or outdated WSL test extras are repaired incrementally without recreation",
            repaired == wsl.TEST_WSL_DISTRO
            and state["repairs"] == 1
            and state["imports"] == 0
            and fake_check("gate", ["dev"], False, False)["ok"],
        )

        print("\n[env-selftest] WSL case 3b: non-repository prerequisite missing")
        state["repairs"] = 0
        state["imports"] = 0
        state["missing_external"].add(wsl.TEST_WSL_DISTRO)
        try:
            test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        except RuntimeError as exc:
            external_guidance = (
                "non-repository prerequisites failed (go)" in str(exc)
                and "--recreate alone does not provide them" in str(exc)
            )
        else:
            external_guidance = False
        _expect(
            "external WSL prerequisite failure does not request a rebuild",
            external_guidance and state["repairs"] == 0 and state["imports"] == 0,
        )
        state["missing_external"].discard(wsl.TEST_WSL_DISTRO)

        print("\n[env-selftest] WSL case 4: existing but otherwise incomplete environment")
        state["unhealthy"].add(wsl.TEST_WSL_DISTRO)
        _expect("incomplete shared WSL check fails", not fake_check("gate", ["dev"], False, False)["ok"])
        try:
            test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        except RuntimeError as exc:
            automatic_rebuild_refused = "never rebuilt automatically" in str(exc)
        else:
            automatic_rebuild_refused = False
        _expect(
            "incomplete shared WSL is not rebuilt without --recreate",
            automatic_rebuild_refused and state["imports"] == 0,
        )
        repaired = test_env_prepare.prepare_shared_wsl("gate", ["dev"], recreate=True)
        _expect(
            "incomplete shared WSL is recreated only when explicitly requested",
            repaired == wsl.TEST_WSL_DISTRO
            and state["imports"] == 1
            and fake_check("gate", ["dev"], False, False)["ok"],
        )

        print("\n[env-selftest] WSL case 5: incompatible existing environment")
        state["distros"][wsl.TEST_WSL_DISTRO] = "22.04"
        _expect("wrong-version shared WSL check fails", not fake_check("gate", ["dev"], False, False)["ok"])
        try:
            test_env_prepare.prepare_shared_wsl("gate", ["dev"])
        except RuntimeError:
            wrong_version_refused = True
        else:
            wrong_version_refused = False
        _expect(
            "wrong-version shared WSL is not rebuilt without --recreate",
            wrong_version_refused and state["imports"] == 1,
        )
        repaired = test_env_prepare.prepare_shared_wsl("gate", ["dev"], recreate=True)
        _expect(
            "wrong-version shared WSL is rebuilt only when explicitly requested",
            repaired == wsl.TEST_WSL_DISTRO
            and state["imports"] == 2
            and state["distros"].get(wsl.TEST_WSL_DISTRO) == "24.04"
            and fake_check("gate", ["dev"], False, False)["ok"],
        )

        print("\n[env-selftest] WSL case 6: explicit cleanup")
        _expect("explicit WSL cleanup succeeds", wsl.cleanup_prepared_wsl("gate"))
        try:
            wsl.require_prepared_wsl("gate")
        except wsl.ProfileError:
            cleaned = True
        else:
            cleaned = False
        _expect("cleaned shared WSL is detected as missing", cleaned)
    finally:
        for name, value in saved.items():
            setattr(wsl, name, value)
        wsl.prepare_wsl_workspace = saved_workspace_prepare
        wsl.repair_wsl_test_extras = saved_extras_repair
        test_env_check._check_wsl_kind = saved_check
        for key, value in saved_env.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--with-wsl",
        action="store_true",
        help="also prepare and check the shared WSL environment (explicitly mutates it)",
    )
    parser.add_argument(
        "--real-python",
        action="store_true",
        help="also prepare/check the real flashcli-bundle[infer,test] extras in an isolated venv (may use the network)",
    )
    parser.add_argument("--network", action="store_true", help="include live probes in WSL check")
    parser.add_argument("--keep-temp", action="store_true")
    args = parser.parse_args(argv)
    if args.with_wsl and os.name != "nt":
        print("[env-selftest] --with-wsl is only valid on Windows", file=sys.stderr)
        return 2

    dist = ROOT / "dist"
    dist.mkdir(parents=True, exist_ok=True)
    work = Path(tempfile.mkdtemp(prefix="test-env-selftest-", dir=dist))
    env_root = work / "environment"
    modules = ("selftest_probe",)
    wheel = _make_probe_wheel(work)
    saved_env = os.environ.get("FLASHCLI_TEST_ENV")
    os.environ["FLASHCLI_TEST_ENV"] = str(env_root)
    ok = False
    try:
        print("\n[env-selftest] case 1: no environment")
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("missing environment is detected", not check["ok"] and "python-interpreter" in check["missing"])
        target, action = test_env_prepare.prepare_python_test_environment(
            recreate=False, spec=str(wheel), modules=modules
        )
        _expect("missing environment is prepared", target.is_file() and action == "prepared")
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("prepared environment passes check", check["ok"], str(check))

        print("\n[env-selftest] case 2: complete existing environment")
        target, action = test_env_prepare.prepare_python_test_environment(
            recreate=False, spec=str(wheel), modules=modules
        )
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("complete environment preparation is skipped", target.is_file() and action == "skipped")
        _expect("complete existing environment passes check", check["ok"], str(check))

        print("\n[env-selftest] case 3: installed files are corrupted")
        site = Path(
            subprocess.check_output(
                [
                    str(target),
                    "-I",
                    "-c",
                    "import sysconfig; print(sysconfig.get_path('purelib'))",
                ],
                text=True,
            ).strip()
        )
        installed_module = site / "selftest_probe" / "__init__.py"
        installed_module.write_bytes(b"\0" * installed_module.stat().st_size)
        check = test_env_check.check_python_modules(env_root, modules)
        _expect(
            "NUL-corrupted installed module is detected",
            not check["ok"] and "SyntaxError" in check["detail"],
            str(check),
        )
        try:
            test_env_prepare.prepare_python_test_environment(
                recreate=False, spec=str(wheel), modules=modules
            )
        except RuntimeError as exc:
            automatic_rebuild_refused = "never rebuilt automatically" in str(exc)
        else:
            automatic_rebuild_refused = False
        _expect("corrupted environment is not rebuilt automatically", automatic_rebuild_refused)
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("corrupted environment remains unchanged without --recreate", not check["ok"], str(check))
        target, action = test_env_prepare.prepare_python_test_environment(
            recreate=True, spec=str(wheel), modules=modules
        )
        _expect("corrupted environment is rebuilt on explicit --recreate", action == "prepared")
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("rebuilt environment passes real import check", check["ok"], str(check))

        print("\n[env-selftest] case 4: existing but incomplete environment")
        uv = shutil.which("uv")
        uninstall = (
            [uv, "pip", "uninstall", "--python", str(target), "selftest-probe"]
            if uv
            else [str(target), "-m", "pip", "uninstall", "-y", "selftest-probe"]
        )
        removed = _run(uninstall, dict(os.environ))
        _expect("test fixture removes one required module", removed.returncode == 0)
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("incomplete environment is detected", not check["ok"] and "selftest_probe" in check["missing"])
        target, action = test_env_prepare.prepare_python_test_environment(
            recreate=False, spec=str(wheel), modules=modules
        )
        _expect("incomplete environment is repaired", action == "prepared")
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("repaired environment passes check", check["ok"], str(check))

        print("\n[env-selftest] case 5: corrupted environment interpreter")
        target.unlink()
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("broken interpreter is detected", not check["ok"] and "python-interpreter" in check["missing"])
        try:
            test_env_prepare.prepare_python_test_environment(
                recreate=False, spec=str(wheel), modules=modules
            )
        except RuntimeError as exc:
            automatic_rebuild_refused = "--recreate" in str(exc)
        else:
            automatic_rebuild_refused = False
        _expect("broken interpreter is not rebuilt automatically", automatic_rebuild_refused)
        target, action = test_env_prepare.prepare_python_test_environment(
            recreate=True, spec=str(wheel), modules=modules
        )
        _expect("broken environment is rebuilt on explicit --recreate", target.is_file() and action == "prepared")
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("rebuilt environment passes check", check["ok"], str(check))

        print("\n[env-selftest] case 6: explicit cleanup")
        clean_env = dict(os.environ)
        clean_env["FLASHCLI_TEST_ENV"] = str(env_root)
        cleaned = _run(
            [sys.executable, str(SCRIPTS / "test_env_prepare.py"), "--clean"], clean_env
        )
        _expect("explicit cleanup removes environment", cleaned.returncode == 0 and not env_root.exists())
        check = test_env_check.check_python_modules(env_root, modules)
        _expect("cleaned environment is detected as missing", not check["ok"])

        print("\n[env-selftest] case 7: WSL preparation plan")
        plan = _run(
            [sys.executable, str(SCRIPTS / "test_env_prepare.py"), "dev", "--with-wsl", "--dry-run"],
            clean_env,
        )
        _expect(
            "WSL plan resolves without touching shared WSL",
            plan.returncode == 0 and "shared WSL environment: gate" in plan.stdout,
        )
        _exercise_wsl_states(work)

        real_env = dict(clean_env)
        real_root = work / "real-environment"
        real_env["FLASHCLI_TEST_ENV"] = str(real_root)
        if args.real_python or args.with_wsl:
            print("\n[env-selftest] case 8: real Python test dependencies (isolated venv)")
            real_prepare = _run(
                [sys.executable, str(SCRIPTS / "test_env_prepare.py"), "dev"],
                real_env,
                timeout=1800,
            )
            _expect("real Python test environment prepares", real_prepare.returncode == 0)
            real_check = _run(
                [sys.executable, str(SCRIPTS / "test_env_check.py"), "dev"],
                real_env,
                timeout=600,
            )
            _expect(
                "real prepared Python environment passes check",
                real_check.returncode == 0 and "[env-check] PASS" in real_check.stdout,
            )

        if args.with_wsl:
            print("\n[env-selftest] case 8: shared WSL prepare and check (explicit)")
            prepared = _run(
                [sys.executable, str(SCRIPTS / "test_env_prepare.py"), "dev", "--with-wsl"],
                real_env,
                timeout=3600,
            )
            _expect("shared WSL preparation succeeds", prepared.returncode == 0)
            check_args = [
                sys.executable,
                str(SCRIPTS / "test_env_check.py"),
                "dev",
                "--with-wsl",
            ]
            if args.network:
                check_args.append("--network")
            checked = _run(check_args, real_env, timeout=1200)
            _expect(
                "shared WSL environment check passes",
                checked.returncode == 0 and "WSL gate: ok" in checked.stdout,
            )
        else:
            print("[env-selftest] SKIP shared WSL mutation; pass --with-wsl to prepare and check it")

        ok = True
        return 0
    except (OSError, subprocess.SubprocessError, RuntimeError) as exc:
        print(f"[env-selftest] FAIL: {exc}", file=sys.stderr)
        return 1
    finally:
        if saved_env is None:
            os.environ.pop("FLASHCLI_TEST_ENV", None)
        else:
            os.environ["FLASHCLI_TEST_ENV"] = saved_env
        if args.keep_temp:
            print(f"[env-selftest] kept isolated fixtures: {work}")
        else:
            shutil.rmtree(work, ignore_errors=True)
        print("[env-selftest] RESULT:", "PASS" if ok else "FAIL", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
