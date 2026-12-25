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
    seen: list[list[str]] = []
    check.check_environment = lambda profiles, **kwargs: seen.append(profiles) or {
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
    args = SimpleNamespace(profiles=["pr"], with_wsl=False, platform=None, skip_gpu=False)
    runner._require_environment_evidence(args, {"profiles": {}})
    runner._require_environment_evidence(args, {"profiles": {}})
    assert seen == [["pr"]]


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

    python.unlink()
    calls.clear()
    environment.activate_if_prepared()
    assert calls == [], "activation must not create or repair a missing environment"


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
    assert "--break-system-packages" in pip
    editable = pip[pip.index("--editable") + 1]
    assert editable == f"{root}/flashcli-bundle"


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
