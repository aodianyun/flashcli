"""PowerShell 5.1 parser acceptance for the standalone Windows installer."""

from __future__ import annotations

import subprocess

from support.paths import ROOT


def test_install_ps1_parses_with_windows_powershell() -> None:
    script = str(ROOT / "install.ps1")
    command = (
        "$err=$null; [void][System.Management.Automation.Language.Parser]::ParseFile("
        f"'{script}',[ref]$null,[ref]$err); "
        "if($err){$err|ForEach-Object{$_.Message};exit 1}"
    )
    proc = subprocess.run(
        ["powershell.exe", "-NoProfile", "-Command", command],
        capture_output=True,
        text=True,
        timeout=60,
    )
    assert proc.returncode == 0, proc.stdout + proc.stderr
