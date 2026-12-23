"""Windows installer mechanics that do not apply to the POSIX installer."""

from __future__ import annotations

import json
from pathlib import Path

from support.cli_lifecycle import (
    TEST_VERSION_1,
    TEST_VERSION_2,
    Lifecycle,
    host_executable,
    prepare_release,
    serve_release,
)


def test_install_ps1_rejects_unknown_binary_unless_forced(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    root = lc.make_dir(lc.work / "force-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    binary.write_bytes(b"unknown-existing")
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root)
        assert proc.returncode != 0
        assert "unknown existing" in (proc.stdout + proc.stderr).lower()
        assert binary.read_bytes() == b"unknown-existing"
        assert not (bin_dir / ".flashcli-standalone.json").exists()
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, extra_args=["-Force"])
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert lc.version(binary) == TEST_VERSION_1


def test_install_ps1_wheel_failure_keeps_existing_install(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    wheel2 = str(artifacts["wheel2"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    prepare_release(
        lc,
        TEST_VERSION_2,
        Path(artifacts["v2"]),
        {wheel2: b"wheel-two"},
        bad_checksums={wheel2},
    )
    root = lc.work / "reinstall-root"
    home = lc.work / "reinstall-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, home_dir=home)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        binary = lc.binary(root)
        proc = lc.install(base, TEST_VERSION_2, install_dir=root, home_dir=home)
        assert proc.returncode != 0
        assert "checksum mismatch" in (proc.stdout + proc.stderr).lower()
        assert lc.version(binary) == TEST_VERSION_1
        assert (root / "bin" / wheel1).is_file()
        assert not (root / "bin" / wheel2).exists()
        assert lc.marker(root)["version"] == TEST_VERSION_1
        assert f"FLASHCLI_INSTALL_REF=v{TEST_VERSION_1}" in lc.install_env(home)


def test_install_ps1_rejects_server_home_overlap(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    # Use a non-ASCII path: server-home.txt is UTF-8 without BOM (written by Go),
    # and Windows PowerShell 5 must read it with explicit UTF-8 encoding.
    server_home = lc.make_dir(lc.work / "服务端数据")
    state = lc.make_dir(lc.localappdata / "flashcli-desktop")
    (state / "server-home.txt").write_text(str(server_home), encoding="utf-8")
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=server_home / "flashcli")
    assert proc.returncode != 0
    assert "overlaps" in (proc.stdout + proc.stderr).lower()
    assert not (server_home / "flashcli" / "bin" / "flashcli.exe").exists()


def test_install_ps1_rejects_legacy_config_home_overlap(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    server_home = lc.make_dir(lc.work / "旧版服务端数据")
    state = lc.make_dir(lc.localappdata / "flashcli-desktop")
    (state / "config.json").write_text(
        json.dumps({"log_dir": str(server_home / "logs")}), encoding="utf-8"
    )
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=server_home / "flashcli")
    assert proc.returncode != 0
    assert "overlaps" in (proc.stdout + proc.stderr).lower()
    assert not (server_home / "flashcli" / "bin" / "flashcli.exe").exists()


def test_install_ps1_rejects_data_home_containing_server_home(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    parent = lc.make_dir(lc.work / "shared-data-parent")
    server_home = lc.make_dir(parent / "native-server-home")
    state = lc.make_dir(lc.localappdata / "flashcli-desktop")
    (state / "server-home.txt").write_text(str(server_home), encoding="utf-8")
    root = lc.work / "separate-install-root"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, home_dir=parent)
    assert proc.returncode != 0
    assert "overlaps" in (proc.stdout + proc.stderr).lower()
    assert not (root / "bin" / "flashcli.exe").exists()


def test_install_ps1_rejects_broad_localappdata_home(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    root = lc.work / "broad-home-install-root"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, home_dir=lc.localappdata)
    assert proc.returncode != 0
    assert "unsafe standalone path" in (proc.stdout + proc.stderr).lower()
    assert not (root / "bin" / "flashcli.exe").exists()
