# Runs Windows installer acceptance scenarios against the clean Hyper-V guest.
#
# Prerequisites: see README.md (VM, checkpoints, payload). Run elevated:
#   powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-acceptance.ps1 `
#     -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload -Scenario all
param(
    [ValidateSet(
        '01-default-install', '02-move-wsl-dir', '03-preflight-retry',
        '04-legacy-reuse', '05-vmp-recover', '06-cancel-install',
        '07-uninstall-purge', '08-clean-host-messages', '09-no-appinstaller', 'all')]
    [string]$Scenario = 'all',
    [string]$VMName = 'FLASHTEST-W11',
    [string]$SetupExe = '',
    [switch]$ValidateOnly,
    [string]$PayloadDir = '',
    [string]$CleanCheckpoint = 'clean-no-wsl-v3',
    [string]$PreflightCheckpoint = 'clean-no-wsl-v2',
    [string]$InstalledCheckpoint = 'installed-logon',
    [string]$WSLReadyCheckpoint = 'wsl-ready-logon',
    [string]$EvidenceDir = (Join-Path $PSScriptRoot '..\..\..\..\dist\windows-vm-evidence'),
    [string]$LedgerPath = '',
    [switch]$RetryFailed,
    [switch]$KeepRunning
)

$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'GuestLib.ps1')
if (-not $SetupExe) {
    throw '-SetupExe is required (path to flashserver-setup.exe)'
}
if (-not (Test-Path -LiteralPath $SetupExe)) { throw "setup binary not found: $SetupExe" }
$setupVersion = (& $SetupExe --version 2>&1 | Out-String).Trim()
Assert-Elevated -ScriptPath $PSCommandPath -Parameters $PSBoundParameters -Skip:$ValidateOnly

$ScenarioDir = Join-Path (Split-Path $PSScriptRoot -Parent) 'scenarios'
if (-not $LedgerPath) { $LedgerPath = Join-Path $EvidenceDir 'ledger.jsonl' }
New-Item -ItemType Directory -Force -Path $EvidenceDir | Out-Null

# Append-only ledger: one JSON line per state change, flushed immediately so a
# host restart keeps every completed scenario and never reruns it.
function Read-LedgerResults {
    $map = @{}
    if (Test-Path -LiteralPath $LedgerPath) {
        foreach ($line in Get-Content -LiteralPath $LedgerPath -ErrorAction SilentlyContinue) {
            if (-not $line.Trim()) { continue }
            try { $entry = $line | ConvertFrom-Json } catch { continue }
            if ($entry.kind -eq 'result') { $map[[string]$entry.scenario] = $entry }
        }
    }
    return $map
}

function Add-LedgerEntry {
    param(
        [string]$Scenario, [string]$Kind, [string]$Status,
        [int]$ExitCode = 0, [int]$Seconds = 0, [string]$Evidence = ''
    )
    $entry = [ordered]@{
        timestamp = (Get-Date).ToUniversalTime().ToString('o')
        scenario  = $Scenario
        kind      = $Kind
        status    = $Status
        exit      = $ExitCode
        seconds   = $Seconds
        evidence  = $Evidence
    }
    [IO.File]::AppendAllText($LedgerPath, (($entry | ConvertTo-Json -Compress) + "`n"),
        (New-Object Text.UTF8Encoding($false)))
}

function Start-ScenarioVM {
    param([string]$Checkpoint)
    "restoring checkpoint $Checkpoint on $VMName"
    $existing = Get-VM -Name $VMName -ErrorAction SilentlyContinue
    if ($existing -and $existing.State -ne 'Off') {
        Stop-VM -Name $VMName -TurnOff -Force -ErrorAction Stop
        $deadline = (Get-Date).AddMinutes(5)
        while ((Get-VM -Name $VMName).State -ne 'Off') {
            if ((Get-Date) -gt $deadline) { throw "VM $VMName did not stop before checkpoint restore" }
            Start-Sleep -Seconds 2
        }
    }
    & (Join-Path $PSScriptRoot 'Restore-VMCheckpoint.ps1') -VMName $VMName -Name $Checkpoint -NoStart |
        Out-Null
    Start-VM -Name $VMName | Out-Null
    Wait-GuestReady -VMName $VMName | Out-Null
    Wait-GuestInteractive -VMName $VMName | Out-Null
    Start-Sleep -Seconds 5
}

function Prepare-Guest {
    Copy-GuestPayload -SetupExe $SetupExe -PayloadDir $PayloadDir -VMName $VMName | Out-Null
}

function Assert-Exit {
    param($Result, [int]$Expected, [string]$Phase)
    if ($Result.Exit -ne $Expected) {
        throw "$Phase returned exit $($Result.Exit), expected $Expected`n$($Result.Log)"
    }
    "$Phase exit=$($Result.Exit) OK"
}

function Save-Evidence {
    param([string]$Name)
    $dir = & (Join-Path $PSScriptRoot 'collect-evidence.ps1') -Scenario $Name `
        -VMName $VMName -EvidenceDir $EvidenceDir
    $script:LastEvidence = [string]$dir
    "evidence=$dir"
}

function Invoke-Scenario01 {
    Start-ScenarioVM -Checkpoint $CleanCheckpoint
    Prepare-Guest
    $first = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '01a-install.ps1') -TimeoutSec 2700
    "01a exit=$($first.Exit)"
    if ($first.Exit -eq 0) {
        Save-Evidence '01-default-install'
        return
    }
    if ($first.Exit -ne 3) { throw "01a failed with exit $($first.Exit)`n$($first.Log)" }

    Restart-GuestAndWait -VMName $VMName -TimeoutSec 900 | Out-Null
    Start-Sleep -Seconds 20
    $second = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '01b-install.ps1') -TimeoutSec 5400
    Assert-Exit $second 0 '01b'
    Save-Evidence '01-default-install'
}

function Invoke-Scenario02 {
    Start-ScenarioVM -Checkpoint $InstalledCheckpoint
    Prepare-Guest
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '02-move-wsl-dir.ps1') -TimeoutSec 1800
    Assert-Exit $result 0 '02'
    Save-Evidence '02-move-wsl-dir'
}

function Invoke-Scenario03 {
    # The unresolved-recovery guard only runs before installing WSL; use the
    # pristine checkpoint without the baseline WSL MSI.
    Start-ScenarioVM -Checkpoint $PreflightCheckpoint
    Prepare-Guest
    $blocked = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '03a-unresolved-block.ps1') -TimeoutSec 900
    Assert-Exit $blocked 2 '03a'
    if ($blocked.Log -notmatch 'unresolved') {
        throw "03a did not report an unresolved recovery stage`n$($blocked.Log)"
    }
    $retried = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '03b-preflight-retry.ps1') -TimeoutSec 1800
    Assert-Exit $retried 3 '03b'
    Save-Evidence '03-preflight-retry'
}

function Invoke-Scenario04 {
    Start-ScenarioVM -Checkpoint $InstalledCheckpoint
    Prepare-Guest
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '04-legacy-reuse.ps1') -TimeoutSec 1800
    Assert-Exit $result 0 '04'
    Save-Evidence '04-legacy-reuse'
}

function Invoke-Scenario05 {
    Start-ScenarioVM -Checkpoint $InstalledCheckpoint
    $disable = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '05a-disable-vmp.ps1') -TimeoutSec 1200
    Assert-Exit $disable 0 '05a'
    Restart-GuestAndWait -VMName $VMName -TimeoutSec 900 | Out-Null
    Start-Sleep -Seconds 20
    $recover = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '05b-vmp-recover.ps1') -TimeoutSec 1200
    Assert-Exit $recover 3 '05b'
    Save-Evidence '05-vmp-recover'
}

function Invoke-Scenario06 {
    Start-ScenarioVM -Checkpoint $WSLReadyCheckpoint
    Prepare-Guest
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '06-cancel-install.ps1') -TimeoutSec 1800
    Assert-Exit $result 2 '06'
    if ($result.Log -notmatch 'cancel') {
        throw "06 did not report cancellation`n$($result.Log)"
    }
    Save-Evidence '06-cancel-install'
}

function Invoke-Scenario07 {
    Start-ScenarioVM -Checkpoint $InstalledCheckpoint
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '07-uninstall-purge.ps1') -TimeoutSec 1200
    Assert-Exit $result 0 '07'
    Save-Evidence '07-uninstall-purge'
}

function Invoke-Scenario08 {
    Start-ScenarioVM -Checkpoint $CleanCheckpoint
    Prepare-Guest
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '08-clean-host-messages.ps1') -TimeoutSec 1200
    Assert-Exit $result 3 '08'
    Save-Evidence '08-clean-host-messages'
}

function Invoke-Scenario09 {
    Start-ScenarioVM -Checkpoint $WSLReadyCheckpoint
    Prepare-Guest
    $result = Invoke-GuestScript -VMName $VMName -Script (Join-Path $ScenarioDir '09-no-appinstaller.ps1') -TimeoutSec 3600
    Assert-Exit $result 0 '09'
    Save-Evidence '09-no-appinstaller'
}

$all = @(
    '01-default-install', '02-move-wsl-dir', '03-preflight-retry', '04-legacy-reuse',
    '05-vmp-recover', '06-cancel-install', '07-uninstall-purge', '08-clean-host-messages')
$selected = if ($Scenario -eq 'all') { $all } else { @($Scenario) }
$ledger = Read-LedgerResults
if ($ValidateOnly) {
    "setup=$SetupExe version=$setupVersion payload=$PayloadDir"
    "checkpoints: clean=$CleanCheckpoint preflight=$PreflightCheckpoint installed=$InstalledCheckpoint wsl=$WSLReadyCheckpoint"
    "ledger=$LedgerPath"
    foreach ($name in $all) {
        $status = if ($ledger.ContainsKey($name)) { $ledger[$name].status } else { 'pending' }
        "scenario $name = $status"
    }
    exit 0
}
$results = @()

try {
foreach ($name in $selected) {
    if ($ledger.ContainsKey($name)) {
        $previous = $ledger[$name]
        if ($previous.status -eq 'PASS' -and -not $RetryFailed) {
            "=== $name SKIP (already $($previous.status)) ==="
            $results += [pscustomobject]@{
                Scenario = $name
                Result   = 'SKIP'
                Seconds  = 0
                Detail   = "already $($previous.status)"
            }
            continue
        }
    }

    $started = Get-Date
    $script:LastEvidence = ''
    "=== $name ==="
    Add-LedgerEntry -Scenario $name -Kind 'started'
    $status = 'FAIL'
    $exitCode = 1
    try {
        & "Invoke-Scenario$($name.Substring(0, 2))"
        $status = 'PASS'
        $exitCode = 0
        $results += [pscustomobject]@{
            Scenario = $name
            Result   = 'PASS'
            Seconds  = [int]((Get-Date) - $started).TotalSeconds
            Detail   = ''
        }
    } catch {
        $results += [pscustomobject]@{
            Scenario = $name
            Result   = 'FAIL'
            Seconds  = [int]((Get-Date) - $started).TotalSeconds
            Detail   = $_.Exception.Message
        }
        "FAILED $name`: $($_.Exception.Message)"
    }
    $elapsed = [int]((Get-Date) - $started).TotalSeconds
    Add-LedgerEntry -Scenario $name -Kind 'result' -Status $status -ExitCode $exitCode `
        -Seconds $elapsed -Evidence $script:LastEvidence
    "=== $name done in $($elapsed)s ==="
}
}
finally {
    if (-not $KeepRunning) {
        try {
            $vm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
            if ($vm -and $vm.State -ne 'Off') {
                Stop-VM -Name $VMName -TurnOff -Force -ErrorAction SilentlyContinue
                $deadline = (Get-Date).AddMinutes(5)
                while ((Get-VM -Name $VMName).State -ne 'Off') {
                    if ((Get-Date) -gt $deadline) { throw "VM $VMName did not stop after acceptance" }
                    Start-Sleep -Seconds 2
                }
            }
            if (Get-VMCheckpoint -VMName $VMName -Name $CleanCheckpoint -ErrorAction SilentlyContinue) {
                & (Join-Path $PSScriptRoot 'Restore-VMCheckpoint.ps1') `
                    -VMName $VMName -Name $CleanCheckpoint -NoStart | Out-Null
            }
        } catch {
            Write-Warning "acceptance VM cleanup failed: $_"
        }
    }
}

$results | Format-Table -AutoSize | Out-String
$failed = @($results | Where-Object Result -eq 'FAIL')
if ($failed.Count -gt 0) { exit 1 }
