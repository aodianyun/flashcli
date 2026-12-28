"""Meta-tests for the profile-driven test standard.

These tests keep the test suite itself from drifting: profiles expose explicit
platform variants, no required suite hides a skip, GPU blocks are declared and
auditable, the release profile composes gate + install_smoke, and new test files
stay inside a known tier.
"""

from __future__ import annotations

import glob
import importlib.util
import json
import re
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

from support.paths import ROOT, TESTS_DIR

PROFILES = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
TIERS = {"unit", "contract", "integration", "e2e", "release", "bench"}
SNAKE_CASE = re.compile(r"^[a-z][a-z0-9_]*$")
VARIANT_KEYS = {
    "budget_s",
    "requires",
    "include",
    "modules",
    "commands",
    "steps",
    "go",
    "go_packages",
    "go_tags",
    "go_coverage",
    "gofmt",
    "early_compile",
    "build_dev_bins",
    "gpu_block",
}
GPU_BLOCK_KEYS = {
    "description",
    "requires",
    "include",
    "modules",
    "commands",
    "steps",
    "go_packages",
    "go_tags",
    "budget_s",
    "hint",
}


def test_module_globs_resolve() -> None:
    for name, patterns in PROFILES["modules"].items():
        assert SNAKE_CASE.match(name), f"module {name!r} is not snake_case"
        for pattern in patterns:
            matches = [
                Path(p)
                for p in glob.glob(str(TESTS_DIR / pattern), recursive=True)
                if Path(p).is_file()
            ]
            assert matches, f"module {name!r} pattern {pattern!r} matches no files"


def _assert_steps_and_commands(where: str, block: dict) -> None:
    for command in block.get("commands", []):
        assert isinstance(command, dict), f"{where}: command must be an object"
        assert command.get("name"), f"{where}: command has no name"
        assert isinstance(command.get("run"), list) and command["run"], f"{where}: command has no run"
        assert isinstance(command.get("timeout_s"), int) and command["timeout_s"] > 0, where
        assert isinstance(command.get("expected_s"), int) and command["expected_s"] > 0, where
        assert command["expected_s"] <= command["timeout_s"], where
    for step in block.get("steps", []):
        assert isinstance(step, dict), f"{where}: step must be an object"
        assert step.get("name"), f"{where}: step has no name"
        assert isinstance(step.get("run"), list) and step["run"], f"{where}: step has no run"
        assert isinstance(step.get("outputs"), list) and step["outputs"], (
            f"{where}.{step['name']} must declare the artifact that makes it reusable"
        )
        assert isinstance(step.get("timeout_s"), int) and step["timeout_s"] > 0, step
        assert isinstance(step.get("expected_s"), int) and step["expected_s"] > 0, step
        assert step["expected_s"] <= step["timeout_s"], (
            f"{where}.{step['name']} expected_s must not exceed timeout_s"
        )
        if "host_arch" in step:
            assert step["host_arch"] in {"amd64", "arm64"}, step


def _assert_selection(where: str, block: dict) -> None:
    assert (
        block.get("include")
        or block.get("modules")
        or block.get("commands")
        or block.get("steps")
        or block.get("go")
    ), f"{where} selects nothing"
    for pattern in block.get("include", []):
        matches = [
            Path(p)
            for p in glob.glob(str(TESTS_DIR / pattern), recursive=True)
            if Path(p).is_file()
        ]
        assert matches, f"{where} include {pattern!r} matches no files"
    for module in block.get("modules", []):
        assert module in PROFILES["modules"], f"{where} uses unknown module {module!r}"
    _assert_steps_and_commands(where, block)


def test_profiles_are_explicit_platform_variants() -> None:
    profiles = PROFILES["profiles"]
    for name, profile in profiles.items():
        assert SNAKE_CASE.match(name), f"profile {name!r} is not snake_case"
        assert "platform" not in profile, f"{name}: use platforms.linux/platforms.windows"
        assert "requires" not in profile, f"{name}: requires must live in a platform variant"
        assert "optional" not in profile, f"{name}: mandatory gpu_block/waivers replace optional blocks"
        assert "targets" not in profile, f"{name}: release targets were replaced by profiles"
        assert not (set(profile) - {"description", "platforms", "compose"}), (
            f"{name}: unexpected top-level keys {sorted(set(profile) - {'description', 'platforms', 'compose'})}"
        )
        if "compose" in profile:
            assert profile["compose"], f"{name}: empty compose list"
            for component in profile["compose"]:
                assert component in profiles, f"{name}: unknown composed profile {component!r}"
            continue
        variants = profile.get("platforms")
        assert isinstance(variants, dict) and variants, f"{name}: no platform variants"
        for platform_name, variant in variants.items():
            assert platform_name in {"linux", "windows"}, f"{name}: unknown platform {platform_name!r}"
            assert not (set(variant) - VARIANT_KEYS), (
                f"{name}.{platform_name}: unexpected keys {sorted(set(variant) - VARIANT_KEYS)}"
            )
            _assert_selection(f"{name}.{platform_name}", variant)
            budget = variant.get("budget_s")
            assert isinstance(budget, int) and 0 < budget <= 3600, (
                f"{name}.{platform_name} budget_s={budget!r} is not meaningful"
            )
            gpu_block = variant.get("gpu_block")
            if gpu_block:
                assert not (set(gpu_block) - GPU_BLOCK_KEYS), (
                    f"{name}.{platform_name}.gpu_block: unexpected keys "
                    f"{sorted(set(gpu_block) - GPU_BLOCK_KEYS)}"
                )
                assert "gpu" in gpu_block.get("requires", []), (
                    f"{name}.{platform_name}.gpu_block must require gpu"
                )
                assert gpu_block.get("hint"), f"{name}.{platform_name}.gpu_block needs a hint"
                _assert_selection(f"{name}.{platform_name}.gpu_block", gpu_block)
                assert isinstance(gpu_block.get("budget_s"), int) and gpu_block["budget_s"] > 0


def test_windows_python_profile_is_retired() -> None:
    assert "windows-python" not in PROFILES["profiles"]
    assert "windows" in PROFILES["modules"]
    assert "e2e/windows/**" in PROFILES["modules"]["windows"]
    for name in ("dev", "pr", "heavy", "runtime", "gate"):
        assert "windows" in PROFILES["profiles"][name]["platforms"], (
            f"{name} must carry the Windows variant instead of a separate OS+language profile"
        )


def test_release_composes_gate_and_install_smoke() -> None:
    profiles = PROFILES["profiles"]
    assert profiles["release"]["compose"] == ["gate", "install_smoke"]
    gate = profiles["gate"]
    install = profiles["install_smoke"]
    assert set(gate["platforms"]) == {"linux", "windows"}
    assert set(install["platforms"]) == {"linux", "windows"}
    linux_gate = gate["platforms"]["linux"]
    assert "gpu_block" in linux_gate
    assert "gpu" in linux_gate["gpu_block"]["requires"]
    commands = [
        command
        for command in linux_gate["gpu_block"].get("commands", [])
    ]
    assert any("scheduler_public.py" in " ".join(cmd["run"]) for cmd in commands)
    assert any("--strict" in cmd["run"] for cmd in commands)
    windows_gate = gate["platforms"]["windows"]
    assert "gpu_block" in windows_gate
    assert "windows_gpu" in windows_gate["gpu_block"]["modules"]
    assert "gpu" in windows_gate["gpu_block"]["requires"]


def test_scheduler_gpu_block_is_explicit_and_waivable() -> None:
    platforms = PROFILES["profiles"]["scheduler"]["platforms"]
    assert set(platforms) == {"linux", "windows"}

    linux = platforms["linux"]
    assert "scheduler_gpu" not in linux.get("modules", [])
    assert "scheduler_gpu" in linux["gpu_block"]["modules"]
    assert any(
        cmd["name"] == "scheduler-matrix"
        and "scheduler_public.py" in " ".join(cmd["run"])
        and "--strict" in cmd["run"]
        for cmd in linux["gpu_block"]["commands"]
    )

    windows = platforms["windows"]
    assert "gpu_block" in windows
    assert windows["go"] and "./internal/server/..." in windows["go_packages"]
    assert any(
        cmd["name"] == "scheduler-coverage"
        and "check_scheduler_coverage.py" in " ".join(cmd["run"])
        for cmd in windows["commands"]
    )
    assert any(
        cmd["name"] == "scheduler-windows-native"
        and "scheduler_windows.py" in " ".join(cmd["run"])
        and "--strict" in cmd["run"]
        for cmd in windows["gpu_block"]["commands"]
    )


def test_scheduler_windows_resolves_gpu_block_with_explicit_waiver() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    variant = runner.resolve_profiles(["scheduler"], data, "windows")[0]
    assert variant["platform_variant"] == "windows"
    assert variant["_gpu_block"]["present"] and not variant["_gpu_block"]["waived"]
    assert any(
        command["name"] == "scheduler-windows-native"
        and "--strict" in command["run"]
        for command in variant["commands"]
    )
    waived = runner.resolve_profiles(["scheduler"], data, "windows", skip_gpu=True)[0]
    assert waived["_gpu_block"]["waived"] is True
    assert not any(
        command["name"] == "scheduler-windows-native"
        for command in waived["commands"]
    )


def test_scheduler_coverage_decodes_non_locale_child_output() -> None:
    spec = importlib.util.spec_from_file_location(
        "flashcli_check_scheduler_coverage",
        ROOT / "scripts" / "check_scheduler_coverage.py",
    )
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    proc = module.run(
        [
            sys.executable,
            "-c",
            "import sys; sys.stdout.buffer.write(b'\\xff\\xfeok')",
        ]
    )
    assert proc.returncode == 0
    assert "ok" in proc.stdout


def test_install_smoke_variants_build_and_smoke_real_packages() -> None:
    variants = PROFILES["profiles"]["install_smoke"]["platforms"]
    linux_steps = variants["linux"]["steps"]
    windows_steps = variants["windows"]["steps"]
    linux_by_name = {step["name"]: step for step in linux_steps}
    windows_by_name = {step["name"]: step for step in windows_steps}
    linux_go_assets = next(step for step in linux_steps if step["name"] == "go-assets")
    assert "--platform" in linux_go_assets["run"]
    assert linux_go_assets["run"][linux_go_assets["run"].index("--platform") + 1] == "linux"
    assert not any("windows" in output for output in linux_go_assets["outputs"])
    assert any(
        any("flashcli-windows-amd64.exe" in output for output in step["outputs"])
        for step in windows_steps
        if step["name"] == "go-assets"
    )
    windows_go_assets = next(step for step in windows_steps if step["name"] == "go-assets")
    assert windows_go_assets["run"] == ["bash", "scripts/build_go_assets.sh"]
    assert any("flashcli-linux-amd64" in output for output in windows_go_assets["outputs"])
    for steps in (linux_steps, windows_steps):
        go_assets = next(step for step in steps if step["name"] == "go-assets")
        assert "scripts/build_go_assets.sh" in go_assets["run"]
    wrapper = (ROOT / "scripts" / "build_go_assets.sh").read_text(encoding="utf-8")
    assert "scripts/build_go.sh" in wrapper
    assert "scripts/build_bundle_wheel.sh" in wrapper
    assert "linux-package-amd64" in linux_by_name
    assert "--install-smoke" in linux_by_name["linux-package-amd64"]["run"]
    assert linux_by_name["linux-package-amd64"]["host_arch"] == "amd64"
    assert linux_by_name["linux-package-arm64"]["host_arch"] == "amd64"
    assert "--no-install-smoke" in linux_by_name["linux-package-arm64"]["run"]
    assert linux_by_name["linux-package-arm64-native"]["host_arch"] == "arm64"
    assert "--install-smoke" in linux_by_name["linux-package-arm64-native"]["run"]
    assert any("-InstallSmoke" in step["run"] for step in windows_steps)
    windows_names = [step["name"] for step in windows_steps]
    assert windows_names.index("windows-native-setup-go-tests") < windows_names.index(
        "windows-package-build"
    )
    assert windows_names.index("windows-package-build") < windows_names.index(
        "windows-installer-native-smoke"
    ) < windows_names.index("windows-installer-wsl-smoke")
    assert "requires" not in windows_by_name["windows-package-build"]
    assert "windows_install_smoke_vm" in variants["windows"]["requires"]
    for name in ("windows-installer-native-smoke", "windows-installer-wsl-smoke"):
        installer_step = windows_by_name[name]
        assert installer_step["requires"] == ["admin"]
        assert "-SmokeOnly" in installer_step["run"]
        assert installer_step["timeout_s"] <= variants["windows"]["budget_s"]
        assert installer_step["expected_s"] <= installer_step["timeout_s"]
    assert "cli-standalone-linux-smoke" in linux_by_name
    assert "cli_install_smoke_linux.py" in " ".join(
        linux_by_name["cli-standalone-linux-smoke"]["run"]
    )
    assert "cli-standalone-windows-smoke" in windows_by_name
    assert "cli_install_smoke_windows.ps1" in " ".join(
        windows_by_name["cli-standalone-windows-smoke"]["run"]
    )
    assert "cli-install-matrix" in linux_by_name
    assert "run_cli_install_matrix.sh" in " ".join(
        linux_by_name["cli-install-matrix"]["run"]
    )
    assert "cli-install-matrix" in windows_by_name
    assert "run_cli_install_matrix.ps1" in " ".join(
        windows_by_name["cli-install-matrix"]["run"]
    )


def test_desktop_has_linux_and_windows_variants() -> None:
    desktop = PROFILES["profiles"]["desktop"]["platforms"]
    assert set(desktop) == {"linux", "windows"}
    assert "gpu_block" not in desktop["linux"]
    assert "desktop" in desktop["linux"]["modules"]
    assert "desktop" in desktop["windows"]["modules"]
    assert [cmd["name"] for cmd in desktop["linux"]["commands"]] == ["desktop-cargo-test"]
    assert [cmd["name"] for cmd in desktop["windows"]["commands"]] == ["desktop-cargo-test"]
    ui = desktop["windows"]["gpu_block"]
    assert "desktop" in ui["modules"]
    assert any(cmd["name"] == "desktop-acceptance" for cmd in ui["commands"])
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


def test_cli_commands_profile_is_platform_complete_and_in_gate() -> None:
    profiles = PROFILES["profiles"]
    commands = profiles["cli_commands"]["platforms"]
    assert set(commands) == {"linux", "windows"}
    assert commands["linux"]["modules"] == ["cli_commands"]
    assert commands["windows"]["modules"] == ["cli_commands"]
    gate = profiles["gate"]["platforms"]
    assert "cli_commands" in gate["linux"]["modules"]
    assert "cli_commands" in gate["windows"]["modules"]
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    for platform_name in ("linux", "windows"):
        variant = runner.resolve_profiles(["cli_commands"], data, platform_name)[0]
        assert variant["platform_variant"] == platform_name
    # Layer-3 lifecycle tests must not be part of the gate command profile.
    for name in ("cli_lifecycle", "cli_lifecycle_linux", "cli_lifecycle_windows"):
        assert name not in profiles["gate"]["platforms"]["linux"].get("modules", [])
        assert name not in PROFILES["modules"]


def test_gate_has_early_platform_compile_check() -> None:
    gate = PROFILES["profiles"]["gate"]["platforms"]
    assert gate["linux"]["early_compile"] is True
    assert gate["windows"]["early_compile"] is True
    heavy = PROFILES["profiles"]["heavy"]["platforms"]["linux"]
    assert "early_compile" not in heavy


def _wsl_support():
    if str(ROOT / "scripts") not in sys.path:
        sys.path.insert(0, str(ROOT / "scripts"))
    spec = importlib.util.spec_from_file_location(
        "flashcli_wsl_support", ROOT / "scripts" / "test_wsl_support.py"
    )
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _test_runner(*, require_environment: bool = False):
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    if not require_environment:
        module._require_environment_evidence = lambda args, data: None
    return module


def test_profiles_resolve_only_the_host_variant() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    windows = runner.resolve_profiles(["dev"], data, "windows")
    assert windows[0]["platform_variant"] == "windows"
    assert "windows" in windows[0]["requires"]
    linux = runner.resolve_profiles(["dev"], data, "linux")
    assert linux[0]["platform_variant"] == "linux"
    assert "linux" in linux[0]["requires"]

    for name in ("flashrt",):
        with pytest.raises(runner.ProfileError) as exc:
            runner.resolve_profiles([name], data, "windows")
        assert "no windows variant" in str(exc.value)
        assert "--with-wsl" in str(exc.value), "missing Windows variants must explain explicit WSL coverage"

    for name in ("gateway", "scheduler", "dev", "pr", "heavy", "runtime", "desktop", "cli_commands", "gate", "install_smoke", "bench", "github", "flashhub", "coverage"):
        assert runner.resolve_profiles([name], data, "windows")


def test_dev_and_gate_windows_include_all_shared_unit_tests() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    unit_files = {
        path.resolve() for path in (TESTS_DIR / "unit").rglob("test_*.py")
    }
    parity_files = {
        path.resolve()
        for path in (TESTS_DIR / "contract" / "conformance").glob("test_*_parity.py")
    }
    for profile_name in ("dev", "pr", "heavy", "gate"):
        variant = runner.resolve_profiles([profile_name], data, "windows")[0]
        module_paths: list[str] = []
        for module in variant.get("modules", []):
            module_paths.extend(data["modules"][module])
        selected = runner.expand_patterns(
            list(variant.get("include", [])) + module_paths, data["modules"], []
        )
        resolved = {path.resolve() for path in selected}
        missing_unit = unit_files - resolved
        assert not missing_unit, (
            f"{profile_name}.windows omits shared unit tests: "
            + ", ".join(str(path.relative_to(TESTS_DIR)) for path in sorted(missing_unit))
        )
        missing_parity = parity_files - resolved
        assert not missing_parity, (
            f"{profile_name}.windows omits portable parity tests: "
            + ", ".join(str(path.relative_to(TESTS_DIR)) for path in sorted(missing_parity))
        )


def test_windows_integration_matrix_runs_every_shared_file() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    integration = {
        path.relative_to(TESTS_DIR / "integration").as_posix()
        for path in (TESTS_DIR / "integration").rglob("test_*.py")
    }
    for profile_name in ("pr", "heavy", "gate"):
        variant = runner.resolve_profiles([profile_name], data, "windows")[0]
        module_paths: list[str] = []
        for module in variant.get("modules", []):
            module_paths.extend(data["modules"][module])
        selected = {
            path.relative_to(TESTS_DIR / "integration").as_posix()
            for path in runner.expand_patterns(
                list(variant.get("include", [])) + module_paths, data["modules"], []
            )
            if "integration" in path.parts
        }
        missing = integration - selected
        assert not missing, (
            f"{profile_name}.windows omits shared integration tests: "
            + ", ".join(sorted(missing))
        )


def test_go_test_entry_matches_between_linux_and_windows_variants() -> None:
    """Platform differences belong in Go build tags/test bodies, not profile filters."""
    for profile_name, profile in PROFILES["profiles"].items():
        platforms = profile.get("platforms", {})
        linux = platforms.get("linux")
        windows = platforms.get("windows")
        if not isinstance(linux, dict) or not isinstance(windows, dict):
            continue
        if not (linux.get("go") and windows.get("go")):
            continue
        # No go_packages means the runner's shared ./... default.
        assert linux.get("go_packages") == windows.get("go_packages"), (
            f"{profile_name}: Linux and Windows Go test entries diverged"
        )
        assert bool(linux.get("go_coverage")) == bool(windows.get("go_coverage")), (
            f"{profile_name}: Linux and Windows Go coverage selection diverged"
        )
        assert linux.get("go_tags") == windows.get("go_tags"), (
            f"{profile_name}: Linux and Windows Go build tags diverged"
        )

    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    for profile_name in ("dev", "pr", "heavy", "gate"):
        for platform in ("linux", "windows"):
            variant = data["profiles"][profile_name]["platforms"][platform]
            assert "go_packages" not in variant, (
                f"{profile_name}.{platform} must use the shared ./... Go test entry"
            )


def test_gpu_block_is_required_by_default_and_waived_explicitly() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    gate = runner.resolve_profiles(["gate"], data, "linux")[0]
    assert "gpu" in gate["requires"]
    assert gate["_gpu_block"]["present"] and not gate["_gpu_block"]["waived"]
    assert any("scheduler_public.py" in " ".join(cmd["run"]) for cmd in gate["commands"])

    waived = runner.resolve_profiles(["gate"], data, "linux", skip_gpu=True)[0]
    assert "gpu" not in waived["requires"]
    assert waived["_gpu_block"]["waived"] is True
    assert waived["_gpu_block"]["blocks_skipped"] == ["gpu_block"]

    desktop = runner.resolve_profiles(["desktop"], data, "windows")[0]
    assert "gpu" in desktop["requires"]
    waived_desktop = runner.resolve_profiles(["desktop"], data, "windows", skip_gpu=True)[0]
    assert "gpu" not in waived_desktop["requires"]
    assert [cmd["name"] for cmd in waived_desktop["commands"]] == ["desktop-cargo-test"]


def test_release_on_linux_fails_closed_with_platform_hint(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    monkeypatch.setattr(runner, "host_os", lambda: "linux")
    args = SimpleNamespace(
        platform=None,
        with_wsl=False,
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
    )
    with pytest.raises(runner.ProfileError) as exc:
        runner._run_release(args, data)
    message = str(exc.value)
    assert "all platforms" in message
    assert "python scripts/test.py release --platform linux" in message

    args.platform = "windows"
    with pytest.raises(runner.ProfileError) as exc:
        runner._run_release(args, data)
    assert "all platforms" in str(exc.value)


def test_release_explicit_linux_partial_runs_components(monkeypatch) -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    monkeypatch.setattr(runner, "host_os", lambda: "linux")
    calls: list[str] = []
    monkeypatch.setattr(runner, "require_release_commit_on_dev", lambda: None)
    monkeypatch.setattr(runner, "_invoke_profile", lambda name, args: calls.append(name) or 0)
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)
    args = SimpleNamespace(
        platform="linux",
        with_wsl=False,
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
    )
    assert runner._run_release(args, data) == 0
    assert calls == ["gate", "install_smoke"]


def test_every_command_has_a_time_budget() -> None:
    profiles = PROFILES["profiles"]
    for name, profile in profiles.items():
        for platform_name, variant in profile.get("platforms", {}).items():
            _assert_steps_and_commands(f"{name}.{platform_name}", variant)
            for block in [variant.get("gpu_block")]:
                if block:
                    _assert_steps_and_commands(f"{name}.{platform_name}.gpu_block", block)


def test_release_rejects_module_narrowing(monkeypatch, capsys) -> None:
    runner = _test_runner()
    monkeypatch.setattr(sys, "argv", ["test.py", "release", "--module", "apps"])
    with pytest.raises(SystemExit) as exc:
        runner.main()
    assert exc.value.code == 2
    assert "--module cannot be combined with the release profile" in capsys.readouterr().err


def test_release_rejects_allow_skips(monkeypatch, capsys) -> None:
    runner = _test_runner()
    monkeypatch.setattr(sys, "argv", ["test.py", "release", "--allow-skips"])
    with pytest.raises(SystemExit) as exc:
        runner.main()
    assert exc.value.code == 2
    assert "--allow-skips is not allowed" in capsys.readouterr().err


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


def test_command_phase_ignores_flag_values() -> None:
    runner = _test_runner()
    assert runner.command_phase(["powershell", "-ExecutionPolicy", "Bypass", "-File", "x.ps1"]) == (
        "command:x"
    )
    assert runner.command_phase(["bash", "scripts/build_go.sh"]) == "command:build_go"


def test_step_entries_filter_host_arch() -> None:
    runner = _test_runner()
    entries = [
        {"name": "amd", "run": ["echo", "amd"], "host_arch": "amd64", "outputs": ["x"]},
        {"name": "arm", "run": ["echo", "arm"], "host_arch": "arm64", "outputs": ["y"]},
    ]
    steps = runner.step_entries_to_steps(entries, 60, arch="amd64")
    assert [step.name for step in steps] == ["amd"]


def test_release_refuses_host_runtime_and_daily_wsl_distros(monkeypatch) -> None:
    runner = _wsl_support()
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

    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: "Ubuntu-24.04")
    with pytest.raises(runner.ProfileError) as exc:
        runner.require_disposable_wsl()
    assert "daily-use WSL distro" in str(exc.value)

    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: "flashserver_test_ubuntu24")
    assert runner.require_disposable_wsl() == "flashserver_test_ubuntu24"

    monkeypatch.setenv("FLASHCLI_ALLOW_HOST_WSL", "1")
    assert runner.require_disposable_wsl() == "flashserver_test_ubuntu24"
    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: runner.HOST_RUNTIME_WSL_DISTRO)
    assert runner.require_disposable_wsl() == runner.HOST_RUNTIME_WSL_DISTRO


def test_wsl_root_defaults_to_the_data_drive(monkeypatch) -> None:
    runner = _wsl_support()
    monkeypatch.delenv("FLASHCLI_TEST_WSL_ROOT", raising=False)
    assert runner._test_wsl_root() == Path("D:/WSL")
    monkeypatch.setenv("FLASHCLI_TEST_WSL_ROOT", "D:/wsl-tests")
    assert runner._test_wsl_root() == Path("D:/wsl-tests")


def test_ensure_test_wsl_reuses_a_dedicated_distro(monkeypatch) -> None:
    runner = _wsl_support()
    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_DISTRO", raising=False)
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(
        runner, "_wsl_distro_names", lambda exe: [runner.TEST_WSL_DISTRO]
    )
    monkeypatch.setattr(runner, "_configure_test_distro", lambda exe, distro: None)
    assert runner.ensure_test_wsl() == runner.TEST_WSL_DISTRO


def test_configure_test_distro_reuses_ready_distro_without_restart(monkeypatch) -> None:
    runner = _wsl_support()
    calls: list[list[str]] = []

    def fake_run(argv, env, **kwargs):
        calls.append([str(item) for item in argv])
        if any("printf configured" in item for item in argv):
            return runner.StepResult(0, "configured\n", "", 0.1)
        return runner.StepResult(0, "", "", 0.1)

    monkeypatch.setattr(runner, "run_process", fake_run)
    runner._configure_test_distro("wsl.exe", runner.TEST_WSL_DISTRO)
    assert len(calls) == 1
    assert not any("--terminate" in call for call in calls)

    calls.clear()

    def fake_missing(argv, env, **kwargs):
        calls.append([str(item) for item in argv])
        if any("printf configured" in item for item in argv):
            return runner.StepResult(0, "missing\n", "", 0.1)
        return runner.StepResult(0, "", "", 0.1)

    monkeypatch.setattr(runner, "run_process", fake_missing)
    runner._configure_test_distro("wsl.exe", runner.TEST_WSL_DISTRO)
    assert any("--terminate" in call for call in calls)
    assert any("systemd=true" in "".join(call) for call in calls)


def test_ensure_test_wsl_rejects_missing_explicit_or_disabled_creation(monkeypatch) -> None:
    runner = _wsl_support()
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
    runner = _wsl_support()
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


def test_ensure_test_wsl_rolls_back_failed_post_import_setup(tmp_path, monkeypatch) -> None:
    runner = _wsl_support()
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
    monkeypatch.setattr(runner, "run_process", fake_run)

    def fail_sanitize(exe, distro):
        raise runner.ProfileError("sanitize failed")

    monkeypatch.setattr(runner, "_sanitize_cloned_distro", fail_sanitize)
    with pytest.raises(runner.ProfileError, match="sanitize failed"):
        runner.ensure_test_wsl()
    assert any("--unregister" in call and runner.TEST_WSL_DISTRO in call for call in calls), calls
    assert not image.exists(), "the temporary export image is removed after a failed import"


def test_package_wsl_uses_only_dedicated_disposable_22_04(monkeypatch) -> None:
    runner = _wsl_support()
    for key in (
        "FLASHCLI_LINUX_PACKAGE_WSL_DISTRO",
        "FLASHCLI_WSL_DISTRO",
        "FLASHCLI_ALLOW_HOST_WSL",
        "FLASHCLI_TEST_WSL_PACKAGE_DISTRO",
    ):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_configure_test_distro", lambda exe, distro: None)
    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: [runner.PACKAGE_TEST_WSL_DISTRO])
    monkeypatch.setattr(runner, "_wsl_distro_version", lambda distro: "22.04")
    assert runner.ensure_package_wsl() == runner.PACKAGE_TEST_WSL_DISTRO

    # Daily-use Ubuntu-22.04 is not silently reused as a test distro.
    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["Ubuntu-22.04"])
    monkeypatch.setenv("FLASHCLI_TEST_WSL_CREATE", "0")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_package_wsl()
    assert "does not exist" in str(exc.value) or "daily-use WSL distro" in str(exc.value)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_CREATE", raising=False)

    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: [runner.TEST_WSL_DISTRO])
    monkeypatch.setenv("FLASHCLI_TEST_WSL_CREATE", "0")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_package_wsl()
    assert "does not exist" in str(exc.value)
    monkeypatch.delenv("FLASHCLI_TEST_WSL_CREATE", raising=False)

    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["Ubuntu-24.04"])
    monkeypatch.setenv("FLASHCLI_LINUX_PACKAGE_WSL_DISTRO", "Ubuntu-24.04")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_package_wsl()
    assert "daily-use WSL distro" in str(exc.value)


def test_wsl_base_never_implicitly_selects_a_daily_distro(monkeypatch) -> None:
    runner = _wsl_support()
    names = "\ufeffCentOS8\r\nUbuntu-22.04\r\nUbuntu-24.04"

    class Result:
        returncode = 0
        stdout = names.encode("utf-16-le")
        stderr = b""

    monkeypatch.delenv("FLASHCLI_WSL_DISTRO", raising=False)
    monkeypatch.delenv("FLASHCLI_WSL_USER", raising=False)
    monkeypatch.setattr(runner.shutil, "which", lambda name: "wsl.exe")
    monkeypatch.setattr(runner.subprocess, "run", lambda *a, **k: Result())
    with pytest.raises(runner.ProfileError) as exc:
        runner._wsl_base()
    assert "no disposable WSL test distro" in str(exc.value)

    monkeypatch.setenv("FLASHCLI_WSL_DISTRO", "flashserver_test_ubuntu24")
    assert runner._wsl_base() == ["wsl.exe", "-d", "flashserver_test_ubuntu24", "-u", "root"]

    monkeypatch.setenv("FLASHCLI_WSL_DISTRO", "custom-test-distro")
    assert runner._wsl_base() == ["wsl.exe", "-d", "custom-test-distro", "-u", "root"]


WINDOWS_LINUX_ONLY_CONTRACT = {
    "conformance/test_execution_abi_posix.py": "POSIX shell executable fixture",
    "conformance/test_go_native_abi.py": "compiles/loads ELF fixture on POSIX",
    "conformance/test_go_native_exec.py": "runs POSIX exec_echo fixture",
    "conformance/test_go_reexec.py": "fake POSIX shell interpreter + syscall.Exec",
}

WINDOWS_LINUX_ONLY_E2E = {
    "bundle/test_run_native_posix.py": "POSIX shell native-exec adapter fixture",
    "cli_install/test_cli_install.py": "install_smoke layer-3 CLI lifecycle matrix step",
    "cli_install/test_install_sh_lifecycle.py": "install_smoke layer-3 POSIX installer mechanics",
    "cli_install/test_windows_install_script.py": "install_smoke layer-3 Windows installer mechanics",
    "flashrt/test_abi_echo_flashrt.py": "requires FlashRT headers/ELF native ABI on Linux",
    "runtime/test_go_v4_runtime_matrix.py": "Linux runtime cell/ELF/native matrix",
}


def test_desktop_profile_selects_button_coverage_without_gpu() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    for os_name in ("linux", "windows"):
        variant = runner.resolve_profiles(["desktop"], data, os_name, skip_gpu=True)[0]
        selected = runner.expand_patterns(
            list(variant.get("include", [])),
            data["modules"],
            [],
        )
        module_paths: list[str] = []
        for module in variant.get("modules", []):
            module_paths.extend(data["modules"][module])
        selected |= runner.expand_patterns(module_paths, data["modules"], [])
        assert (TESTS_DIR / "e2e" / "desktop" / "test_button_coverage.py").resolve() in {
            path.resolve() for path in selected
        }


def test_windows_contract_and_e2e_files_are_explicitly_classified() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    contract = {
        path.relative_to(TESTS_DIR / "contract").as_posix()
        for path in (TESTS_DIR / "contract").rglob("test_*.py")
    }
    windows_gate = runner.resolve_profiles(["gate"], data, "windows")[0]
    selected_contract = {
        path.relative_to(TESTS_DIR / "contract").as_posix()
        for path in runner.expand_patterns(
            list(windows_gate.get("include", [])), data["modules"], []
        )
        if "contract" in path.parts
    }
    assert not (contract - selected_contract - set(WINDOWS_LINUX_ONLY_CONTRACT))
    for name, reason in WINDOWS_LINUX_ONLY_CONTRACT.items():
        assert name in contract and reason.strip()

    e2e = {
        path.relative_to(TESTS_DIR / "e2e").as_posix()
        for path in (TESTS_DIR / "e2e").rglob("test_*.py")
    }
    windows_profiles = ("heavy", "gate", "desktop", "flashhub")
    selected_e2e = set()
    for profile_name in windows_profiles:
        variants = [
            runner.resolve_profiles([profile_name], data, "windows")[0],
        ]
        for variant in variants:
            for path in runner.expand_patterns(
                list(variant.get("include", [])), data["modules"], []
            ):
                rec = path.relative_to(TESTS_DIR).as_posix()
                if rec.startswith("e2e/"):
                    selected_e2e.add(rec.removeprefix("e2e/"))
            for module in variant.get("modules", []):
                for path in runner.expand_patterns(
                    data["modules"][module], data["modules"], []
                ):
                    rec = path.relative_to(TESTS_DIR).as_posix()
                    if rec.startswith("e2e/"):
                        selected_e2e.add(rec.removeprefix("e2e/"))
    assert not (e2e - selected_e2e - set(WINDOWS_LINUX_ONLY_E2E))
    for name, reason in WINDOWS_LINUX_ONLY_E2E.items():
        assert name in e2e and reason.strip()


def test_desktop_scripts_do_not_hardcode_host_runtime_distro() -> None:
    for path in (ROOT / "tests" / "e2e" / "desktop").glob("*.ps1"):
        text = path.read_text(encoding="utf-8")
        assert not re.search(r"wsl(?:\s+\.exe)?\s+-d\s+flashserver_ubuntu", text), path.name
    ui = (ROOT / "tests" / "e2e" / "desktop" / "verify_desktop_ui.ps1").read_text(
        encoding="utf-8"
    )
    assert "FLASHCLI_DESKTOP_WSL_DISTRO" in ui
    assert "FLASHCLI_DESKTOP_WSL_HOME" in ui


def test_sanitize_cloned_distro_fails_closed(monkeypatch) -> None:
    runner = _wsl_support()
    calls: list[list[str]] = []

    def fake_run(argv, env, **kwargs):
        calls.append([str(item) for item in argv])
        return runner.StepResult(1, "", "cleanup failed", 0.1)

    monkeypatch.setattr(runner, "run_process", fake_run)
    with pytest.raises(runner.ProfileError) as exc:
        runner._sanitize_cloned_distro("wsl.exe", "flashserver_test_ubuntu24")
    assert "failed to sanitize" in str(exc.value)
    script = calls[0][-1]
    assert "/root/.flashcli" in script
    assert calls[0][:2] == ["wsl.exe", "-d"]
    assert "-e" in calls[0]




def test_wsl_artifact_cache_checksum_validation(tmp_path, monkeypatch) -> None:
    runner = _wsl_support()
    artifact = tmp_path / "rootfs.tar.xz"
    artifact.write_bytes(b"content")
    sidecar = tmp_path / "rootfs.tar.xz.sha256"
    sidecar.write_text("0" * 64 + "  rootfs.tar.xz\n", encoding="utf-8")
    with pytest.raises(runner.ProfileError) as exc:
        runner._artifact_cache_valid(artifact, 0)
    assert "failed checksum validation" in str(exc.value)
    sidecar.write_text(runner._sha256_file(artifact) + "  rootfs.tar.xz\n", encoding="utf-8")
    assert runner._artifact_cache_valid(artifact, 0) is True


def test_wsl_distro_version_uses_exec_and_strips_stdout(monkeypatch) -> None:
    runner = _wsl_support()
    captured: list[list[str]] = []

    class Proc:
        returncode = 0
        stdout = "24.04\n"
        stderr = ""

    def fake_run(argv, **kwargs):
        captured.append([str(item) for item in argv])
        return Proc()

    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner.subprocess, "run", fake_run)
    assert runner._wsl_distro_version("flashserver_test_ubuntu24") == "24.04"
    assert captured
    assert "-e" in captured[0]
    assert captured[0][captured[0].index("-e") + 1] == "sh"
