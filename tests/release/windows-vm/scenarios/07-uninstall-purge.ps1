# Uninstalls the Windows-side integration while preserving WSL and logs, then
# removes only the client API URL with --purge-settings.
$ErrorActionPreference = 'Continue'

$stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
'--- state before ---'
Get-ChildItem -LiteralPath $stateDir -ErrorAction SilentlyContinue |
    Select-Object Name, Length | Format-Table -AutoSize | Out-String
'--- distros before ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()

& 'C:\flashcli-test\setup.exe' --backend wsl --uninstall --purge-settings `
    --progress-file 'C:\flashcli-test\progress-07.txt'
"setup_exit=$LASTEXITCODE"

'--- state after ---'
Get-ChildItem -LiteralPath $stateDir -ErrorAction SilentlyContinue |
    Select-Object Name, Length | Format-Table -AutoSize | Out-String
'--- distros after ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
'--- leftover scheduled tasks ---'
Get-ScheduledTask -TaskName 'Flashcli*' -ErrorAction SilentlyContinue |
    Select-Object TaskName, State | Format-Table -AutoSize | Out-String
