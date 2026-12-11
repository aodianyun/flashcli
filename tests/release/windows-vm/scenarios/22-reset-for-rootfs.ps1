# Converts an installed guest into the "WSL runtime ready, no distro" state used
# by the isolation scenarios. The host copies the rootfs afterwards.
$ErrorActionPreference = 'Continue'

$wsl = "$env:SystemRoot\System32\wsl.exe"
foreach ($entry in @(& $wsl --list --quiet 2>&1)) {
    $name = ($entry -replace "`0", '').Trim().TrimStart('*').Trim()
    if ($name) { & $wsl --unregister $name | Out-Null }
}

Get-ScheduledTask -TaskName 'flashserver*' -ErrorAction SilentlyContinue |
    Unregister-ScheduledTask -Confirm:$false
Get-Process -Name 'flashserver-agent' -ErrorAction SilentlyContinue | Stop-Process -Force

$stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
foreach ($file in @('distro.txt', 'wsl-install-state.json', 'wsl-keepalive.vbs', 'api-url.txt')) {
    Remove-Item -LiteralPath (Join-Path $stateDir $file) -Force -ErrorAction SilentlyContinue
}
Remove-Item -Path 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard' `
    -Recurse -Force -ErrorAction SilentlyContinue

"distros_remaining=$(@(& $wsl --list --quiet 2>&1 | Where-Object { $_ }).Count)"
exit 0
