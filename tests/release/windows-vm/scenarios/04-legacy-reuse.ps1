# Simulates a pre-marker legacy install: a keepalive script that names the
# registered distribution, but no distro.txt ownership marker. Setup must reuse
# the existing distribution and migrate the marker instead of reinstalling.
$ErrorActionPreference = 'Stop'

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
$code = $LASTEXITCODE
"setup_exit=$code"
if ($code -ne 0) { exit $code }

'--- marker after ---'
$markerPath = Join-Path $stateDir 'distro.txt'
if (-not (Test-Path -LiteralPath $markerPath)) {
    throw 'setup reused the legacy distribution but did not migrate distro.txt'
}
$marker = (Get-Content -LiteralPath $markerPath -Raw).Trim()
Get-Content -LiteralPath $markerPath -Raw
if ($marker -ne $distro) {
    throw "distro.txt contains '$marker'; expected the reused legacy distro '$distro'"
}
'--- distros ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
"legacy_reuse_verified=$marker"
