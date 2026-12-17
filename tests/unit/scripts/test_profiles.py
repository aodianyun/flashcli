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
    variant = PROFILES["profiles"]["scheduler"]["platforms"]["linux"]
    assert "scheduler_gpu" not in variant.get("modules", [])
    assert "gpu_block" in variant
    assert "scheduler_gpu" in variant["gpu_block"]["modules"]
    assert any(
        cmd["name"] == "scheduler-matrix"
        and "--strict" in cmd["run"]
        for cmd in variant["gpu_block"]["commands"]
    )


def test_install_smoke_variants_build_and_smoke_real_packages() -> None:
    variants = PROFILES["profiles"]["install_smoke"]["platforms"]
    linux_steps = variants["linux"]["steps"]
    windows_steps = variants["windows"]["steps"]
    linux_by_name = {step["name"]: step for step in linux_steps}
    windows_by_name = {step["name"]: step for step in windows_steps}
    assert any(
        any("flashcli-windows-amd64.exe" in output for output in step["outputs"])
        for step in linux_steps
        if step["name"] == "go-assets"
    )
    assert any(
        any("flashcli-windows-amd64.exe" in output for output in step["outputs"])
        for step in windows_steps
        if step["name"] == "go-assets"
    )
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
        "windows-installer-ui"
    )
    assert "windows-installer-ui" in windows_by_name


def test_desktop_has_linux_and_windows_variants() -> None:
    desktop = PROFILES["profiles"]["desktop"]["platforms"]
    assert set(desktop) == {"linux", "windows"}
    assert "gpu_block" not in desktop["linux"]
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


def _test_runner():
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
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

    for name in ("scheduler", "gateway", "flashhub", "flashrt", "coverage"):
        with pytest.raises(runner.ProfileError) as exc:
            runner.resolve_profiles([name], data, "windows")
        assert "no windows variant" in str(exc.value)
        assert "--with-wsl" in str(exc.value), "missing Windows variants must explain explicit WSL coverage"

    for name in ("dev", "pr", "heavy", "runtime", "desktop", "gate", "install_smoke", "bench", "github"):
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


WINDOWS_LINUX_ONLY_GO_PACKAGES = {
    "server": "native Windows flashserver/scheduler support is deferred and fail-closed",
}

WINDOWS_LINUX_ONLY_INTEGRATION = {
    "apps/test_apps_server.py": "runs the Linux flashserver dev binary; apps Go service is covered on Windows",
    "cli/test_cli_runtime_cache.py": "native-exec POSIX fixture; Python runtime cache is covered by e2e/windows",
    "serve/test_serve_bundles.py": "real ServeEngine matrix uses the Linux Python 3.12 runtime cell",
    "server/test_catalog.py": "runs the Linux flashserver dev binary",
    "server/test_server.py": "runs the Linux flashserver dev binary",
    "server/test_server_flows.py": "runs the Linux flashserver dev binary",
}


def test_windows_integration_matrix_classifies_every_file() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    integration = {
        path.relative_to(TESTS_DIR / "integration").as_posix()
        for path in (TESTS_DIR / "integration").rglob("test_*.py")
    }
    variant = runner.resolve_profiles(["pr"], data, "windows")[0]
    selected = {
        path.relative_to(TESTS_DIR / "integration").as_posix()
        for path in runner.expand_patterns(
            list(variant.get("include", [])), data["modules"], []
        )
        if "integration" in path.parts
    }
    unclassified = integration - selected - set(WINDOWS_LINUX_ONLY_INTEGRATION)
    assert not unclassified, (
        "integration tests need a Windows profile or explicit Linux-only classification: "
        + ", ".join(sorted(unclassified))
    )
    for name, reason in WINDOWS_LINUX_ONLY_INTEGRATION.items():
        assert name in integration and reason.strip()
    assert "sync/test_sync_offline.py" in selected
    assert "cli/test_cli.py" in selected


def test_windows_go_package_matrix_covers_every_internal_package() -> None:
    runner = _test_runner()
    data = json.loads((TESTS_DIR / "profiles.json").read_text(encoding="utf-8"))
    internal = {
        path.name for path in (ROOT / "go" / "internal").iterdir() if path.is_dir()
    }
    dev = runner.resolve_profiles(["dev"], data, "windows")[0]
    listed = {
        item.removeprefix("./internal/").removesuffix("/...")
        for item in dev.get("go_packages", [])
        if item.startswith("./internal/") and item.endswith("/...")
    }
    unclassified = internal - listed - set(WINDOWS_LINUX_ONLY_GO_PACKAGES)
    assert not unclassified, (
        "go/internal packages must be in the Windows profile or explicitly marked Linux-only: "
        + ", ".join(sorted(unclassified))
    )
    for name, reason in WINDOWS_LINUX_ONLY_GO_PACKAGES.items():
        assert name in internal and reason.strip()
    for profile_name in ("pr", "heavy", "gate"):
        variant = runner.resolve_profiles([profile_name], data, "windows")[0]
        packages = {
            item.removeprefix("./internal/").removesuffix("/...")
            for item in variant.get("go_packages", [])
            if item.startswith("./internal/") and item.endswith("/...")
        }
        assert listed <= packages, (
            f"{profile_name}.windows must include all shared Windows Go packages"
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


def test_package_wsl_requires_ubuntu_22_04(monkeypatch) -> None:
    runner = _test_runner()
    for key in (
        "FLASHCLI_LINUX_PACKAGE_WSL_DISTRO",
        "FLASHCLI_WSL_DISTRO",
        "FLASHCLI_ALLOW_HOST_WSL",
    ):
        monkeypatch.delenv(key, raising=False)
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["Ubuntu-22.04"])
    monkeypatch.setattr(runner, "_wsl_distro_version", lambda distro: "22.04")
    assert runner.ensure_package_wsl() == "Ubuntu-22.04"

    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["flashserver_test_ubuntu24"])
    monkeypatch.setattr(runner, "_wsl_distro_version", lambda distro: "24.04")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_package_wsl()
    assert "Ubuntu 22.04" in str(exc.value)

    monkeypatch.setattr(runner, "_wsl_distro_names", lambda exe: ["Ubuntu-24.04"])
    monkeypatch.setenv("FLASHCLI_LINUX_PACKAGE_WSL_DISTRO", "Ubuntu-24.04")
    with pytest.raises(runner.ProfileError) as exc:
        runner.ensure_package_wsl()
    assert "VERSION_ID=24.04" in str(exc.value)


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
