from __future__ import annotations

import json
import os
import shlex
import shutil
import subprocess
import sys
from pathlib import Path

from support.paths import ROOT


def _bash_path(path: Path) -> str:
    raw = path.as_posix()
    if len(raw) >= 3 and raw[1] == ":" and raw[2] == "/":
        return f"/{raw[0].lower()}{raw[2:]}"
    return raw


def _bash_executable() -> str:
    candidates: list[Path | str | None] = [os.environ.get("FLASHCLI_BASH")]
    git = shutil.which("git")
    if git:
        git_root = Path(git).resolve().parent.parent
        candidates.extend((git_root / "bin" / "bash.exe", git_root / "bin" / "bash"))
    candidates.append(shutil.which("bash"))
    for candidate in candidates:
        if candidate and Path(candidate).is_file():
            return str(candidate)
    raise AssertionError("release shell tests require bash")


def test_release_snapshot_fields_strip_windows_crlf_in_git_bash(tmp_path: Path) -> None:
    bash = _bash_executable()

    artifact_root = tmp_path / "snapshot"
    go_dir = artifact_root / "dist" / "go"
    go_dir.mkdir(parents=True)
    wheel = "flashcli_bundle-0.3.4-py3-none-any.whl"
    expected = {
        "flashcli-linux-amd64": b"linux-amd64",
        "flashcli-linux-arm64": b"linux-arm64",
        "flashcli-windows-amd64.exe": b"windows-amd64",
        wheel: b"bundle-wheel",
    }
    for name, data in expected.items():
        (go_dir / name).write_bytes(data)

    cache = tmp_path / "cache"
    cache.mkdir()
    resolved = json.dumps(
        {
            "session_id": "snapshot-session",
            "cache_root": cache.as_posix(),
            "destination": artifact_root.as_posix(),
            "set_id": "snapshot-set",
        }
    )
    wrapper = tmp_path / "fake-python.sh"
    script = (
        "#!/usr/bin/env bash\n"
        'if [ "${2:-}" = "resolve-snapshot" ]; then\n'
        f"  printf '%s\\r\\n' {shlex.quote(resolved)}\n"
        "  exit 0\n"
        "fi\n"
        'if [ "${1:-}" = "-c" ]; then\n'
        "  printf 'snapshot-session\\r\\n%s\\r\\n%s\\r\\nsnapshot-set\\r\\n' "
        f"{shlex.quote(cache.as_posix())} {shlex.quote(artifact_root.as_posix())}\n"
        "  exit 0\n"
        "fi\n"
        f"exec {shlex.quote(_bash_path(Path(sys.executable)))} \"$@\"\n"
    )
    wrapper.write_bytes(script.encode("utf-8"))
    wrapper.chmod(0o755)

    stage = tmp_path / "stage"
    env = dict(os.environ)
    for key in ("FLASHCLI_ASSET_ROOT", "FLASHCLI_GO_DIST", "FLASHCLI_RELEASE_STAGE"):
        env.pop(key, None)
    env["PYTHON_BIN"] = _bash_path(wrapper)
    # Keep the synthetic resolver independent from caller-selected targets.
    env["FLASHCLI_GO_TARGETS"] = "linux/amd64 linux/arm64"
    env["FLASHCLI_WINDOWS_CLI_TARGETS"] = "windows/amd64"

    proc = subprocess.run(
        [
            bash,
            str(ROOT / "scripts" / "release_go.sh"),
            "--no-build",
            "--auto-assets",
            "--go-only",
            "--stage",
            str(stage),
        ],
        cwd=str(ROOT),
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=120,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "[ok] immutable artifact snapshot snapshot-set" in proc.stdout
    for name, data in expected.items():
        assert (stage / name).read_bytes() == data
    assert (stage / "sha256sums.txt").is_file()
    assert (stage / "release.json").is_file()
