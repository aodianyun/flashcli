# Starts an install and requests cancellation from the cancel file while the
# WSL step is running. Setup must exit 2 before later steps. If wsl --import
# already completed, Setup deliberately preserves the imported distro and its
# recovery record for inspection; the scenario verifies that state and cleans
# up its disposable guest.
$ErrorActionPreference = 'Stop'

$rootfs = 'C:\flashcli-test\ubuntu-rootfs.tar.xz'
if (-not (Test-Path -LiteralPath $rootfs)) {
    throw "scenario 06 requires $rootfs (create the checkpoint with New-Environment -UbuntuRootfs)"
}

function Get-DistroNames {
    @(& "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>$null |
        ForEach-Object { ($_ -replace "`0", '').Trim() } |
        Where-Object { $_ })
}

$cancel = 'C:\flashcli-test\cancel-06.txt'
Remove-Item -LiteralPath $cancel -Force -ErrorAction SilentlyContinue
$before = Get-DistroNames

$setup = 'C:\flashcli-test\setup.exe'
$argList = @(
    '--backend', 'wsl',
    '--bin-dir', 'C:\flashcli-test\payload',
    '--distro-rootfs', $rootfs,
    '--cancel-file', $cancel,
    '--progress-file', 'C:\flashcli-test\progress-06.txt'
)
$p = Start-Process -FilePath $setup -ArgumentList $argList -PassThru
Start-Sleep -Seconds 12
New-Item -ItemType File -Force -Path $cancel | Out-Null
"cancel_requested_after=12s pid=$($p.Id)"
if (-not $p.WaitForExit(900000)) { throw 'setup did not exit after cancellation' }
$setupCode = $p.ExitCode
"setup_exit=$setupCode"
Get-Content -LiteralPath 'C:\flashcli-test\progress-06.txt' -Tail 25 -ErrorAction SilentlyContinue
'--- distros ---'
(& "$env:SystemRoot\System32\wsl.exe" --list --verbose 2>&1 | Out-String).Trim()
$after = Get-DistroNames
$added = @($after | Where-Object { $before -notcontains $_ })
if ($added.Count -gt 0) {
    if ($added.Count -ne 1 -or $added[0] -ne 'flashserver_ubuntu') {
        throw "cancelled setup left unexpected distro(s): $($added -join ', ')"
    }
    $statePath = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\wsl-import-state.json'
    if (-not (Test-Path -LiteralPath $statePath)) {
        throw 'cancelled setup left a registered distro without an import recovery record'
    }
    $intent = Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json
    if ($intent.distro -ne 'flashserver_ubuntu' -or $intent.stage -notin @('import-running', 'import-finished')) {
        throw "unexpected import recovery record: distro=$($intent.distro) stage=$($intent.stage)"
    }
    if ($intent.target_path -and -not (Test-Path -LiteralPath $intent.target_path)) {
        throw "import recovery target is missing: $($intent.target_path)"
    }
    $progress = Get-Content -LiteralPath 'C:\flashcli-test\progress-06.txt' -Raw -ErrorAction SilentlyContinue
    if ($progress -match '\[3/8\]') {
        throw 'cancelled setup continued past Ubuntu import'
    }
    "cancel preserved imported distro with recovery record (stage=$($intent.stage))"
    & "$env:SystemRoot\System32\wsl.exe" --unregister flashserver_ubuntu 2>&1 | Out-Null
    Remove-Item -LiteralPath $statePath -Force -ErrorAction SilentlyContinue
    Remove-Item -Path 'HKLM:\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard' -Recurse -Force -ErrorAction SilentlyContinue
}
exit $setupCode
