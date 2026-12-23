# Layer-3 fast matrix for the standalone CLI lifecycle (install/upgrade/uninstall).
# Runs on the Windows release host before the clean-VM smoke.
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
Set-Location $root
New-Item -ItemType Directory -Force -Path (Join-Path $root 'dist\test-reports') | Out-Null
$bundleSrc = Join-Path $root 'flashcli-bundle\src'
if ($env:PYTHONPATH) {
    $env:PYTHONPATH = "$bundleSrc;$env:PYTHONPATH"
} else {
    $env:PYTHONPATH = $bundleSrc
}
& python -c 'import pytest, pytest_timeout' 2>$null
if ($LASTEXITCODE -ne 0) {
    & python -m pip install --quiet --disable-pip-version-check pytest pytest-timeout
    if ($LASTEXITCODE -ne 0) { throw 'failed to bootstrap pytest/pytest-timeout for the CLI install matrix' }
}
$junit = Join-Path $root 'dist\test-reports\cli-install-matrix-windows.xml'
& python -m pytest `
    tests/e2e/cli_install/test_cli_install.py `
    tests/e2e/cli_install/test_windows_install_script.py `
    -q "--junitxml=$junit"
exit $LASTEXITCODE
