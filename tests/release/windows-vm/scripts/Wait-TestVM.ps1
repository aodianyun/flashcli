param(
    [string]$VMName = 'FLASHTEST-W11',
    [string]$User = 'vagrant',
    [string]$Password = 'vagrant',
    [int]$TimeoutMinutes = 45,
    [string]$LogPath = 'D:\vm\vms\FLASHTEST-W11-wait.log',
    [string]$StatePath = 'D:\vm\vms\FLASHTEST-W11-state.txt'
)

$ErrorActionPreference = 'Continue'
New-Item -ItemType Directory -Force -Path (Split-Path $LogPath) | Out-Null
$deadline = (Get-Date).AddMinutes($TimeoutMinutes)
$secure = ConvertTo-SecureString $Password -AsPlainText -Force
$cred = New-Object System.Management.Automation.PSCredential($User, $secure)
"wait_start=$(Get-Date -Format o) vm=$VMName" | Set-Content -LiteralPath $LogPath

while ((Get-Date) -lt $deadline) {
    try {
        $session = New-PSSession -VMName $VMName -Credential $cred -ErrorAction Stop
        "psdirect_connected=$(Get-Date -Format o)" | Add-Content -LiteralPath $LogPath
        $result = Invoke-Command -Session $session -ScriptBlock {
            $os = Get-CimInstance Win32_OperatingSystem
            $wslExe = Test-Path "$env:SystemRoot\System32\wsl.exe"
            $wslAppx = @(Get-AppxPackage -Name '*WindowsSubsystemForLinux*' -ErrorAction SilentlyContinue)
            $appInstaller = @(Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue)
            [pscustomobject]@{
                ComputerName = $env:COMPUTERNAME
                Caption      = $os.Caption
                Version      = $os.Version
                Build        = $os.BuildNumber
                User         = "$env:USERDOMAIN\$env:USERNAME"
                WSLExe       = $wslExe
                WSLAppx      = ($wslAppx | ForEach-Object { $_.PackageFullName }) -join ';'
                AppInstaller = ($appInstaller | ForEach-Object { $_.PackageFullName }) -join ';'
            }
        }
        $session | Remove-PSSession
        $result | Format-List | Out-String | Set-Content -LiteralPath $StatePath
        "state_written=$(Get-Date -Format o)" | Add-Content -LiteralPath $LogPath
        exit 0
    }
    catch {
        "$(Get-Date -Format o) waiting: $($_.Exception.Message)" | Add-Content -LiteralPath $LogPath
        Start-Sleep -Seconds 20
    }
}
"timeout=$(Get-Date -Format o)" | Add-Content -LiteralPath $LogPath
exit 1
