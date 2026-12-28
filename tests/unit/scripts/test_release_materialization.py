from __future__ import annotations

import gzip
import os
import re
import subprocess
import sys
from pathlib import Path

import pytest

from support.paths import ROOT


def _module(name: str):
    import importlib.util

    scripts = str(ROOT / "scripts")
    if scripts not in sys.path:
        sys.path.insert(0, scripts)
    path = ROOT / "scripts" / f"{name}.py"
    spec = importlib.util.spec_from_file_location(f"flashcli_{name}", path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _git(root: Path, *args: str) -> None:
    subprocess.run(["git", "-C", str(root), *args], check=True, capture_output=True)


def test_git_archive_materialization_is_clean_verifiable_and_excludes_untracked(tmp_path: Path) -> None:
    identity = _module("release_identity")
    materialization = _module("release_materialization")
    repo = tmp_path / "repo"
    repo.mkdir()
    _git(repo, "init", "-q")
    _git(repo, "config", "user.email", "test@example.invalid")
    _git(repo, "config", "user.name", "Test")
    (repo / "tracked.txt").write_text("committed\n", encoding="utf-8")
    _git(repo, "add", "tracked.txt")
    _git(repo, "commit", "-q", "-m", "initial")
    (repo / "untracked.txt").write_text("must not enter archive\n", encoding="utf-8")

    source = identity.source_identity(repo)
    assert source is not None and not source.clean
    with pytest.raises(materialization.MaterializationError):
        materialization.materialize_tree(repo, tmp_path / "from-dirty", commit=source.commit)

    (repo / "untracked.txt").unlink()
    source = identity.source_identity(repo)
    assert source is not None and source.clean
    destination = tmp_path / "materialized"
    manifest = materialization.materialize_tree(repo, destination, commit=source.commit)
    assert manifest["git_tree"] == source.git_tree
    assert manifest["files"][0]["executable"] is False
    assert (destination / "tracked.txt").read_text(encoding="utf-8") == "committed\n"
    assert not (destination / "untracked.txt").exists()
    materialized = identity.source_identity(destination)
    assert materialized is not None
    assert materialized.fingerprint == source.fingerprint

    (destination / "tracked.txt").write_text("changed after materialization\n", encoding="utf-8")
    assert identity.source_identity(destination) is None


def test_git_archive_materialization_drains_a_large_stream(tmp_path: Path) -> None:
    identity = _module("release_identity")
    materialization = _module("release_materialization")
    repo = tmp_path / "repo"
    repo.mkdir()
    _git(repo, "init", "-q")
    _git(repo, "config", "user.email", "test@example.invalid")
    _git(repo, "config", "user.name", "Test")
    payload = bytes(range(256)) * (16 * 1024)
    (repo / "large.bin").write_bytes(payload)
    _git(repo, "add", "large.bin")
    _git(repo, "commit", "-q", "-m", "large fixture")

    source = identity.source_identity(repo)
    assert source is not None and source.clean
    destination = tmp_path / "materialized"
    manifest = materialization.materialize_tree(repo, destination, commit=source.commit)
    assert manifest["git_tree"] == source.git_tree
    assert (destination / "large.bin").read_bytes() == payload


def test_toolchain_lock_rejects_any_observed_version_mismatch(tmp_path: Path) -> None:
    environment = _module("release_environment")
    lock = {"schema": 1, "roles": {"windows-amd64": {"go": "go version expected", "python": "Python 9"}}}
    errors = environment.validate_components(
        "windows-amd64", {"go": "go version changed", "python": "Python 9"}, lock
    )
    assert errors == ["go: expected 'go version expected', observed 'go version changed'"]
    assert environment.validate_components("unknown-role", {}, lock)[0].startswith(
        "toolchain role 'unknown-role' is not pinned"
    )
    assert environment.validate_vm_lock("b" * 64, lock)[0].startswith(
        "scripts/release_toolchain.lock.json has no vm_versions_lock_sha256"
    )
    vm_errors = environment.validate_vm_lock(
        "b" * 64,
        {"schema": 1, "vm_versions_lock_sha256": "a" * 64},
    )
    assert vm_errors == [f"VM versions lock: expected {'a' * 64!r}, observed {'b' * 64!r}"]


def test_toolchain_lock_pins_normalized_uv_version(monkeypatch) -> None:
    environment = _module("release_environment")
    monkeypatch.setattr(
        environment,
        "_run",
        lambda argv: "uv 0.14.0 (x86_64-unknown-linux-gnu)" if argv[0] == "uv" else "x",
    )
    assert environment._uv_version() == "0.14.0"
    lock = environment.load_lock()
    for role in ("windows-amd64", "ubuntu-24.04-amd64", "ubuntu-22.04-amd64"):
        assert re.fullmatch(r"\d+\.\d+\.\d+", lock["roles"][role]["uv"])
    expected = dict(lock["roles"]["ubuntu-24.04-amd64"])
    errors = environment.validate_components(
        "ubuntu-24.04-amd64",
        {**expected, "uv": "0.13.13"},
        lock,
    )
    assert errors == ["uv: expected '0.14.0', observed '0.13.13'"]


def test_materialized_runner_binds_bundle_imports_to_archived_source(
    tmp_path: Path, monkeypatch
) -> None:
    runner = _module("test")
    environment = _module("test_environment")
    root = tmp_path / "materialized"
    source = root / "flashcli-bundle" / "src"
    (source / "flashcli_bundle").mkdir(parents=True)
    (source / "flashcli_bundle" / "__init__.py").write_text(
        "SOURCE = 'materialized'\n", encoding="utf-8"
    )
    (root / ".flashcli-materialized-source.json").write_text("{}\n", encoding="utf-8")
    monkeypatch.setenv("PYTHONPATH", "existing-entry")
    before = list(sys.path)
    try:
        assert runner._bind_materialized_bundle_source(root) == source.resolve()
        assert sys.path[0] == str(source.resolve())
        parts = os.environ["PYTHONPATH"].split(os.pathsep)
        bootstrap = Path(parts[0])
        assert bootstrap.parent == root / "dist" / "test-harness"
        assert (bootstrap / "sitecustomize.py").is_file()
        assert parts[1:] == ["existing-entry"]
        runner._bind_materialized_bundle_source(root)
        assert os.environ["PYTHONPATH"].split(os.pathsep) == parts
        assert sys.path.count(str(source.resolve())) == 1

        host_candidate = environment.environment_python(Path(sys.prefix))
        host_python = host_candidate if host_candidate.is_file() else Path(sys.executable)
        host = subprocess.run(
            [
                str(host_python),
                "-c",
                "import flashcli_bundle; print(flashcli_bundle.__file__)",
            ],
            check=True,
            capture_output=True,
            text=True,
            env={**os.environ, "PYTHONPATH": os.environ["PYTHONPATH"]},
            timeout=30,
        )
        assert Path(host.stdout.strip()).resolve() == (
            source / "flashcli_bundle" / "__init__.py"
        ).resolve()

        foreign = tmp_path / "bundle-venv"
        subprocess.run(
            [sys.executable, "-m", "venv", "--without-pip", str(foreign)],
            check=True,
            capture_output=True,
            timeout=120,
        )
        foreign_python = environment.environment_python(foreign)
        isolated = subprocess.run(
            [str(foreign_python), "-c", "import flashcli_bundle"],
            capture_output=True,
            text=True,
            env={**os.environ},
            timeout=30,
        )
        assert isolated.returncode != 0, isolated.stdout
    finally:
        sys.path[:] = before


def test_release_cache_defaults_to_checkout_dist_and_honors_override(
    tmp_path: Path, monkeypatch
) -> None:
    session_module = _module("release_session")
    monkeypatch.delenv("FLASHCLI_RELEASE_CACHE", raising=False)
    repo = tmp_path / "repo"
    assert session_module.default_cache_root(repo) == (
        repo / "dist" / "release-cache"
    ).resolve()
    monkeypatch.setenv("FLASHCLI_RELEASE_CACHE", "custom-cache")
    assert session_module.default_cache_root(repo) == (repo / "custom-cache").resolve()
    absolute = tmp_path / "other-drive" / "cache"
    monkeypatch.setenv("FLASHCLI_RELEASE_CACHE", str(absolute))
    assert session_module.default_cache_root(repo) == absolute


def test_formal_session_freezes_restores_and_compacts_failure_log(tmp_path: Path, monkeypatch) -> None:
    session_module = _module("release_session")
    artifacts = _module("release_artifacts")
    repo = tmp_path / "repo"
    (repo / "scripts").mkdir(parents=True)
    script = repo / "scripts" / "test.py"
    script.write_text(
        "from pathlib import Path\n"
        "import os, sys\n"
        "root = Path(__file__).resolve().parents[1]\n"
        "out = root / 'dist/test-reports'\n"
        "out.mkdir(parents=True, exist_ok=True)\n"
        "(out / 'seen.txt').write_text('restored' if (out / 'result.json').exists() else 'fresh')\n"
        "(out / 'result.json').write_text('ok')\n"
        "sys.exit(7 if '--fail' in sys.argv else 0)\n",
        encoding="utf-8",
    )
    _git(repo, "init", "-q")
    _git(repo, "config", "user.email", "test@example.invalid")
    _git(repo, "config", "user.name", "Test")
    _git(repo, "add", "scripts/test.py")
    _git(repo, "commit", "-q", "-m", "fixture")
    cache = tmp_path / "cache"
    environment = {
        "digest": "d" * 64,
        "host": {"role": "test"},
        "roles": [{"role": "test"}],
    }
    monkeypatch.setattr(session_module, "default_cache_root", lambda root: cache)
    monkeypatch.setattr(session_module, "composite_environment", lambda include_wsl=True: environment)
    monkeypatch.setattr(session_module, "published_keep_trees", lambda root, limit=3: set())

    first = session_module.ReleaseMaterializedRun(repo, include_wsl=False)
    assert first.environment_vars()["FLASHCLI_ELEVATION_STATE"] == str(
        session_module.elevation_state_path(repo)
    )
    assert first.environment_vars()["FLASHCLI_ELEVATION_WORKSPACE_ROOT"] == str(repo.resolve())
    assert first.environment_vars()["FLASHCLI_WORKSPACE_ROOT"] == str(repo.resolve())
    assert first.run(["--fake"]) == 0
    assert not first.session.exists()
    store = artifacts.ArtifactStore(cache)
    frozen = store.find_latest(first.identity.git_tree, environment["digest"])
    assert frozen is not None
    restored = tmp_path / "verify"
    store.materialize(frozen, restored)
    assert (restored / "dist/test-reports/seen.txt").read_text(encoding="utf-8") == "fresh"

    second = session_module.ReleaseMaterializedRun(repo, include_wsl=False)
    assert second.run(["--fake"]) == 0
    latest = store.find_latest(first.identity.git_tree, environment["digest"])
    assert latest is not None
    check = tmp_path / "verify-second"
    store.materialize(latest, check)
    assert (check / "dist/test-reports/seen.txt").read_text(encoding="utf-8") == "restored"

    resolved = session_module.resolve_snapshot(repo, include_wsl=False)
    resolved_dest = Path(resolved["destination"])
    assert (resolved_dest / "dist/test-reports/result.json").read_text(encoding="utf-8") == "ok"
    assert resolved["set_id"] == latest.set_id
    store.finish_session(resolved["session_id"])

    failed = session_module.ReleaseMaterializedRun(repo, include_wsl=False)
    failed_id = failed.session_id
    assert failed.run(["--fake", "--fail"]) == 7
    assert not failed.session.exists()
    history = store.history_root / f"{failed_id}.log.gz"
    assert history.is_file()
    assert b"elevated" not in gzip.decompress(history.read_bytes())
