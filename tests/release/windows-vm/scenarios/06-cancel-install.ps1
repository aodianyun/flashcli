# Starts an install and requests cancellation from the cancel file while the
# WSL step is running. Setup must exit 2 and leave no half-registered distro.
$ErrorActionPreference = 'Continue'

$cancel = 'C:\flashcli-test\cancel-06.txt'
Remove-Item -LiteralPath $cancel -Force -ErrorAction SilentlyContinue

$setup  = 'C:\flashcli-test\setup.exe'
$argList = @(
    '--backend', 'wsl',
    '--bin-dir', 'C:\flashcli-test\payload',
    '--distro-rootfs', 'C:\flashcli-test\ubuntu-rootfs.tar.xz',
    '--cancel-file', $cancel,
    '--progress-file', 'C:\flashcli-test\progress-06.txt'
)
$p = Start-Process -FilePath $setup -ArgumentList $argList -PassThru
Start-Sleep -Seconds 12
New-Item -ItemType File -Force -Path $cancel | Out-Null
"cancel_requested_after=12s pid=$($p.Id)"
$p.WaitForExit(900000) | Out-Null
$setupCode = $p.ExitCode
"setup_exit=$setupCode"
Get-Content -LiteralPath 'C:\flashcli-test\progress-06.txt' -Tail 25 -ErrorAction SilentlyContinue
'--- distros ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
exit $setupCode
