param(
    [string]$Dest = (Join-Path $env:LOCALAPPDATA "Programs\flashcli-desktop")
)
# Install the optional desktop client from a host-embed package and add a
# Start Menu shortcut. Does not touch the shared runtime.
$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
$Exe = Join-Path $Here "ui\flashcli-desktop.exe"
if (-not (Test-Path $Exe)) { throw "missing $Exe; this embed package has no UI payload" }
New-Item -ItemType Directory -Force -Path $Dest | Out-Null
Copy-Item $Exe (Join-Path $Dest "flashcli-desktop.exe") -Force
$Shell = New-Object -ComObject WScript.Shell
$Shortcut = $Shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath("Programs")) "flashcli Desktop.lnk"))
$Shortcut.TargetPath = (Join-Path $Dest "flashcli-desktop.exe")
$Shortcut.Save()
Write-Host "installed flashcli-desktop into $Dest"
