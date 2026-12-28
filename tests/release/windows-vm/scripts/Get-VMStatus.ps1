# Read-only Hyper-V VM and checkpoint status probe used by test preflight.
# It never changes VM state; it reports missing VM/checkpoint or access denial
# as JSON so the caller can decide whether a read-only elevated probe is needed.
param(
    [Parameter(Mandatory)][string]$VMName,
    [string]$NativeCheckpoint = 'clean-no-wsl-v3',
    [string]$WslCheckpoint = 'wsl-ready-logon'
)

$ErrorActionPreference = 'Stop'

$result = [ordered]@{
    ok = $false
    vm = $VMName
    vm_found = $false
    state = ''
    checkpoints = @()
    missing = @()
    required = @()
    error = ''
    access_denied = $false
}

function Test-AccessDenied {
    param([System.Exception]$Exception)
    if ($Exception -is [System.UnauthorizedAccessException]) { return $true }
    $inner = $Exception.InnerException
    if ($inner -and ($inner.GetType().FullName -match 'ServerConnectionException|UnauthorizedAccessException')) {
        return $true
    }
    $message = [string]$Exception.Message
    return ($message -match 'access is denied|permission|administrator|not authorized|权限|管理员|拒绝')
}

try {
    $service = Get-Service -Name vmms -ErrorAction Stop
    if ($service.Status -ne 'Running') {
        throw "Hyper-V vmms service is not running (status: $($service.Status))"
    }
    $vm = Get-VM -Name $VMName -ErrorAction Stop
    $result.vm_found = $true
    $result.state = [string]$vm.State
    $checkpoints = @(Get-VMCheckpoint -VMName $VMName -ErrorAction Stop |
        ForEach-Object { [string]$_.Name })
    $result.checkpoints = $checkpoints
    $required = @($NativeCheckpoint, $WslCheckpoint) |
        Where-Object { $_ } |
        Select-Object -Unique
    $result.required = @($required)
    $missing = @($required | Where-Object { $checkpoints -notcontains $_ })
    $result.missing = @($missing)
    $result.ok = ($missing.Count -eq 0)
    if (-not $result.ok) {
        $result.error = "missing checkpoint(s): " + ($missing -join ', ')
    }
} catch {
    $ex = $_.Exception
    $result.error = [string]$ex.Message
    $result.access_denied = Test-AccessDenied -Exception $ex
}

$result | ConvertTo-Json -Depth 6 -Compress
