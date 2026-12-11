# Uninstalls the Windows-side integration while preserving WSL and logs, then
# removes only the client API URL with --purge-settings.
$ErrorActionPreference = 'Stop'

$stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
$name = (Get-Content (Join-Path $stateDir 'distro.txt') -Raw).Trim()
if (-not $name) { throw 'distro.txt is empty; scenario 07 needs an installed distro' }
'--- state before ---'
Get-ChildItem -LiteralPath $stateDir -ErrorAction SilentlyContinue |
    Select-Object Name, Length | Format-Table -AutoSize | Out-String
'--- distros before ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()

& 'C:\flashcli-test\setup.exe' --backend wsl --uninstall --purge-settings `
    --progress-file 'C:\flashcli-test\progress-07.txt'
$code = $LASTEXITCODE
"setup_exit=$code"
if ($code -ne 0) { exit $code }

'--- state after ---'
Get-ChildItem -LiteralPath $stateDir -ErrorAction SilentlyContinue |
    Select-Object Name, Length | Format-Table -AutoSize | Out-String
'--- distros after ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
'--- leftover scheduled tasks ---'
Get-ScheduledTask -TaskName 'Flashcli*' -ErrorAction SilentlyContinue |
    Select-Object TaskName, State | Format-Table -AutoSize | Out-String

if (Test-Path -LiteralPath (Join-Path $stateDir 'api-url.txt')) {
    throw '--purge-settings did not remove api-url.txt'
}
if (-not (Test-Path -LiteralPath (Join-Path $stateDir 'distro.txt'))) {
    throw '--purge-settings removed the WSL ownership marker'
}
if (-not (Test-Path -LiteralPath (Join-Path $stateDir 'logs'))) {
    throw '--purge-settings removed the diagnostic logs'
}
$registered = @(& "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>$null | Where-Object { $_ })
if ($registered -notcontains $name) {
    throw "uninstall removed the WSL distro $name; it must be preserved"
}
"uninstall_purge_verified=$name"
