# Read-only Hyper-V discovery for clean VM candidates used by env preparation.
# A candidate is a VM that has all required clean checkpoints.
param(
    [string]$NativeCheckpoint = 'clean-no-wsl-v3',
    [string]$WslCheckpoint = 'wsl-ready-logon'
)

$ErrorActionPreference = 'Stop'

$result = [ordered]@{
    ok = $false
    candidates = @()
    vms = @()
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
    $required = @($NativeCheckpoint, $WslCheckpoint) |
        Where-Object { $_ } |
        Select-Object -Unique
    $result.required = @($required)
    $vms = @()
    $candidates = @()
    foreach ($vm in @(Get-VM -ErrorAction Stop | Sort-Object Name)) {
        $checkpoints = @(Get-VMCheckpoint -VMName $vm.Name -ErrorAction SilentlyContinue |
            ForEach-Object { [string]$_.Name })
        $missing = @($required | Where-Object { $checkpoints -notcontains $_ })
        $entry = [ordered]@{
            name = [string]$vm.Name
            state = [string]$vm.State
            checkpoints = $checkpoints
            missing = @($missing)
        }
        $vms += $entry
        if ($missing.Count -eq 0) {
            $candidates += $entry
        }
    }
    $result.vms = @($vms)
    $result.candidates = @($candidates)
    $result.ok = $true
} catch {
    $ex = $_.Exception
    $result.error = [string]$ex.Message
    $result.access_denied = Test-AccessDenied -Exception $ex
}

$result | ConvertTo-Json -Depth 7 -Compress
