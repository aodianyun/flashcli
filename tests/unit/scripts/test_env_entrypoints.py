"""Contract tests for the separate environment check and prepare commands."""

from __future__ import annotations

import importlib.util
import sys
from pathlib import Path
from types import SimpleNamespace

from support.paths import ROOT


def _load(name: str, script: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / script)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def test_env_check_reports_missing_without_running_preparation(monkeypatch, capsys) -> None:
    check = _load("flashcli_env_check", "test_env_check.py")
    seen: list[str] = []
    monkeypatch.setattr(
        check,
        "evaluate_requirements",
        lambda requirements: (
            seen.extend(requirements)
            or [
                {"requirement": item, "ok": False, "detail": "missing", "seconds": 0.01}
                for item in requirements
            ]
        ),
    )
    assert check.main(["pr", "--platform", "windows"]) == 1
    assert "dev_bins" not in seen, "the runner builds dev binaries before consuming them"
    output = capsys.readouterr()
    assert "MISSING" in output.out
    assert "test_env_prepare.py pr" in output.err


def test_default_check_is_fast_and_excludes_live_network_probes(monkeypatch) -> None:
    check = _load("flashcli_env_check_fast", "test_env_check.py")
    seen: list[str] = []
    monkeypatch.setattr(
        check,
        "evaluate_requirements",
        lambda requirements: (
            seen.extend(requirements)
            or [
                {"requirement": item, "ok": True, "detail": "ok", "seconds": 0.01}
                for item in requirements
            ]
        ),
    )
    result = check.check_environment(["pr"], platform="windows", network=False)
    assert result["ok"] is True
    assert "python_index" not in seen
    seen.clear()
    check.check_environment(["pr"], platform="windows", network=True)
    assert "python_index" in seen


def test_test_py_runs_the_environment_check_once_per_invocation(monkeypatch) -> None:
    runner = _load("flashcli_test_evidence_gate", "test.py")
    check = _load("flashcli_test_evidence_gate_check", "test_env_check.py")
    monkeypatch.setitem(sys.modules, "test_env_check", check)
    seen: list[tuple[list[str], dict]] = []
    check.check_environment = lambda profiles, **kwargs: seen.append((profiles, kwargs)) or {
        "profile": profiles,
        "platform": "windows",
        "network": False,
        "ok": True,
        "checks": [],
        "wsl": [],
    }
    monkeypatch.setattr(check, "render_result", lambda result: None)
    monkeypatch.delenv("FLASHCLI_TEST_ENV_CHECKED", raising=False)
    monkeypatch.setattr(runner, "activate_if_prepared", lambda **kwargs: None)
    args = SimpleNamespace(
        profiles=["pr"], with_wsl=False, platform=None, skip_gpu=False, no_build=True
    )
    runner._require_environment_evidence(args, {"profiles": {}})
    runner._require_environment_evidence(args, {"profiles": {}})
    assert seen == [(["pr"], {"platform": runner.host_os(), "skip_gpu": False, "with_wsl": False, "network": False, "no_build": True})]
    assert seen[0][1]["no_build"] is True


def test_test_py_stops_when_automatic_environment_check_fails(monkeypatch) -> None:
    runner = _load("flashcli_test_environment_gate_fail", "test.py")
    check = _load("flashcli_test_environment_gate_fail_check", "test_env_check.py")
    monkeypatch.setitem(sys.modules, "test_env_check", check)
    check.check_environment = lambda profiles, **kwargs: {
        "profile": profiles,
        "platform": runner.host_os(),
        "network": False,
        "ok": False,
        "checks": [{"requirement": "go", "ok": False, "detail": "missing", "seconds": 0}],
        "wsl": [],
    }
    monkeypatch.setattr(check, "render_result", lambda result: None)
    monkeypatch.delenv("FLASHCLI_TEST_ENV_CHECKED", raising=False)
    monkeypatch.setattr(runner, "activate_if_prepared", lambda **kwargs: None)
    args = SimpleNamespace(profiles=["pr"], with_wsl=False, platform=None, skip_gpu=False)
    try:
        runner._require_environment_evidence(args, {"profiles": {}})
    except runner.ProfileError as exc:
        assert "no tests were executed" in str(exc)
        assert "test_env_prepare.py pr" in str(exc)
    else:  # pragma: no cover
        raise AssertionError("failed environment check must stop execution")


def test_env_prepare_dry_run_uses_declared_python_extras(
    tmp_path: Path, monkeypatch, capsys
) -> None:
    prepare = _load("flashcli_env_prepare", "test_env_prepare.py")
    monkeypatch.setenv("FLASHCLI_TEST_ENV", str(tmp_path / "test-env"))
    monkeypatch.setattr(prepare.shutil, "which", lambda name: None)
    assert prepare.main(["dev", "--dry-run"]) == 0
    output = capsys.readouterr().out
    assert "pip install" in output
    assert "flashcli-bundle[infer,test]" in output
    assert "test-env" in output


def test_activation_uses_only_an_existing_dedicated_environment(
    tmp_path: Path, monkeypatch
) -> None:
    environment = _load("flashcli_test_environment", "test_environment.py")
    root = tmp_path / "test-env"
    python = environment.environment_python(root)
    python.parent.mkdir(parents=True)
    python.write_text("", encoding="utf-8")
    monkeypatch.setenv("FLASHCLI_TEST_ENV", str(root))
    monkeypatch.setattr(sys, "prefix", str(tmp_path / "caller"))
    monkeypatch.setattr(environment, "_interpreter_usable", lambda executable: True)
    calls: list[tuple[str, list[str], dict[str, str]]] = []
    if environment.os.name == "nt":
        monkeypatch.setattr(
            environment.subprocess,
            "call",
            lambda argv, env=None: calls.append((argv[0], argv, env or {})) or 0,
        )
        try:
            environment.activate_if_prepared()
        except SystemExit as exc:
            assert exc.code == 0
    else:
        monkeypatch.setattr(
            environment.os,
            "execve",
            lambda executable, argv, env: calls.append((executable, argv, env)),
        )
        environment.activate_if_prepared()
    assert calls and calls[0][0] == str(python)
    assert calls[0][1][0] == str(python)
    assert calls[0][2]["VIRTUAL_ENV"] == str(root)
    assert calls[0][2]["PATH"].split(environment.os.pathsep)[0] == str(python.parent)
    assert calls[0][2]["FLASHCLI_PYTHON"] == str(python)
    assert calls[0][2]["FLASHCLI_SETUP_PYTHON"] == str(python)

    monkeypatch.setattr(environment, "_interpreter_usable", lambda executable: False)
    try:
        environment.activate_if_prepared(required=True)
    except RuntimeError as exc:
        assert "unhealthy" in str(exc) and "--recreate" in str(exc)
    else:  # pragma: no cover
        raise AssertionError("an unhealthy prepared interpreter must fail closed")
    calls.clear()
    environment.activate_if_prepared()
    assert calls == [], "optional activation must not exec an unhealthy interpreter"

    python.unlink()
    calls.clear()
    environment.activate_if_prepared()
    assert calls == [], "activation must not create or repair a missing environment"


def _prepare_module(name: str):
    return _load(name, "test_env_prepare.py")


def test_env_prepare_targeted_recreate_flags_preserve_unrelated_environment(monkeypatch, tmp_path: Path) -> None:
    prepare = _prepare_module("flashcli_env_prepare_targeted")
    calls: list[tuple[str, dict]] = []
    monkeypatch.setattr(prepare, "host_os", lambda: "windows")
    monkeypatch.setattr(
        prepare,
        "requirements_for",
        lambda profiles, **kwargs: ("windows", ["test_extras"], []),
    )
    monkeypatch.setattr(
        prepare,
        "prepare_python_test_environment",
        lambda **kwargs: calls.append(("venv", kwargs)) or (tmp_path / "python.exe", "planned"),
    )
    monkeypatch.setattr(
        prepare,
        "prepare_shared_wsl",
        lambda kind, profiles, **kwargs: calls.append((kind, kwargs)) or kind,
    )
    assert prepare.main(["dev", "--with-wsl", "--recreate-wsl", "gate", "--dry-run"]) == 0
    assert calls[0] == ("venv", {"recreate": False, "dry_run": True})
    gate = next(kwargs for kind, kwargs in calls if kind == "gate")
    assert gate["recreate"] is True and gate["dry_run"] is True

    calls.clear()
    assert prepare.main(["dev", "--with-wsl", "--recreate-wsl", "all", "--dry-run"]) == 0
    gate = next(kwargs for kind, kwargs in calls if kind == "gate")
    assert gate["recreate"] is True

    calls.clear()
    assert prepare.main(["dev", "--with-wsl", "--recreate", "--dry-run"]) == 0
    assert calls[0] == ("venv", {"recreate": True, "dry_run": True})
    gate = next(kwargs for kind, kwargs in calls if kind == "gate")
    assert gate["recreate"] is True

    calls.clear()
    assert prepare.main(["dev", "--with-wsl", "--recreate-wsl", "package", "--dry-run"]) == 2
    assert calls == []


def test_env_prepare_reports_bounded_command_timeout(monkeypatch) -> None:
    prepare = _prepare_module("flashcli_env_prepare_timeout")
    def timeout(*args, **kwargs):
        raise prepare.subprocess.TimeoutExpired(args[0], kwargs.get("timeout", 0))
    monkeypatch.setattr(prepare.subprocess, "run", timeout)
    try:
        prepare._run(["fake-command"], timeout=3)
    except RuntimeError as exc:
        assert "timed out after 3s" in str(exc) and "fake-command" in str(exc)
    else:  # pragma: no cover
        raise AssertionError("timed-out preparation command must fail explicitly")


def test_wsl_check_parses_structured_failed_requirements() -> None:
    check = _load("flashcli_env_check_wsl_json", "test_env_check.py")
    payload = {
        "ok": False,
        "platform": "linux",
        "checks": [
            {"requirement": "go", "ok": True, "detail": "go 1.24.5", "seconds": 0.1},
            {"requirement": "test_extras", "ok": False, "detail": "Python test extras: uv: installed 0.13.13 is older than required 0.14.0", "seconds": 0.2},
        ],
        "wsl": [],
    }
    import json
    parsed = check._parse_wsl_check_result(
        "gate", 1, json.dumps(payload), "prepare the environment first"
    )
    assert parsed["ok"] is False
    assert parsed["failed_requirements"] == ["test_extras"]
    assert "MISSING test_extras" in parsed["output"]
    assert "uv: installed 0.13.13" in parsed["output"]


def test_workspace_work_env_keeps_temp_and_caches_under_checkout(
    tmp_path: Path, monkeypatch
) -> None:
    paths = _load("flashcli_workspace_paths", "workspace_paths.py")
    for key in (
        "FLASHCLI_TEST_TMP",
        "GOCACHE",
        "GOTMPDIR",
        "UV_CACHE_DIR",
        "FLASHCLI_WORKSPACE_ROOT",
    ):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.delenv("FLASHCLI_RELEASE_CACHE", raising=False)
    assert paths.release_cache_root(tmp_path / "repo") == (
        tmp_path / "repo" / "dist" / "release-cache"
    ).resolve()
    monkeypatch.setenv("FLASHCLI_RELEASE_CACHE", "custom-cache")
    assert paths.release_cache_root(tmp_path / "repo") == (
        tmp_path / "repo" / "custom-cache"
    ).resolve()
    monkeypatch.delenv("FLASHCLI_RELEASE_CACHE", raising=False)

    env = {"TEMP": "system-temp", "TMP": "system-temp", "GOCACHE": "explicit-go"}
    paths.apply_work_env(env, tmp_path / "repo")
    tmp = (tmp_path / "repo-test-tmp").resolve()
    assert paths.temp_root(tmp_path / "repo") == tmp
    monkeypatch.setenv("FLASHCLI_WORKSPACE_ROOT", str(tmp_path / "outer-repo"))
    assert paths.temp_root() == (tmp_path / "outer-repo-test-tmp").resolve()
    assert paths.temp_root(tmp_path / "inner" / "source") == (
        tmp_path / "outer-repo-test-tmp"
    ).resolve()
    monkeypatch.delenv("FLASHCLI_WORKSPACE_ROOT")
    assert env["TEMP"] == str(tmp) and env["TMP"] == str(tmp)
    assert tmp.is_dir() and (tmp / "go").is_dir()
    assert env["GOTMPDIR"] == str(tmp / "go")
    assert env["GOCACHE"] == "explicit-go"
    assert env["UV_CACHE_DIR"] == str(
        (tmp_path / "repo" / "dist" / "cache" / "uv").resolve()
    )

    override = tmp_path / "other-drive" / "tmp"
    monkeypatch.setenv("FLASHCLI_TEST_TMP", str(override))
    assert paths.temp_root(tmp_path / "repo") == override
    env = {}
    paths.apply_work_env(env, tmp_path / "repo")
    assert env["TEMP"] == str(override) and override.is_dir()


def test_env_prepare_persists_and_validates_clean_vm_selection(
    monkeypatch, capsys, tmp_path: Path
) -> None:
    prepare = _prepare_module("flashcli_env_prepare_vm")
    paths = _load("flashcli_workspace_paths_saved", "workspace_paths.py")
    monkeypatch.setenv("FLASHCLI_WORKSPACE_ROOT", str(tmp_path / "repo"))
    monkeypatch.setenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", "FLASHTEST-VHD")
    monkeypatch.delenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT", raising=False)
    monkeypatch.delenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT", raising=False)
    monkeypatch.setattr(prepare, "host_os", lambda: "windows")
    monkeypatch.setattr(
        prepare,
        "requirements_for",
        lambda profiles, **kwargs: ("windows", ["windows_install_smoke_vm"], []),
    )
    import support.capabilities as capabilities

    monkeypatch.setattr(
        capabilities,
        "evaluate_requirements",
        lambda requirements: [
            {
                "requirement": "windows_install_smoke_vm",
                "ok": False,
                "detail": "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM (not set)",
                "seconds": 0.01,
            }
        ],
    )
    assert prepare.main(["install_smoke"]) == 1
    output = capsys.readouterr()
    assert "clean-VM resource is not ready" in output.err
    assert "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM" in output.err
    monkeypatch.setattr(
        capabilities,
        "evaluate_requirements",
        lambda requirements: [
            {
                "requirement": "windows_install_smoke_vm",
                "ok": True,
                "detail": "VM FLASHTEST-VHD (Off); checkpoints clean-no-wsl-v3, wsl-ready-logon",
                "seconds": 0.01,
            }
        ],
    )
    assert prepare.main(["install_smoke"]) == 0
    output = capsys.readouterr()
    assert "clean-VM resource: VM FLASHTEST-VHD" in output.out
    assert "saved harness environment" in output.out
    saved = paths.load_saved_env()
    assert saved == {"FLASHCLI_WINDOWS_INSTALL_SMOKE_VM": "FLASHTEST-VHD"}
    assert paths.harness_config_path() == (
        tmp_path / "repo" / "dist" / "cache" / "test-harness.json"
    ).resolve()

    # A later shell with no exported variable picks up the saved selection.
    monkeypatch.delenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM")
    env: dict[str, str] = {}
    paths.apply_saved_env(env)
    assert env["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "FLASHTEST-VHD"
    explicit = {"FLASHCLI_WINDOWS_INSTALL_SMOKE_VM": "OTHER-VM"}
    paths.apply_saved_env(explicit)
    assert explicit["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "OTHER-VM"


def test_env_prepare_auto_selects_unique_clean_vm_or_requires_choice(
    monkeypatch, capsys, tmp_path: Path
) -> None:
    prepare = _prepare_module("flashcli_env_prepare_vm_discover")
    paths = _load("flashcli_workspace_paths_saved_discover", "workspace_paths.py")
    monkeypatch.setenv("FLASHCLI_WORKSPACE_ROOT", str(tmp_path / "repo"))
    monkeypatch.setenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", "")
    monkeypatch.setattr(prepare, "host_os", lambda: "windows")
    monkeypatch.setattr(
        prepare,
        "requirements_for",
        lambda profiles, **kwargs: ("windows", ["windows_install_smoke_vm"], []),
    )
    import support.capabilities as capabilities

    monkeypatch.setattr(
        capabilities,
        "evaluate_requirements",
        lambda requirements: [
            {
                "requirement": "windows_install_smoke_vm",
                "ok": True,
                "detail": "VM FLASHTEST-VHD (Off); checkpoints clean-no-wsl-v3, wsl-ready-logon",
                "seconds": 0.01,
            }
        ],
    )
    monkeypatch.setattr(
        capabilities,
        "discover_clean_vms",
        lambda native=None, wsl=None: (
            {
                "ok": True,
                "candidates": [{"name": "FLASHTEST-VHD"}],
                "vms": [{"name": "FLASHTEST-VHD"}],
            },
            "",
        ),
    )
    assert prepare.main(["install_smoke"]) == 0
    output = capsys.readouterr()
    assert "auto-selected clean Hyper-V VM: FLASHTEST-VHD" in output.out
    assert prepare.os.environ["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "FLASHTEST-VHD"
    assert paths.load_saved_env()["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "FLASHTEST-VHD"

    # An ambiguous discovery requires an explicit choice; the flag is persisted.
    paths.harness_config_path().unlink(missing_ok=True)
    monkeypatch.setenv("FLASHCLI_WINDOWS_INSTALL_SMOKE_VM", "")
    monkeypatch.setattr(
        capabilities,
        "discover_clean_vms",
        lambda native=None, wsl=None: (
            {
                "ok": True,
                "candidates": [{"name": "VM-A"}, {"name": "VM-B"}],
                "vms": [{"name": "VM-A"}, {"name": "VM-B"}],
            },
            "",
        ),
    )
    assert prepare.main(["install_smoke"]) == 1
    output = capsys.readouterr()
    assert "multiple clean Hyper-V VMs" in output.err
    assert "--windows-install-smoke-vm" in output.err
    assert prepare.main(["install_smoke", "--windows-install-smoke-vm", "VM-B"]) == 0
    output = capsys.readouterr()
    assert "clean-VM resource: VM FLASHTEST-VHD" in output.out
    assert prepare.os.environ["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "VM-B"
    assert paths.load_saved_env()["FLASHCLI_WINDOWS_INSTALL_SMOKE_VM"] == "VM-B"


def test_env_requirements_resolve_composed_release_for_one_host() -> None:
    requirements = _load("flashcli_env_requirements", "test_env_requirements.py")
    platform, values, variants = requirements.requirements_for(
        ["release"], os_name="windows"
    )
    assert platform == "windows"
    assert {"gate", "install_smoke"} == {item["profile"] for item in variants}
    assert "go" in values and "inno_setup" in values


def test_wsl_execution_requires_and_reuses_the_prepared_shared_distro(monkeypatch) -> None:
    wsl = _load("flashcli_wsl_shared", "test_wsl_support.py")
    for name in (
        "FLASHCLI_WSL_DISTRO",
        "FLASHCLI_TEST_WSL_DISTRO",
        "FLASHCLI_TEST_WSL_PACKAGE_DISTRO",
        "FLASHCLI_LINUX_PACKAGE_WSL_DISTRO",
    ):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setattr(wsl, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(wsl, "_wsl_distro_names", lambda exe: [wsl.TEST_WSL_DISTRO])
    monkeypatch.setattr(wsl, "_wsl_distro_version", lambda distro: "24.04")
    monkeypatch.setattr(wsl, "_reject_daily_or_host_distro", lambda *a: None)
    assert wsl.require_prepared_wsl("gate") == wsl.TEST_WSL_DISTRO

    monkeypatch.setattr(wsl, "_wsl_distro_names", lambda exe: [])
    try:
        wsl.require_prepared_wsl("gate")
    except wsl.ProfileError as exc:
        assert "test_env_prepare.py" in str(exc)
    else:  # pragma: no cover
        raise AssertionError("missing shared WSL environment must fail")


def test_linked_worktree_git_pointer_is_portable_to_wsl(tmp_path: Path, monkeypatch) -> None:
    wsl = _load("flashcli_wsl_portable_git", "test_wsl_support.py")
    main = tmp_path / "main"
    linked = tmp_path / "linked"
    git_dir = main / ".git" / "worktrees" / "linked"
    git_dir.mkdir(parents=True)
    linked.mkdir()
    (linked / ".git").write_text(f"gitdir: {git_dir.as_posix()}\n", encoding="utf-8")
    monkeypatch.setattr(wsl, "ROOT", linked)

    wsl._portable_worktree_gitdir()

    pointer = (linked / ".git").read_text(encoding="utf-8").strip()
    assert pointer.startswith("gitdir: ../")
    resolved = (linked / pointer.removeprefix("gitdir: ")).resolve()
    assert resolved == git_dir.resolve()


def test_wsl_workspace_binding_repairs_stale_editable_source_without_reclone(
    monkeypatch,
) -> None:
    wsl = _load("flashcli_wsl_bind_source", "test_wsl_support.py")
    root = "/mnt/d/current-checkout"
    monkeypatch.setattr(wsl, "_wsl_base_for_distro", lambda distro: ["wsl.exe"])
    monkeypatch.setattr(wsl, "_wsl_path_for_distro", lambda distro: root)
    monkeypatch.setattr(wsl, "_portable_worktree_gitdir", lambda: None)
    monkeypatch.setattr(wsl, "_ensure_wsl_git_access", lambda distro, resolved: None)
    monkeypatch.setattr(
        wsl.subprocess,
        "run",
        lambda *args, **kwargs: SimpleNamespace(
            returncode=0,
            stdout="/usr/local/lib/python3/dist-packages/flashcli_bundle/__init__.py\n",
        ),
    )
    calls: list[list[str]] = []
    monkeypatch.setattr(
        wsl,
        "run_process",
        lambda argv, env, **kwargs: calls.append(argv)
        or wsl.StepResult(0, "", "", 0.1),
    )

    wsl.prepare_wsl_workspace(wsl.TEST_WSL_DISTRO)

    pip = next(argv for argv in calls if "pip" in argv)
    assert "PIP_BREAK_SYSTEM_PACKAGES=1" in pip
    assert "--break-system-packages" not in pip
    editable = pip[pip.index("--editable") + 1]
    assert editable == f"{root}/flashcli-bundle"


def test_bundle_wheel_build_prefers_the_prepared_interpreter() -> None:
    script = (ROOT / "scripts" / "build_bundle_wheel.sh").read_text(encoding="utf-8")
    assert 'PY_BIN="${PYTHON_BIN:-${FLASHCLI_PYTHON:-}}"' in script


def test_cleanup_wsl_environment_is_explicit(monkeypatch, tmp_path) -> None:
    wsl = _load("flashcli_wsl_clean", "test_wsl_support.py")
    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_DISTRO", raising=False)
    monkeypatch.setattr(wsl, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(wsl, "_wsl_distro_names", lambda exe: [wsl.TEST_WSL_DISTRO])
    monkeypatch.setattr(wsl, "_reject_daily_or_host_distro", lambda *a: None)
    monkeypatch.setattr(wsl, "_test_wsl_root", lambda: tmp_path)
    (tmp_path / wsl.TEST_WSL_DISTRO).mkdir()
    calls: list[list[str]] = []
    monkeypatch.setattr(
        wsl,
        "run_process",
        lambda argv, env, **kwargs: calls.append([str(item) for item in argv])
        or wsl.StepResult(0, "", "", 0.1),
    )
    assert wsl.cleanup_prepared_wsl("gate") is True
    assert [item[:2] for item in calls] == [
        ["wsl.exe", "--terminate"],
        ["wsl.exe", "--unregister"],
    ]
    assert not (tmp_path / wsl.TEST_WSL_DISTRO).exists()
