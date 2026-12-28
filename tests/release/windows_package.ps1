# Release-windows acceptance: build the real desktop client and Inno Setup
# installer, then verify the published artifact and (when elevated) install it.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1
#   powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke
#
# Requires: cargo (MSVC), Inno Setup 6.6+, and dist/go produced by scripts/build_go.sh
# (Linux amd64 + Windows CLI/setup assets). -InstallSmoke requires an elevated shell.

param(
    [switch]$InstallSmoke,
    [switch]$SmokeOnly,
    [ValidateSet("both", "native", "wsl")]
    [string]$Flavor = "both",
    [switch]$ServerOnly,
    [switch]$SkipClient,
    [string]$OutDir = "",
    [string]$ServerOutDir = ""
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
if ($SmokeOnly -and -not $InstallSmoke) { throw "-SmokeOnly requires -InstallSmoke" }

function Invoke-SchtasksQuiet {
    param([Parameter(ValueFromRemainingArguments = $true)][string[]]$Arguments)
    $previous = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        & schtasks.exe @Arguments 2>&1 | Out-Null
        return $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }
}

function Stop-FlashserverAgentProcesses {
    # The agent task runs a PowerShell/VBS wrapper that respawns the exe if it
    # is killed alone. Stop both the wrapper and the child (including a smoke
    # agent started with --distro flashserver_test_win_ubuntu24).
    for ($i = 0; $i -lt 20; $i++) {
        $procs = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
            ($_.Name -eq "flashserver-agent.exe") -or
            (($_.Name -in @("powershell.exe", "wscript.exe")) -and $_.CommandLine -and
                ($_.CommandLine -match 'flashserver-agent\.(ps1|vbs)'))
        })
        if ($procs.Count -eq 0) { break }
        foreach ($proc in $procs) {
            Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
        }
        Start-Sleep -Milliseconds 300
    }
}

$VersionLine = Select-String -Path (Join-Path $Root "pyproject.toml") -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1
if (-not $VersionLine) { throw "cannot read version from pyproject.toml" }
$Version = $VersionLine.Matches[0].Groups[1].Value
$ShortVersion = (($Version -split '\.')[0..2] -join '.')

$CargoLine = Select-String -Path (Join-Path $Root "desktop\Cargo.toml") -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1
if (-not $CargoLine) { throw "cannot read version from desktop/Cargo.toml" }
if ($CargoLine.Matches[0].Groups[1].Value -ne $ShortVersion) {
    throw "desktop/Cargo.toml version does not match pyproject prefix $ShortVersion"
}

$GoDist = Join-Path $Root "dist\go"
$RequiredAssets = @(
    "flashcli-linux-amd64",
    "flashcli-windows-amd64.exe",
    "flashserver-linux-amd64",
    "flashserver-windows-amd64.exe",
    "flashserver-agent-windows-amd64.exe",
    "flashserver-setup-windows-amd64.exe"
)
foreach ($name in $RequiredAssets) {
    $path = Join-Path $GoDist $name
    if (-not (Test-Path $path)) { throw "missing $path; run bash scripts/build_go.sh first" }
}

$Sums = @{}
foreach ($line in Get-Content (Join-Path $GoDist "sha256sums.txt")) {
    if (-not $line.Trim()) { continue }
    $parts = $line -split '\s+', 2
    $Sums[$parts[1].Trim()] = $parts[0].ToLower()
}
foreach ($name in $RequiredAssets) {
    $actual = (Get-FileHash (Join-Path $GoDist $name) -Algorithm SHA256).Hash.ToLower()
    if (-not $Sums.ContainsKey($name) -or $Sums[$name] -ne $actual) {
        throw "dist/go checksum mismatch for $name; rerun scripts/build_go.sh"
    }
}

# A checksum only proves the files match their own manifest. Verify the
# injected version too, so a stale dist/go cannot be packaged under a new
# pyproject version.
$setupExe = Join-Path $GoDist "flashserver-setup-windows-amd64.exe"
$goVersion = (& $setupExe --version | Out-String).Trim()
if ($goVersion -ne $Version) {
    throw "dist/go was built for $goVersion, expected $Version; rerun bash scripts/build_go.sh"
}

if ($ServerOnly -and $ServerOutDir) {
    $OutDir = $ServerOutDir
} elseif (-not $ServerOnly -and $OutDir) {
    # keep the caller-provided UI directory
} else {
    $OutDir = if ($ServerOnly) { "dist\windows-server" } else { "dist\windows" }
}
$Out = if ([IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $Root $OutDir }

if (-not $ServerOnly -and -not $SkipClient) {
if (-not $SmokeOnly) {
    $cargoBin = Join-Path $env:USERPROFILE ".cargo\bin"
    if (Test-Path $cargoBin) { $env:PATH = "$cargoBin;$env:PATH" }
    if (-not (Get-Command "cargo" -ErrorAction SilentlyContinue)) {
        $rustup = Join-Path $env:USERPROFILE ".rustup\toolchains"
        if (Test-Path $rustup) {
            foreach ($toolchain in Get-ChildItem $rustup -Directory) {
                $bin = Join-Path $toolchain.FullName "bin"
                if (Test-Path (Join-Path $bin "cargo.exe")) {
                    $env:PATH = "$bin;$env:PATH"
                    break
                }
            }
        }
    }
    if (-not (Get-Command "cargo" -ErrorAction SilentlyContinue)) {
        throw "cargo not found; install the Rust MSVC toolchain"
    }

    Write-Host "[1/3] desktop release build ..."
    Push-Location (Join-Path $Root "desktop")
    try {
        $previous = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        try {
            & cargo build --release
            $code = $LASTEXITCODE
        }
        finally {
            $ErrorActionPreference = $previous
        }
        if ($code -ne 0) { throw "cargo build --release failed (exit $code)" }
    }
    finally {
        Pop-Location
    }
}
$ClientExe = Join-Path $Root "desktop\target\release\flashcli-desktop.exe"
}
if (-not $ServerOnly) {
    if (-not (Test-Path $ClientExe)) { throw "missing $ClientExe" }
    $bytes = [System.IO.File]::ReadAllBytes($ClientExe)
    $peOffset = [BitConverter]::ToInt32($bytes, 0x3C)
    $subsystem = [BitConverter]::ToUInt16($bytes, $peOffset + 24 + 68)
    if ($subsystem -ne 2) {
        throw "desktop client subsystem is $subsystem; expected 2 (Windows GUI)"
    }
}

Write-Host "[2/3] Inno Setup installer ..."
if (-not $SmokeOnly) {
    if (Test-Path $Out) { Remove-Item $Out -Recurse -Force }
    & (Join-Path $Root "scripts\build_windows_package.ps1") -SkipGo -ServerOnly:$ServerOnly -SkipClient:$SkipClient -OutDir $OutDir
    if ($LASTEXITCODE -ne 0) { throw "build_windows_package.ps1 failed (exit $LASTEXITCODE)" }
} elseif (-not (Test-Path -LiteralPath $Out)) {
    throw "-SmokeOnly requires previously built installers in $Out"
}

function Test-InstallerArtifact([string]$Name) {
    $artifact = Get-ChildItem $Out -Filter $Name -File |
        Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $artifact) { throw "installer output not found in ${OutDir}: $Name" }
    if ($artifact.Length -lt 5MB) { throw "installer $Name is unexpectedly small: $($artifact.Length) bytes" }
    $bytes = [System.IO.File]::ReadAllBytes($artifact.FullName)
    if ($bytes[0] -ne 0x4D -or $bytes[1] -ne 0x5A) {
        throw "installer $Name is not a PE executable"
    }
    $info = (Get-Item $artifact.FullName).VersionInfo
    $text = "$($info.ProductVersion) $($info.FileVersion)"
    if (-not ($text -match [regex]::Escape($ShortVersion))) {
        throw "installer $Name version metadata does not contain $ShortVersion (got '$text')"
    }
    return [ordered]@{
        file = $artifact
        name = $artifact.Name
        version = $text
        sha256 = (Get-FileHash $artifact.FullName -Algorithm SHA256).Hash.ToLower()
    }
}

$nativeSetupName = if ($ServerOnly) { "flashcli-server-setup-windows-amd64.exe" } else { "flashcli-desktop-setup-windows-amd64.exe" }
$wslSetupName = if ($ServerOnly) { "flashcli-server-setup-windows-wsl-amd64.exe" } else { "flashcli-desktop-setup-windows-wsl-amd64.exe" }
$nativeSetup = Test-InstallerArtifact $nativeSetupName
$wslSetup = Test-InstallerArtifact $wslSetupName
$setup = $nativeSetup.file
$hash = $nativeSetup.sha256

Write-Host "[3/3] verify published installers ..."
foreach ($artifact in @($nativeSetup, $wslSetup)) {
    Write-Host "Package: $($artifact.file.FullName)"
    Write-Host "Size:    $($artifact.file.Length) bytes"
    Write-Host "SHA256:  $($artifact.sha256)"
    Write-Host "Version: $($artifact.version)"
}

$EmbedName = "flashserver-embed-windows-amd64.zip"
$EmbedPath = Join-Path $Root "dist\windows-embed\$EmbedName"
$EmbedHash = $null
if (-not $ServerOnly) {
    if (-not (Test-Path $EmbedPath)) { throw "missing Windows embed zip: $EmbedPath" }
    if ((Get-Item $EmbedPath).Length -lt 5MB) { throw "Windows embed zip is unexpectedly small" }
    $EmbedHash = (Get-FileHash $EmbedPath -Algorithm SHA256).Hash.ToLower()
    $verifyDir = Join-Path $env:TEMP ("flashcli-embed-verify-" + [guid]::NewGuid().ToString("N"))
    try {
        Expand-Archive -Path $EmbedPath -DestinationPath $verifyDir -Force
        foreach ($rel in @(
            "flashserver-embed-windows-amd64\flashserver-setup.exe",
            "flashserver-embed-windows-amd64\payload\flashserver-linux-amd64",
            "flashserver-embed-windows-amd64\payload\flashserver-windows-amd64.exe",
            "flashserver-embed-windows-amd64\payload\flashserver-agent-windows-amd64.exe",
            "flashserver-embed-windows-amd64\install-ui.ps1"
        )) {
            if (-not (Test-Path (Join-Path $verifyDir $rel))) { throw "Windows embed zip missing: $rel" }
        }
    }
    finally {
        Remove-Item $verifyDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

# Exercise the real setup binary against the exact payload layout the Inno
# installer creates. This catches renamed-payload regressions without elevation.
$checkDir = Join-Path $env:TEMP ("flashcli-assets-check-" + [guid]::NewGuid().ToString("N"))
try {
    New-Item -ItemType Directory -Force -Path $checkDir | Out-Null
    Copy-Item (Join-Path $GoDist "flashserver-setup-windows-amd64.exe") (Join-Path $checkDir "flashserver-setup.exe")
    Copy-Item (Join-Path $GoDist "flashserver-agent-windows-amd64.exe") (Join-Path $checkDir "flashserver-agent.exe")
    Copy-Item (Join-Path $GoDist "flashserver-linux-amd64") (Join-Path $checkDir "flashserver-linux-amd64")
    $setupCheck = Join-Path $GoDist "flashserver-setup-windows-amd64.exe"
    $checkOutput = & $setupCheck --check-assets --backend wsl --bin-dir $checkDir --agent 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "setup --check-assets (wsl) failed: $($checkOutput -join ' ')"
    }
    if (-not (($checkOutput -join "`n") -match "assets ok:")) {
        throw "setup --check-assets (wsl) did not report success: $($checkOutput -join ' ')"
    }
    $nativeCheckDir = Join-Path $env:TEMP ("flashcli-native-assets-check-" + [guid]::NewGuid().ToString("N"))
    try {
        New-Item -ItemType Directory -Force -Path $nativeCheckDir | Out-Null
        Copy-Item (Join-Path $GoDist "flashserver-setup-windows-amd64.exe") (Join-Path $nativeCheckDir "flashserver-setup.exe")
        Copy-Item (Join-Path $GoDist "flashserver-agent-windows-amd64.exe") (Join-Path $nativeCheckDir "flashserver-agent.exe")
        Copy-Item (Join-Path $GoDist "flashserver-windows-amd64.exe") (Join-Path $nativeCheckDir "flashserver.exe")
        $nativeCheck = & $setupCheck --check-assets --backend native --bin-dir $nativeCheckDir --agent 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "setup --check-assets (native) failed: $($nativeCheck -join ' ')"
        }
        if (-not (($nativeCheck -join "`n") -match "assets ok:")) {
            throw "setup --check-assets (native) did not report success: $($nativeCheck -join ' ')"
        }
    }
    finally {
        Remove-Item $nativeCheckDir -Recurse -Force -ErrorAction SilentlyContinue
    }
    Write-Host "[ok] native and WSL payload assets recognized by setup"
}
finally {
    Remove-Item $checkDir -Recurse -Force -ErrorAction SilentlyContinue
}

$NativeSmokePassed = $false
$WslSmokePassed = $false
$HostInstallOverride = $false
$SmokeVM = ""
if ($env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM) { $SmokeVM = $env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM.Trim() }
$SmokeCheckpoint = "wsl-ready-logon"
if ($env:FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT) { $SmokeCheckpoint = $env:FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT.Trim() }
$NativeSmokeCheckpoint = "clean-no-wsl-v3"
if ($env:FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT) { $NativeSmokeCheckpoint = $env:FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT.Trim() }
$CleanVmSmokes = @{}
$TargetFlavors = if ($Flavor -eq "both") { @("native", "wsl") } else { @($Flavor) }
if ($InstallSmoke -and $SmokeVM) {
    $principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw "-InstallSmoke requires an elevated shell (Hyper-V and clean VM installer verification)"
    }
    foreach ($smokeFlavor in $TargetFlavors) {
        $artifact = if ($smokeFlavor -eq "native") { $nativeSetup } else { $wslSetup }
        $checkpoint = if ($smokeFlavor -eq "native") { $NativeSmokeCheckpoint } else { $SmokeCheckpoint }
        $vmResultPath = Join-Path $env:TEMP ("flashcli-vm-install-smoke-" + $smokeFlavor + "-" + [guid]::NewGuid().ToString("N") + ".json")
        try {
            $switchInstaller = if (($smokeFlavor -eq "wsl") -and (-not $ServerOnly)) { $nativeSetup.file.FullName } else { "" }
            & (Join-Path $Root "tests\release\windows-vm\scripts\run-installer-smoke.ps1") `
                -VMName $SmokeVM -Checkpoint $checkpoint -Flavor $smokeFlavor -InstallerPath $artifact.file.FullName `
                -SwitchInstallerPath $switchInstaller `
                -GoDist $GoDist -ClientExe $ClientExe -ServerOnly:$ServerOnly -OutputJson $vmResultPath
            if (-not (Test-Path -LiteralPath $vmResultPath)) { throw "clean VM installer smoke produced no result: $vmResultPath" }
            $result = Get-Content -LiteralPath $vmResultPath -Raw -Encoding UTF8 | ConvertFrom-Json
            if (-not $result.ok -or -not $result.cleanup_ok) {
                throw "clean VM installer smoke ($smokeFlavor) did not pass/clean up: $($result | ConvertTo-Json -Compress)"
            }
            $CleanVmSmokes[$smokeFlavor] = $result
            if ($smokeFlavor -eq "native") { $NativeSmokePassed = $true } else { $WslSmokePassed = $true }
            $HostInstallOverride = $false
            Write-Host "[ok] $smokeFlavor install smoke passed in clean VM $SmokeVM ($checkpoint)"
        }
        finally {
            Remove-Item -LiteralPath $vmResultPath -Force -ErrorAction SilentlyContinue
        }
    }
}
elseif ($InstallSmoke -and ($TargetFlavors -contains "native")) {
    throw "native Windows installer smoke requires FLASHCLI_WINDOWS_INSTALL_SMOKE_VM pointing at a clean no-WSL VM/checkpoint (set FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT, default clean-no-wsl-v3); pass -Flavor wsl for the legacy host smoke"
}
elseif ($InstallSmoke) {
    $principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw "-InstallSmoke requires an elevated shell (installer PrivilegesRequired=admin)"
    }
    # The installer configures the shared WSL runtime and writes client state
    # under %LOCALAPPDATA%\flashcli-desktop. Running it on a host that already
    # has flashcli-desktop/server installed would reconfigure or restart the
    # user's runtime. Require a disposable host/VM unless explicitly allowed.
    $TestDistro = if ($env:FLASHCLI_TEST_WSL_INSTALLER_DISTRO) { $env:FLASHCLI_TEST_WSL_INSTALLER_DISTRO } else { "flashserver_test_win_ubuntu24" }
    if ($TestDistro -eq "flashserver_ubuntu") {
        throw "FLASHCLI_TEST_WSL_INSTALLER_DISTRO must not be the host runtime distro flashserver_ubuntu"
    }
    if ($env:FLASHCLI_ALLOW_HOST_INSTALL_SMOKE -ne "1") {
        $hostBases = @($env:ProgramFiles, ${env:ProgramFiles(x86)})
        if ($env:LOCALAPPDATA) { $hostBases += (Join-Path $env:LOCALAPPDATA "Programs") }
        $hostPaths = @()
        foreach ($base in $hostBases) {
            if (-not $base) { continue }
            $hostPaths += Join-Path $base "flashcli-desktop\flashcli-desktop.exe"
            $hostPaths += Join-Path $base "flashcli-server\payload\flashserver-setup.exe"
        }
        $hostInstall = $hostPaths | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
        if ($hostInstall) {
            throw "refusing -InstallSmoke on a host with flashcli-desktop/server installed ($hostInstall); the installer reconfigures the shared WSL runtime and %LOCALAPPDATA%\flashcli-desktop. Run it on a disposable host/VM, or set FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1 if you accept the impact."
        }
        $stateDistroFile = Join-Path $env:LOCALAPPDATA "flashcli-desktop\distro.txt"
        if (Test-Path $stateDistroFile) {
            $stateDistro = (Get-Content $stateDistroFile -Raw).Trim()
            if ($stateDistro -and $stateDistro -ne $TestDistro) {
                throw "refusing -InstallSmoke: existing flashcli-desktop state points to WSL distro '$stateDistro'. Use a disposable host/VM, or set FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1 if you accept the impact."
            }
        }
        $uninstallRoots = @(
            "HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall",
            "HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall",
            "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall"
        )
        foreach ($uninstallRoot in $uninstallRoots) {
            if (-not (Test-Path $uninstallRoot)) { continue }
            foreach ($key in Get-ChildItem $uninstallRoot -ErrorAction SilentlyContinue) {
                $props = Get-ItemProperty $key.PSPath -ErrorAction SilentlyContinue
                if ($props.DisplayName -match '^flashcli[- ](desktop|server)') {
                    throw "refusing -InstallSmoke: '$($props.DisplayName)' is installed ($($props.InstallLocation)). Use a disposable host/VM, or set FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1 if you accept the impact."
                }
            }
        }
    }
    if (Get-NetTCPConnection -LocalPort 8790 -State Listen -ErrorAction SilentlyContinue) {
        throw "port 8790 is already in use; the install smoke needs a disposable runtime and must not collide with an existing flashserver"
    }
    $env:FLASHCLI_SETUP_DISTRO = $TestDistro
    $existingTestDistros = @(& wsl.exe --list --quiet 2>$null |
        ForEach-Object { ($_ -replace "`0", "").Trim() } |
        Where-Object { $_ })
    if ($existingTestDistros -contains $TestDistro) {
        Write-Host "[i] unregistering stale test distro $TestDistro"
        & wsl.exe --unregister $TestDistro 2>&1 | Out-Null
        Start-Sleep -Seconds 2
    }
    $WslRoot = if ($env:FLASHCLI_TEST_WSL_ROOT) { $env:FLASHCLI_TEST_WSL_ROOT } else { "D:\WSL" }
    $WslVolume = Split-Path -Qualifier $WslRoot
    if ($WslVolume -and -not (Test-Path ($WslVolume + "\"))) {
        throw "test WSL root $WslRoot is on $WslVolume, which is not available; set FLASHCLI_TEST_WSL_ROOT to an existing NTFS volume"
    }
    New-Item -ItemType Directory -Force -Path $WslRoot | Out-Null
    $env:FLASHCLI_SETUP_WSL_DIR = Join-Path $WslRoot $TestDistro
    $rootfs = if ($env:FLASHCLI_TEST_WSL_ROOTFS) { $env:FLASHCLI_TEST_WSL_ROOTFS } else {
        Join-Path $WslRoot "rootfs\noble-server-cloudimg-amd64-root.tar.xz"
    }
    if ($rootfs -and (Test-Path $rootfs)) {
        $env:FLASHCLI_SETUP_DISTRO_ROOTFS = $rootfs
        Write-Host "[i] reusing local Ubuntu rootfs: $rootfs"
    }
    Write-Host "[i] install smoke uses dedicated WSL distro: $TestDistro"
    $InstallDir = Join-Path $env:TEMP ("flashcli-installer-smoke-" + [guid]::NewGuid().ToString("N"))
    $InstallerLog = Join-Path $env:TEMP ("flashcli-installer-smoke-" + [guid]::NewGuid().ToString("N") + ".log")
    $StateDir = Join-Path $env:LOCALAPPDATA "flashcli-desktop"
    $StateBackup = Join-Path $env:TEMP ("flashcli-installer-state-" + [guid]::NewGuid().ToString("N"))
    $StateExisted = Test-Path $StateDir
    if ($StateExisted) { Copy-Item $StateDir $StateBackup -Recurse -Force }
    # This is the legacy host smoke path, not a clean VM. It must never be
    # uploaded as clean release evidence, regardless of the env override flag.
    $HostInstallOverride = $true
    $TaskNames = @("flashserver-agent", "flashserver-wsl")
    $TaskBackupDir = Join-Path $env:TEMP ("flashcli-installer-tasks-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $TaskBackupDir | Out-Null
    $TaskBackup = @{}
    $TaskWasRunning = @{}
    foreach ($tn in $TaskNames) {
        $task = Get-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue
        if ($task) {
            $xml = Export-ScheduledTask -TaskName $tn -TaskPath "\" -ErrorAction SilentlyContinue
            if ($xml) {
                $xmlPath = Join-Path $TaskBackupDir ($tn + ".xml")
                [System.IO.File]::WriteAllText($xmlPath, $xml, [System.Text.Encoding]::Unicode)
                $TaskBackup[$tn] = $xmlPath
                $TaskWasRunning[$tn] = ($task.State -eq "Running")
            }
        }
    }
    $FirewallRuleBackup = $null
    $fwRule = Get-NetFirewallRule -DisplayName "FlashServer models" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($fwRule) {
        $pf = $fwRule | Get-NetFirewallPortFilter
        $af = $fwRule | Get-NetFirewallAddressFilter
        $apf = $fwRule | Get-NetFirewallApplicationFilter
        $FirewallRuleBackup = @{
            Direction = [string]$fwRule.Direction
            Action = [string]$fwRule.Action
            Profile = [string]$fwRule.Profile
            Enabled = [string]$fwRule.Enabled
            Protocol = [string]$pf.Protocol
            LocalPort = @($pf.LocalPort)
            RemoteAddress = @($af.RemoteAddress)
            Program = [string]$apf.Program
        } | ConvertTo-Json -Depth 4
    }
    $InstallerStarted = $false
    $SmokePrimaryError = $null
    try {
        $InstallerStarted = $true
        # The backup above lets us present the installer a clean client state:
        # an existing host distro.txt would make Setup refuse to adopt the
        # dedicated test distro, and a live agent wrapper would hold files open.
        Stop-FlashserverAgentProcesses
        for ($i = 0; $i -lt 20 -and (Test-Path $StateDir); $i++) {
            Remove-Item $StateDir -Recurse -Force -ErrorAction SilentlyContinue
            if (Test-Path $StateDir) { Start-Sleep -Milliseconds 300 }
        }
        if (Test-Path $StateDir) { throw "cannot clear client state before install: $StateDir" }
        Write-Host "Installing into $InstallDir ..."
        $proc = Start-Process -FilePath $wslSetup.file.FullName -Wait -PassThru -ArgumentList @(
            "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/TASKS=",
            "/DIR=`"$InstallDir`"", "/LOG=`"$InstallerLog`""
        )
        if ($proc.ExitCode -ne 0) { throw "installer exited $($proc.ExitCode)" }
        if (-not (Test-Path $InstallerLog)) {
            throw "installer log missing: $InstallerLog"
        }
        $installerLogText = Get-Content $InstallerLog -Raw
        if ($installerLogText -notmatch 'flashcli-progress step=[1-9][0-9]*/[1-9][0-9]* done=[01]') {
            throw "installer never reported an intermediate progress step; progress UI parsing regressed (log: $InstallerLog)"
        }
        if ($installerLogText -notmatch 'flashcli-progress step=[1-9][0-9]*/[1-9][0-9]* done=0') {
            throw "installer did not report in-progress (not yet done) step state; progress UI would stay blank (log: $InstallerLog)"
        }

        # The installer only reports success after setup has configured WSL and
        # started the runtime; verify that path instead of trusting the exit code.
        $ApiURL = "http://localhost:8790"
        $apiFile = Join-Path $env:LOCALAPPDATA "flashcli-desktop\api-url.txt"
        if (Test-Path $apiFile) { $ApiURL = (Get-Content $apiFile -Raw).Trim() }
        $health = $null
        for ($i = 0; $i -lt 60; $i++) {
            try { $health = Invoke-RestMethod -Uri "$ApiURL/health" -TimeoutSec 3; break }
            catch { Start-Sleep -Seconds 2 }
        }
        if (-not $health -or $health.status -ne "ok") {
            throw "runtime health check failed: $ApiURL/health"
        }
        $distro = "flashserver_ubuntu"
        $distroFile = Join-Path $env:LOCALAPPDATA "flashcli-desktop\distro.txt"
        if (Test-Path $distroFile) { $distro = (Get-Content $distroFile -Raw).Trim() }
        if ($distro -ne $TestDistro) {
            throw "installer used WSL distro '$distro', expected the disposable test distro '$TestDistro'; FLASHCLI_SETUP_DISTRO did not reach flashserver-setup"
        }
        # The Windows backend installs the control plane as a Windows logon task
        # (`flashserver-agent.exe`); only `flashserver` is a WSL systemd unit. The
        # agent is verified through its control endpoint below.
        $state = (& wsl.exe -d $distro -u root systemctl is-active flashserver 2>&1 | Out-String).Trim()
        if ($state -ne "active") {
            throw "runtime service flashserver is not active in WSL: $state"
        }
        $control = Join-Path $env:LOCALAPPDATA "flashcli-desktop\agent\control.json"
        $runtimeStatus = $null
        $lastReadinessError = ""
        for ($i = 0; $i -lt 90; $i++) {
            try {
                if (Test-Path -LiteralPath $control) {
                    $ctl = Get-Content -LiteralPath $control -Raw | ConvertFrom-Json
                    $runtimeStatus = Invoke-RestMethod -Uri "$($ctl.control_url)/v1/runtime/status" `
                        -Headers @{ "X-Flashcli-Token" = $ctl.token } -TimeoutSec 10
                    if ($runtimeStatus.state -eq "ready") { break }
                    $lastReadinessError = "state=$($runtimeStatus.state)"
                } else {
                    $lastReadinessError = "missing $control"
                }
            } catch {
                $lastReadinessError = $_.Exception.Message
            }
            Start-Sleep -Seconds 1
        }
        if ($null -eq $runtimeStatus -or $runtimeStatus.state -ne "ready") {
            $agentLogs = @(Get-ChildItem (Join-Path $env:LOCALAPPDATA "flashcli-desktop\agent") `
                -Filter "*.log" -File -ErrorAction SilentlyContinue |
                Sort-Object LastWriteTime -Descending | Select-Object -First 3 |
                ForEach-Object {
                    $tail = @(Get-Content -LiteralPath $_.FullName -Tail 20 -ErrorAction SilentlyContinue)
                    "{0}: {1}" -f $_.Name, ($tail -join " | ")
                })
            $diagnostic = if ($agentLogs.Count -gt 0) { "; logs: " + ($agentLogs -join "; ") } else { "" }
            throw "Agent readiness timed out ($lastReadinessError)$diagnostic"
        }
        Write-Host "[ok] runtime ready through the Agent"

        $checks = @{
            "payload\flashserver-setup.exe" = (Join-Path $GoDist "flashserver-setup-windows-amd64.exe")
            "payload\flashserver-agent.exe" = (Join-Path $GoDist "flashserver-agent-windows-amd64.exe")
            "payload\flashserver-linux-amd64" = (Join-Path $GoDist "flashserver-linux-amd64")
        }
        if (-not $ServerOnly) {
            $checks["flashcli-desktop.exe"] = $ClientExe
        }
        foreach ($rel in $checks.Keys) {
            $installed = Join-Path $InstallDir $rel
            if (-not (Test-Path $installed)) { throw "installed payload missing: $rel" }
            $want = (Get-FileHash $checks[$rel] -Algorithm SHA256).Hash.ToLower()
            $got = (Get-FileHash $installed -Algorithm SHA256).Hash.ToLower()
            if ($got -ne $want) { throw "installed payload hash mismatch: $rel" }
        }
        $bundleWheel = Get-ChildItem (Join-Path $InstallDir "payload") -Filter "flashcli_bundle-*.whl" -ErrorAction SilentlyContinue | Select-Object -First 1
        if (-not $bundleWheel) { throw "installed payload missing: flashcli_bundle-*.whl" }
        $WslSmokePassed = $true
    } catch {
        $SmokePrimaryError = $_
    } finally {
        $cleanupErrors = @()
        $uninstall = Join-Path $InstallDir "unins000.exe"
        if (Test-Path $uninstall) {
            try {
                $unins = Start-Process -FilePath $uninstall -Wait -PassThru -ArgumentList @("/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART")
                if ($unins.ExitCode -ne 0) { $cleanupErrors += "uninstaller exited $($unins.ExitCode)" }
            } catch { $cleanupErrors += "uninstaller failed: $_" }
        }
        if (Test-Path $InstallDir) {
            Remove-Item $InstallDir -Recurse -Force -ErrorAction SilentlyContinue
            if (Test-Path $InstallDir) { $cleanupErrors += "install dir still present: $InstallDir" }
        }
        Stop-FlashserverAgentProcesses
        & wsl.exe --terminate $TestDistro 2>&1 | Out-Null
        & wsl.exe --unregister $TestDistro 2>&1 | Out-Null
        $remaining = @(& wsl.exe --list --quiet 2>$null | ForEach-Object { ($_ -replace "`0", "").Trim() } | Where-Object { $_ })
        if ($remaining -contains $TestDistro) { $cleanupErrors += "test distro still registered: $TestDistro" }
        # Restore host-global integration state the installer/uninstaller
        # replaces: scheduled tasks, firewall rule, client state, and the host
        # Agent process. This must be safe on failure and timeout too.
        if ($InstallerStarted) {
            Stop-FlashserverAgentProcesses
            foreach ($tn in $TaskNames) {
                try {
                    $existing = Get-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue
                    if ($existing) {
                        Stop-ScheduledTask -TaskName $tn -ErrorAction SilentlyContinue
                    }
                    # The uninstaller may already have removed the task; a failed
                    # delete is fine as long as restoring our saved XML succeeds.
                    $null = Invoke-SchtasksQuiet "/Delete" "/TN" $tn "/F"
                    if ($TaskBackup.ContainsKey($tn) -and (Test-Path -LiteralPath $TaskBackup[$tn])) {
                        $createCode = Invoke-SchtasksQuiet "/Create" "/TN" $tn "/XML" $TaskBackup[$tn] "/F"
                        if ($createCode -ne 0) {
                            $cleanupErrors += "restore scheduled task failed: $tn (exit $createCode)"
                        }
                    }
                } catch { $cleanupErrors += "restore scheduled task $tn failed: $_" }
            }
            try {
                Get-NetFirewallRule -DisplayName "FlashServer models" -ErrorAction SilentlyContinue |
                    Remove-NetFirewallRule -ErrorAction SilentlyContinue
                if ($FirewallRuleBackup) {
                    $fw = $FirewallRuleBackup | ConvertFrom-Json
                    $params = @{
                        DisplayName = "FlashServer models"
                        Direction = $fw.Direction
                        Action = $fw.Action
                        Profile = @($fw.Profile -split ",\s*" | Where-Object { $_ })
                        Enabled = $fw.Enabled
                        Protocol = $fw.Protocol
                    }
                    if ($fw.LocalPort -and @($fw.LocalPort).Count -gt 0) { $params.LocalPort = @($fw.LocalPort) }
                    if ($fw.RemoteAddress -and @($fw.RemoteAddress).Count -gt 0) { $params.RemoteAddress = @($fw.RemoteAddress) }
                    if ($fw.Program -and $fw.Program -ne "Any") { $params.Program = $fw.Program }
                    New-NetFirewallRule @params | Out-Null
                }
            } catch { $cleanupErrors += "restore firewall rule failed: $_" }
        }
        # Restore the user's client state exactly as it was before the smoke.
        for ($i = 0; $i -lt 20 -and (Test-Path $StateDir); $i++) {
            Remove-Item $StateDir -Recurse -Force -ErrorAction SilentlyContinue
            if (Test-Path $StateDir) { Start-Sleep -Milliseconds 300 }
        }
        if (Test-Path $StateDir) { $cleanupErrors += "client state dir still present: $StateDir" }
        if ($StateExisted -and (Test-Path $StateBackup)) {
            Copy-Item $StateBackup $StateDir -Recurse -Force
            Remove-Item $StateBackup -Recurse -Force -ErrorAction SilentlyContinue
        } elseif (-not $StateExisted -and (Test-Path $StateBackup)) {
            Remove-Item $StateBackup -Recurse -Force -ErrorAction SilentlyContinue
        }
        if ($InstallerStarted -and $TaskBackup.ContainsKey("flashserver-agent") -and
            $TaskWasRunning.ContainsKey("flashserver-agent") -and $TaskWasRunning["flashserver-agent"]) {
            try {
                $runCode = Invoke-SchtasksQuiet "/Run" "/TN" "flashserver-agent"
                if ($runCode -ne 0) {
                    $cleanupErrors += "restart host agent task failed"
                } else {
                    $restored = $false
                    for ($i = 0; $i -lt 40; $i++) {
                        if (Test-Path (Join-Path $StateDir "agent\control.json")) {
                            $restored = $true
                            break
                        }
                        Start-Sleep -Milliseconds 500
                    }
                    if (-not $restored) { $cleanupErrors += "host agent did not recreate control.json" }
                }
            } catch { $cleanupErrors += "restart host agent failed: $_" }
        }
        if ($InstallerStarted -and $TaskBackup.ContainsKey("flashserver-wsl") -and
            $TaskWasRunning.ContainsKey("flashserver-wsl") -and $TaskWasRunning["flashserver-wsl"]) {
            try { $null = Invoke-SchtasksQuiet "/Run" "/TN" "flashserver-wsl" } catch { }
        }
        if (Test-Path $TaskBackupDir) { Remove-Item $TaskBackupDir -Recurse -Force -ErrorAction SilentlyContinue }
        if (Test-Path $InstallerLog) { Remove-Item $InstallerLog -Force -ErrorAction SilentlyContinue }
        if ($cleanupErrors.Count -gt 0) {
            $msg = "install smoke cleanup failed: " + ($cleanupErrors -join "; ")
            if ($null -eq $SmokePrimaryError) { $SmokePrimaryError = $msg } else { Write-Warning $msg }
        }
    }
    if ($null -ne $SmokePrimaryError) {
        $WslSmokePassed = $false
        throw $SmokePrimaryError
    }
    Write-Host "[ok] install smoke passed"
}
else {
    Write-Host "[i] installers build verified; pass -InstallSmoke with FLASHCLI_WINDOWS_INSTALL_SMOKE_VM for clean-VM smoke"
}

function New-PackageRecord($flavor, $artifact, [bool]$smokePassed) {
    $record = [ordered]@{
        version = $Version
        flavor = $flavor
        name = $artifact.name
        sha256 = $artifact.sha256
        install_smoke = $smokePassed
        cleanup_ok = $true
        host_install_override = [bool]($HostInstallOverride)
        built_at = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    }
    if ($InstallSmoke -and $HostInstallOverride) {
        $record["waivers"] = [ordered]@{
            host_install_smoke = "FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1 (not clean-host release evidence)"
        }
    }
    if ($CleanVmSmokes.ContainsKey($flavor)) {
        $vm = $CleanVmSmokes[$flavor]
        $record["clean_vm"] = [ordered]@{
            flavor = $flavor
            vm = [string]$vm.vm
            checkpoint = [string]$vm.checkpoint
            cleanup_ok = [bool]$vm.cleanup_ok
            evidence_dir = [string]$vm.evidence_dir
        }
    }
    return $record
}

$NativeEvidence = Join-Path $Root $(if ($ServerOnly) { "dist\windows-server-package.json" } else { "dist\windows-package.json" })
$WslEvidence = Join-Path $Root $(if ($ServerOnly) { "dist\windows-server-wsl-package.json" } else { "dist\windows-wsl-package.json" })
function Read-SmokeOnlyRecord([string]$Path, $Artifact) {
    if (-not (Test-Path -LiteralPath $Path)) { return $null }
    $record = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($record.version -ne $Version -or $record.name -ne $Artifact.name -or $record.sha256 -ne $Artifact.sha256) {
        throw "existing smoke evidence does not match the packaged artifact: $Path; rebuild the package before rerunning smoke"
    }
    return $record
}

if ($SmokeOnly) {
    if ($Flavor -eq "both") {
        $nativeRecord = New-PackageRecord "native" $nativeSetup $NativeSmokePassed
        $wslRecord = New-PackageRecord "wsl" $wslSetup $WslSmokePassed
    } elseif ($Flavor -eq "native") {
        $nativeRecord = New-PackageRecord "native" $nativeSetup $NativeSmokePassed
        $wslRecord = Read-SmokeOnlyRecord $WslEvidence $wslSetup
        if ($null -eq $wslRecord) { throw "-SmokeOnly -Flavor native requires an existing WSL package record; run the package build step first" }
    } else {
        $nativeRecord = Read-SmokeOnlyRecord $NativeEvidence $nativeSetup
        if ($null -eq $nativeRecord) { throw "-SmokeOnly -Flavor wsl requires an existing native package record; run the package build step first" }
        $wslRecord = New-PackageRecord "wsl" $wslSetup $WslSmokePassed
    }
} else {
    $nativeRecord = New-PackageRecord "native" $nativeSetup $NativeSmokePassed
    $wslRecord = New-PackageRecord "wsl" $wslSetup $WslSmokePassed
}
if ($EmbedHash -and $nativeRecord -is [System.Collections.IDictionary]) {
    if (-not $nativeRecord.Contains("embed")) {
        $nativeRecord["embed"] = [ordered]@{
            name = $EmbedName
            sha256 = $EmbedHash
        }
    }
}
[System.IO.File]::WriteAllText($NativeEvidence, ($nativeRecord | ConvertTo-Json) + "`n")
[System.IO.File]::WriteAllText($WslEvidence, ($wslRecord | ConvertTo-Json) + "`n")
Write-Host "Evidence: $NativeEvidence"
Write-Host "Evidence: $WslEvidence"

Write-Host "[ok] Windows package $Version"
exit 0
