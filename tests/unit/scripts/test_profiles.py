"""Meta-tests for the profile-driven test standard.

These tests keep the test suite itself from drifting: every module glob must
resolve, no required suite may hide a skip, Go live tests use build tags, and
new test files stay inside a known tier.
"""

from __future__ import annotations

import glob
import importlib.util
import json
import re
import sys
from pathlib import Path

import pytest

from support.paths import ROOT, TESTS_DIR

PROFILES = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
TIERS = {"unit", "contract", "integration", "e2e", "release", "bench"}


def test_module_globs_resolve() -> None:
    for name, patterns in PROFILES["modules"].items():
        for pattern in patterns:
            matches = [
                Path(p)
                for p in glob.glob(str(TESTS_DIR / pattern), recursive=True)
                if Path(p).is_file()
            ]
            assert matches, f"module {name!r} pattern {pattern!r} matches no files"


def _assert_selection(name: str, profile: dict) -> None:
    assert (
        profile.get("include")
        or profile.get("modules")
        or profile.get("commands")
        or profile.get("steps")
        or profile.get("go")
        or profile.get("extends")
    ), f"profile {name!r} selects nothing"
    for pattern in profile.get("include", []):
        matches = [
            Path(p)
            for p in glob.glob(str(TESTS_DIR / pattern), recursive=True)
            if Path(p).is_file()
        ]
        assert matches, f"profile {name!r} include {pattern!r} matches no files"
    for module in profile.get("modules", []):
        assert module in PROFILES["modules"], f"profile {name!r} uses unknown module {module!r}"
    for block in profile.get("optional", []):
        assert block.get("requires"), f"profile {name!r} optional block has no requires"
        for module in block.get("modules", []):
            assert module in PROFILES["modules"], (
                f"profile {name!r} optional block uses unknown module {module!r}"
            )


def test_profiles_are_resolvable() -> None:
    profiles = PROFILES["profiles"]
    for name, profile in profiles.items():
        base = profile.get("extends")
        if base:
            assert base in profiles, f"profile {name!r} extends unknown {base!r}"
        targets = profile.get("targets")
        if targets:
            assert "gate" in targets, f"profile {name!r} must define the `gate` target"
            for target, block in targets.items():
                _assert_selection(f"{name}.{target}", {**profile, **block})
                assert isinstance(block.get("budget_s"), int), (
                    f"profile {name!r} target {target!r} has no integer budget_s"
                )
            continue
        _assert_selection(name, profile)


def test_release_runs_gpu_matrix_and_desktop_runs_multi_model() -> None:
    profiles = PROFILES["profiles"]
    release = profiles["release"]
    targets = release["targets"]
    assert set(targets) == {"gate", "linux", "linux-arm64", "windows"}, (
        "the release profile must expose one target per release scenario"
    )
    assert not {"release-gpu", "release-linux", "release-linux-arm64", "release-windows"} & set(
        profiles
    ), "release scenarios must be targets of the single release profile"
    gate = targets["gate"]
    gpu_blocks = [
        block for block in gate.get("optional", []) if "gpu" in block.get("requires", [])
    ]
    assert gpu_blocks, "release must auto-run the GPU scheduler matrix when a GPU is visible"
    scheduler_cmds = [
        (cmd.get("run") if isinstance(cmd, dict) else cmd)
        for block in gpu_blocks
        for cmd in block.get("commands", [])
    ]
    assert any("scheduler_public.py" in " ".join(cmd) for cmd in scheduler_cmds)
    assert any("--strict" in cmd for cmd in scheduler_cmds), "GPU matrix must fail, not skip"

    desktop = profiles["desktop"]
    assert "gpu" in desktop.get("requires", []), "desktop needs a GPU for the multi-model flow"

    wrapper = (ROOT / "tests" / "e2e" / "desktop" / "run_desktop_acceptance.ps1").read_text(
        encoding="utf-8"
    )
    assert '$env:FLASHCLI_DESKTOP_MULTI -ne "0"' in wrapper, "multi-model must be on by default"
    assert "at least three cached serve models" in wrapper
    assert "FLASHCLI_DESKTOP_FLOW_TIMEOUT" in wrapper
    assert wrapper.index('Invoke-Flow "preload"') < wrapper.index('Invoke-Flow "scheduler"'), (
        "preload/unload must run before the scheduler flow"
    )
    assert "-NoUnload" in wrapper, "the scheduler flow must not delete the cache"


def _test_runner():
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    # dataclasses resolves string annotations through sys.modules.
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def test_release_default_targets_follow_host(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))

    monkeypatch.setattr(runner.platform, "system", lambda: "Linux")
    monkeypatch.setattr(runner.platform, "machine", lambda: "x86_64")
    profiles, targets = runner.resolve_profiles(["release"], data, [], False)
    assert targets == ["gate", "linux", "linux-arm64"]
    assert profiles[0]["targets"] == targets
    assert profiles[0]["budget_s"] == 900 + 1200 + 900, (
        "release budgets must add up across sequential targets"
    )
    assert "gpu" not in profiles[0]["requires"]

    monkeypatch.setattr(runner.platform, "machine", lambda: "aarch64")
    _, targets = runner.resolve_profiles(["release"], data, [], False)
    assert targets == ["gate", "linux"]

    monkeypatch.setattr(runner.platform, "system", lambda: "Windows")
    monkeypatch.setattr(runner.platform, "machine", lambda: "AMD64")
    profiles, targets = runner.resolve_profiles(["release"], data, [], False)
    assert targets == ["windows"]
    assert profiles[0]["targets"] == targets


def test_release_explicit_targets(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    monkeypatch.setattr(runner.platform, "system", lambda: "Linux")

    gate, targets = runner.resolve_profiles(["release"], data, ["gate"], False)
    assert targets == ["gate"]
    assert "gpu" not in gate[0]["requires"]

    linux, targets = runner.resolve_profiles(["release"], data, ["linux"], False)
    assert targets == ["linux"]
    linux_steps = runner.step_entries_to_steps(linux[0]["steps"], 1800)
    assert any("linux_package.sh" in " ".join(step.argv) for step in linux_steps)
    assert any("--install-smoke" in step.argv for step in linux_steps)

    windows, targets = runner.resolve_profiles(["release"], data, ["windows"], False)
    assert targets == ["windows"]
    assert "go" in windows[0]["requires"]
    windows_steps = runner.step_entries_to_steps(windows[0]["steps"], 1800)
    assert windows_steps[0].name == "windows-native-setup-go-tests"
    assert windows_steps[0].argv[:4] == [
        "powershell", "-ExecutionPolicy", "Bypass", "-File",
    ]
    assert Path(windows_steps[0].argv[4]) == ROOT / "scripts" / "test_windows_setup.ps1"
    assert windows_steps[0].outputs == ["dist/windows-native-setup-go-tests.json"]
    assert any("-InstallSmoke" in step.argv for step in windows_steps)

    # Both Linux package targets declare the Go asset prerequisite; the runner
    # must execute the identical build step only once.
    both, _ = runner.resolve_profiles(["release"], data, ["linux", "linux-arm64"], False)
    deduped = runner.step_entries_to_steps(both[0]["steps"], 1800)
    assert sum("scripts/build_go.sh" in " ".join(step.argv) for step in deduped) == 1
    assert any(str(item).endswith("dist/go/flashcli-linux-arm64") for item in deduped[0].outputs)

    _, targets = runner.resolve_profiles(["release"], data, ["linux", "linux-arm64"], False)
    assert targets == ["linux", "linux-arm64"]

    _, targets = runner.resolve_profiles(["release"], data, ["gate", "linux"], False)
    assert targets == ["gate", "linux"]

    with pytest.raises(runner.ProfileError):
        runner.resolve_profiles(["release"], data, ["bogus"], False)
    with pytest.raises(runner.ProfileError):
        runner.resolve_profiles(["pr"], data, ["linux"], False)


def test_release_windows_plan_splits_wsl_and_native_targets(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    monkeypatch.setattr(runner, "host_arch", lambda: "amd64")

    chosen, linux_targets, windows_targets = runner.release_target_plan(
        data, [], False, "windows"
    )
    assert chosen == ["gate", "linux", "linux-arm64", "windows"]
    assert linux_targets == ["gate", "linux", "linux-arm64"]
    assert windows_targets == ["windows"]

    _, linux_targets, windows_targets = runner.release_target_plan(
        data, ["windows"], False, "windows"
    )
    assert linux_targets == [] and windows_targets == ["windows"]

    _, linux_targets, windows_targets = runner.release_target_plan(
        data, ["gate", "linux"], False, "windows"
    )
    assert linux_targets == ["gate", "linux"] and windows_targets == []

    with pytest.raises(runner.ProfileError):
        runner.release_target_plan(data, ["windows"], True, "windows")
    with pytest.raises(runner.ProfileError):
        runner.release_target_plan(data, ["bogus"], False, "windows")


def test_release_gpu_requires_gate(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))

    monkeypatch.setattr(runner.platform, "system", lambda: "Linux")
    default_gpu, targets = runner.resolve_profiles(["release"], data, [], True)
    assert targets == ["gate", "linux", "linux-arm64"]
    assert "gpu" in default_gpu[0]["requires"]

    explicit_gpu, targets = runner.resolve_profiles(["release"], data, ["gate"], True)
    assert targets == ["gate"] and "gpu" in explicit_gpu[0]["requires"]

    with pytest.raises(runner.ProfileError):
        runner.resolve_profiles(["release"], data, ["linux"], True)

    monkeypatch.setattr(runner.platform, "system", lambda: "Windows")
    with pytest.raises(runner.ProfileError):
        runner.resolve_profiles(["release"], data, [], True)


def test_every_profile_declares_a_time_budget() -> None:
    for name, profile in PROFILES["profiles"].items():
        budget = profile.get("budget_s")
        assert isinstance(budget, int), f"profile {name!r} has no integer budget_s"
        assert 0 < budget <= 3600, f"profile {name!r} budget_s={budget} is not meaningful"
        for target, block in profile.get("targets", {}).items():
            target_budget = block.get("budget_s")
            assert isinstance(target_budget, int), (
                f"profile {name!r} target {target!r} has no integer budget_s"
            )
            assert 0 < target_budget <= 3600, (
                f"profile {name!r} target {target!r} budget_s={target_budget} is not meaningful"
            )


def test_test_files_live_in_a_known_tier() -> None:
    for path in TESTS_DIR.rglob("test_*.py"):
        rel = path.relative_to(TESTS_DIR)
        assert rel.parts[0] in TIERS, f"{rel} is not under a known tier {sorted(TIERS)}"


def test_python_suites_do_not_hide_skips() -> None:
    forbidden = ("pytest.skip(", "pytest.mark.skipif", "pytest.importorskip")
    for path in TESTS_DIR.rglob("*.py"):
        if path.resolve() == Path(__file__).resolve():
            continue
        text = path.read_text(encoding="utf-8")
        for needle in forbidden:
            assert needle not in text, f"{path.relative_to(ROOT)} uses {needle}"


def test_go_suites_do_not_hide_skips() -> None:
    for path in (ROOT / "go").rglob("*_test.go"):
        text = path.read_text(encoding="utf-8")
        assert not re.search(r"\bt\.Skip(?:f)?\(", text), (
            f"{path.relative_to(ROOT)} uses t.Skip; use a build tag/profile instead"
        )


def test_pytest_config_is_strict() -> None:
    text = (ROOT / "pyproject.toml").read_text(encoding="utf-8")
    assert "--strict-markers" in text
    assert "--strict-config" in text
    assert '"-m"' not in text, "global -m filters hide coverage; select paths in profiles.json"

def test_release_rejects_module_narrowing(monkeypatch, capsys) -> None:
    runner = _test_runner()
    monkeypatch.setattr(sys, "argv", ["test.py", "release", "--module", "apps"])
    with pytest.raises(SystemExit) as exc:
        runner.main()
    assert exc.value.code == 2
    assert "--module cannot be combined with the release profile" in capsys.readouterr().err

def test_release_steps_declare_limits_and_outputs() -> None:
    targets = PROFILES["profiles"]["release"]["targets"]
    for name in ("linux", "linux-arm64", "windows"):
        steps = targets[name]["steps"]
        assert steps, f"release target {name!r} has no steps"
        names = [step["name"] for step in steps]
        assert len(names) == len(set(names)), f"{name!r} step names are not unique: {names}"
        for step in steps:
            assert isinstance(step.get("run"), list) and step["run"], step
            assert isinstance(step.get("outputs"), list) and step["outputs"], (
                f"{name}.{step['name']} must declare the artifact that makes it reusable"
            )
            assert isinstance(step.get("timeout_s"), int) and step["timeout_s"] > 0, step
            assert isinstance(step.get("expected_s"), int) and step["expected_s"] > 0, step
            assert step["expected_s"] <= step["timeout_s"], (
                f"{name}.{step['name']} expected_s must not exceed timeout_s"
            )

    gate_commands = targets["gate"]["commands"]
    assert gate_commands and all(isinstance(cmd, dict) for cmd in gate_commands)
    assert all(cmd.get("timeout_s") and cmd.get("expected_s") for cmd in gate_commands)

    linux_go = next(step for step in targets["linux"]["steps"] if step["name"] == "go-assets")
    arm_go = next(step for step in targets["linux-arm64"]["steps"] if step["name"] == "go-assets")
    assert linux_go["outputs"] == arm_go["outputs"], (
        "the shared go-assets step must declare identical outputs or a target switch will rerun it"
    )


def test_every_command_has_a_time_budget() -> None:
    def check(name: str, commands: list) -> None:
        for cmd in commands:
            assert isinstance(cmd, dict), f"{name}: command must declare name/timeout_s/expected_s"
            assert cmd.get("name"), f"{name}: command has no name"
            assert isinstance(cmd.get("run"), list) and cmd["run"], f"{name}: command has no run"
            assert isinstance(cmd.get("timeout_s"), int) and cmd["timeout_s"] > 0, name
            assert isinstance(cmd.get("expected_s"), int) and cmd["expected_s"] > 0, name
            assert cmd["expected_s"] <= cmd["timeout_s"], name

    for name, profile in PROFILES["profiles"].items():
        check(name, profile.get("commands", []))
        for target, block in profile.get("targets", {}).items():
            check(f"{name}.{target}", block.get("commands", []))
        for block in profile.get("optional", []):
            check(f"{name}.optional", block.get("commands", []))


def test_release_rejects_allow_skips(monkeypatch, capsys) -> None:
    runner = _test_runner()
    monkeypatch.setattr(sys, "argv", ["test.py", "release", "--allow-skips"])
    with pytest.raises(SystemExit) as exc:
        runner.main()
    assert exc.value.code == 2
    assert "--allow-skips is not allowed" in capsys.readouterr().err


def test_command_phase_ignores_flag_values() -> None:
    runner = _test_runner()
    assert runner.command_phase(["powershell", "-ExecutionPolicy", "Bypass", "-File", "x.ps1"]) == (
        "command:x"
    )
    assert runner.command_phase(["bash", "scripts/build_go.sh"]) == "command:build_go"


def test_release_refuses_the_host_runtime_wsl_distro(monkeypatch) -> None:
    runner = _test_runner()
    monkeypatch.delenv("FLASHCLI_ALLOW_HOST_WSL", raising=False)
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(
        runner,
        "_release_wsl_distro",
        lambda exe=None: runner.HOST_RUNTIME_WSL_DISTRO,
    )
    with pytest.raises(runner.ProfileError) as exc:
        runner.require_disposable_wsl()
    assert "host runtime distro" in str(exc.value)

    monkeypatch.setenv("FLASHCLI_ALLOW_HOST_WSL", "1")
    assert runner.require_disposable_wsl() == runner.HOST_RUNTIME_WSL_DISTRO

    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: "Ubuntu-24.04")
    assert runner.require_disposable_wsl() == "Ubuntu-24.04"


def test_windows_linux_profiles_are_delegated_to_the_test_distro() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    for name in ("dev", "pr", "gateway", "scheduler", "heavy", "flashhub", "runtime", "flashrt"):
        profiles, _ = runner.resolve_profiles([name], data, [], False)
        assert runner.profiles_need_wsl(profiles), f"{name} must run in the test WSL"
    for name in ("desktop", "bench"):
        profiles, _ = runner.resolve_profiles([name], data, [], False)
        assert not runner.profiles_need_wsl(profiles), f"{name} must stay native"


def test_test_wsl_root_defaults_to_the_data_drive(monkeypatch) -> None:
    runner = _test_runner()
    monkeypatch.delenv("FLASHCLI_TEST_WSL_ROOT", raising=False)
    assert runner._test_wsl_root() == Path("D:/WSL")
    monkeypatch.setenv("FLASHCLI_TEST_WSL_ROOT", "D:/wsl-tests")
    assert runner._test_wsl_root() == Path("D:/wsl-tests")


def test_ensure_test_wsl_reuses_a_dedicated_distro(monkeypatch) -> None:
    runner = _test_runner()
    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_DISTRO", raising=False)
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(
        runner, "_wsl_distro_names", lambda exe: [runner.TEST_WSL_DISTRO]
    )
    monkeypatch.setattr(runner, "_configure_test_distro", lambda exe, distro: None)
    assert runner.ensure_test_wsl() == runner.TEST_WSL_DISTRO


def test_ensure_test_wsl_rejects_missing_explicit_or_disabled_creation(monkeypatch) -> None:
    runner = _test_runner()
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: [])
    monkeypatch.setenv("FLASHCLI_WSL_DISTRO", "Ubuntu-99")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_test_wsl()
    assert "not a registered WSL distro" in str(exc.value)

    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.setenv("FLASHCLI_TEST_WSL_CREATE", "0")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_test_wsl()
    assert "FLASHCLI_TEST_WSL_CREATE=0" in str(exc.value)


def test_ensure_test_wsl_clones_the_prepared_template_by_default(
    tmp_path, monkeypatch
) -> None:
    runner = _test_runner()
    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_DIR", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_SOURCE", raising=False)
    monkeypatch.setenv("FLASHCLI_TEST_WSL_ROOT", str(tmp_path / "WSL"))
    image = tmp_path / "Ubuntu-24.04.tar"
    image.write_bytes(b"template")
    calls: list[list[str]] = []

    def fake_run(argv, env, **kwargs):
        calls.append([str(item) for item in argv])
        return runner.StepResult(0, "", "", 0.0)

    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["Ubuntu-24.04"])
    monkeypatch.setattr(runner, "_clone_template_image", lambda exe, template: image)
    monkeypatch.setattr(runner, "_configure_test_distro", lambda exe, distro: None)
    monkeypatch.setattr(runner, "run_process", fake_run)

    assert runner.ensure_test_wsl() == runner.TEST_WSL_DISTRO
    import_calls = [call for call in calls if "--import" in call]
    assert import_calls, calls
    assert import_calls[0][2] == runner.TEST_WSL_DISTRO
    assert str(image) in import_calls[0]
    assert not image.exists(), "the temporary export image is removed after a successful import"


def test_wsl_release_prefers_ubuntu_24(monkeypatch) -> None:
    runner = _test_runner()
    names = "\ufeffCentOS8\r\nUbuntu-22.04\r\nUbuntu-24.04"

    class Result:
        returncode = 0
        stdout = names.encode("utf-16-le")
        stderr = b""

    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_WSL_USER", raising=False)
    monkeypatch.setattr(runner.shutil, "which", lambda name: "wsl.exe")
    monkeypatch.setattr(runner.subprocess, "run", lambda *a, **k: Result())
    assert runner._wsl_base() == ["wsl.exe", "-d", "Ubuntu-24.04", "-u", "root"]

    monkeypatch.setenv("FLASHCLI_WSL_DISTRO", "custom")
    assert runner._wsl_base() == ["wsl.exe", "-d", "custom", "-u", "root"]
