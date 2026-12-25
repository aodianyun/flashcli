# Clean-VM acceptance for the standalone flashcli Windows installer.
#
# Usage (elevated, clean VM checkpoint restored before and after):
#   $env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM = 'FLASHTEST-VHD'
#   powershell -ExecutionPolicy Bypass -File tests/release/cli_install_smoke_windows.ps1
#
# The step consumes dist/go/flashcli-windows-amd64.exe + flashserver-windows-amd64.exe
# built by install_smoke's go-assets step, builds the real bundle wheel from the
# current checkout, and serves those real artifacts inside the guest on loopback.
param(
    [string]$VMName = '',
    [string]$Checkpoint = 'clean-no-wsl-v3',
    [string]$GoDist = '',
    [string]$OutputJson = '',
    [string]$EvidenceDir = '',
    [int]$TimeoutSec = 1200
)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$harness = Join-Path $PSScriptRoot 'windows-vm'
. (Join-Path $harness 'scripts\GuestLib.ps1')
if (-not $VMName) { $VMName = [string]$env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM }
if (-not $VMName) { throw 'CLI clean-VM smoke requires FLASHCLI_WINDOWS_INSTALL_SMOKE_VM (or -VMName) pointing at the clean no-WSL VM' }
if (-not $GoDist) { $GoDist = Join-Path $root 'dist\go' }
$GoDist = (Resolve-Path -LiteralPath $GoDist).Path
if (-not $OutputJson) { $OutputJson = Join-Path $root 'dist\cli-install-smoke-windows.json' }
if (-not $EvidenceDir) { $EvidenceDir = Join-Path $root 'dist\cli-install-smoke-evidence' }
if (-not (Test-Path -LiteralPath (Join-Path $GoDist 'flashcli-windows-amd64.exe'))) {
    throw "missing built CLI asset in $GoDist (run scripts/build_go.sh first)"
}
if (-not (Test-Path -LiteralPath (Join-Path $GoDist 'flashserver-windows-amd64.exe'))) {
    throw "missing built flashserver asset in $GoDist (run scripts/build_go.sh first)"
}
$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'CLI clean-VM smoke requires an elevated shell (Hyper-V + guest installer verification)'
}
if (-not (Get-VM -Name $VMName -ErrorAction SilentlyContinue)) { throw "VM not found: $VMName" }
if (-not (Get-VMCheckpoint -VMName $VMName -Name $Checkpoint -ErrorAction SilentlyContinue)) {
    throw "checkpoint '$Checkpoint' not found on $VMName"
}

$versionLine = Select-String -Path (Join-Path $root 'pyproject.toml') -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1
if (-not $versionLine) { throw 'cannot read version from pyproject.toml' }
$version = [string]$versionLine.Matches[0].Groups[1].Value
$asset = 'flashcli-windows-amd64.exe'
$serverAsset = 'flashserver-windows-amd64.exe'
$binaryPath = Join-Path $GoDist $asset
$serverPath = Join-Path $GoDist $serverAsset
$binarySha = (Get-FileHash -LiteralPath $binaryPath -Algorithm SHA256).Hash.ToLowerInvariant()
$serverSha = (Get-FileHash -LiteralPath $serverPath -Algorithm SHA256).Hash.ToLowerInvariant()

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$runEvidence = Join-Path $EvidenceDir ("cli-install-smoke-$VMName-$stamp")
New-Item -ItemType Directory -Force -Path $runEvidence | Out-Null
$tracePath = Join-Path $runEvidence 'driver.log'
function Trace([string]$message) {
    Add-Content -LiteralPath $tracePath -Value ("{0} {1}" -f (Get-Date -Format 'o'), $message) -Encoding UTF8
}

$smokeError = $null
$guestExit = 1
$guestLog = ''
$cleanupErrors = @()
$recoveredRunningVM = $false
$wheelName = ''
$wheelSha = ''
$staging = Join-Path $env:TEMP ('flashcli-cli-smoke-' + [guid]::NewGuid().ToString('N'))
try {
    Trace "start vm=$VMName checkpoint=$Checkpoint version=$version"
    $leftoverVm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
    if ($leftoverVm -and $leftoverVm.State -eq 'Running') {
        Trace 'recover-leftover-running-vm'
        Stop-VM -Name $VMName -TurnOff -Force -ErrorAction Stop
        $recoverDeadline = (Get-Date).AddMinutes(2)
        while ((Get-VM -Name $VMName).State -ne 'Off') {
            if ((Get-Date) -gt $recoverDeadline) { throw "leftover VM $VMName did not stop" }
            Start-Sleep -Seconds 1
        }
        $recoveredRunningVM = $true
    }
    $releaseStage = Join-Path (Join-Path $staging 'release') "v$version"
    New-Item -ItemType Directory -Force -Path $releaseStage | Out-Null
    $wheelDest = $releaseStage
    $existingWheels = @(Get-ChildItem -LiteralPath $GoDist -Filter 'flashcli_bundle-*.whl' -File -ErrorAction SilentlyContinue)
    if ($existingWheels.Count -eq 1) {
        $wheelPath = Join-Path $wheelDest $existingWheels[0].Name
        Copy-Item -LiteralPath $existingWheels[0].FullName -Destination $wheelPath -Force
    } elseif ($existingWheels.Count -gt 1) {
        throw "expected at most one bundle wheel in $GoDist, got $($existingWheels.Count)"
    } else {
        . (Join-Path $root 'scripts\bundle_wheel.ps1')
        $wheelPath = Build-BundleWheel -SourceDir (Join-Path $root 'flashcli-bundle') -DestDir $wheelDest
        $wheelPath = [string]$wheelPath
    }
    if (-not (Test-Path -LiteralPath $wheelPath)) { throw "bundle wheel not available: $wheelPath" }
    $wheelName = Split-Path $wheelPath -Leaf
    $wheelSha = (Get-FileHash -LiteralPath $wheelPath -Algorithm SHA256).Hash.ToLowerInvariant()
    Copy-Item -LiteralPath $binaryPath -Destination (Join-Path $wheelDest $asset) -Force
    Copy-Item -LiteralPath $serverPath -Destination (Join-Path $staging $serverAsset) -Force
    Copy-Item -LiteralPath (Join-Path $root 'install.ps1') -Destination (Join-Path $staging 'install.ps1') -Force
    Copy-Item -LiteralPath (Join-Path $harness 'scripts\cli-smoke-http.ps1') -Destination (Join-Path $staging 'http.ps1') -Force
    $sums = @(
        "$binarySha  $asset",
        "$wheelSha  $wheelName"
    ) -join "`n"
    [IO.File]::WriteAllText((Join-Path $wheelDest 'sha256sums.txt'), $sums + "`n", (New-Object Text.UTF8Encoding($false)))
    $config = [ordered]@{
        version = $version
        wheel = $wheelName
        server = $serverAsset
        port = 18083
    }
    [IO.File]::WriteAllText((Join-Path $staging 'config.json'), ($config | ConvertTo-Json -Depth 3) + "`n", (New-Object Text.UTF8Encoding($false)))

    Trace 'restore-checkpoint'
    & (Join-Path $harness 'scripts\Restore-VMCheckpoint.ps1') -VMName $VMName -Name $Checkpoint -NoStart | Out-Null
    Trace 'start-vm'
    Start-VM -Name $VMName | Out-Null
    $boot = Wait-GuestReady -VMName $VMName -TimeoutSec 900
    Trace "guest-ready boot=$boot"
    Wait-GuestInteractive -VMName $VMName -TimeoutSec 600 | Out-Null
    Start-Sleep -Seconds 4

    $guestBase = 'C:\flashcli-test\cli-smoke'
    $session = New-GuestSession -VMName $VMName
    try {
        Invoke-Command -Session $session -ScriptBlock {
            param($Base)
            if (Test-Path -LiteralPath $Base) { Remove-Item -LiteralPath $Base -Recurse -Force -ErrorAction SilentlyContinue }
            New-Item -ItemType Directory -Force -Path (Join-Path $Base 'release') | Out-Null
        } -ArgumentList $guestBase
        $guestRelease = "$guestBase\release\v$version"
        Invoke-Command -Session $session -ScriptBlock {
            param($Dir, $Base)
            New-Item -ItemType Directory -Force -Path $Dir, $Base | Out-Null
        } -ArgumentList $guestRelease, $guestBase
        Copy-Item -ToSession $session -LiteralPath (Join-Path $releaseStage $asset) -Destination "$guestRelease\$asset" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $releaseStage $wheelName) -Destination "$guestRelease\$wheelName" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $releaseStage 'sha256sums.txt') -Destination "$guestRelease\sha256sums.txt" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $staging $serverAsset) -Destination "$guestBase\$serverAsset" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $staging 'install.ps1') -Destination "$guestBase\install.ps1" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $staging 'http.ps1') -Destination "$guestBase\http.ps1" -Force
        Copy-Item -ToSession $session -LiteralPath (Join-Path $staging 'config.json') -Destination "$guestBase\config.json" -Force
    } finally {
        Remove-PSSession $session
    }
    Trace 'guest-files-staged'
    Trace 'invoke-guest-script'
    $result = Invoke-GuestScript -VMName $VMName -TimeoutSec $TimeoutSec `
        -Script (Join-Path $harness 'scenarios\22-cli-install-smoke.ps1')
    Trace "guest-script-returned exit=$($result.Exit)"
    $guestExit = [int]$result.Exit
    $guestLog = [string]$result.Log
    [IO.File]::WriteAllText((Join-Path $runEvidence 'guest.log'), $guestLog, (New-Object Text.UTF8Encoding($false)))
    if ($guestExit -ne 0) {
        throw "clean VM CLI install smoke failed (guest exit $guestExit)`n$guestLog"
    }
    if ($guestLog -notmatch '\[ok\] clean VM CLI install smoke passed') {
        throw "clean VM CLI install smoke did not report success`n$guestLog"
    }
} catch {
    $smokeError = $_
    Trace ("smoke-error=" + $_.Exception.ToString())
} finally {
    try {
        if ((Get-VM -Name $VMName -ErrorAction SilentlyContinue).State -ne 'Off') {
            Stop-VM -Name $VMName -TurnOff -Force -ErrorAction SilentlyContinue
            $deadline = (Get-Date).AddMinutes(5)
            while ((Get-VM -Name $VMName).State -ne 'Off') {
                if ((Get-Date) -gt $deadline) { throw "VM $VMName did not stop" }
                Start-Sleep -Seconds 2
            }
        }
        & (Join-Path $harness 'scripts\Restore-VMCheckpoint.ps1') -VMName $VMName -Name $Checkpoint -NoStart | Out-Null
    } catch {
        $cleanupErrors += "restore VM checkpoint failed: $_"
    }
    Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue
    Trace ("cleanup-errors=" + ($cleanupErrors -join '; '))
}

$cleanupOk = ($cleanupErrors.Count -eq 0)
$record = [ordered]@{
    ok = ($null -eq $smokeError -and $guestExit -eq 0)
    platform = 'windows'
    vm = $VMName
    checkpoint = $Checkpoint
    version = $version
    wheel = $wheelName
    binary_sha256 = $binarySha
    wheel_sha256 = $wheelSha
    server_sha256 = $serverSha
    guest_exit = $guestExit
    cleanup_ok = $cleanupOk
    evidence_dir = $runEvidence
    guest_log = (Join-Path $runEvidence 'guest.log')
    driver_log = $tracePath
    error = if ($null -ne $smokeError) { [string]$smokeError } else { '' }
    recovered_running_vm = $recoveredRunningVM
}
$OutputJsonParent = Split-Path $OutputJson -Parent
if ($OutputJsonParent) { New-Item -ItemType Directory -Force -Path $OutputJsonParent | Out-Null }
[IO.File]::WriteAllText($OutputJson, ($record | ConvertTo-Json -Depth 5) + "`n", (New-Object Text.UTF8Encoding($false)))
if ($cleanupErrors.Count -gt 0) {
    $msg = 'clean VM CLI smoke cleanup failed: ' + ($cleanupErrors -join '; ')
    if ($null -ne $smokeError) { Write-Warning $msg } else { throw $msg }
}
if ($null -ne $smokeError) { throw $smokeError }
Write-Output $OutputJson
