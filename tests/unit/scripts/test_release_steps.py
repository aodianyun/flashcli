"""Resumable release steps, fingerprints, and bounded command execution.

These are unit tests for the runner itself: they use the real process runner and
a temporary profile, but no network, daemon, or GPU.
"""

from __future__ import annotations

import importlib.util
import json
import os
import sys
from pathlib import Path

import pytest

from support.paths import ROOT


def _runner():
    spec = importlib.util.spec_from_file_location(
        "flashcli_test_runner_steps", ROOT / "scripts" / "test.py"
    )
    module = importlib.util.module_from_spec(spec)
    # dataclasses resolves string annotations through sys.modules.
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _step(runner, name: str, argv: list[str], outputs: list[str] | None = None):
    return runner.Step(name=name, argv=argv, outputs=outputs or [])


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


def test_check_env_does_not_execute_steps(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = _runner()
    profiles_path = tmp_path / "profiles.json"
    marker = tmp_path / "ran.txt"
    profiles_path.write_text(
        json.dumps(
            {
                "modules": {},
                "profiles": {
                    "env_probe": {
                        "requires": ["python"],
                        "commands": [
                            {
                                "name": "would-run",
                                "run": [
                                    "{python}",
                                    "-c",
                                    f"from pathlib import Path; Path({str(marker)!r}).write_text('x')",
                                ],
                                "timeout_s": 60,
                                "expected_s": 10,
                            }
                        ],
                    }
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(
        runner,
        "evaluate_requirements",
        lambda reqs: [
            {"requirement": req, "ok": True, "detail": "ok", "seconds": 0.01}
            for req in reqs
        ],
    )
    monkeypatch.setattr(sys, "argv", ["test.py", "env_probe", "--check-env"])
    assert runner.main() == 0
    assert not marker.exists(), "--check-env must not execute a step"


def test_missing_environment_writes_a_preflight_report(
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
                    "env_probe": {
                        "requires": ["python"],
                        "commands": [["{python}", "-c", "pass"]],
                    }
                },
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setattr(runner, "PROFILES_PATH", profiles_path)
    monkeypatch.setattr(runner, "REPORTS", reports)
    monkeypatch.setattr(runner, "TIMINGS", reports / "timings.jsonl")
    monkeypatch.setattr(
        runner,
        "evaluate_requirements",
        lambda reqs: [
            {"requirement": req, "ok": False, "detail": "broken", "seconds": 0.01}
            for req in reqs
        ],
    )
    monkeypatch.setattr(sys, "argv", ["test.py", "env_probe"])
    with pytest.raises(runner.ProfileError):
        runner.main()
    report = json.loads((reports / "env_probe.json").read_text(encoding="utf-8"))
    assert report["failed_phase"] == "preflight" and report["ok"] is False
    assert report["preflight"][0]["detail"] == "broken"


def test_release_steps_resume_after_a_late_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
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
                        "resume_probe": {
                            "description": "unit test of resumable steps",
                            "budget_s": 60,
                            "commands": [
                                ["{python}", "-c", write],
                                second,
                            ],
                        }
                    },
                }
            ),
            encoding="utf-8",
        )

    profiles(fail=True)
    monkeypatch.setattr(sys, "argv", ["test.py", "resume_probe", "--resume"])
    assert runner.main() == 3
    assert marker.read_text(encoding="utf-8").count("step") == 1
    records = json.loads((state_dir / "resume_probe.json").read_text(encoding="utf-8"))
    assert len(records["steps"]) == 1, "a failed step must not be recorded as reusable"

    profiles(fail=False)
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 1, (
        "the first successful step must be skipped on the second run"
    )
    report = json.loads((reports / "resume_probe.json").read_text(encoding="utf-8"))
    assert report["steps_resumed"] == 1
    assert [item["status"] for item in report["steps"]] == ["resumed", "passed"]

    monkeypatch.setattr(sys, "argv", ["test.py", "resume_probe", "--resume", "--fresh"])
    assert runner.main() == 0
    assert marker.read_text(encoding="utf-8").count("step") == 2, "--fresh must execute every step"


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
                    "output_probe": {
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
                },
            }
        ),
        encoding="utf-8",
    )
    artifact.parent.mkdir(parents=True, exist_ok=True)
    monkeypatch.setattr(sys, "argv", ["test.py", "output_probe", "--resume"])
    assert runner.main() == 0
    artifact.unlink()
    assert runner.main() == 0
    report = json.loads((dist / "test-reports" / "output_probe.json").read_text(encoding="utf-8"))
    assert report["steps"][0]["status"] == "passed", "a missing output must not be resumed"
    assert report["steps_resumed"] == 0
