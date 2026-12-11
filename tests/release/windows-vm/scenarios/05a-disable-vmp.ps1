# Disables VirtualMachinePlatform (no restart) so 05b can prove Setup repairs it.
$ErrorActionPreference = 'Continue'

$feature = 'VirtualMachinePlatform'
$before = Get-WindowsOptionalFeature -Online -FeatureName $feature
"before=$($before.State)"
$result = Disable-WindowsOptionalFeature -Online -FeatureName $feature -NoRestart
"restart_needed=$($result.RestartNeeded)"
$after = Get-WindowsOptionalFeature -Online -FeatureName $feature
"after=$($after.State)"
"DISABLE_EXIT=0"
