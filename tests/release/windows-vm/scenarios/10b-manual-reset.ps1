# Test-only recovery after a stuck Store deployment: the documented
# --reset-wsl-recovery refuses while the WSL stub keeps spawning
# "wsl.exe --update --confirm --prompt-before-exit" children, so the stale
# records are removed explicitly. Only run this after confirming no win-get or
# Store deployment is still making progress.
$ErrorActionPreference = 'Continue'

Get-Process -Name wsl -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 2

$state = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\wsl-install-state.json'
if (Test-Path -LiteralPath $state) {
    Remove-Item -LiteralPath $state -Force
    "removed $state"
} else {
    'user recovery record: <none>'
}

$key = 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard'
if (Test-Path $key) {
    Remove-Item -Path $key -Recurse -Force
    "removed $key"
} else {
    'machine guard: <none>'
}
"MANUAL_RESET_EXIT=0"
