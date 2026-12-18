"""Static policy checks for disposable test environments and cleanup."""

from __future__ import annotations

import re

from support.paths import ROOT


def _read(rel: str) -> str:
    return (ROOT / rel).read_text(encoding="utf-8")


def test_release_build_does_not_embed_install_smoke() -> None:
    text = _read("scripts/build_release.sh")
    assert "--install-smoke" not in text
    assert "-InstallSmoke" not in text
    assert "linux_package.sh" in text
    assert "windows_package.ps1" in text


def test_linux_package_smoke_is_disposable_and_cleans_up() -> None:
    text = _read("tests/release/linux_package.sh")
    assert "flashserver_test_*" in text
    assert "FLASHCLI_DISPOSABLE_HOST" in text
    assert "trap cleanup EXIT" in text
    assert "cleanup_smoke" in text
    assert '"cleanup_ok": True' in text


def test_windows_install_smoke_has_failure_cleanup_and_audit_fields() -> None:
    text = _read("tests/release/windows_package.ps1")
    assert "finally {" in text
    assert "SmokePrimaryError" in text
    assert "cleanup_ok = $true" in text
    assert "host_install_override" in text
    assert "Restore the user's client state" in text
    assert "cleanup failed" in text
    assert "Export-ScheduledTask" in text
    assert "New-NetFirewallRule" in text
    assert "restart host agent task failed" in text
    assert "Invoke-SchtasksQuiet" in text
    assert "flashserver-agent\\.(ps1|vbs)" in text
    assert "cannot clear client state before install" in text


def test_install_smoke_wrapper_uses_disposable_22_04_and_cleanup() -> None:
    text = _read("scripts/test_install_smoke.ps1")
    assert '{ "flashserver_test_ubuntu22" }' in text
    assert 'Ubuntu-22.04" -or' in text
    assert "finally {" in text
    assert "linuxSmokeStarted" in text
    assert "FLASHCLI_WINDOWS_INSTALL_SMOKE_VM" in text


def test_windows_package_builds_both_installer_flavors() -> None:
    text = _read("tests/release/windows_package.ps1")
    assert "flashcli-desktop-setup-windows-amd64.exe" in text
    assert "flashcli-desktop-setup-windows-wsl-amd64.exe" in text
    assert "windows-wsl-package.json" in text
    assert "clean-no-wsl-v3" in text
    assert "wsl-ready-logon" in text
    assert "native Windows installer smoke requires FLASHCLI_WINDOWS_INSTALL_SMOKE_VM" in text
    smoke = _read("tests/release/windows-vm/scenarios/11-installer-smoke.ps1")
    assert "$flavor -eq 'native'" in smoke
    assert "must not touch WSL" in smoke
    assert "native runtime, current-user logon entry, and autostart marker" in smoke
    assert "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run" in smoke or "HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Run" in smoke


def test_windows_installers_offer_cross_flavor_uninstall() -> None:
    native = _read("installer/windows/flashcli-native.iss")
    wsl = _read("installer/windows/flashcli-desktop.iss")
    assert "PrivilegesRequired=lowest" in native
    assert "{localappdata}\\Programs\\flashcli-server" in native
    assert "OtherNativeProductInstalled" in native
    assert "FindOtherFlavor" in native
    assert "FindNativeFlavor" in wsl
    assert "PrepareToInstall" in wsl
    assert "--backend native --purge-models --purge-settings --remove-cli" in wsl
    assert "--backend wsl --purge-models --purge-settings --purge-distro --remove-cli" in native


def test_test_fixtures_separate_cache_from_mutable_home() -> None:
    text = _read("tests/conftest.py")
    assert 'ROOT / "dist" / "cache" / "acceptance"' in text
    assert "def home(tmp_path: Path)" in text
    assert "def acceptance_cache()" in text
    assert 'FLASHCLI_HOME": str(home / "home")' in text
    assert 'UV_CACHE_DIR": str(acceptance_cache / "uv")' in text
    assert "/tmp/flashcli-acceptance" not in text


def test_windows_e2e_reuses_cache_and_cleans_derived_state() -> None:
    text = _read("tests/e2e/windows/test_python_infer.py")
    assert "FLASHCLI_ACCEPTANCE_HOME" in text
    assert "windows-e2e" in text
    assert 'UV_CACHE_DIR": str(_acceptance_cache() / "uv")' in text
    assert "shutil.rmtree(stale" in text


def test_scheduler_acceptance_defaults_to_cache_root() -> None:
    text = _read("tests/e2e/scheduler/scheduler_public.py")
    assert 'Path.home() / ".flashcli" / "scheduler-acceptance"' not in text
    assert 'ROOT / "dist" / "cache" / "acceptance"' in text
    assert "HOME_MARKER" in text
    assert "FLASHCLI_SCHEDULER_FRESH" in text
    assert "missing ownership marker" in text


def test_desktop_scripts_require_explicit_disposable_target() -> None:
    ui = _read("tests/e2e/desktop/verify_desktop_ui.ps1")
    wrapper = _read("tests/e2e/desktop/run_desktop_acceptance.ps1")
    assert "FLASHCLI_DESKTOP_WSL_DISTRO" in ui
    assert "FLASHCLI_DESKTOP_WSL_HOME" in ui
    assert re.search(r"wsl(?:\.exe)?\s+-d\s+flashserver_ubuntu", ui) is None
    assert "FLASHCLI_DESKTOP_TEST_ROOT" in wrapper
    assert "FLASHCLI_DESKTOP_WSL_DISTRO" in wrapper
    assert "FLASHCLI_ALLOW_HOST_DESKTOP" in wrapper
