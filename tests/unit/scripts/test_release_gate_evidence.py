"""Release evidence marker must require strict all-platform gate results."""

from __future__ import annotations

import importlib.util
import sys
from pathlib import Path

from support.paths import ROOT


def _module():
    spec = importlib.util.spec_from_file_location(
        "flashcli_release_gate_evidence", ROOT / "scripts" / "release_gate_evidence.py"
    )
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _record(platform: str, **overrides):
    environment = {
        "digest": "e" * 64,
        "role": f"{platform}-test",
        "components": {"go": "go version test"},
    }
    base = {
        "ok": True,
        "strict": True,
        "skipped": 0,
        "cleanup": {"status": "not-required"},
        "elevation": {"mode": "already_admin", "uac_count": 0},
        "tree": "tree:1111111111111111111111111111111111111111",
        "git_tree": "1111111111111111111111111111111111111111",
        "clean": True,
        "environment": environment,
    }
    base.update(overrides)
    return {platform: base}


def test_marker_requires_linux_and_windows_on_exact_commit() -> None:
    module = _module()
    marker = {
        "commit": "abc",
        "tree": "tree:1111111111111111111111111111111111111111",
        "git_tree": "1111111111111111111111111111111111111111",
        "clean": True,
        "modules": [],
        "heavy": True,
        "network": True,
        "strict": True,
        "skipped": 0,
        "environment": {
            "digest": "e" * 64,
            "host": {"role": "windows-amd64"},
            "roles": [],
        },
        "platforms": {
            **_record("linux"),
            **_record("windows"),
        },
    }
    assert module.validate_marker(marker, "abc") == []
    # Rebase may change the commit while preserving the fully verified tree.
    assert module.validate_marker(
        marker, "rebased", marker["git_tree"]
    ) == []
    assert any("Git tree mismatch" in error for error in module.validate_marker(marker, "rebased", "222"))

    missing_window = {**marker, "platforms": _record("linux")}
    assert any("windows" in error for error in module.validate_marker(missing_window, "abc"))
    stale = {**marker, "commit": "old"}
    assert any("commit mismatch" in error for error in module.validate_marker(stale, "abc"))
    skipped = {**marker, "platforms": {**_record("linux"), **_record("windows", skipped=2)}}
    assert any("windows gate skipped" in error for error in module.validate_marker(skipped, "abc"))
    not_strict = {**marker, "platforms": {**_record("linux"), **_record("windows", strict=False)}}
    assert any("windows gate not strict" in error for error in module.validate_marker(not_strict, "abc"))
    host_waiver = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record(
                "windows",
                waivers={
                    "host_install_smoke": {
                        "env": "FLASHCLI_ALLOW_HOST_INSTALL_SMOKE",
                        "clean_evidence": False,
                    }
                },
            ),
        },
    }
    assert any(
        "host override waiver" in error for error in module.validate_marker(host_waiver, "abc")
    )
    cleanup_failed = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record("windows", cleanup={"status": "failed"}),
        },
    }
    assert any("cleanup is not verified" in error for error in module.validate_marker(cleanup_failed, "abc"))
    dirty = {**marker, "clean": False}
    assert any("dirty working tree" in error for error in module.validate_marker(dirty, "abc"))
    narrowed = {**marker, "modules": ["gateway"]}
    assert any("narrowed --module" in error for error in module.validate_marker(narrowed, "abc"))
    missing_cleanup = {
        **marker,
        "platforms": {
            **_record("linux"),
            "windows": {"ok": True, "strict": True, "skipped": 0},
        },
    }
    assert any("missing cleanup" in error for error in module.validate_marker(missing_cleanup, "abc"))
    mismatched_tree = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record("windows", tree="other-tree"),
        },
    }
    assert any("tree fingerprint" in error for error in module.validate_marker(mismatched_tree, "abc"))
    dirty_platform = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record("windows", clean=False),
        },
    }
    assert any("dirty working tree" in error for error in module.validate_marker(dirty_platform, "abc"))
    gpu_waived = {**marker, "gpu_waived": True}
    assert any("GPU waiver" in error for error in module.validate_marker(gpu_waived, "abc"))
    platform_gpu_waived = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record("windows", gpu_waived=True),
        },
    }
    assert any("--skip-gpu" in error for error in module.validate_marker(platform_gpu_waived, "abc"))
    platform_gpu_waiver = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record(
                "windows",
                waivers={"gpu": {"flag": "--skip-gpu", "blocks_skipped": ["gpu_block"]}},
            ),
        },
    }
    assert any("--skip-gpu" in error for error in module.validate_marker(platform_gpu_waiver, "abc"))
    repeated_elevation = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record(
                "windows",
                elevation={"mode": "broker_session", "uac_count": 2},
            ),
        },
    }
    assert any(
        "exactly one UAC call" in error
        for error in module.validate_marker(repeated_elevation, "abc")
    )
    missing_environment = {**marker, "environment": None}
    assert any(
        "missing toolchain/environment identity" in error
        for error in module.validate_marker(missing_environment, "abc")
    )
    mismatched_environment = {
        **marker,
        "platforms": {
            **_record("linux"),
            **_record(
                "windows",
                environment={"digest": "f" * 64, "role": "windows", "components": {"go": "x"}},
            ),
        },
    }
    assert any(
        "environment digest does not match" in error
        for error in module.validate_marker(mismatched_environment, "abc")
    )


def test_marker_cli_rejects_invalid_and_accepts_valid(tmp_path: Path) -> None:
    module = _module()
    marker = tmp_path / "e2e-pass.json"
    marker.write_text("{}", encoding="utf-8")
    tree = "1111111111111111111111111111111111111111"
    assert module.main(["release_gate_evidence.py", str(marker), "abc", tree]) == 1
    marker.write_text(
        """
{
  "commit": "abc",
  "tree": "tree:1111111111111111111111111111111111111111",
  "git_tree": "1111111111111111111111111111111111111111",
  "clean": true,
  "modules": [],
  "heavy": true,
  "network": true,
  "strict": true,
  "skipped": 0,
  "environment": {"digest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "host": {"role": "windows-amd64"}, "roles": []},
  "platforms": {
    "linux": {"ok": true, "strict": true, "skipped": 0, "cleanup": {"status": "not-required"}, "elevation": {"mode": "already_admin", "uac_count": 0}, "environment": {"digest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "role": "ubuntu-test", "components": {"go": "go test"}}, "tree": "tree:1111111111111111111111111111111111111111", "git_tree": "1111111111111111111111111111111111111111", "clean": true},
    "windows": {"ok": true, "strict": true, "skipped": 0, "cleanup": {"status": "not-required"}, "elevation": {"mode": "broker_session", "uac_count": 1}, "environment": {"digest": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "role": "windows-test", "components": {"go": "go test"}}, "tree": "tree:1111111111111111111111111111111111111111", "git_tree": "1111111111111111111111111111111111111111", "clean": true}
  }
}
""",
        encoding="utf-8",
    )
    assert module.main(["release_gate_evidence.py", str(marker), "abc", tree]) == 0
    assert module.main(["release_gate_evidence.py", str(marker), "rebased", tree]) == 0
