"""Resumable release steps, fingerprints, and bounded command execution.

These are unit tests for the runner itself: they use the real process runner and
a temporary profile, but no network, daemon, or GPU.
"""

from __future__ import annotations

import importlib.util
import json
import os
import shutil
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

from support.paths import ROOT


@pytest.fixture(autouse=True)
def _isolate_release_child_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    for key in ("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "FLASHCLI_RELEASE_INNER"):
        monkeypatch.delenv(key, raising=False)


def _runner(*, require_environment: bool = False):
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner_steps", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    # dataclasses resolves string annotations through sys.modules.
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    if not require_environment:
        module._require_environment_evidence = lambda args, data: None
    return module


def _identity(*, clean: bool = True, dirty: str = "clean-test"):
    tree = "a" * 40
    digest = "" if clean else dirty
    fingerprint = f"tree:{tree}" if clean else f"tree:{tree}:dirty:{digest}"
    return SimpleNamespace(
        commit="test-commit",
        git_tree=tree,
        clean=clean,
        dirty_digest=digest,
        fingerprint=fingerprint,
    )


def _step(runner, name: str, argv: list[str], outputs: list[str] | None = None):
    return runner.Step(name=name, argv=argv, outputs=outputs or [])


def test_requested_platforms_record_invocation_scope(monkeypatch) -> None:
    runner = _runner()
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    assert runner._requested_platforms(SimpleNamespace(profiles=["dev"])) == ["windows"]
    assert runner._requested_platforms(
        SimpleNamespace(profiles=["dev"], with_wsl=True)
    ) == ["windows", "linux"]
    assert runner._requested_platforms(
        SimpleNamespace(profiles=["release"], platform="all")
    ) == ["linux", "windows"]
    assert runner._requested_platforms(
        SimpleNamespace(profiles=["release"], platform="linux")
    ) == ["linux"]
    assert runner._requested_platforms(
        SimpleNamespace(profiles=["release"], platform="windows")
    ) == ["windows"]
    assert runner._requested_platforms(
        SimpleNamespace(profiles=["dev"], requested_platforms="linux,windows")
    ) == ["linux", "windows"]


def test_invoke_profile_forwards_requested_platforms(monkeypatch) -> None:
    runner = _runner()
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.delenv("FLASHCLI_TEST_REQUESTED_PLATFORMS", raising=False)
    captured: dict = {}
    monkeypatch.setattr(
        runner.subprocess,
        "run",
        lambda cmd, cwd, env: captured.update(cmd=cmd, env=env)
        or SimpleNamespace(returncode=0),
    )
    args = SimpleNamespace(
        profiles=["release"],
        platform="all",
        module=[],
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        list=False,
        list_steps=False,
        fresh=False,
        last_failed=False,
    )
    assert runner._invoke_profile("gate", args) == 0
    cmd = captured["cmd"]
    assert cmd[cmd.index("--requested-platforms") + 1] == "linux,windows"
    assert "FLASHCLI_TEST_REQUESTED_PLATFORMS" not in captured["env"]


def test_resume_invalidates_when_declared_output_content_changes(tmp_path: Path) -> None:
    runner = _runner()
    output = tmp_path / "artifact.bin"
    output.write_bytes(b"tested")
    step = _step(runner, "artifact", ["tool"], [str(output)])
    record = {
        "ok": True,
        "fingerprint": "same-source",
        "outputs": step.outputs,
        "output_hashes": runner._output_hashes(step),
    }
    assert runner.can_resume(record, "same-source", step)
    output.write_bytes(b"overwritten-after-test")
    assert not runner.can_resume(record, "same-source", step)


def _both_variants(block: dict) -> dict:
    return {"platforms": {"linux": block, "windows": block}}


def test_step_state_roundtrip_and_corruption(tmp_path: Path) -> None:
    runner = _runner()
    path = tmp_path / "state.json"
    state = runner.StepState(path, enabled=True)
    state.load()
    state.remember("a", {"ok": True, "fingerprint": "f", "outputs": []})
    assert json.loads(path.read_text(encoding="utf-8"))["steps"]["a"]["ok"] is True

    reloaded = runner.StepState(path, enabled=True)
    reloaded.load()
    assert reloaded.record("a")["fingerprint"] == "f"

    path.write_text("{not json", encoding="utf-8")
    broken = runner.StepState(path, enabled=True)
    broken.load()
    assert broken.record("a") is None


def test_can_resume_requires_matching_fingerprint_and_outputs(tmp_path: Path) -> None:
    runner = _runner()
    step = _step(runner, "pkg", ["tool"], ["dist/pkg.json"])
    record = {"ok": True, "fingerprint": "abc", "outputs": step.outputs}
    assert not runner.can_resume(record, "abc", step, tmp_path)
    (tmp_path / "dist").mkdir()
    (tmp_path / "dist" / "pkg.json").write_text("x", encoding="utf-8")
    record["output_hashes"] = runner._output_hashes(step, tmp_path)
    assert runner.can_resume(record, "abc", step, tmp_path)
    assert not runner.can_resume(record, "other", step, tmp_path)
    assert not runner.can_resume({**record, "ok": False}, "abc", step, tmp_path)


def test_fingerprint_changes_with_tree_command_outputs_and_env(tmp_path: Path) -> None:
    runner = _runner()
    step = _step(runner, "pkg", ["tool", "--flag"], ["dist/pkg.json"])
    env = {"FLASHCLI_ACCEPTANCE_HOME": "/tmp/a", "FLASHCLI_TEST_PROFILE": "release"}
    base = runner.step_fingerprint(step, "tree", env)

    assert base == runner.step_fingerprint(step, "tree", env)
    assert base != runner.step_fingerprint(step, "other-tree", env)
    assert base != runner.step_fingerprint(
        _step(runner, "pkg", ["tool", "--other"], ["dist/pkg.json"]), "tree", env
    )
    assert base != runner.step_fingerprint(
        _step(runner, "pkg", ["tool", "--flag"], ["dist/other.json"]), "tree", env
    )
    assert base != runner.step_fingerprint(
        step, "tree", {**env, "FLASHCLI_ACCEPTANCE_HOME": "/tmp/b"}
    )
    # Runner-private test knobs must not invalidate a step.
    assert base == runner.step_fingerprint(
        step, "tree", {**env, "FLASHCLI_TEST_TARGET": "linux"}
    )


def test_resolve_windows_bash_prefers_git_install_over_wsl_stub(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    git = tmp_path / "Git"
    (git / "cmd").mkdir(parents=True)
    (git / "bin").mkdir()
    (git / "cmd" / "git.exe").write_text("", encoding="utf-8")
    (git / "bin" / "bash.exe").write_text("", encoding="utf-8")
    monkeypatch.setattr(
        shutil,
        "which",
        lambda name, path=None: str(git / "cmd" / "git.exe") if name == "git" else None,
    )
    resolved = runner._resolve_windows_bash({"PATH": "x"})
    assert Path(resolved) == (git / "bin" / "bash.exe")
    assert runner._resolve_windows_bash(
        {"FLASHCLI_BASH": "C:/custom/bash.exe", "PATH": "x"}
    ) == "C:/custom/bash.exe"

    # ProgramFiles fallback when git.exe is not on PATH.
    pf = tmp_path / "pf"
    (pf / "Git" / "bin").mkdir(parents=True)
    (pf / "Git" / "bin" / "bash.exe").write_text("", encoding="utf-8")
    monkeypatch.setattr(shutil, "which", lambda name, path=None: None)
    assert Path(runner._resolve_windows_bash({"ProgramFiles": str(pf)})) == (
        pf / "Git" / "bin" / "bash.exe"
    )
    assert runner._resolve_exec_argv(["bash", "x.sh"], {"PATH": ""}, is_windows=False) == [
        "bash",
        "x.sh",
    ]


def test_run_process_enforces_timeout_and_reports_it() -> None:
    runner = _runner()
    result = runner.run_process(
        [sys.executable, "-c", "import time; time.sleep(30)"],
        dict(os.environ),
        timeout=0.6,
        heartbeat_s=0.2,
    )
    assert result.timed_out
    assert result.returncode == 124
    assert result.duration_s < 15


def test_run_process_kills_a_stalled_step_without_output(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    runner = _runner()
    monkeypatch.setenv("FLASHCLI_TEST_STALL_S", "0.6")
    result = runner.run_process(
        [sys.executable, "-c", "import time; time.sleep(30)"],
        dict(os.environ),
        timeout=30,
        heartbeat_s=0.2,
    )
    assert result.stalled
    assert not result.timed_out
    assert result.returncode == 124
    assert result.duration_s < 15








def test_release_steps_resume_after_a_late_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    monkeypatch.setattr(runner, "source_identity", lambda root: _identity())
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    state_dir = dist / "test-state"
    profiles_path = tmp_path / "profiles.json"
    marker = tmp_path / "marker.txt"
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", state_dir)
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)

    write = (
        "from pathlib import Path; "
        f"Path({str(marker)!r}).open('a', encoding='utf-8').write('step\\n')"
    )

    def profiles(fail: bool) -> None:
        second = ["{python}", "-c", "raise SystemExit(3)"] if fail else [
            "{python}",
            "-c",
            "pass",
        ]
        profiles_path.write_text(
            json.dumps(
                {
                    "modules": {},
                    "profiles": {
                        "resume_probe": _both_variants(
                            {
                                "budget_s": 60,
                                "commands": [
                                    ["{python}", "-c", write],
                                    second,
                                ],
                            }
                        )
                    },
                }
            ),
            encoding="utf-8",
        )

    profiles(fail=True)
    monkeypatch.setattr(sys, "argv", ["test.py", "resume_probe"])
    assert runner.main() == 3
    assert marker.read_text(encoding="utf-8").count("step") == 1
    state_path = state_dir / f"resume_probe-{runner.host_os()}.json"
    records = json.loads(state_path.read_text(encoding="utf-8"))
    assert len(records["steps"]) == 1, "a failed step must not be recorded as reusable"

    monkeypatch.setenv("FLASHCLI_TEST_REQUESTED_PLATFORMS", "windows,linux")
    profiles(fail=False)
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 1, (
        "the first successful step must be skipped on the second run"
    )
    report = json.loads((reports / "resume_probe.json").read_text(encoding="utf-8"))
    assert report["steps_resumed"] == 1
    assert report["requested_platforms"] == [runner.host_os()]
    assert [item["status"] for item in report["steps"]] == ["resumed", "passed"]

    monkeypatch.setattr(sys, "argv", ["test.py", "resume_probe", "--fresh"])
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 2, "--fresh must execute every step"


def _gpu_probe_profiles(tmp_path: Path, marker: Path, gpu_marker: Path) -> dict:
    base_cmd = [
        "{python}",
        "-c",
        f"from pathlib import Path; Path({str(marker)!r}).write_text('base')",
    ]
    gpu_cmd = [
        "{python}",
        "-c",
        f"from pathlib import Path; Path({str(gpu_marker)!r}).write_text('gpu')",
    ]
    return {
        "modules": {},
        "profiles": {
            "gpu_probe": _both_variants(
                {
                    "budget_s": 60,
                    "requires": ["python", "gpu"],
                    "commands": [
                        {"name": "base", "run": base_cmd, "timeout_s": 60, "expected_s": 10}
                    ],
                    "gpu_block": {
                        "requires": ["gpu"],
                        "description": "test GPU block",
                        "hint": "no GPU; pass --skip-gpu to waive",
                        "commands": [
                            {"name": "gpu", "run": gpu_cmd, "timeout_s": 60, "expected_s": 10}
                        ],
                    },
                }
            )
        },
    }




def test_with_wsl_runs_native_then_explicit_wsl_linux(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    args = SimpleNamespace(
        profiles=["dev"],
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=False,
    )
    calls: list[str] = []
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(
        runner, "_invoke_profile", lambda name, a, extra_env=None: calls.append("native:" + name) or 0
    )
    monkeypatch.setattr(
        runner, "require_prepared_wsl", lambda kind: f"flashserver_test_run_{kind}"
    )
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda a, names, check_only=False: calls.append("wsl:" + ",".join(names)) or 0,
    )
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)
    assert runner._run_with_wsl(args, data) == 0
    assert calls == ["native:dev", "wsl:dev"]


def test_with_wsl_failure_propagation_and_missing_native_variant(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    args = SimpleNamespace(
        profiles=["dev"],
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=False,
    )
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(
        runner, "require_prepared_wsl", lambda kind: f"flashserver_test_run_{kind}"
    )
    calls: list[str] = []
    monkeypatch.setattr(runner, "_invoke_profile", lambda name, a, extra_env=None: calls.append("native") or 7)
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda *a, **k: calls.append("wsl") or 0,
    )
    assert runner._run_with_wsl(args, data) == 7
    assert calls == ["native"], "a failed native variant must stop before WSL"

    args.profiles = ["flashrt"]
    calls.clear()
    monkeypatch.setattr(runner, "_invoke_profile", lambda name, a, extra_env=None: calls.append("native") or 0)
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda a, names, check_only=False: calls.append("wsl:" + ",".join(names)) or 0,
    )
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)
    assert runner._run_with_wsl(args, data) == 0
    assert calls == ["wsl:flashrt"], (
        "a profile without a Windows variant must run only the explicit WSL Linux variant"
    )

    args.profiles = ["dev"]
    calls.clear()
    monkeypatch.setattr(runner, "_invoke_profile", lambda name, a, extra_env=None: calls.append("native") or 0)
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda *a, **k: calls.append("wsl") or 5,
    )
    assert runner._run_with_wsl(args, data) == 5
    assert calls == ["native", "wsl"], "WSL failure must propagate after native success"


def test_release_windows_all_platforms_orders_components_and_distros(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    calls: list[str] = []
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(runner, "require_release_commit_on_dev", lambda: None)
    monkeypatch.setattr(
        runner,
        "_invoke_profile",
        lambda name, a, extra_env=None: calls.append(f"native:{name}") or 0,
    )
    monkeypatch.setattr(
        runner, "require_prepared_wsl", lambda kind: f"flashserver_test_run_{kind}"
    )
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda a, names, check_only=False: calls.append(
            f"wsl:{os.environ.get('FLASHCLI_WSL_DISTRO')}:{','.join(names)}"
        )
        or 0,
    )
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)
    args = SimpleNamespace(
        platform="all",
        with_wsl=False,
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=False,
    )
    assert runner._run_release(args, data) == 0
    assert calls == [
        "wsl:flashserver_test_run_gate:gate",
        "wsl:flashserver_test_run_package:install_smoke",
        "native:gate",
        "native:install_smoke",
    ]


def test_release_windows_explicit_platform_selection(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    calls: list[str] = []
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(runner, "require_release_commit_on_dev", lambda: None)
    monkeypatch.setattr(
        runner,
        "_invoke_profile",
        lambda name, a, extra_env=None: calls.append("native:" + name) or 0,
    )
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda a, names, check_only=False: calls.append("wsl:" + names[0]) or 0,
    )
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)
    args = SimpleNamespace(
        platform="windows",
        with_wsl=False,
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=False,
    )
    assert runner._run_release(args, data) == 0
    assert calls == ["native:gate", "native:install_smoke"]

    calls.clear()
    args.platform = "linux"
    monkeypatch.setattr(
        runner, "require_prepared_wsl", lambda kind: f"flashserver_test_run_{kind}"
    )
    assert runner._run_release(args, data) == 0
    assert calls == ["wsl:gate", "wsl:install_smoke"]


def _write_release_evidence(
    dist: Path,
    *,
    commit: str = "old-commit",
    environment_digest: str = "e" * 64,
    tree: str = "a" * 40,
) -> None:
    reports = dist / "test-reports"
    reports.mkdir(parents=True, exist_ok=True)
    environment = {
        "digest": environment_digest,
        "role": "windows-amd64",
        "components": {"go": "go version test"},
    }
    platform_record = {
        "ok": True,
        "strict": True,
        "skipped": 0,
        "gpu_waived": False,
        "tree": f"tree:{tree}",
        "git_tree": tree,
        "clean": True,
        "cleanup": {"status": "not-required"},
        "elevation": {"mode": "no_admin", "uac_count": 0},
        "environment": environment,
        "waivers": {},
    }
    marker = {
        "commit": commit,
        "tree": f"tree:{tree}",
        "git_tree": tree,
        "clean": True,
        "modules": [],
        "heavy": True,
        "network": True,
        "strict": True,
        "skipped": 0,
        "environment": environment,
        "platforms": {"linux": platform_record, "windows": platform_record},
    }
    (dist / "e2e-pass.json").write_text(
        json.dumps(marker, indent=2) + "\n", encoding="utf-8"
    )
    for platform in ("linux", "windows"):
        for component in ("gate", "install_smoke"):
            report = {
                "ok": True,
                "profile": [component],
                "commit": commit,
                "git_tree": tree,
                "clean": True,
                "environment": environment,
                "waivers": {},
                "cleanup": {"status": "not-required"},
            }
            (reports / f"{component}-{platform}.json").write_text(
                json.dumps(report, indent=2) + "\n", encoding="utf-8"
            )


def _release_args(*, fresh: bool = False, platform: str = "all") -> SimpleNamespace:
    return SimpleNamespace(
        platform=platform,
        with_wsl=False,
        module=[],
        list=False,
        list_steps=False,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=fresh,
    )


def test_release_reuses_complete_same_tree_evidence_across_rebase(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    _write_release_evidence(dist)
    monkeypatch.setattr(runner, "DIST", dist)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(runner, "require_release_commit_on_dev", lambda: None)
    monkeypatch.setenv("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "e" * 64)
    monkeypatch.setenv("FLASHCLI_RELEASE_INNER", "1")
    monkeypatch.delenv("FLASHCLI_TEST_PROFILE", raising=False)
    identity = _identity(clean=True)
    identity.commit = "final-commit"
    monkeypatch.setattr(runner, "source_identity", lambda root: identity)
    calls: list[str] = []
    monkeypatch.setattr(
        runner,
        "_invoke_profile",
        lambda name, args, extra_env=None: calls.append(f"native:{name}") or 0,
    )
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda args, names, check_only=False: calls.append(f"wsl:{','.join(names)}") or 0,
    )

    assert runner._run_release(_release_args(), data) == 0
    assert calls == [], "same tree/environment evidence must skip component execution"
    marker = json.loads((dist / "e2e-pass.json").read_text(encoding="utf-8"))
    assert marker["commit"] == "final-commit"
    assert marker["git_tree"] == "a" * 40
    assert marker["tree"] == f"tree:{'a' * 40}"
    for platform in ("linux", "windows"):
        for component in ("gate", "install_smoke"):
            report = json.loads(
                (reports / f"{component}-{platform}.json").read_text(encoding="utf-8")
            )
            assert report["commit"] == "final-commit"
    assert json.loads((reports / "release.json").read_text(encoding="utf-8"))["ok"] is True


def test_release_fresh_or_incomplete_evidence_runs_components(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    _write_release_evidence(dist)
    monkeypatch.setattr(runner, "DIST", dist)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(runner, "require_release_commit_on_dev", lambda: None)
    monkeypatch.setenv("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "e" * 64)
    monkeypatch.setenv("FLASHCLI_RELEASE_INNER", "1")
    monkeypatch.delenv("FLASHCLI_TEST_PROFILE", raising=False)
    identity = _identity(clean=True)
    identity.commit = "final-commit"
    monkeypatch.setattr(runner, "source_identity", lambda root: identity)
    calls: list[str] = []
    monkeypatch.setattr(
        runner,
        "_invoke_profile",
        lambda name, args, extra_env=None: calls.append(f"native:{name}") or 0,
    )
    monkeypatch.setattr(
        runner,
        "run_profiles_in_wsl",
        lambda args, names, check_only=False: calls.append(f"wsl:{','.join(names)}") or 0,
    )
    monkeypatch.setattr(runner, "_combine_variant_reports", lambda *a, **k: None)

    expected = ["wsl:gate", "wsl:install_smoke", "native:gate", "native:install_smoke"]
    assert runner._run_release(_release_args(fresh=True), data) == 0
    assert calls == expected

    calls.clear()
    (reports / "install_smoke-linux.json").unlink()
    assert runner._run_release(_release_args(), data) == 0
    assert calls == ["wsl:install_smoke"], (
        "complete gate evidence and Windows install-smoke evidence must still be skipped"
    )

    calls.clear()
    _write_release_evidence(dist)
    (reports / "gate-windows.json").unlink()
    assert runner._run_release(_release_args(), data) == 0
    assert calls == ["native:gate"], (
        "complete Linux gate and both install-smoke records must still be skipped"
    )

    calls.clear()
    _write_release_evidence(dist)
    monkeypatch.setenv("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "f" * 64)
    assert runner._run_release(_release_args(), data) == 0
    assert calls == expected, "a different toolchain/environment must not reuse evidence"

    calls.clear()
    _write_release_evidence(dist)
    monkeypatch.setenv("FLASHCLI_RELEASE_ENVIRONMENT_DIGEST", "e" * 64)
    monkeypatch.setenv("FLASHCLI_TEST_PROFILE", "gate")
    assert runner._run_release(_release_args(), data) == 0
    assert calls == expected, "a component test-profile process must not reuse release evidence"

    calls.clear()
    monkeypatch.delenv("FLASHCLI_TEST_PROFILE", raising=False)
    monkeypatch.delenv("FLASHCLI_RELEASE_INNER", raising=False)
    assert runner._run_release(_release_args(), data) == 0
    assert calls == expected, "reuse requires the formal release orchestrator context"


def test_gate_marker_merges_platforms_and_records_resume(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    profiles_path = tmp_path / "profiles.json"
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    state_dir = dist / "test-state"
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "gate": {
                        "description": "marker test",
                        "platforms": {
                            "linux": {
                                "budget_s": 60,
                                "requires": ["linux"],
                                "commands": [
                                    {
                                        "name": "noop-linux",
                                        "run": ["{python}", "-c", "pass  # linux"],
                                        "timeout_s": 60,
                                        "expected_s": 10,
                                    }
                                ],
                            },
                            "windows": {
                                "budget_s": 60,
                                "requires": ["windows"],
                                "commands": [
                                    {
                                        "name": "noop-windows",
                                        "run": ["{python}", "-c", "pass  # windows"],
                                        "timeout_s": 60,
                                        "expected_s": 10,
                                    }
                                ],
                            },
                        },
                    }
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "DIST", dist)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", state_dir)
    monkeypatch.setattr(sys, "argv", ["test.py", "gate"])
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    git_status = {"text": ""}
    monkeypatch.setattr(
        runner,
        "source_identity",
        lambda root: _identity(
            clean=not bool(git_status["text"]),
            dirty="dirty-tree",
        ),
    )
    assert runner.main() == 0
    marker = json.loads((dist / "e2e-pass.json").read_text(encoding="utf-8"))
    assert set(marker["platforms"]) == {"windows"}
    assert marker["platforms"]["windows"]["steps_resumed"] == 0
    assert marker["platforms"]["windows"]["clean"] is True
    assert marker["platforms"]["windows"]["tree"] == marker["tree"]
    assert marker["git_tree"] == "a" * 40
    assert marker["platforms"]["windows"]["git_tree"] == marker["git_tree"]
    assert runner.main() == 0
    marker = json.loads((dist / "e2e-pass.json").read_text(encoding="utf-8"))
    assert marker["platforms"]["windows"]["steps_resumed"] == 1

    monkeypatch.setattr(runner, "host_os", lambda: "linux")
    assert runner.main() == 0
    marker = json.loads((dist / "e2e-pass.json").read_text(encoding="utf-8"))
    assert set(marker["platforms"]) == {"windows", "linux"}

    # A dirty-tree run must not reuse clean platform records from another tree.
    git_status["text"] = " M dirty.txt\n"
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    assert runner.main() == 0
    marker = json.loads((dist / "e2e-pass.json").read_text(encoding="utf-8"))
    assert marker["clean"] is False
    assert set(marker["platforms"]) == {"windows"}
    assert marker["platforms"]["windows"]["clean"] is False




def test_release_list_steps_does_not_create_wsl(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    calls: list[str] = []
    monkeypatch.setattr(runner, "_invoke_profile", lambda name, a, extra_env=None: calls.append("local:" + name) or 0)
    monkeypatch.setattr(runner, "ensure_test_wsl", lambda: (_ for _ in ()).throw(AssertionError("must not create WSL")))
    monkeypatch.setattr(runner, "ensure_package_wsl", lambda: (_ for _ in ()).throw(AssertionError("must not create WSL")))
    args = SimpleNamespace(
        platform="all",
        with_wsl=False,
        module=[],
        list=False,
        list_steps=True,
        check_env=False,
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        fresh=False,
    )
    assert runner._run_release(args, data) == 0
    assert calls == ["local:gate", "local:install_smoke"]


def test_skip_gpu_with_no_non_gpu_tests_fails(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    profiles_path = tmp_path / "profiles.json"
    reports = tmp_path / "reports"
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "gpu_only": _both_variants(
                        {
                            "budget_s": 60,
                            "gpu_block": {
                                "requires": ["gpu"],
                                "description": "only gpu work",
                                "hint": "pass --skip-gpu to waive",
                                "commands": [
                                    {
                                        "name": "only-gpu",
                                        "run": ["{python}", "-c", "pass"],
                                        "timeout_s": 60,
                                        "expected_s": 10,
                                    }
                                ],
                            },
                        }
                    )
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(sys, "argv", ["test.py", "gpu_only", "--skip-gpu"])
    with pytest.raises(runner.ProfileError) as exc:
        runner.main()
    assert "no non-GPU tests" in str(exc.value)


def test_with_wsl_is_rejected_on_linux(monkeypatch) -> None:
    runner = _runner()
    data = json.loads((runner.TESTS / "profiles.json").read_text(encoding="utf-8"))
    args = SimpleNamespace(profiles=["dev"])
    monkeypatch.setattr(runner, "host_os", lambda: "linux")
    with pytest.raises(runner.ProfileError) as exc:
        runner._run_with_wsl(args, data)
    assert "only valid on Windows" in str(exc.value)


def test_resumable_state_is_per_platform_and_fresh_clears_variant(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    monkeypatch.setattr(runner, "source_identity", lambda root: _identity())
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    state_dir = dist / "test-state"
    profiles_path = tmp_path / "profiles.json"
    marker = tmp_path / "marker.txt"
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", state_dir)
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    write = (
        "from pathlib import Path; "
        f"Path({str(marker)!r}).open('a', encoding='utf-8').write('step\\n')"
    )
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "probe": _both_variants(
                        {
                            "budget_s": 60,
                            "commands": [["{python}", "-c", write]],
                        }
                    )
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(sys, "argv", ["test.py", "probe"])
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 1
    assert (state_dir / "probe-windows.json").is_file()

    monkeypatch.setattr(runner, "host_os", lambda: "linux")
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 2, (
        "another platform variant must not reuse the Windows state"
    )
    assert (state_dir / "probe-linux.json").is_file()
    linux_report = json.loads((reports / "probe-linux.json").read_text(encoding="utf-8"))
    assert linux_report["steps_resumed"] == 0

    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 2
    resumed = json.loads((reports / "probe-windows.json").read_text(encoding="utf-8"))
    assert resumed["steps_resumed"] == 1

    monkeypatch.setattr(sys, "argv", ["test.py", "probe", "--fresh"])
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 3
    fresh = json.loads((reports / "probe-windows.json").read_text(encoding="utf-8"))
    assert fresh["steps_resumed"] == 0


def test_fresh_run_clears_old_later_step_records(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    runner = _runner()
    dist = tmp_path / "dist"
    reports = dist / "test-reports"
    state_dir = dist / "test-state"
    profiles_path = tmp_path / "profiles.json"
    marker = tmp_path / "marker.txt"
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", state_dir)
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    write = (
        "from pathlib import Path; "
        f"Path({str(marker)!r}).open('a', encoding='utf-8').write('x')"
    )
    fail_second = ["{python}", "-c", "import sys; sys.exit(3)"]
    pass_second = ["{python}", "-c", "pass"]
    pass_third = ["{python}", "-c", "pass  # c"]
    profile = {
        "budget_s": 60,
        "commands": [
            {"name": "a", "run": ["{python}", "-c", write], "timeout_s": 60, "expected_s": 10},
            {"name": "b", "run": pass_second, "timeout_s": 60, "expected_s": 10},
            {"name": "c", "run": pass_third, "timeout_s": 60, "expected_s": 10},
        ],
    }
    profiles_path.write_text(
        json.dumps({"modules": {}, "profiles": {"fresh_probe": _both_variants(profile)}}),
        encoding="utf-8",
    )
    monkeypatch.setattr(sys, "argv", ["test.py", "fresh_probe"])
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("x") == 1
    records = json.loads((state_dir / "fresh_probe-windows.json").read_text(encoding="utf-8"))
    assert len(records["steps"]) == 3

    profile["commands"][1]["run"] = fail_second
    profiles_path.write_text(
        json.dumps({"modules": {}, "profiles": {"fresh_probe": _both_variants(profile)}}),
        encoding="utf-8",
    )
    monkeypatch.setattr(sys, "argv", ["test.py", "fresh_probe", "--fresh"])
    assert runner.main() == 3
    assert marker.read_text(encoding="utf-8").count("x") == 2
    records = json.loads((state_dir / "fresh_probe-windows.json").read_text(encoding="utf-8"))
    assert len(records["steps"]) == 1, "fresh must clear old later-step records before rerunning"


def test_removed_resume_flag_is_rejected(monkeypatch, capsys) -> None:
    runner = _runner()
    monkeypatch.setattr(sys, "argv", ["test.py", "pr", "--resume"])
    with pytest.raises(SystemExit) as exc:
        runner.main()
    assert exc.value.code == 2
    assert "unrecognized arguments: --resume" in capsys.readouterr().err


def test_go_tests_use_native_cache_unless_fresh_is_requested(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    profiles_path = tmp_path / "profiles.json"
    reports = tmp_path / "reports"
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "go_probe": _both_variants(
                        {"budget_s": 60, "requires": ["go"], "go": True}
                    )
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "DIST", tmp_path)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", tmp_path / "state")
    monkeypatch.setattr(runner, "source_identity", lambda root: _identity())
    commands: list[list[str]] = []

    def fake_run(argv, env, **kwargs):
        commands.append(list(argv))
        output = '{"Action":"pass","Package":"example","Elapsed":0.1}\n'
        return runner.StepResult(0, output, "", 0.1)

    monkeypatch.setattr(runner, "run_process", fake_run)
    monkeypatch.setattr(sys, "argv", ["test.py", "go_probe"])
    assert runner.main() == 0
    assert commands == [["go", "test", "-json", "./..."]]

    commands.clear()
    monkeypatch.setattr(sys, "argv", ["test.py", "go_probe", "--fresh"])
    assert runner.main() == 0
    assert commands == [["go", "test", "-json", "-count=1", "./..."]]


def test_missing_output_forces_a_rerun(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    dist = tmp_path / "dist"
    profiles_path = tmp_path / "profiles.json"
    artifact = dist / "artifact.txt"
    monkeypatch.setattr(runner, "REPORTS", dist / "test-reports")
    monkeypatch.setattr(runner, "TIMINGS", dist / "test-reports" / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", dist / "test-state")
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    write = (
        f"from pathlib import Path; Path({str(artifact)!r}).write_text('x', encoding='utf-8')"
    )
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "output_probe": _both_variants(
                        {
                            "budget_s": 60,
                            "steps": [
                                {
                                    "name": "artifact",
                                    "run": ["{python}", "-c", write],
                                    "outputs": [str(artifact)],
                                    "timeout_s": 60,
                                    "expected_s": 10,
                                }
                            ],
                        }
                    )
                },
            }
        ),
        encoding="utf-8",
    )
    artifact.parent.mkdir(parents=True, exist_ok=True)
    monkeypatch.setattr(sys, "argv", ["test.py", "output_probe"])
    assert runner.main() == 0
    artifact.unlink()
    assert runner.main() == 0
    report = json.loads((dist / "test-reports" / "output_probe.json").read_text(encoding="utf-8"))
    assert report["steps"][0]["status"] == "passed", "a missing output must not be resumed"
    assert report["steps_resumed"] == 0


def test_host_override_is_recorded_as_non_clean_waiver(tmp_path, monkeypatch) -> None:
    runner = _runner()
    profiles_path = tmp_path / "profiles.json"
    reports = tmp_path / "reports"
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "probe": _both_variants(
                        {
                            "budget_s": 60,
                            "commands": [
                                {"name": "noop", "run": ["{python}", "-c", "pass"], "timeout_s": 60, "expected_s": 10}
                            ],
                        }
                    )
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(runner, "STATE_DIR", tmp_path / "state")
    monkeypatch.delenv("FLASHCLI_TEST_WSL", raising=False)
    monkeypatch.setenv("FLASHCLI_ALLOW_HOST_INSTALL_SMOKE", "1")
    monkeypatch.setattr(sys, "argv", ["test.py", "probe"])
    assert runner.main() == 0
    report = json.loads((reports / f"probe-{runner.host_os()}.json").read_text(encoding="utf-8"))
    assert report["waivers"]["host_install_smoke"]["clean_evidence"] is False
    assert report["cleanup"]["status"] == "not-required"


def test_run_profiles_in_wsl_forwards_scheduler_home_and_skips_windows_paths(monkeypatch) -> None:
    runner = _runner()
    captured: dict[str, list[str]] = {}

    class Result:
        returncode = 0
        stdout = ""
        stderr = ""
        duration_s = 0.1

    monkeypatch.setattr(runner, "host_os", lambda: "windows")
    monkeypatch.setattr(runner, "require_disposable_wsl", lambda: "flashserver_test_ubuntu24")
    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: "flashserver_test_ubuntu24")
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_wsl_base", lambda: ["wsl.exe", "-d", "flashserver_test_ubuntu24", "-u", "root"])
    monkeypatch.setattr(runner, "_wsl_path", lambda: "/mnt/d/flashcli")
    monkeypatch.setenv("FLASHCLI_SCHEDULER_HOME", "/root/.flashcli/scheduler-acceptance")
    monkeypatch.setenv("FLASHCLI_ACCEPTANCE_HOME", "C:\\not-a-wsl-path")

    def fake_run(argv, env, **kwargs):
        captured["argv"] = [str(item) for item in argv]
        return Result()

    monkeypatch.setattr(runner, "run_process", fake_run)
    args = SimpleNamespace(
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        list=False,
        list_steps=False,
        fresh=False,
        module=[],
        check_env=False,
    )
    assert runner.run_profiles_in_wsl(args, ["gate"]) == 0
    command = " ".join(captured["argv"])
    assert "FLASHCLI_SCHEDULER_HOME=/root/.flashcli/scheduler-acceptance" in command
    assert "C:\\not-a-wsl-path" not in command
    assert "--requested-platforms windows" in command
    assert "FLASHCLI_TEST_REQUESTED_PLATFORMS" not in command


def test_run_profiles_in_wsl_keeps_shared_environment_when_child_raises(monkeypatch) -> None:
    runner = _runner()
    monkeypatch.setattr(runner, "require_disposable_wsl", lambda: "flashserver_test_ubuntu24")
    monkeypatch.setattr(runner, "_release_wsl_distro", lambda exe=None: "flashserver_test_ubuntu24")
    monkeypatch.setattr(runner, "_wsl_exe", lambda: "wsl.exe")
    monkeypatch.setattr(runner, "_wsl_base", lambda: ["wsl.exe", "-d", "flashserver_test_ubuntu24", "-u", "root"])
    monkeypatch.setattr(runner, "_wsl_path", lambda: "/mnt/d/flashcli")

    def interrupted(argv, env, **kwargs):
        raise KeyboardInterrupt

    monkeypatch.setattr(runner, "run_process", interrupted)
    args = SimpleNamespace(
        skip_gpu=False,
        no_build=False,
        allow_skips=False,
        list=False,
        list_steps=False,
        fresh=False,
        module=[],
        check_env=False,
    )
    with pytest.raises(KeyboardInterrupt):
        runner.run_profiles_in_wsl(args, ["gate"])
