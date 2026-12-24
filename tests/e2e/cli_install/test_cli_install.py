"""Process-level acceptance for the standalone flashcli install lifecycle.

These tests run real binaries and the real installers against a local HTTP
release fixture. Platform mechanics live in support.cli_lifecycle; the test
bodies are shared by the Linux and Windows profile variants.
"""

from __future__ import annotations

import shutil
from pathlib import Path

import pytest

from support.cli_lifecycle import (
    MARKER_NAME,
    TEST_VERSION_1,
    TEST_VERSION_2,
    Lifecycle,
    host_executable,
    prepare_release,
    serve_release,
)

V1 = TEST_VERSION_1
V2 = TEST_VERSION_2


def _prepare_pair(lc: Lifecycle, artifacts: dict[str, object]) -> tuple[str, str, str]:
    wheel1 = str(artifacts["wheel1"])
    wheel2 = str(artifacts["wheel2"])
    prepare_release(
        lc,
        V1,
        Path(artifacts["v1"]),
        {wheel1: b"wheel-one"},
    )
    prepare_release(
        lc,
        V2,
        Path(artifacts["v2"]),
        {wheel2: b"wheel-two"},
    )
    return wheel1, wheel2, str(artifacts["wheel1"])


def test_install_upgrade_uninstall_roundtrip(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    wheel1, wheel2, _ = _prepare_pair(lc, artifacts)
    root = lc.work / "install-root"
    home = lc.work / "data-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, install_dir=root, home_dir=home)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        binary = lc.binary(root)
        assert lc.version(binary) == V1
        marker = lc.marker(root)
        assert marker["owner"] == "standalone"
        assert marker["version"] == V1
        assert Path(marker["install_root"]) == root
        assert Path(marker["home_dir"]) == home
        assert (root / "bin" / wheel1).is_file()
        assert f"FLASHCLI_INSTALL_REF=v{V1}" in lc.install_env(home)

        keep = home / "models" / "keep.txt"
        keep.parent.mkdir(parents=True, exist_ok=True)
        keep.write_text("keep", encoding="utf-8")

        proc = lc.cli(
            binary,
            "upgrade",
            "--version",
            V2,
            extra_env={"FLASHCLI_GO_RELEASE_BASE": base},
        )
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert lc.version(binary) == V2
        assert (root / "bin" / wheel2).is_file()
        assert not (root / "bin" / wheel1).exists()
        marker = lc.marker(root)
        assert marker["version"] == V2
        assert f"FLASHCLI_INSTALL_REF=v{V2}" in lc.install_env(home)
        assert not (root / "bin" / (binary.name + ".old")).exists()

        proc = lc.cli(binary, "uninstall", "-y")
        assert proc.returncode == 0, proc.stdout + proc.stderr
        lc.wait_gone(root)
        assert keep.is_file()
        assert "FLASHCLI_INSTALL_REF=" in lc.install_env(home)


@pytest.mark.parametrize("mode", ["default", "only_install", "only_home", "both"])
def test_install_directory_combinations(
    lc: Lifecycle, artifacts: dict[str, object], mode: str
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, V1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    custom_root = lc.work / "chosen-root"
    custom_home = lc.work / "chosen-home"
    kwargs: dict[str, Path] = {}
    if mode in ("only_install", "both"):
        kwargs["install_dir"] = custom_root
    if mode in ("only_home", "both"):
        kwargs["home_dir"] = custom_home
    expected_root = lc.default_root if mode in ("default", "only_home") else custom_root
    expected_home = {
        "default": lc.default_root,
        "only_install": custom_root,
        "only_home": custom_home,
        "both": custom_home,
    }[mode]
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, **kwargs)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert lc.version(lc.binary(expected_root)) == V1
    marker = lc.marker(expected_root)
    assert Path(marker["install_root"]) == expected_root
    assert Path(marker["home_dir"]) == expected_home
    install_env = lc.install_env(expected_home)
    assert "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git" in install_env
    assert "FLASHCLI_USE_MIRROR=1" in (expected_home / "mirror.env").read_text(encoding="utf-8")


def test_install_reads_mirror_mode_from_environment(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, V1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    root = lc.work / "env-mirror-root"
    home = lc.work / "env-mirror-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(
            base,
            V1,
            install_dir=root,
            home_dir=home,
            mirror=False,
            extra_env={"FLASHCLI_USE_MIRROR": "true"},
        )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert lc.version(lc.binary(root)) == V1
    install_env = lc.install_env(home)
    assert "FLASHCLI_INSTALL_REPO=https://gitee.com/aodiansoft/flashcli.git" in install_env
    assert "FLASHCLI_USE_MIRROR=1" in (home / "mirror.env").read_text(encoding="utf-8")


def test_purge_removes_program_and_home(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    _prepare_pair(lc, artifacts)
    root = lc.work / "purge-root"
    home = lc.work / "purge-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, install_dir=root, home_dir=home)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        binary = lc.binary(root)
        keep = home / "models" / "keep.txt"
        keep.parent.mkdir(parents=True, exist_ok=True)
        keep.write_text("keep", encoding="utf-8")
        lc.make_dir(keep.parent)
        # Default purge is interactive. A declined confirmation must leave both
        # roots intact; --yes then skips only the prompt.
        proc = lc.cli(binary, "purge", input="n\n")
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert "Aborted" in proc.stdout
        assert root.is_dir() and home.is_dir()
        proc = lc.cli(binary, "purge", input="")
        assert proc.returncode != 0
        assert "confirmation required; use --yes" in proc.stdout + proc.stderr
        assert root.is_dir() and keep.is_file()
        proc = lc.cli(binary, "purge", "--yes")
        assert proc.returncode == 0, proc.stdout + proc.stderr
        lc.wait_gone(root)
        lc.wait_gone(home)


def test_install_rejects_bad_wheel_checksum(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    wheel2 = str(artifacts["wheel2"])
    prepare_release(
        lc,
        V2,
        Path(artifacts["v2"]),
        {wheel2: b"wheel-two"},
        bad_checksums={wheel2},
    )
    root = lc.work / "bad-wheel-root"
    home = lc.work / "bad-wheel-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V2, install_dir=root, home_dir=home)
    assert proc.returncode != 0
    assert "checksum mismatch" in (proc.stdout + proc.stderr).lower()
    assert not lc.binary(root).exists()
    assert not (root / "bin" / wheel2).exists()


def test_install_rejects_missing_listed_wheel_file(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel2 = str(artifacts["wheel2"])
    prepare_release(
        lc,
        V2,
        Path(artifacts["v2"]),
        {wheel2: b"wheel-two"},
        omit_files={wheel2},
    )
    root = lc.work / "missing-wheel-root"
    home = lc.work / "missing-wheel-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V2, install_dir=root, home_dir=home)
    assert proc.returncode != 0
    assert not lc.binary(root).exists()


def test_upgrade_rejects_bad_wheel_and_keeps_current_install(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    wheel2 = str(artifacts["wheel2"])
    prepare_release(lc, V1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    prepare_release(
        lc,
        V2,
        Path(artifacts["v2"]),
        {wheel2: b"wheel-two"},
        bad_checksums={wheel2},
    )
    root = lc.work / "bad-upgrade-root"
    home = lc.work / "bad-upgrade-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, install_dir=root, home_dir=home)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        binary = lc.binary(root)
        proc = lc.cli(
            binary,
            "upgrade",
            "--version",
            V2,
            extra_env={"FLASHCLI_GO_RELEASE_BASE": base},
        )
        assert proc.returncode != 0
        assert "checksum mismatch" in (proc.stdout + proc.stderr).lower()
        assert lc.version(binary) == V1
        assert (root / "bin" / wheel1).is_file()
        assert not (root / "bin" / wheel2).exists()
        assert lc.marker(root)["version"] == V1


def test_upgrade_without_wheel_removes_old_wheel(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, V1, Path(artifacts["v1"]), {wheel1: b"wheel-one"})
    prepare_release(lc, V2, Path(artifacts["v2"]))
    root = lc.work / "legacy-upgrade-root"
    home = lc.work / "legacy-upgrade-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, install_dir=root, home_dir=home)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        binary = lc.binary(root)
        proc = lc.cli(
            binary,
            "upgrade",
            "--version",
            V2,
            extra_env={"FLASHCLI_GO_RELEASE_BASE": base},
        )
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert lc.version(binary) == V2
        assert not (root / "bin" / wheel1).exists()
        assert lc.marker(root)["version"] == V2


def test_install_legacy_release_without_wheel(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    prepare_release(lc, V1, Path(artifacts["v1"]))
    root = lc.work / "legacy-install-root"
    home = lc.work / "legacy-install-home"
    with serve_release(lc.releases) as base:
        proc = lc.install(base, V1, install_dir=root, home_dir=home)
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert lc.version(lc.binary(root)) == V1
    assert not list((root / "bin").glob("flashcli_bundle-*.whl"))
    assert f"FLASHCLI_INSTALL_REF=v{V1}" in lc.install_env(home)


def test_legacy_unmarked_upgrade_replaces_only_binary(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    wheel1 = str(artifacts["wheel1"])
    prepare_release(lc, V2, Path(artifacts["v2"]), {wheel1: b"wheel-two"})
    root = lc.make_dir(lc.work / "unmarked-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    shutil.copy2(Path(artifacts["v1"]), binary)
    stale = bin_dir / wheel1
    stale.write_bytes(b"stale-wheel")
    with serve_release(lc.releases) as base:
        proc = lc.cli(
            binary,
            "upgrade",
            "--version",
            V2,
            extra_env={"FLASHCLI_GO_RELEASE_BASE": base},
        )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert lc.version(binary) == V2
    assert not (bin_dir / MARKER_NAME).exists()
    assert stale.read_bytes() == b"stale-wheel"


def test_invalid_marker_refuses_uninstall(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    root = lc.make_dir(lc.work / "bad-marker-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    shutil.copy2(Path(artifacts["v1"]), binary)
    (bin_dir / MARKER_NAME).write_text("{not-json", encoding="utf-8")
    proc = lc.cli(binary, "uninstall")
    assert proc.returncode != 0
    assert "invalid install marker" in (proc.stdout + proc.stderr)
    assert binary.exists()


def test_legacy_unmarked_uninstall_keeps_data(lc: Lifecycle, artifacts: dict[str, object]) -> None:
    root = lc.make_dir(lc.work / "legacy-uninstall-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    shutil.copy2(Path(artifacts["v1"]), binary)
    home = lc.make_dir(lc.work / "legacy-uninstall-home")
    keep = home / "models" / "keep.txt"
    keep.parent.mkdir(parents=True, exist_ok=True)
    keep.write_text("keep", encoding="utf-8")
    proc = lc.cli(binary, "uninstall", "--yes", extra_env={"FLASHCLI_HOME": str(home)})
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "treating unmarked" in proc.stdout
    lc.wait_gone(binary)
    assert keep.is_file()


def test_uninstall_only_accepts_explicit_y_or_yes_flag(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    root = lc.make_dir(lc.work / "confirm-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    shutil.copy2(Path(artifacts["v1"]), binary)
    home = lc.make_dir(lc.work / "confirm-home")
    keep = home / "models" / "keep.txt"
    keep.parent.mkdir(parents=True, exist_ok=True)
    keep.write_text("keep", encoding="utf-8")
    env = {"FLASHCLI_HOME": str(home)}

    proc = lc.cli(binary, "uninstall", extra_env=env, input="")
    assert proc.returncode != 0
    assert "confirmation required; use --yes" in proc.stdout + proc.stderr
    assert binary.is_file()

    for answer in ("n\n", "\n", "yes\n"):
        proc = lc.cli(binary, "uninstall", extra_env=env, input=answer)
        assert proc.returncode == 0, proc.stdout + proc.stderr
        assert "Aborted" in proc.stdout
        assert binary.is_file()

    proc = lc.cli(binary, "uninstall", extra_env=env, input="y\n")
    assert proc.returncode == 0, proc.stdout + proc.stderr
    lc.wait_gone(binary)
    assert keep.is_file()


def test_legacy_unmarked_purge_refuses_and_keeps_binary(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    root = lc.make_dir(lc.work / "legacy-purge-root")
    bin_dir = lc.make_dir(root / "bin")
    binary = bin_dir / host_executable("flashcli")
    shutil.copy2(Path(artifacts["v1"]), binary)
    home = lc.make_dir(lc.work / "legacy-purge-home")
    keep = home / "models" / "keep.txt"
    keep.parent.mkdir(parents=True, exist_ok=True)
    keep.write_text("keep", encoding="utf-8")
    proc = lc.cli(binary, "purge", extra_env={"FLASHCLI_HOME": str(home)})
    assert proc.returncode != 0
    assert "installer-managed" in (proc.stdout + proc.stderr)
    assert binary.is_file()
    assert keep.is_file()


def test_modelserve_entrypoint_without_flashcli_on_path(
    lc: Lifecycle, artifacts: dict[str, object]
) -> None:
    empty_path = lc.make_dir(lc.work / "empty-path")
    proc = lc.run(
        [str(Path(artifacts["server"])), "modelserve", "--help"],
        extra_env={"PATH": str(empty_path)},
        timeout=60,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
    assert "Usage: flashcli serve" in proc.stdout
