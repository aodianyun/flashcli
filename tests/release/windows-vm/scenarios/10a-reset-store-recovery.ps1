# Clears the unresolved Store recovery state left by the timed-out WinGet run.
# The documented path is --reset-wsl-recovery --confirm-store-idle after the
# store deployment is confirmed idle.
$ErrorActionPreference = 'Continue'

'--- installer processes before reset ---'
Get-Process -Name winget, AppInstallerCLI -ErrorAction SilentlyContinue |
    Select-Object Id, ProcessName, StartTime | Format-Table -AutoSize | Out-String
Get-Process -Name winget -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 3
'--- installer processes after kill ---'
Get-Process -Name winget, AppInstallerCLI -ErrorAction SilentlyContinue |
    Select-Object Id, ProcessName, StartTime | Format-Table -AutoSize | Out-String

& 'C:\flashcli-test\setup.exe' --backend wsl --reset-wsl-recovery --confirm-store-idle `
    --progress-file 'C:\flashcli-test\progress-10a.txt'
"setup_exit=$LASTEXITCODE"

'--- user recovery record ---'
$state = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\wsl-install-state.json'
if (Test-Path -LiteralPath $state) { Get-Content -LiteralPath $state -Raw } else { '<none>' }
'--- machine guard ---'
$key = 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard'
$v = Get-ItemProperty -Path $key -Name State -ErrorAction SilentlyContinue
if ($v) { $v.State } else { '<none>' }
