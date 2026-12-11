# Creates an unresolved WSL recovery record and asserts that Setup refuses to
# continue. Run from the interactive guest task (see GuestLib.ps1).
$ErrorActionPreference = 'Continue'

$sid   = ([Security.Principal.WindowsIdentity]::GetCurrent()).User.Value
$runId = [guid]::NewGuid().ToString('N')
$now   = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ss.fffffffZ')
$dir   = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
New-Item -ItemType Directory -Force -Path $dir | Out-Null

[ordered]@{
    version    = 1
    run_id     = $runId
    target_sid = $sid
    stage      = 'official-running'
    started_at = $now
    updated_at = $now
} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dir 'wsl-install-state.json') -Encoding ascii

$key = 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard'
New-Item -Path $key -Force | Out-Null
Set-ItemProperty -Path $key -Name State -Type String -Value (
    [ordered]@{
        version    = 1
        run_id     = $runId
        target_sid = $sid
        stage      = 'official-running'
        updated_at = $now
    } | ConvertTo-Json -Compress)

"recovery records: user=$sid run=$runId stage=official-running"
& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --progress-file 'C:\flashcli-test\progress-03a.txt'
"setup_exit=$LASTEXITCODE"
exit $LASTEXITCODE
