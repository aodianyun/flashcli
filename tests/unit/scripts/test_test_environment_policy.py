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
    assert "build_go.sh" not in text
    assert "install_smoke" in text
    assert "--collect-only" in text


def test_release_upload_and_verification_never_rebuild_the_validated_snapshot() -> None:
    text = _read("scripts/release_go.sh")
    assert "--upload requires --no-build" in text
    assert "--verify-artifacts requires --no-build" in text


def test_unix_install_helpers_normalize_git_bash_to_windows_assets() -> None:
    install = _read("install.sh")
    verify = _read("scripts/verify_release.sh")
    assert "mingw*|msys*|cygwin*" in install
    assert "bin_name=flashcli.exe" in install
    assert 'asset="${asset}.exe"' in install
    assert "mingw*|msys*|cygwin*" in verify
    assert "flashcli.exe" in verify
    assert "PYTHONUTF8=1" in verify and "chcp.com 65001" in verify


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
    # Host smoke is never clean release evidence, even without the env override.
    assert "$HostInstallOverride = $true" in text
    assert "[switch]$SmokeOnly" in text
    assert "Read-SmokeOnlyRecord" in text
    guest = _read("tests/release/windows-vm/scripts/GuestLib.ps1")
    assert "Verb RunAs" not in guest
    assert "elevated_runner.py" in guest
    assert "hyperv-vm-acceptance" in guest
    acceptance = _read("tests/release/windows-vm/scripts/run-acceptance.ps1")
    assert "finally {" in acceptance
    assert "Restore-VMCheckpoint.ps1" in acceptance
    assert "Stop-VM" in acceptance


def test_linux_package_records_and_rejects_host_override_evidence() -> None:
    script = _read("tests/release/linux_package.sh")
    release = _read("scripts/release_go.sh")
    assert '"host_install_override": bool(int(host_override))' in script
    assert 'packages[p.get("name")] = (p, record)' in release
    assert 'owner.get("cleanup_ok") is not True' in release
    assert "owner.get(\"host_install_override\") is True" in release
    assert "curl --noproxy '*' -fsS" in script


def test_release_upload_requires_the_complete_published_asset_set() -> None:
    release = _read("scripts/release_go.sh")
    assert "upload requires the complete published asset set" in release
    for asset in (
        "flashcli-linux-amd64",
        "flashcli-linux-arm64",
        "flashcli-windows-amd64.exe",
        "flashcli-desktop-linux-amd64.deb",
        "flashcli-desktop-linux-arm64.deb",
        "flashcli-desktop-setup-windows-amd64.exe",
        "flashcli-desktop-setup-windows-wsl-amd64.exe",
        "flashserver-embed-linux-amd64.tar.gz",
        "flashserver-embed-linux-arm64.tar.gz",
        "flashserver-embed-windows-amd64.zip",
    ):
        assert asset in release


def test_release_and_install_smoke_have_one_runner_entry() -> None:
    assert not (ROOT / "scripts" / "run_release_checks.ps1").exists()
    assert not (ROOT / "scripts" / "test_install_smoke.ps1").exists()
    runner = _read("scripts/test.py")
    assert "should_delegate_to_elevated_worker" not in runner
    assert "submit_workflow(" in runner
    profiles = _read("tests/profiles.json")
    assert '"admin"' in profiles and '"root"' in profiles


def test_windows_package_builds_both_installer_flavors() -> None:
    text = _read("tests/release/windows_package.ps1")
    assert "flashcli-desktop-setup-windows-amd64.exe" in text
    assert "flashcli-desktop-setup-windows-wsl-amd64.exe" in text
    assert "windows-wsl-package.json" in text
    assert "clean-no-wsl-v3" in text
    assert "wsl-ready-logon" in text
    smoke_driver = _read("tests/release/windows-vm/scripts/run-installer-smoke.ps1")
    assert "Stop-VM -Name $VMName -TurnOff -Force" in smoke_driver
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
    assert "--backend native --purge-models --purge-settings" in wsl
    assert "--remove-cli" not in wsl
    assert "--backend wsl --purge-models --purge-settings --purge-distro --remove-cli" in native
    # Never elevate an uninstaller recorded in HKCU/user-writable storage.
    assert "RegQueryStringValue(HKLM, Keys[I], 'UninstallString'" in native
    assert "CleanupPreviousFlavor" in wsl and "CleanupPreviousFlavor" in native
    assert "ShellExecAsOriginalUser('open'" in wsl
    assert "ShellExecAsOriginalUser('open', CleanupHelper" in wsl
    assert "powershell.exe" in wsl and "powershell.exe" in native
    assert "-Exe \"' +" in wsl and "-Exe \"' +" in native
    assert "OtherUninstaller" in wsl and "OtherUninstaller" in native
    assert "ShellExec('runas', ExpandConstant('{sys}\\WindowsPowerShell\\v1.0\\powershell.exe')" in native
    assert "ExtractTemporaryFile('flashserver-setup-windows-amd64.exe')" in native
    assert "ExtractTemporaryFile('flashserver-setup-windows-amd64.exe')" in wsl
    assert "ProgressTail(" in native and "ProgressTail(" in wsl
    # The elevated WSL installer runs the old per-user uninstaller with the
    # original token; its completion/progress files therefore live in the
    # user-writable state log directory, not Inno's ACL-protected {tmp}.
    assert "CleanupDir := StateDir + '\\logs'" in native
    assert "CleanupDir := StateDir + '\\logs'" in wsl
    assert "ProgressPage.SetProgress(" in native and "ProgressPage.SetProgress(" in wsl
    assert "Exec(OtherUninstaller" not in wsl
    assert "Exec(OtherUninstaller" not in native
    assert "if not SetupOK then" in native


def test_test_fixtures_separate_cache_from_mutable_home() -> None:
    conftest = _read("tests/conftest.py")
    acceptance = _read("tests/support/acceptance.py")
    assert 'ROOT / "dist" / "cache" / "acceptance"' in conftest
    assert "def home(tmp_path: Path)" in conftest
    assert "def acceptance_cache()" in conftest
    assert 'FLASHCLI_HOME": str(home / "home")' in acceptance
    assert 'UV_CACHE_DIR": str(acceptance_cache / "uv")' in acceptance
    assert "/tmp/flashcli-acceptance" not in conftest + acceptance


def test_windows_e2e_reuses_cache_and_cleans_derived_state() -> None:
    text = _read("tests/e2e/windows/test_python_infer.py")
    assert "FLASHCLI_ACCEPTANCE_HOME" in text
    assert "windows-e2e" in text
    assert 'UV_CACHE_DIR": str(_acceptance_cache() / "uv")' in text
    assert "shutil.rmtree(stale" in text


def test_wsl_template_sanitizer_preserves_rust_before_removing_homes() -> None:
    text = _read("scripts/test_wsl_support.py")
    move_cargo = text.index('mv \\"$home/.cargo\\" /root/.cargo')
    move_rustup = text.index('mv \\"$home/.rustup\\" /root/.rustup')
    erase_homes = text.index("find /home -mindepth 1 -maxdepth 1 -exec rm -rf")
    assert move_cargo < erase_homes
    assert move_rustup < erase_homes
    assert "rm -f /root/.cargo/credentials /root/.cargo/credentials.toml" in text


def test_scheduler_acceptance_defaults_to_cache_root() -> None:
    text = _read("tests/e2e/scheduler/scheduler_public.py")
    # WSL /mnt is 9p; large runtime venv walks must stay on the distro ext4.
    assert 'ROOT.as_posix().startswith("/mnt/")' in text
    assert 'Path.home() / ".flashcli" / "scheduler-acceptance"' in text
    assert 'ROOT / "dist" / "cache" / "acceptance"' in text
    assert "HOME_MARKER" in text
    assert "FLASHCLI_SCHEDULER_FRESH" in text
    assert "missing ownership marker" in text


def test_windows_scheduler_acceptance_defaults_to_cache_root() -> None:
    text = _read("tests/e2e/scheduler/scheduler_windows.py")
    assert 'Path.home() / ".flashcli" / "scheduler-acceptance"' not in text
    assert 'ROOT / "dist" / "cache" / "acceptance"' in text
    assert "HOME_MARKER" in text
    assert "FLASHCLI_SCHEDULER_FRESH" in text
    assert "missing ownership marker" in text
    assert "os.name != \"nt\"" in text


def test_desktop_scripts_require_explicit_disposable_target() -> None:
    ui = _read("tests/e2e/desktop/verify_desktop_ui.ps1")
    wrapper = _read("tests/e2e/desktop/run_desktop_acceptance.ps1")
    assert "FLASHCLI_DESKTOP_WSL_DISTRO" in ui
    assert "FLASHCLI_DESKTOP_WSL_HOME" in ui
    assert re.search(r"wsl(?:\.exe)?\s+-d\s+flashserver_ubuntu", ui) is None
    assert "FLASHCLI_DESKTOP_TEST_ROOT" in wrapper
    assert "FLASHCLI_DESKTOP_WSL_DISTRO" in wrapper
    assert "FLASHCLI_ALLOW_HOST_DESKTOP" in wrapper
