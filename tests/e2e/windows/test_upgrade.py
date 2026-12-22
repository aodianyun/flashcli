"""Native Windows CLI upgrade E2E against a local release server."""

from __future__ import annotations

import hashlib
import http.server
import os
import threading
from pathlib import Path

from support.acceptance import run_cli


def _serve(directory: Path):
    class Handler(http.server.SimpleHTTPRequestHandler):
        def __init__(self, *args, **kwargs):
            super().__init__(*args, directory=str(directory), **kwargs)

        def log_message(self, *args):  # noqa: D401 - silence test server
            return

    httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=httpd.serve_forever, daemon=True)
    thread.start()
    return httpd, f"http://127.0.0.1:{httpd.server_address[1]}"


def test_windows_upgrade_downloads_verifies_and_replaces_target(
    windows_flashcli: Path, tmp_path: Path
) -> None:
    payload = windows_flashcli.read_bytes()
    version = "9.9.9"
    release = tmp_path / "release" / f"v{version}"
    release.mkdir(parents=True)
    asset = "flashcli-windows-amd64.exe"
    (release / asset).write_bytes(payload)
    digest = hashlib.sha256(payload).hexdigest()
    (release / "sha256sums.txt").write_text(f"{digest}  {asset}\n", encoding="utf-8")
    httpd, base = _serve(tmp_path / "release")
    target = tmp_path / "installed" / "flashcli.exe"
    target.parent.mkdir()
    target.write_bytes(b"old")
    env = dict(os.environ)
    env["FLASHCLI_HOME"] = str(tmp_path / "home")
    try:
        proc = run_cli(
            windows_flashcli,
            env,
            "upgrade",
            "--version",
            f"v{version}",
            "--base-url",
            base,
            "--target",
            str(target),
            timeout=120,
        )
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert target.read_bytes() == payload
        assert not target.with_suffix(target.suffix + ".old").exists()

        bad_release = tmp_path / "release" / "v9.9.10"
        bad_release.mkdir(parents=True)
        (bad_release / asset).write_bytes(b"different-bytes")
        (bad_release / "sha256sums.txt").write_text(f"deadbeef  {asset}\n", encoding="utf-8")
        rejected = run_cli(
            windows_flashcli,
            env,
            "upgrade",
            "--version",
            "v9.9.10",
            "--base-url",
            base,
            "--target",
            str(target),
            timeout=120,
        )
        assert rejected.returncode != 0
        assert "checksum" in (rejected.stdout + rejected.stderr).lower()
        assert target.read_bytes() == payload
    finally:
        httpd.shutdown()
