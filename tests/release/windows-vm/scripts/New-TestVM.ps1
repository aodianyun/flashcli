param(
    [string]$VMName = 'FLASHTEST-W11',
    [string]$Root = 'D:\vm\vms',
    [string]$IsoPath = 'D:\vm\iso\win11-enterprise-eval-zh-cn.iso',
    [string]$AnswerIso = 'D:\vm\answer.iso',
    [int]$MemoryGB = 8,
    [int]$CPU = 4,
    [int]$DiskGB = 128,
    [string]$VhdxPath = '',
    [switch]$NoBootKey
)

$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path $Root | Out-Null
Start-Transcript -Path (Join-Path $Root "$VMName-create.log") -Force | Out-Null
try {
    Import-Module Hyper-V -ErrorAction Stop
    $vmDir = Join-Path $Root $VMName
    New-Item -ItemType Directory -Force -Path $vmDir | Out-Null
    $vhd = Join-Path $vmDir "$VMName.vhdx"

    if (Get-VM -Name $VMName -ErrorAction SilentlyContinue) {
        throw "VM $VMName already exists"
    }
    $switch = Get-VMSwitch -Name 'Default Switch' -ErrorAction SilentlyContinue
    if (-not $switch) {
        throw "Hyper-V 'Default Switch' not found; create/verify a NAT switch before running"
    }
    if (Test-Path -LiteralPath $vhd) {
        throw "VHDX already exists: $vhd"
    }

    if ($VhdxPath) {
        if (-not (Test-Path -LiteralPath $VhdxPath)) { throw "VHDX not found: $VhdxPath" }
        Copy-Item -LiteralPath $VhdxPath -Destination $vhd -Force
    } else {
        New-VHD -Path $vhd -SizeBytes ([int64]$DiskGB * 1GB) -Dynamic | Out-Null
    }
    New-VM -Name $VMName -Generation 2 -MemoryStartupBytes ([int64]$MemoryGB * 1GB) `
        -VHDPath $vhd -SwitchName $switch.Name | Out-Null
    Set-VMMemory -VMName $VMName -DynamicMemoryEnabled $false
    Set-VMProcessor -VMName $VMName -Count $CPU -ExposeVirtualizationExtensions $true
    Set-VMFirmware -VMName $VMName -EnableSecureBoot On -SecureBootTemplate MicrosoftWindows
    Set-VMKeyProtector -VMName $VMName -NewLocalKeyProtector
    Enable-VMTPM -VMName $VMName

    if (-not $VhdxPath) {
        $installDvd = Add-VMDvdDrive -VMName $VMName -Path $IsoPath -Passthru
        $answerDvd = Add-VMDvdDrive -VMName $VMName -Path $AnswerIso -Passthru
        Set-VMFirmware -VMName $VMName -BootOrder $installDvd, $answerDvd
    }
    Set-VM -VMName $VMName -AutomaticStartAction Nothing -AutomaticStopAction ShutDown

    Start-VM -Name $VMName
    if (-not $VhdxPath -and -not $NoBootKey) {
        Start-Sleep -Seconds 2
        & (Join-Path $PSScriptRoot 'Send-VMBootKey.ps1') -VMName $VMName
    }
    "VM=$VMName"
    "VHDX=$vhd"
    if ($VhdxPath) { "BootSource=golden VHDX $VhdxPath" } else {
        "InstallISO=$IsoPath"
        "AnswerISO=$AnswerIso"
    }
    "Switch=$($switch.Name)"
    "Generation=2 TPM=enabled SecureBoot=enabled Nested=enabled"
    "Started=$((Get-VM -Name $VMName).State)"
}
catch {
    "ERROR: $($_.Exception.Message)"
    exit 1
}
finally {
    Stop-Transcript | Out-Null
}
