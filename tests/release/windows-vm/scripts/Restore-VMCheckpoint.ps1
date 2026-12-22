param(
    [Parameter(Mandatory)][string]$VMName,
    [Parameter(Mandatory)][string]$Name,
    [switch]$NoStart,
    [int]$StopTimeoutSec = 300
)

$ErrorActionPreference = 'Stop'

if (-not (Get-VMCheckpoint -VMName $VMName -Name $Name -ErrorAction SilentlyContinue)) {
    throw "checkpoint '$Name' does not exist on $VMName"
}

$deadline = (Get-Date).AddSeconds($StopTimeoutSec)
while ($true) {
    $state = (Get-VM -Name $VMName).State.ToString()
    if ($state -eq 'Off') { break }
    if ($state -eq 'Saved') {
        Remove-VMSavedState -VMName $VMName
        break
    }
    if ($state -eq 'Running' -or $state -eq 'Paused') {
        try { Stop-VM -Name $VMName -TurnOff -Force -ErrorAction Stop } catch {
            # The VM can be in a transient Starting/Stopping state; retry.
        }
    }
    if ((Get-Date) -gt $deadline) {
        throw "VM $VMName stayed in state '$state' and did not reach Off within $StopTimeoutSec s"
    }
    Start-Sleep -Seconds 2
}

Restore-VMCheckpoint -VMName $VMName -Name $Name -Confirm:$false
"restored $VMName to checkpoint '$Name'"

if (-not $NoStart) {
    Start-VM -Name $VMName
    "started $VMName"
}
