param(
    [Parameter(Mandatory)][string]$Scenario,
    [string]$VMName = 'FLASHTEST-W11',
    [string]$User = 'vagrant',
    [string]$Password = 'vagrant',
    [string]$EvidenceDir = (Join-Path $PSScriptRoot '..\..\..\..\dist\windows-vm-evidence')
)

$ErrorActionPreference = 'Stop'

$secure = ConvertTo-SecureString $Password -AsPlainText -Force
$cred = New-Object System.Management.Automation.PSCredential($User, $secure)
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$out = Join-Path $EvidenceDir "$Scenario-$stamp"
New-Item -ItemType Directory -Force -Path $out | Out-Null

$session = New-PSSession -VMName $VMName -Credential $cred
try {
    $guest = Invoke-Command -Session $session -ScriptBlock {
        $os = Get-CimInstance Win32_OperatingSystem
        $wslExe = Test-Path "$env:SystemRoot\System32\wsl.exe"
        $wslAppx = @(Get-AppxPackage -Name '*WindowsSubsystemForLinux*' -ErrorAction SilentlyContinue)
        $appInstaller = @(Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue)
        $features = [ordered]@{}
        foreach ($name in @('Microsoft-Windows-Subsystem-Linux', 'VirtualMachinePlatform')) {
            $f = Get-WindowsOptionalFeature -Online -FeatureName $name -ErrorAction SilentlyContinue
            $features[$name] = if ($f) { $f.State.ToString() } else { 'Unknown' }
        }
        $distros = @()
        try {
            $distros = @(& "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>&1 |
                Where-Object { $_ -and ($_ -replace "`0", '').Trim() -ne '' } |
                ForEach-Object { ($_ -replace "`0", '').Trim() })
        } catch { }
        [pscustomobject]@{
            ComputerName  = $env:COMPUTERNAME
            Caption       = $os.Caption
            Version       = $os.Version
            Build         = $os.BuildNumber
            BootTime      = $os.LastBootUpTime
            WSLExe        = $wslExe
            WSLAppx       = ($wslAppx | ForEach-Object { $_.PackageFullName }) -join ';'
            AppInstaller  = ($appInstaller | ForEach-Object { "$($_.PackageFullName) $($_.Version)" }) -join ';'
            Features      = $features
            Distros       = $distros
            WSLStatus     = ((& "$env:SystemRoot\System32\wsl.exe" --status 2>&1 | Out-String).Trim() -replace "`r?`n", ' | ')
        }
    }
    $guest | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $out 'guest.json') -Encoding UTF8

    $paths = @(
        'C:\flashcli-test\task.log',
        'C:\flashcli-test\task.exit',
        'C:\flashcli-test\progress-*.txt',
        'C:\flashcli-test\cancel-*.txt'
    )
    foreach ($pattern in $paths) {
        $found = Invoke-Command -Session $session -ArgumentList $pattern -ScriptBlock {
            Get-ChildItem -Path $args[0] -ErrorAction SilentlyContinue | Select-Object -ExpandProperty FullName
        }
        foreach ($path in @($found)) {
            Copy-Item -FromSession $session -LiteralPath $path -Destination $out -Force
        }
    }

    foreach ($root in @(
            'C:\Users\vagrant\AppData\Local\flashcli-desktop\logs',
            'C:\Users\vagrant\AppData\Local\FlashServer\logs')) {
        $exists = Invoke-Command -Session $session -ArgumentList $root -ScriptBlock {
            Test-Path -LiteralPath $args[0]
        }
        if ($exists) {
            $dest = Join-Path $out ((Split-Path $root -Leaf) + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
            Copy-Item -FromSession $session -Path $root -Destination $dest -Recurse -Force
        }
    }

    $lxss = Invoke-Command -Session $session -ScriptBlock {
        Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss' -ErrorAction SilentlyContinue |
            ForEach-Object { Get-ItemProperty $_.PSPath } |
            Select-Object DistributionName, BasePath, Version, Flags
    }
    $lxss | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $out 'lxss.json') -Encoding UTF8
} finally {
    Remove-PSSession $session
}

Set-Content -LiteralPath (Join-Path $EvidenceDir 'latest.txt') -Value $out -Encoding ascii
Write-Output $out
