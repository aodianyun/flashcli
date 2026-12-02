"""Meta-tests for the profile-driven test standard.

These tests keep the test suite itself from drifting: every module glob must
resolve, no required suite may hide a skip, Go live tests use build tags, and
new test files stay inside a known tier.
"""

from __future__ import annotations

import glob
import json
import re
from pathlib import Path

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


def test_profiles_are_resolvable() -> None:
    profiles = PROFILES["profiles"]
    for name, profile in profiles.items():
        base = profile.get("extends")
        if base:
            assert base in profiles, f"profile {name!r} extends unknown {base!r}"
        assert (
            profile.get("include")
            or profile.get("modules")
            or profile.get("commands")
            or profile.get("go")
            or base
        ), f"profile {name!r} selects nothing"
        for module in profile.get("modules", []):
            assert module in PROFILES["modules"], f"profile {name!r} uses unknown module {module!r}"
        for block in profile.get("optional", []):
            assert block.get("requires"), f"profile {name!r} optional block has no requires"
            for module in block.get("modules", []):
                assert module in PROFILES["modules"], (
                    f"profile {name!r} optional block uses unknown module {module!r}"
                )


def test_release_runs_gpu_matrix_and_desktop_runs_multi_model() -> None:
    profiles = PROFILES["profiles"]
    release = profiles["release"]
    gpu_blocks = [
        block for block in release.get("optional", []) if "gpu" in block.get("requires", [])
    ]
    assert gpu_blocks, "release must auto-run the GPU scheduler matrix when a GPU is visible"
    scheduler_cmds = [cmd for block in gpu_blocks for cmd in block.get("commands", [])]
    assert any("scheduler_public.py" in " ".join(cmd) for cmd in scheduler_cmds)
    assert any("--strict" in cmd for cmd in scheduler_cmds), "GPU matrix must fail, not skip"

    release_gpu = profiles["release-gpu"]
    assert release_gpu.get("extends") == "release"
    assert "gpu" in release_gpu.get("requires", [])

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


def test_every_profile_declares_a_time_budget() -> None:
    for name, profile in PROFILES["profiles"].items():
        budget = profile.get("budget_s")
        assert isinstance(budget, int), f"profile {name!r} has no integer budget_s"
        assert 0 < budget <= 3600, f"profile {name!r} budget_s={budget} is not meaningful"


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
