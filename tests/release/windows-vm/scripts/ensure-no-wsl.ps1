param(
    [switch]$Restart,
    [string]$StatePath = 'C:\flashcli-test\no-wsl-state.json'
)

$ErrorActionPreference = 'Continue'
New-Item -ItemType Directory -Force -Path (Split-Path $StatePath) | Out-Null
$result = [ordered]@{
    timestamp     = (Get-Date).ToUniversalTime().ToString('o')
    computer      = $env:COMPUTERNAME
    wsl_exe       = Test-Path "$env:SystemRoot\System32\wsl.exe"
    distros       = @()
    wsl_appx      = @()
    features      = @{}
    wsl_status    = ''
    wsl_list      = ''
    restart_needed = $false
}

try {
    $list = & "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>&1
    $result.distros = @($list | Where-Object { $_ -and $_.Trim() -ne '' } | ForEach-Object { $_.Trim() })
} catch {
    $result.distros = @()
}

foreach ($distro in @($result.distros)) {
    & "$env:SystemRoot\System32\wsl.exe" --unregister $distro 2>&1 | Out-Null
}

$packages = @(Get-AppxPackage -Name '*WindowsSubsystemForLinux*' -ErrorAction SilentlyContinue)
$result.wsl_appx = @($packages | ForEach-Object { $_.PackageFullName })
foreach ($pkg in $packages) {
    try { Remove-AppxPackage -Package $pkg.PackageFullName -AllUsers -ErrorAction Stop } catch {
        try { Remove-AppxPackage -Package $pkg.PackageFullName -ErrorAction Stop } catch {}
    }
}

foreach ($feature in @('Microsoft-Windows-Subsystem-Linux', 'VirtualMachinePlatform')) {
    $state = Get-WindowsOptionalFeature -Online -FeatureName $feature -ErrorAction SilentlyContinue
    $result.features[$feature] = if ($state) { $state.State.ToString() } else { 'Unknown' }
    if ($state -and $state.State -ne 'Disabled') {
        $disable = Disable-WindowsOptionalFeature -Online -FeatureName $feature -NoRestart -ErrorAction SilentlyContinue
        if ($disable -and $disable.RestartNeeded) { $result.restart_needed = $true }
        $state = Get-WindowsOptionalFeature -Online -FeatureName $feature -ErrorAction SilentlyContinue
        $result.features[$feature] = if ($state) { $state.State.ToString() } else { 'Unknown' }
    }
}

$status = & "$env:SystemRoot\System32\wsl.exe" --status 2>&1
$result.wsl_status = (($status | Out-String).Trim() -replace "`r?`n", ' | ')
$list = & "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>&1
$result.wsl_list = (($list | Out-String).Trim() -replace "`r?`n", ' | ')

$result | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $StatePath -Encoding UTF8
$result | ConvertTo-Json -Depth 5

$ok = ($result.wsl_appx.Count -eq 0) -and
      ($result.distros.Count -eq 0) -and
      ($result.features['Microsoft-Windows-Subsystem-Linux'] -eq 'Disabled') -and
      ($result.features['VirtualMachinePlatform'] -eq 'Disabled')

if ($Restart) { Restart-Computer -Force; exit 0 }
if (-not $ok) { exit 2 }
exit 0
