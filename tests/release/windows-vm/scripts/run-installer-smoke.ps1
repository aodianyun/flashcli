# Host driver for running the real Windows desktop installer smoke inside the
# disposable clean Hyper-V VM (no host FlashServer/client state is touched).
#
# Requires an elevated PowerShell 5.1+ process with Hyper-V access. The VM is
# restored from -Checkpoint before the run and restored again afterwards.
param(
    [Parameter(Mandatory)][string]$VMName,
    [string]$Checkpoint = '',
    [ValidateSet('native', 'wsl')][string]$Flavor = 'wsl',
    [Parameter(Mandatory)][string]$InstallerPath,
    [string]$SwitchInstallerPath = '',
    [Parameter(Mandatory)][string]$GoDist,
    [string]$ClientExe = '',
    [switch]$ServerOnly,
    [string]$RootfsPath = '',
    [string]$OutputJson = '',
    [string]$EvidenceDir = '',
    [int]$TimeoutSec = 1200
)
if (-not $Checkpoint) {
    $Checkpoint = if ($Flavor -eq 'native') { 'clean-no-wsl-v3' } else { 'wsl-ready-logon' }
}

$ErrorActionPreference = 'Stop'

$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..\..\..')).Path
$harness = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'GuestLib.ps1')

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'run-installer-smoke.ps1 requires an elevated shell (Hyper-V and installer admin)'
}
if (-not (Test-Path -LiteralPath $InstallerPath)) { throw "installer not found: $InstallerPath" }
if ($SwitchInstallerPath -and -not (Test-Path -LiteralPath $SwitchInstallerPath)) { throw "switch installer not found: $SwitchInstallerPath" }
if (-not (Get-VM -Name $VMName -ErrorAction SilentlyContinue)) { throw "VM not found: $VMName" }
if (-not (Get-VMCheckpoint -VMName $VMName -Name $Checkpoint -ErrorAction SilentlyContinue)) {
    throw "checkpoint '$Checkpoint' not found on $VMName"
}
$installerSha = (Get-FileHash -LiteralPath $InstallerPath -Algorithm SHA256).Hash.ToLowerInvariant()
$switchInstallerSha = ''
if ($SwitchInstallerPath) {
    $switchInstallerSha = (Get-FileHash -LiteralPath $SwitchInstallerPath -Algorithm SHA256).Hash.ToLowerInvariant()
}

if (-not $EvidenceDir) { $EvidenceDir = Join-Path $root 'dist\windows-install-smoke-evidence' }
New-Item -ItemType Directory -Force -Path $EvidenceDir | Out-Null
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$runEvidence = Join-Path $EvidenceDir ("installer-smoke-" + $VMName + "-" + $stamp)
New-Item -ItemType Directory -Force -Path $runEvidence | Out-Null
$tracePath = Join-Path $runEvidence 'driver.log'
function Trace([string]$message) {
    Add-Content -LiteralPath $tracePath -Value ("{0} {1}" -f (Get-Date -Format 'o'), $message) -Encoding UTF8
}
Trace "start flavor=$Flavor checkpoint=$Checkpoint vm=$VMName timeout_s=$TimeoutSec"
if (-not $OutputJson) { $OutputJson = Join-Path $runEvidence 'result.json' }

$expected = @{}
$expected['payload\flashserver-setup.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-setup-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
if ($Flavor -eq 'native') {
    $expected['payload\flashserver-agent-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-agent-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    $expected['payload\flashcli-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashcli-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    $expected['payload\flashserver-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
} else {
    $expected['payload\flashserver-agent.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-agent-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    $expected['payload\flashcli-linux-amd64'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashcli-linux-amd64') -Algorithm SHA256).Hash.ToLowerInvariant()
    $expected['payload\flashserver-linux-amd64'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-linux-amd64') -Algorithm SHA256).Hash.ToLowerInvariant()
}
if (-not $ServerOnly) {
    if (-not $ClientExe -or -not (Test-Path -LiteralPath $ClientExe)) { throw "client exe not found: $ClientExe" }
    $expected['flashcli-desktop.exe'] = (Get-FileHash -LiteralPath $ClientExe -Algorithm SHA256).Hash.ToLowerInvariant()
}

$switchFlavor = ''
$switchExpected = @{}
if ($SwitchInstallerPath) {
    $switchFlavor = if ($Flavor -eq 'wsl') { 'native' } else { 'wsl' }
    $switchExpected['payload\flashserver-setup.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-setup-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($switchFlavor -eq 'native') {
        $switchExpected['payload\flashserver-agent-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-agent-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
        $switchExpected['payload\flashcli-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashcli-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
        $switchExpected['payload\flashserver-windows-amd64.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    } else {
        $switchExpected['payload\flashserver-agent.exe'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-agent-windows-amd64.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
        $switchExpected['payload\flashcli-linux-amd64'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashcli-linux-amd64') -Algorithm SHA256).Hash.ToLowerInvariant()
        $switchExpected['payload\flashserver-linux-amd64'] = (Get-FileHash -LiteralPath (Join-Path $GoDist 'flashserver-linux-amd64') -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    if (-not $ServerOnly) {
        $switchExpected['flashcli-desktop.exe'] = (Get-FileHash -LiteralPath $ClientExe -Algorithm SHA256).Hash.ToLowerInvariant()
    }
}

$testDistro = if ($Flavor -eq 'wsl') {
    if ($env:FLASHCLI_TEST_WSL_INSTALLER_DISTRO) { $env:FLASHCLI_TEST_WSL_INSTALLER_DISTRO } else { 'flashserver_test_win_ubuntu24' }
} else {
    ''
}
if ($testDistro -eq 'flashserver_ubuntu') {
    throw 'FLASHCLI_TEST_WSL_INSTALLER_DISTRO must not be the host runtime distro flashserver_ubuntu'
}
if ($Flavor -eq 'wsl' -and -not $RootfsPath) {
    $wslRoot = $env:FLASHCLI_TEST_WSL_ROOT
    if (-not $wslRoot) { $wslRoot = 'D:\WSL' }
    $candidate = Join-Path $wslRoot 'rootfs\noble-server-cloudimg-amd64-root.tar.xz'
    if (Test-Path -LiteralPath $candidate) { $RootfsPath = $candidate }
}

$smokeError = $null
$guestExit = 1
$guestLog = ''
$cleanupErrors = @()
$guestConfigPath = 'C:\flashcli-test\installer-smoke-config.json'
$installerLeaf = Split-Path $InstallerPath -Leaf
$guestInstallerPath = "C:\flashcli-test\installer\$installerLeaf"
$guestSwitchInstallerPath = ''
if ($SwitchInstallerPath) {
    $guestSwitchInstallerPath = "C:\flashcli-test\installer\" + (Split-Path $SwitchInstallerPath -Leaf)
}
$guestRootfs = 'C:\flashcli-test\ubuntu-rootfs.tar.xz'
$installId = [guid]::NewGuid().ToString('N').Substring(0, 8)
$guestInstallDir = "C:\flashcli-test\installer-smoke-$installId"
$guestInstallerLog = "C:\flashcli-test\installer-smoke-$installId.log"

try {
    Trace 'restore-checkpoint'
    & (Join-Path $harness 'scripts\Restore-VMCheckpoint.ps1') -VMName $VMName -Name $Checkpoint -NoStart | Out-Null
    Trace 'start-vm'
    Start-VM -Name $VMName | Out-Null
    Trace 'wait-guest-ready'
    $boot = Wait-GuestReady -VMName $VMName -TimeoutSec 900
    Trace "guest-ready boot=$boot"
    Trace 'wait-guest-interactive'
    Wait-GuestInteractive -VMName $VMName -TimeoutSec 600 | Out-Null
    Trace 'guest-interactive'
    Start-Sleep -Seconds 5

    $config = [ordered]@{
        flavor = $Flavor
        installer = $guestInstallerPath
        installer_sha256 = $installerSha
        install_dir = $guestInstallDir
        installer_log = $guestInstallerLog
        switch_installer = $guestSwitchInstallerPath
        switch_installer_sha256 = $switchInstallerSha
        switch_flavor = $switchFlavor
        switch_expected = $switchExpected
        test_distro = $testDistro
        rootfs = $guestRootfs
        expected = $expected
    }
    $staging = Join-Path $env:TEMP ('flashcli-vm-smoke-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Force -Path $staging | Out-Null
    $configFile = Join-Path $staging 'config.json'
    [IO.File]::WriteAllText($configFile, ($config | ConvertTo-Json -Depth 5), (New-Object Text.UTF8Encoding($false)))
    try {
        $session = New-GuestSession -VMName $VMName
        try {
            Invoke-Command -Session $session -ScriptBlock {
                New-Item -ItemType Directory -Force -Path 'C:\flashcli-test\installer' | Out-Null
            }
            $needRootfs = $Flavor -eq 'wsl' -and -not (Invoke-Command -Session $session -ArgumentList $guestRootfs -ScriptBlock {
                param($p) Test-Path -LiteralPath $p
            })
            Copy-Item -ToSession $session -LiteralPath $InstallerPath -Destination $guestInstallerPath -Force
            if ($SwitchInstallerPath) {
                Copy-Item -ToSession $session -LiteralPath $SwitchInstallerPath -Destination $guestSwitchInstallerPath -Force
            }
            Copy-Item -ToSession $session -LiteralPath $configFile -Destination $guestConfigPath -Force
            if ($needRootfs) {
                if (-not $RootfsPath -or -not (Test-Path -LiteralPath $RootfsPath)) {
                    throw "guest checkpoint lacks $guestRootfs and no host rootfs was found; pass -RootfsPath"
                }
                Copy-Item -ToSession $session -LiteralPath $RootfsPath -Destination $guestRootfs -Force
            }
        } finally {
            Remove-PSSession $session
        }
    } finally {
        Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue
    }
    Trace 'guest-files-staged'

    Trace 'invoke-guest-script'
    $result = Invoke-GuestScript -VMName $VMName -TimeoutSec $TimeoutSec `
        -Script (Join-Path $harness 'scenarios\11-installer-smoke.ps1')
    Trace "guest-script-returned exit=$($result.Exit)"
    $guestExit = [int]$result.Exit
    $guestLog = [string]$result.Log
    [IO.File]::WriteAllText((Join-Path $runEvidence 'guest.log'), $guestLog, (New-Object Text.UTF8Encoding($false)))
    if ($guestExit -ne 0) {
        throw "clean VM installer smoke failed (guest exit $guestExit)`n$guestLog"
    }
    if ($guestLog -notmatch '\[ok\] clean VM installer smoke passed') {
        throw "clean VM installer smoke did not report success`n$guestLog"
    }
}
catch {
    $smokeError = $_
    Trace ("smoke-error=" + $_.Exception.ToString())
}
finally {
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
    Trace ("cleanup-errors=" + ($cleanupErrors -join '; '))
}

$cleanupOk = ($cleanupErrors.Count -eq 0)
$record = [ordered]@{
    ok = ($null -eq $smokeError -and $guestExit -eq 0)
    flavor = $Flavor
    vm = $VMName
    checkpoint = $Checkpoint
    installer_sha256 = $installerSha
    switch_installer_sha256 = $switchInstallerSha
    switch_flavor = $switchFlavor
    test_distro = $testDistro
    guest_exit = $guestExit
    cleanup_ok = $cleanupOk
    evidence_dir = $runEvidence
    guest_log = (Join-Path $runEvidence 'guest.log')
    driver_log = $tracePath
    error = if ($null -ne $smokeError) { [string]$smokeError } else { '' }
}
[IO.File]::WriteAllText($OutputJson, ($record | ConvertTo-Json -Depth 5) + "`n", (New-Object Text.UTF8Encoding($false)))
if ($cleanupErrors.Count -gt 0) {
    $msg = 'clean VM installer smoke cleanup failed: ' + ($cleanupErrors -join '; ')
    if ($null -ne $smokeError) { Write-Warning $msg } else { throw $msg }
}
if ($null -ne $smokeError) {
    throw $smokeError
}
Write-Output $OutputJson
