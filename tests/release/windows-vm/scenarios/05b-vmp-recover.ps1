# After 05a + a host reboot, VMP is disabled while WSL features are ready.
# Setup must re-enable it and stop for a reboot instead of failing.
$ErrorActionPreference = 'Continue'

Get-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform |
    Select-Object FeatureName, State | Format-List | Out-String

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --progress-file 'C:\flashcli-test\progress-05b.txt'
"setup_exit=$LASTEXITCODE"

Get-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform |
    Select-Object FeatureName, State | Format-List | Out-String
