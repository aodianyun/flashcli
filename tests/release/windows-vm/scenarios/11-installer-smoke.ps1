# Clean-VM guest side of the Windows desktop installer smoke.
#
# The host stages the real Inno Setup installer plus C:\flashcli-test\
# installer-smoke-config.json and runs this script through Invoke-GuestScript
# (interactive elevated vagrant task). It installs silently, verifies progress,
# payload hashes, runtime/Agent health, then uninstalls and proves cleanup.
# The config flavor selects native Windows or Windows + WSL verification; the
# native path never invokes wsl.exe.
$ErrorActionPreference = 'Stop'

$configPath = 'C:\flashcli-test\installer-smoke-config.json'
if (-not (Test-Path -LiteralPath $configPath)) {
    throw "missing installer smoke config: $configPath"
}
$cfg = Get-Content -LiteralPath $configPath -Raw | ConvertFrom-Json

$installer = [string]$cfg.installer
$installerSha = ([string]$cfg.installer_sha256).ToLowerInvariant()
$installDir = [string]$cfg.install_dir
$installerLog = [string]$cfg.installer_log
$flavor = if ([string]$cfg.flavor) { [string]$cfg.flavor } else { 'wsl' }
$testDistro = [string]$cfg.test_distro
$rootfs = [string]$cfg.rootfs
$expected = @{}
foreach ($property in $cfg.expected.PSObject.Properties) {
    $expected[$property.Name] = ([string]$property.Value).ToLowerInvariant()
}
$switchInstaller = if ($cfg.switch_installer) { [string]$cfg.switch_installer } else { '' }
$switchInstallerSha = if ($cfg.switch_installer_sha256) { ([string]$cfg.switch_installer_sha256).ToLowerInvariant() } else { '' }
$switchFlavor = if ($cfg.switch_flavor) { [string]$cfg.switch_flavor } else { '' }
$switchExpected = @{}
if ($cfg.switch_expected) {
    foreach ($property in $cfg.switch_expected.PSObject.Properties) {
        $switchExpected[$property.Name] = ([string]$property.Value).ToLowerInvariant()
    }
}

if (-not (Test-Path -LiteralPath $installer)) { throw "installer not found: $installer" }
$actualInstallerSha = (Get-FileHash -LiteralPath $installer -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actualInstallerSha -ne $installerSha) { throw "installer SHA256 mismatch: $actualInstallerSha != $installerSha" }

function Get-DistroNames {
    @(& "$env:SystemRoot\System32\wsl.exe" --list --quiet 2>$null |
        ForEach-Object { ($_ -replace "`0", '').Trim() } |
        Where-Object { $_ })
}

function Stop-AgentProcesses {
    for ($i = 0; $i -lt 20; $i++) {
        $procs = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
            ($_.Name -in @('flashserver-agent.exe', 'flashserver.exe')) -or
            (($_.Name -in @('powershell.exe', 'wscript.exe')) -and $_.CommandLine -and
                ($_.CommandLine -match 'flashserver-agent\.(ps1|vbs)'))
        })
        if ($procs.Count -eq 0) { break }
        foreach ($proc in $procs) {
            Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
        }
        Start-Sleep -Milliseconds 300
    }
}

function Invoke-SmokeInstaller {
    param([string]$Path, [string]$LogPath, [string]$Label)
    if (Test-Path -LiteralPath $LogPath) { Remove-Item -LiteralPath $LogPath -Force }
    "Installing with $Label installer ..."
    $proc = Start-Process -FilePath $Path -PassThru -ArgumentList @(
        '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/TASKS=',
        "/DIR=`"$installDir`"", "/LOG=`"$LogPath`""
    )
    if (-not $proc.WaitForExit(600000)) {
        try { $proc.Kill() } catch {}
        throw "$Label installer did not exit within 600s"
    }
    if ($proc.ExitCode -ne 0) { throw "$Label installer exited $($proc.ExitCode)" }
    $deadline = (Get-Date).AddSeconds(120)
    while ((Get-Date) -lt $deadline) {
        if (Test-Path -LiteralPath $LogPath) {
            $text = Get-Content -LiteralPath $LogPath -Raw
            if ($text -match 'Log closed\.') { break }
        }
        Start-Sleep -Milliseconds 500
    }
    if (-not (Test-Path -LiteralPath $LogPath)) { throw "$Label installer log missing: $LogPath" }
    $text = Get-Content -LiteralPath $LogPath -Raw
    if ($text -notmatch 'Log closed\.') { throw "$Label installer log did not close" }
}

function Wait-SmokeHealth {
    $apiFile = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\api-url.txt'
    $apiUrl = 'http://localhost:8790'
    if (Test-Path -LiteralPath $apiFile) { $apiUrl = (Get-Content -LiteralPath $apiFile -Raw).Trim() }
    for ($i = 0; $i -lt 120; $i++) {
        try {
            $health = Invoke-RestMethod -Uri "$apiUrl/health" -TimeoutSec 3
            if ($health.status -eq 'ok') { return }
        } catch { }
        Start-Sleep -Seconds 2
    }
    throw "runtime health check failed after switch: $apiUrl/health"
}

function Wait-SmokeAgentReady {
    param([string]$ExpectedBackend)
    $control = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\agent\control.json'
    $lastError = 'control file not created'
    for ($i = 0; $i -lt 120; $i++) {
        try {
            if (Test-Path -LiteralPath $control) {
                $ctl = Get-Content -LiteralPath $control -Raw | ConvertFrom-Json
                if ((-not $ctl.backend) -or ($ctl.backend -eq $ExpectedBackend)) {
                    $status = Invoke-RestMethod -Uri "$($ctl.control_url)/v1/runtime/status" `
                        -Headers @{ 'X-Flashcli-Token' = $ctl.token } -TimeoutSec 5
                    if ($status.state -eq 'ready') { return $status }
                    $lastError = "state $($status.state)"
                } else {
                    $lastError = "backend $($ctl.backend)"
                }
            }
        } catch {
            $lastError = $_.Exception.Message
        }
        Start-Sleep -Seconds 1
    }
    throw "Agent did not become ready ($ExpectedBackend): $lastError"
}

function Assert-SmokePayload {
    param([hashtable]$ExpectedMap, [string]$Dir, [string]$Label)
    foreach ($rel in $ExpectedMap.Keys) {
        $path = Join-Path $Dir $rel
        if (-not (Test-Path -LiteralPath $path)) { throw "$Label payload missing: $rel" }
        $got = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($got -ne $ExpectedMap[$rel]) { throw "$Label payload hash mismatch: $rel" }
    }
    if (-not (Get-ChildItem (Join-Path $Dir 'payload') -Filter 'flashcli_bundle-*.whl' -ErrorAction SilentlyContinue | Select-Object -First 1)) {
        throw "$Label missing bundled flashcli_bundle wheel"
    }
}

if ($flavor -eq 'wsl') {
    if ((Get-DistroNames) -contains $testDistro) {
        throw "test distro $testDistro is already registered in the clean checkpoint"
    }
} elseif ($flavor -ne 'native') {
    throw "unknown installer smoke flavor: $flavor"
}
if (Get-NetTCPConnection -LocalPort 8790 -State Listen -ErrorAction SilentlyContinue) {
    throw 'port 8790 is already in use before installer smoke'
}
foreach ($tn in @('flashserver-agent', 'flashserver-wsl')) {
    if (Get-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue) {
        throw "scheduled task $tn already exists before installer smoke"
    }
}
$runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$preRun = (Get-ItemProperty -Path $runKey -Name 'flashserver-agent' -ErrorAction SilentlyContinue).'flashserver-agent'
if ($preRun) { throw "HKCU Run entry flashserver-agent already exists before installer smoke: $preRun" }

if ($flavor -eq 'wsl') {
    $env:FLASHCLI_SETUP_DISTRO = $testDistro
    if ($rootfs -and (Test-Path -LiteralPath $rootfs)) {
        $env:FLASHCLI_SETUP_DISTRO_ROOTFS = $rootfs
        "using local rootfs: $rootfs"
    }
}

$smokeError = $null
$cleanupErrors = @()
$installed = $false
try {
    if (Test-Path -LiteralPath $installDir) { Remove-Item -LiteralPath $installDir -Recurse -Force }
    if (Test-Path -LiteralPath $installerLog) { Remove-Item -LiteralPath $installerLog -Force }
    Remove-Item -LiteralPath (Join-Path $env:LOCALAPPDATA 'flashcli-desktop') -Recurse -Force -ErrorAction SilentlyContinue

    "Installing into $installDir ($flavor) ..."
    # Windows PowerShell's Start-Process -Wait waits for the whole descendant
    # tree. The native installer leaves the Agent/daemon running, so -Wait would
    # never return. Wait only for the installer process itself, then give the
    # detached child setup a bounded window to close its log.
    $proc = Start-Process -FilePath $installer -PassThru -ArgumentList @(
        '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/TASKS=',
        "/DIR=`"$installDir`"", "/LOG=`"$installerLog`""
    )
    $installed = $true
    if (-not $proc.WaitForExit(600000)) {
        try { $proc.Kill() } catch {}
        throw 'installer did not exit within 600s'
    }
    if ($proc.ExitCode -ne 0) { throw "installer exited $($proc.ExitCode)" }
    $logDeadline = (Get-Date).AddSeconds(120)
    while ((Get-Date) -lt $logDeadline) {
        if (Test-Path -LiteralPath $installerLog) {
            $installerLogText = Get-Content -LiteralPath $installerLog -Raw
            if ($installerLogText -match 'Log closed\.') { break }
        }
        Start-Sleep -Milliseconds 500
    }
    if (-not (Test-Path -LiteralPath $installerLog)) { throw "installer log missing: $installerLog" }
    $installerLogText = Get-Content -LiteralPath $installerLog -Raw
    if ($installerLogText -notmatch 'flashcli-progress step=[1-9][0-9]*/[1-9][0-9]* done=[01]') {
        throw 'installer never reported an intermediate progress step'
    }
    if ($installerLogText -notmatch 'flashcli-progress step=[1-9][0-9]*/[1-9][0-9]* done=0') {
        throw 'installer did not report in-progress (done=0) step state'
    }

    $apiUrl = 'http://localhost:8790'
    $apiFile = Join-Path $env:LOCALAPPDATA 'flashcli-desktop\api-url.txt'
    if (Test-Path -LiteralPath $apiFile) {
        $apiUrl = (Get-Content -LiteralPath $apiFile -Raw).Trim()
    }
    $health = $null
    for ($i = 0; $i -lt 120; $i++) {
        try { $health = Invoke-RestMethod -Uri "$apiUrl/health" -TimeoutSec 3; break } catch { Start-Sleep -Seconds 2 }
    }
    if (-not $health -or $health.status -ne 'ok') { throw "runtime health check failed: $apiUrl/health" }

    $stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
    if ($flavor -eq 'native') {
        $configPath = Join-Path $stateDir 'config.json'
        if (-not (Test-Path -LiteralPath $configPath)) { throw "missing native config: $configPath" }
        if (Test-Path -LiteralPath (Join-Path $stateDir 'distro.txt')) {
            throw 'native installer unexpectedly wrote WSL distro ownership marker distro.txt'
        }
        if ($installerLogText -match 'wsl\.exe') {
            throw 'native installer log mentions wsl.exe; the native flavor must not touch WSL'
        }
        # The Inno /LOG does not capture the child setup engine's stdout. Check the
        # real setup diagnostics, which is where the native backend would record
        # any WSL probe or invocation.
        $setupLog = Join-Path $stateDir 'logs\setup.log'
        if (-not (Test-Path -LiteralPath $setupLog)) {
            throw "missing native setup log: $setupLog"
        }
        $setupLogText = Get-Content -LiteralPath $setupLog -Raw
        if ($setupLogText -match '(?i)wsl\.exe') {
            throw 'native setup log mentions wsl.exe; the native flavor must not touch WSL'
        }
        if (Get-ScheduledTask -TaskName 'flashserver-agent' -ErrorAction SilentlyContinue) {
            throw 'native installer created an ONLOGON scheduled task; the no-admin per-user logon entry is required'
        }
        $runValue = (Get-ItemProperty -Path $runKey -Name 'flashserver-agent' -ErrorAction SilentlyContinue).'flashserver-agent'
        if (-not $runValue) { throw 'native installer did not register the current-user HKCU logon entry' }
        if ($runValue -notmatch 'flashserver-agent\.vbs') {
            throw "native logon entry does not launch the hidden agent wrapper: $runValue"
        }
        # Fresh native installs keep their data/home in the program directory.
        $marker = Join-Path $installDir 'flashserver\autostart'
        if (-not (Test-Path -LiteralPath $marker)) { throw "missing native autostart marker: $marker" }
        if ((Get-Content -LiteralPath $marker -Raw).Trim() -ne 'enabled') {
            throw 'native autostart marker is not enabled after install'
        }
        $daemon = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
            $_.Name -eq 'flashserver.exe'
        })
        if ($daemon.Count -eq 0) { throw 'native flashserver.exe daemon is not running' }
        if (-not (Get-Process -Name 'flashserver-agent' -ErrorAction SilentlyContinue)) {
            throw 'native flashserver-agent.exe process is not running'
        }
        '[ok] native runtime, current-user logon entry, and autostart marker are active'
    }
    else {
        $distro = 'flashserver_ubuntu'
        $distroFile = Join-Path $stateDir 'distro.txt'
        if (Test-Path -LiteralPath $distroFile) {
            $distro = (Get-Content -LiteralPath $distroFile -Raw).Trim()
        }
        if ($distro -ne $testDistro) {
            throw "installer used WSL distro '$distro', expected '$testDistro'"
        }
        if (Test-Path -LiteralPath (Join-Path $stateDir 'config.json')) {
            throw 'WSL installer unexpectedly wrote a native Windows config.json'
        }

        $state = (& "$env:SystemRoot\System32\wsl.exe" -d $distro -u root systemctl is-active flashserver 2>&1 | Out-String).Trim()
        if ($state -ne 'active') { throw "runtime service flashserver is not active in WSL: $state" }
    }

    $control = Join-Path $stateDir 'agent\control.json'
    for ($i = 0; $i -lt 30 -and -not (Test-Path -LiteralPath $control); $i++) { Start-Sleep -Seconds 1 }
    if (-not (Test-Path -LiteralPath $control)) { throw "missing control endpoint: $control" }
    $ctl = Get-Content -LiteralPath $control -Raw | ConvertFrom-Json
    if ($ctl.backend -and $ctl.backend -ne $flavor) {
        throw "Agent control file reports backend '$($ctl.backend)', expected '$flavor'"
    }
    $runtimeStatus = Invoke-RestMethod -Uri "$($ctl.control_url)/v1/runtime/status" `
        -Headers @{ 'X-Flashcli-Token' = $ctl.token } -TimeoutSec 10
    if ($runtimeStatus.state -ne 'ready') {
        throw "Agent reports state '$($runtimeStatus.state)' instead of ready"
    }
    '[ok] runtime ready through the Agent'

    foreach ($rel in $expected.Keys) {
        $path = Join-Path $installDir $rel
        if (-not (Test-Path -LiteralPath $path)) { throw "installed payload missing: $rel" }
        $got = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($got -ne $expected[$rel]) { throw "installed payload hash mismatch: $rel" }
    }
    $bundleWheel = Get-ChildItem (Join-Path $installDir 'payload') -Filter 'flashcli_bundle-*.whl' -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if (-not $bundleWheel) { throw 'installed payload missing: flashcli_bundle-*.whl' }
    '[ok] payload hashes verified'

    if ($flavor -eq 'wsl') {
        $reinstallLog = $installerLog -replace '\.log$', '-wsl-reinstall.log'
        Invoke-SmokeInstaller -Path $installer -LogPath $reinstallLog -Label 'WSL reinstall'
        Wait-SmokeHealth
        $null = Wait-SmokeAgentReady -ExpectedBackend 'wsl'
        $reinstallDistro = 'flashserver_ubuntu'
        $reinstallDistroFile = Join-Path $stateDir 'distro.txt'
        if (Test-Path -LiteralPath $reinstallDistroFile) { $reinstallDistro = (Get-Content -LiteralPath $reinstallDistroFile -Raw).Trim() }
        if ($reinstallDistro -ne $testDistro) { throw "WSL reinstall used distro '$reinstallDistro', expected '$testDistro'" }
        $reinstallState = (& "$env:SystemRoot\System32\wsl.exe" -d $reinstallDistro -u root systemctl is-active flashserver 2>&1 | Out-String).Trim()
        if ($reinstallState -ne 'active') { throw "runtime service after WSL reinstall is not active: $reinstallState" }
        Assert-SmokePayload -ExpectedMap $expected -Dir $installDir -Label 'reinstalled WSL'
        '[ok] WSL reinstall over existing WSL verified'
    }

    if ($switchInstaller) {
        if ($flavor -ne 'wsl' -or $switchFlavor -ne 'native') {
            throw "unsupported flavor switch in smoke: $flavor -> $switchFlavor"
        }
        if (-not (Test-Path -LiteralPath $switchInstaller)) { throw "switch installer not found: $switchInstaller" }
        $switchSha = (Get-FileHash -LiteralPath $switchInstaller -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($switchSha -ne $switchInstallerSha) { throw "switch installer SHA256 mismatch: $switchSha != $switchInstallerSha" }

        $switchLog = $installerLog -replace '\.log$', '-wsl-to-native.log'
        Invoke-SmokeInstaller -Path $switchInstaller -LogPath $switchLog -Label 'WSL -> native switch'
        $flavorPath = Join-Path $stateDir 'installed-flavor.txt'
        if (-not (Test-Path -LiteralPath $flavorPath) -or ((Get-Content -LiteralPath $flavorPath -Raw).Trim() -ne 'native')) {
            throw 'WSL -> native switch did not record native flavor'
        }
        Wait-SmokeHealth
        if (-not (Test-Path -LiteralPath (Join-Path $stateDir 'config.json'))) { throw 'native flavor config missing after switch' }
        $runValue = (Get-ItemProperty -Path $runKey -Name 'flashserver-agent' -ErrorAction SilentlyContinue).'flashserver-agent'
        if (-not $runValue -or $runValue -notmatch 'flashserver-agent\.vbs') { throw 'native logon entry missing after switch' }
        $marker = Join-Path $installDir 'flashserver\autostart'
        if (-not (Test-Path -LiteralPath $marker) -or ((Get-Content -LiteralPath $marker -Raw).Trim() -ne 'enabled')) {
            throw 'native autostart marker missing after switch'
        }
        if (-not (Get-Process -Name 'flashserver-agent' -ErrorAction SilentlyContinue) -or
            -not (Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object { $_.Name -eq 'flashserver.exe' })) {
            throw 'native runtime processes missing after switch'
        }
        $null = Wait-SmokeAgentReady -ExpectedBackend 'native'
        Assert-SmokePayload -ExpectedMap $switchExpected -Dir $installDir -Label 'switched native'
        '[ok] WSL -> native switch verified'

        $backLog = $installerLog -replace '\.log$', '-native-to-wsl.log'
        Invoke-SmokeInstaller -Path $installer -LogPath $backLog -Label 'native -> WSL switch'
        if (-not (Test-Path -LiteralPath $flavorPath) -or ((Get-Content -LiteralPath $flavorPath -Raw).Trim() -ne 'wsl')) {
            throw 'native -> WSL switch did not record wsl flavor'
        }
        Wait-SmokeHealth
        if (Test-Path -LiteralPath (Join-Path $stateDir 'config.json')) { throw 'native config.json remains after switching back to WSL' }
        $distro = 'flashserver_ubuntu'
        $distroFile = Join-Path $stateDir 'distro.txt'
        if (Test-Path -LiteralPath $distroFile) { $distro = (Get-Content -LiteralPath $distroFile -Raw).Trim() }
        if ($distro -ne $testDistro) { throw "switch-back WSL installer used distro '$distro', expected '$testDistro'" }
        $state = (& "$env:SystemRoot\System32\wsl.exe" -d $distro -u root systemctl is-active flashserver 2>&1 | Out-String).Trim()
        if ($state -ne 'active') { throw "runtime service after switch-back is not active in WSL: $state" }
        $null = Wait-SmokeAgentReady -ExpectedBackend 'wsl'
        Assert-SmokePayload -ExpectedMap $expected -Dir $installDir -Label 'switched-back WSL'
        '[ok] native -> WSL switch verified'
    }
}
catch {
    $smokeError = $_
}
finally {
    $uninstall = Join-Path $installDir 'unins000.exe'
    if (Test-Path -LiteralPath $uninstall) {
        try {
            $unins = Start-Process -FilePath $uninstall -Wait -PassThru -ArgumentList @(
                '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART'
            )
            if ($unins.ExitCode -ne 0) { $cleanupErrors += "uninstaller exited $($unins.ExitCode)" }
        } catch {
            $cleanupErrors += "uninstaller failed: $_"
        }
    }
    if (Test-Path -LiteralPath $installDir) {
        Remove-Item -LiteralPath $installDir -Recurse -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $installDir) { $cleanupErrors += "install dir still present: $installDir" }
    }
    Stop-AgentProcesses
    if ($flavor -eq 'wsl') {
        & "$env:SystemRoot\System32\wsl.exe" --terminate $testDistro 2>&1 | Out-Null
        & "$env:SystemRoot\System32\wsl.exe" --unregister $testDistro 2>&1 | Out-Null
        Start-Sleep -Seconds 2
        if ((Get-DistroNames) -contains $testDistro) {
            $cleanupErrors += "test distro still registered: $testDistro"
        }
    }
    foreach ($tn in @('flashserver-agent', 'flashserver-wsl')) {
        $task = Get-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue
        if ($task) {
            Stop-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue
            Unregister-ScheduledTask -TaskName $tn -Confirm:$false -ErrorAction SilentlyContinue
            if (Get-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue) {
                $cleanupErrors += "scheduled task still present: $tn"
            }
        }
    }
    Get-NetFirewallRule -DisplayName 'FlashServer models' -ErrorAction SilentlyContinue |
        Remove-NetFirewallRule -ErrorAction SilentlyContinue
    if (Get-NetFirewallRule -DisplayName 'FlashServer models' -ErrorAction SilentlyContinue) {
        $cleanupErrors += 'firewall rule still present: FlashServer models'
    }
    $stateDir = Join-Path $env:LOCALAPPDATA 'flashcli-desktop'
    if ($installed -and (Test-Path -LiteralPath (Join-Path $stateDir 'config.json'))) {
        $cleanupErrors += 'uninstaller left native config.json behind'
    }
    if ($installed -and (Test-Path -LiteralPath (Join-Path $installDir 'flashserver\autostart'))) {
        $cleanupErrors += 'uninstaller left native autostart marker behind'
    }
    $remainingRun = (Get-ItemProperty -Path $runKey -Name 'flashserver-agent' -ErrorAction SilentlyContinue).'flashserver-agent'
    if ($installed -and $remainingRun) {
        $cleanupErrors += 'uninstaller left HKCU logon entry behind'
        Remove-ItemProperty -Path $runKey -Name 'flashserver-agent' -ErrorAction SilentlyContinue
    }
    for ($i = 0; $i -lt 20 -and (Test-Path -LiteralPath $stateDir); $i++) {
        Remove-Item -LiteralPath $stateDir -Recurse -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $stateDir) { Start-Sleep -Milliseconds 300 }
    }
    if (Test-Path -LiteralPath $stateDir) { $cleanupErrors += "client state dir still present: $stateDir" }
    for ($i = 0; $i -lt 30; $i++) {
        if (-not (Get-NetTCPConnection -LocalPort 8790 -State Listen -ErrorAction SilentlyContinue)) { break }
        Start-Sleep -Seconds 1
    }
    if (Get-NetTCPConnection -LocalPort 8790 -State Listen -ErrorAction SilentlyContinue) {
        $cleanupErrors += 'port 8790 still listening after cleanup'
    }
    if (Get-Process -Name 'flashserver-agent', 'flashserver' -ErrorAction SilentlyContinue) {
        $cleanupErrors += 'flashserver process still running after cleanup'
    }
}

if ($cleanupErrors.Count -gt 0) {
    $message = 'install smoke cleanup failed: ' + ($cleanupErrors -join '; ')
    if ($null -ne $smokeError) {
        "primary error: $($smokeError.Exception.Message)"
    }
    throw $message
}
if ($null -ne $smokeError) {
    throw $smokeError
}
'[ok] clean VM installer smoke passed'
exit 0
