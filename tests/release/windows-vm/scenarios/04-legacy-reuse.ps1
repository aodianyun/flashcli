# Simulates a pre-marker legacy install: a keepalive script that names the
# registered distribution, but no distro.txt ownership marker. Setup must reuse
# the existing distribution and migrate the marker instead of reinstalling.
$ErrorActionPreference = 'Continue'

$stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
$distro = (Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss' |
    ForEach-Object { Get-ItemProperty $_.PSPath } |
    Where-Object { $_.DistributionName -and $_.DistributionName -ne '' } |
    Select-Object -First 1 -ExpandProperty DistributionName)
if (-not $distro) { throw 'no registered WSL distribution to reuse' }
"legacy_distro=$distro"

Remove-Item -LiteralPath (Join-Path $stateDir 'distro.txt') -Force -ErrorAction SilentlyContinue
@"
Set sh = CreateObject("WScript.Shell")
sh.Run "wsl.exe -d $distro -u root systemctl start flashserver", 0, True
sh.Run "wsl.exe -d $distro -u root -e sleep infinity", 0, False
"@ | Set-Content -LiteralPath (Join-Path $stateDir 'wsl-keepalive.vbs') -Encoding ascii

'--- marker before ---'
Test-Path -LiteralPath (Join-Path $stateDir 'distro.txt')

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --progress-file 'C:\flashcli-test\progress-04.txt'
"setup_exit=$LASTEXITCODE"

'--- marker after ---'
if (Test-Path -LiteralPath (Join-Path $stateDir 'distro.txt')) {
    Get-Content -LiteralPath (Join-Path $stateDir 'distro.txt') -Raw
} else {
    '<missing>'
}
'--- distros ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
