param(
    [string]$VMName = 'FLASHTEST-W11',
    [switch]$Restart
)

$ErrorActionPreference = 'Continue'
Import-Module Hyper-V -ErrorAction Stop

# Ensure a console window exists; the existing elevated vmconnect can be reused.
$vc = Get-Process vmconnect -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $vc) {
    $vc = Start-Process -FilePath "$env:WINDIR\System32\vmconnect.exe" -ArgumentList 'localhost', $VMName -PassThru
    Start-Sleep -Seconds 4
}

if ($Restart) {
    Stop-VM -Name $VMName -TurnOff -Force -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 1
    Start-VM -Name $VMName
    Start-Sleep -Seconds 2
}

Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName Microsoft.VisualBasic
for ($i = 0; $i -lt 30; $i++) {
    try { [Microsoft.VisualBasic.Interaction]::AppActivate($vc.Id) | Out-Null } catch {}
    try { [System.Windows.Forms.SendKeys]::SendWait(' ') } catch {}
    Start-Sleep -Milliseconds 500
}
"boot_key_sent=$(Get-Date -Format o) vm=$VMName state=$((Get-VM -Name $VMName).State)"
