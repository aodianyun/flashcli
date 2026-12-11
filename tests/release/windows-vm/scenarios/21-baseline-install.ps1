# Bootstrap install used by New-Environment.ps1. Uses the local Ubuntu rootfs
# when it was staged, so the baseline does not depend on the Microsoft Store.
$ErrorActionPreference = 'Continue'

$arguments = @(
    '--backend', 'wsl',
    '--bin-dir', 'C:\flashcli-test\payload',
    '--agent',
    '--progress-file', 'C:\flashcli-test\progress-baseline.txt'
)
if (Test-Path -LiteralPath 'C:\flashcli-test\ubuntu-rootfs.tar.xz') {
    $arguments += @('--distro-rootfs', 'C:\flashcli-test\ubuntu-rootfs.tar.xz')
}

& 'C:\flashcli-test\setup.exe' @arguments
"setup_exit=$LASTEXITCODE"
exit $LASTEXITCODE
