# Rewrites the recovery record left by 03a to a safe-to-retry stage and asserts
# that Setup continues instead of refusing the explicit install directory.
$ErrorActionPreference = 'Continue'

$sid = ([Security.Principal.WindowsIdentity]::GetCurrent()).User.Value
$now = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ss.fffffffZ')
$dir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
$path = Join-Path $dir 'wsl-install-state.json'
$record = Get-Content -LiteralPath $path -Raw | ConvertFrom-Json
$record.stage = 'preflight-failed'
$record.updated_at = $now
$record | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $path -Encoding ascii

$key = 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard'
$guard = Get-ItemProperty -Path $key -Name State | Select-Object -ExpandProperty State |
    ConvertFrom-Json
$guard.stage = 'preflight-failed'
$guard.updated_at = $now
Set-ItemProperty -Path $key -Name State -Type String -Value ($guard | ConvertTo-Json -Compress)

"recovery records rewritten: target=$sid stage=preflight-failed"
& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --progress-file 'C:\flashcli-test\progress-03b.txt'
"setup_exit=$LASTEXITCODE"
exit $LASTEXITCODE
