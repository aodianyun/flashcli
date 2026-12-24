"""Linux/POSIX installer mechanics: standalone symlink and managed PATH block."""

from __future__ import annotations

from pathlib import Path

from support.cli_lifecycle import (
    TEST_VERSION_1,
    Lifecycle,
    prepare_release,
    serve_release,
)


def test_install_sh_symlink_and_managed_path_roundtrip(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    root = lc.work / "link-root"
    home = lc.work / "link-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, home_dir=home)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    binary = lc.binary(root)
    link = lc.link_path
    assert link is not None
    assert link.is_symlink()
    assert link.resolve() == binary.resolve()
    assert lc.version(link) == TEST_VERSION_1
    profile = lc.user_home / ".profile"
    assert "# >>> flashcli standalone PATH >>>" in profile.read_text(encoding="utf-8")

    proc = lc.cli(binary, "uninstall", "--yes")
    assert proc.returncode == 0, proc.stdout + proc.stderr
    lc.wait_gone(root)
    assert not link.is_symlink()
    assert "# >>> flashcli standalone PATH >>>" not in profile.read_text(encoding="utf-8")
    assert (home / "install.env").is_file()


def test_install_sh_replaces_legacy_regular_binary_with_symlink(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, TEST_VERSION_1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    legacy_home = lc.make_dir(lc.user_home / ".flashcli")
    (legacy_home / "install.env").write_text(
        "FLASHCLI_INSTALL_REPO=https://github.com/aodianyun/flashcli.git\n", encoding="utf-8"
    )
    link_dir = lc.make_dir(lc.user_home / ".local" / "bin")
    link = link_dir / "flashcli"
    link.write_text("#!/bin/sh\necho old\n", encoding="utf-8")
    link.chmod(0o755)
    lc.make_dir(link_dir)

    root = lc.work / "new-root"
    home = lc.work / "new-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, TEST_VERSION_1, install_dir=root, home_dir=home)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert link.is_symlink()
    assert link.resolve() == lc.binary(root).resolve()
    assert lc.version(link) == TEST_VERSION_1
