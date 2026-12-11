param(
    [Parameter(Mandatory)][string]$VMName,
    [Parameter(Mandatory)][string]$Name,
    [switch]$Replace
)

$ErrorActionPreference = 'Stop'

$existing = Get-VMCheckpoint -VMName $VMName -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -eq $Name }
if ($existing) {
    if (-not $Replace) {
        throw "checkpoint '$Name' already exists on $VMName (use -Replace to recreate it)"
    }
    $existing | Remove-VMCheckpoint -Confirm:$false
}

$vm = Get-VM -Name $VMName
if ($vm.State -ne 'Off') {
    throw "VM $VMName is $($vm.State); power it off before creating a checkpoint"
}

Checkpoint-VM -Name $VMName -SnapshotName $Name
Get-VMCheckpoint -VMName $VMName |
    Select-Object Name, ParentCheckpointName, CreationTime |
    Format-Table -AutoSize
