# One-command environment bring-up for the Windows VM acceptance harness.
# Keeps the per-step scripts; every successful stage is recorded in a state file
# and skipped on a later run. The whole flow needs one UAC approval.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
#     -IsoPath D:\vm\iso\win11-enterprise-eval-zh-cn.iso `
#     -WithBaseline -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload `
#     -AppInstallerMsix D:\vm\winget\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle `
#     -AppInstallerDepsDir D:\vm\winget\deps -WslMsi D:\vm\winget\wsl.3.0.5.0.x64.msi
param(
    [string]$WorkDir = 'D:\vm',
    [string]$VMName = 'FLASHTEST-W11',
    [string]$IsoPath = '',
    [string]$VhdxPath = '',
    [string]$AnswerIso = '',
    [int]$MemoryGB = 8,
    [int]$CPU = 4,
    [int]$DiskGB = 128,
    [switch]$WithBaseline,
    [string]$SetupExe = '',
    [string]$PayloadDir = '',
    [string]$AppInstallerMsix = '',
    [string]$AppInstallerDepsDir = '',
    [string]$WslMsi = '',
    [string]$UbuntuRootfs = '',
    [switch]$Force,
    [switch]$Plan
)

$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'GuestLib.ps1')
Assert-Elevated -ScriptPath $PSCommandPath -Parameters $PSBoundParameters -Skip:$Plan

$HarnessRoot = Split-Path $PSScriptRoot -Parent

if (-not $IsoPath) { $IsoPath = Join-Path $WorkDir 'iso\win11-enterprise-eval-zh-cn.iso' }
if (-not $AnswerIso) { $AnswerIso = Join-Path $WorkDir 'answer.iso' }
$StatePath = Join-Path $WorkDir "windows-vm-$VMName.json"
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null

$state = @{ vmName = $VMName; stages = [ordered]@{} }
if (Test-Path -LiteralPath $StatePath) {
    $loaded = Get-Content -LiteralPath $StatePath -Raw | ConvertFrom-Json
    foreach ($property in $loaded.stages.PSObject.Properties) {
        $state.stages[$property.Name] = $property.Value
    }
}
if ($Force) { $state.stages = [ordered]@{} }

function Save-State {
    $temp = "$StatePath.tmp"
    $state | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $temp -Encoding UTF8
    Move-Item -LiteralPath $temp -Destination $StatePath -Force
}

function Set-Stage {
    param([string]$Name, [string]$Status, [string]$Detail = '')
    $state.stages[$Name] = [ordered]@{
        status = $Status
        at     = (Get-Date).ToUniversalTime().ToString('o')
        detail = $Detail
    }
    Save-State
}

function Get-StageStatus {
    param([string]$Name)
    if (-not $state.stages.Contains($Name)) { return 'pending' }
    $entry = $state.stages[$Name]
    if ($entry.status -ne 'done' -or $Plan) { return $entry.status }
    switch ($Name) {
        'answer-iso' { if (-not (Test-Path -LiteralPath $AnswerIso)) { return 'pending' } }
        'vm' { if (-not (Get-VM -Name $VMName -ErrorAction SilentlyContinue)) { return 'pending' } }
        'clean-checkpoint' {
            if (-not (Get-VMCheckpoint -VMName $VMName -Name 'clean-no-wsl-v2' -ErrorAction SilentlyContinue)) { return 'pending' }
        }
        'baseline-checkpoint' {
            if (-not (Get-VMCheckpoint -VMName $VMName -Name 'clean-no-wsl-v3' -ErrorAction SilentlyContinue)) { return 'pending' }
        }
        'installed-checkpoint' {
            if (-not (Get-VMCheckpoint -VMName $VMName -Name 'installed-logon' -ErrorAction SilentlyContinue)) { return 'pending' }
        }
        'wsl-ready-checkpoint' {
            if (-not (Get-VMCheckpoint -VMName $VMName -Name 'wsl-ready-logon' -ErrorAction SilentlyContinue)) { return 'pending' }
        }
    }
    return 'done'
}

function Invoke-Stage {
    param([string]$Name, [scriptblock]$Action)
    $status = Get-StageStatus -Name $Name
    if ($status -eq 'done') { "SKIP  $Name (done)"; return }
    if ($Plan) { "PLAN  $Name ($status)"; return }
    "RUN   $Name"
    Set-Stage -Name $Name -Status 'running'
    try {
        & $Action
        Set-Stage -Name $Name -Status 'done'
        "OK    $Name"
    } catch {
        Set-Stage -Name $Name -Status 'failed' -Detail $_.Exception.Message
        throw
    }
}

function Stop-GuestVM {
    $deadline = (Get-Date).AddMinutes(5)
    while ($true) {
        $state = (Get-VM -Name $VMName).State.ToString()
        if ($state -eq 'Off') { return }
        if ($state -eq 'Saved') {
            Remove-VMSavedState -VMName $VMName
            return
        }
        if ($state -eq 'Running' -or $state -eq 'Paused') {
            try { Stop-VM -Name $VMName -TurnOff -Force -ErrorAction Stop } catch {
                # The VM can be in a transient Starting/Stopping state; retry.
            }
        }
        if ((Get-Date) -gt $deadline) {
            throw "VM $VMName stayed in state '$state' and did not reach Off"
        }
        Start-Sleep -Seconds 2
    }
}

function Start-GuestVMAndWait {
    param(
        [int]$ReadyTimeoutSec = 2700,
        [int]$InteractiveTimeoutSec = 600
    )
    if ((Get-VM -Name $VMName).State -ne 'Running') { Start-VM -Name $VMName | Out-Null }
    Wait-GuestReady -VMName $VMName -TimeoutSec $ReadyTimeoutSec | Out-Null
    Wait-GuestInteractive -VMName $VMName -TimeoutSec $InteractiveTimeoutSec | Out-Null
}

function Copy-GuestFile {
    param([string]$Path, [string]$Destination)
    if (-not (Test-Path -LiteralPath $Path)) { throw "missing input: $Path" }
    $session = New-GuestSession -VMName $VMName
    try {
        Invoke-Command -Session $session -ArgumentList (Split-Path $Destination -Parent) -ScriptBlock {
            param($dir)
            New-Item -ItemType Directory -Force -Path $dir | Out-Null
        }
        Copy-Item -ToSession $session -LiteralPath $Path -Destination $Destination -Force
    } finally {
        Remove-PSSession $session
    }
}

function Copy-GuestDirectory {
    param([string]$Path, [string]$Destination, [string]$Filter = '*')
    $session = New-GuestSession -VMName $VMName
    try {
        Invoke-Command -Session $session -ArgumentList $Destination -ScriptBlock {
            param($dir)
            New-Item -ItemType Directory -Force -Path $dir | Out-Null
        }
        Copy-Item -ToSession $session -Path (Join-Path $Path $Filter) -Destination $Destination -Force
    } finally {
        Remove-PSSession $session
    }
}

# Restored checkpoints boot into an interactive session only while autologon is
# enabled; the unattended install consumes the first logon, so re-arm it before
# the baseline is captured.
function Enable-GuestAutoLogon {
    $session = New-GuestSession -VMName $VMName
    try {
        Invoke-Command -Session $session -ScriptBlock {
            $key = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
            Set-ItemProperty -Path $key -Name AutoAdminLogon -Value '1' -Type String
            Set-ItemProperty -Path $key -Name DefaultUserName -Value 'vagrant' -Type String
            Set-ItemProperty -Path $key -Name DefaultPassword -Value 'vagrant' -Type String
            Set-ItemProperty -Path $key -Name DefaultDomainName -Value $env:COMPUTERNAME -Type String
            Remove-ItemProperty -Path $key -Name AutoLogonCount -ErrorAction SilentlyContinue
        }
    } finally {
        Remove-PSSession $session
    }
}

$versions = Get-Content -LiteralPath (Join-Path $HarnessRoot 'versions.lock') -Raw |
    ConvertFrom-Json

$stages = [ordered]@{
    'inputs'             = 'verify pinned inputs and baseline assets'
    'answer-iso'         = 'build the unattended answer ISO'
    'vm'                 = 'create the Gen2/vTPM/nested VM (or attach -VhdxPath)'
    'wait'               = 'wait for PowerShell Direct and the console session'
    'no-wsl'             = 'remove WSL and disable its features'
    'clean-checkpoint'   = 'create the pristine clean-no-wsl-v2 checkpoint'
}
if ($WithBaseline) {
    $stages['app-installer'] = 'install the official App Installer (signed winget)'
    $stages['wsl-msi'] = 'install the official WSL MSI'
    # clean-no-wsl-v3 keeps WSL features disabled and no distro, but includes
    # the signed App Installer and official WSL MSI needed by default-install
    # on this image; the pristine v2 checkpoint still covers the unresolved
    # recovery guard before any WSL runtime is installed.
    $stages['baseline-checkpoint'] = 'create the preflight-baseline clean-no-wsl-v3 checkpoint'
    $stages['install'] = 'run the installer once to create the installed baseline'
    $stages['installed-checkpoint'] = 'create the installed-logon checkpoint'
    $stages['wsl-ready-checkpoint'] = 'unregister the distro and create wsl-ready-logon'
}

if ($Plan) {
    "Environment plan for $VMName (state: $StatePath)"
    foreach ($name in $stages.Keys) { Invoke-Stage -Name $name -Action {} }
    exit 0
}

Invoke-Stage -Name 'inputs' -Action {
    if ($VhdxPath -and -not (Test-Path -LiteralPath $VhdxPath)) {
        throw "golden VHDX not found: $VhdxPath"
    }
    if (-not $VhdxPath) {
        if (-not (Test-Path -LiteralPath $IsoPath)) {
            throw "ISO not found: $IsoPath. Download it from $($versions.windows.iso.direct_url)"
        }
        $hash = (Get-FileHash -LiteralPath $IsoPath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($hash -ne $versions.windows.iso.sha256) {
            throw "ISO SHA256 mismatch: got $hash, expected $($versions.windows.iso.sha256)"
        }
    }
    if ($WithBaseline) {
        foreach ($required in @($SetupExe, $PayloadDir, $AppInstallerMsix, $AppInstallerDepsDir, $WslMsi)) {
            if (-not $required) { throw "-WithBaseline requires -SetupExe, -PayloadDir, -AppInstallerMsix, -AppInstallerDepsDir and -WslMsi" }
        }
        foreach ($path in @($SetupExe, $AppInstallerMsix, $WslMsi)) {
            if (-not (Test-Path -LiteralPath $path)) { throw "missing input: $path" }
        }
        if (-not (Test-Path -LiteralPath $PayloadDir)) { throw "payload directory not found: $PayloadDir" }
        if (-not (Test-Path -LiteralPath $AppInstallerDepsDir)) { throw "App Installer dependencies not found: $AppInstallerDepsDir" }
    }
}

Invoke-Stage -Name 'answer-iso' -Action {
    if ($VhdxPath) { "golden VHDX boot; answer ISO not required"; return }
    if (-not (Test-Path -LiteralPath $AnswerIso)) {
        & (Join-Path $PSScriptRoot 'New-AnswerIso.ps1') -OutIso $AnswerIso
    }
}

Invoke-Stage -Name 'vm' -Action {
    if (Get-VM -Name $VMName -ErrorAction SilentlyContinue) {
        "VM $VMName already exists; adopting it"
        return
    }
    $arguments = @{
        VMName    = $VMName
        Root      = Join-Path $WorkDir 'vms'
        IsoPath   = $IsoPath
        AnswerIso = $AnswerIso
        MemoryGB  = $MemoryGB
        CPU       = $CPU
        DiskGB    = $DiskGB
    }
    if ($VhdxPath) { $arguments.VhdxPath = $VhdxPath }
    & (Join-Path $PSScriptRoot 'New-TestVM.ps1') @arguments
}

Invoke-Stage -Name 'wait' -Action {
    $vhd = Join-Path (Join-Path (Join-Path $WorkDir 'vms') $VMName) "$VMName.vhdx"
    if ((Test-Path -LiteralPath $vhd) -and (Get-Item -LiteralPath $vhd).Length -lt 50MB) {
        # The firmware "press any key" prompt is easy to miss; retry once when
        # the system disk still has no data.
        Start-Sleep -Seconds 90
        if ((Get-Item -LiteralPath $vhd).Length -lt 50MB) {
            "system disk has no data after 90 s; restarting and resending the boot key"
            & (Join-Path $PSScriptRoot 'Send-VMBootKey.ps1') -VMName $VMName -Restart
            Start-Sleep -Seconds 30
        }
    }
    Start-GuestVMAndWait -ReadyTimeoutSec 2700 -InteractiveTimeoutSec 600
}

Invoke-Stage -Name 'no-wsl' -Action {
    $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 1200 `
        -Script (Join-Path $HarnessRoot 'scripts\ensure-no-wsl.ps1')
    "ensure-no-wsl exit=$($result.Exit)"
    if ($result.Exit -eq 2) {
        $stateFile = 'C:\flashcli-test\no-wsl-state.json'
        $restart = $false
        $session = New-GuestSession -VMName $VMName
        try {
            $restart = Invoke-Command -Session $session -ArgumentList $stateFile -ScriptBlock {
                param($path)
                if (Test-Path -LiteralPath $path) {
                    (Get-Content -LiteralPath $path -Raw | ConvertFrom-Json).restart_needed
                } else { $false }
            }
        } finally { Remove-PSSession $session }
        if ($restart) { Restart-GuestAndWait -VMName $VMName | Out-Null }
        $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 1200 `
            -Script (Join-Path $HarnessRoot 'scripts\ensure-no-wsl.ps1')
        "ensure-no-wsl retry exit=$($result.Exit)"
    }
    if ($result.Exit -ne 0) { throw "guest is not WSL-free (exit $($result.Exit))`n$($result.Log)" }
}

Invoke-Stage -Name 'clean-checkpoint' -Action {
    if ((Get-VM -Name $VMName).State -ne 'Running') { Start-GuestVMAndWait }
    Enable-GuestAutoLogon
    Stop-GuestVM
    if (-not (Get-VMCheckpoint -VMName $VMName -Name 'clean-no-wsl-v2' -ErrorAction SilentlyContinue)) {
        & (Join-Path $PSScriptRoot 'New-VMCheckpoint.ps1') -VMName $VMName -Name 'clean-no-wsl-v2'
    }
}

if ($WithBaseline) {
    Invoke-Stage -Name 'app-installer' -Action {
        Start-GuestVMAndWait
        Copy-GuestFile -Path $AppInstallerMsix -Destination 'C:\flashcli-test\winget\appinstaller.msixbundle'
        $x64 = Join-Path $AppInstallerDepsDir 'x64'
        $deps = if (Test-Path -LiteralPath $x64) { $x64 } else { $AppInstallerDepsDir }
        Copy-GuestDirectory -Path $deps -Destination 'C:\flashcli-test\winget\deps' -Filter '*.appx'
        $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 1800 `
            -Script (Join-Path $HarnessRoot 'scenarios\20-install-appinstaller.ps1')
        if ($result.Exit -ne 0) { throw "App Installer stage failed`n$($result.Log)" }
    }

    Invoke-Stage -Name 'wsl-msi' -Action {
        Start-GuestVMAndWait
        Copy-GuestFile -Path $WslMsi -Destination 'C:\flashcli-test\wsl.msi'
        $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 1800 `
            -Script (Join-Path $HarnessRoot 'scenarios\10c-install-wsl-msi.ps1')
        if ($result.Exit -ne 0) { throw "WSL MSI stage failed`n$($result.Log)" }
    }

    Invoke-Stage -Name 'baseline-checkpoint' -Action {
        if ((Get-VM -Name $VMName).State -ne 'Running') { Start-GuestVMAndWait }
        Enable-GuestAutoLogon
        Stop-GuestVM
        if (-not (Get-VMCheckpoint -VMName $VMName -Name 'clean-no-wsl-v3' -ErrorAction SilentlyContinue)) {
            & (Join-Path $PSScriptRoot 'New-VMCheckpoint.ps1') -VMName $VMName -Name 'clean-no-wsl-v3'
        }
    }

    Invoke-Stage -Name 'install' -Action {
        Start-GuestVMAndWait
        Copy-GuestPayload -VMName $VMName -SetupExe $SetupExe -PayloadDir $PayloadDir | Out-Null
        if ($UbuntuRootfs) {
            Copy-GuestFile -Path $UbuntuRootfs -Destination 'C:\flashcli-test\ubuntu-rootfs.tar.xz'
        }
        $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 5400 `
            -Script (Join-Path $HarnessRoot 'scenarios\21-baseline-install.ps1')
        if ($result.Exit -eq 3) {
            Restart-GuestAndWait -VMName $VMName | Out-Null
            Start-Sleep -Seconds 15
            $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 5400 `
                -Script (Join-Path $HarnessRoot 'scenarios\21-baseline-install.ps1')
        }
        if ($result.Exit -ne 0) { throw "baseline install failed (exit $($result.Exit))`n$($result.Log)" }
    }

    Invoke-Stage -Name 'installed-checkpoint' -Action {
        Stop-GuestVM
        if (-not (Get-VMCheckpoint -VMName $VMName -Name 'installed-logon' -ErrorAction SilentlyContinue)) {
            & (Join-Path $PSScriptRoot 'New-VMCheckpoint.ps1') -VMName $VMName -Name 'installed-logon'
        }
    }

    Invoke-Stage -Name 'wsl-ready-checkpoint' -Action {
        Start-GuestVMAndWait
        $result = Invoke-GuestScript -VMName $VMName -TimeoutSec 1200 `
            -Script (Join-Path $HarnessRoot 'scenarios\22-reset-for-rootfs.ps1')
        if ($result.Exit -ne 0) { throw "reset for wsl-ready failed`n$($result.Log)" }
        if ($UbuntuRootfs) {
            Copy-GuestFile -Path $UbuntuRootfs -Destination 'C:\flashcli-test\ubuntu-rootfs.tar.xz'
        }
        Stop-GuestVM
        if (-not (Get-VMCheckpoint -VMName $VMName -Name 'wsl-ready-logon' -ErrorAction SilentlyContinue)) {
            & (Join-Path $PSScriptRoot 'New-VMCheckpoint.ps1') -VMName $VMName -Name 'wsl-ready-logon'
        }
    }
}

"Environment ready: $VMName (state: $StatePath)"
