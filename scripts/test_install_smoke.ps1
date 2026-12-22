# Unified installer smoke gate: Windows first, then Linux. The final release
# directory is assembled only after both installs pass.
#
# Usage (from an elevated or normal PowerShell; the script self-elevates):
#   powershell -ExecutionPolicy Bypass -File scripts/test_install_smoke.ps1
#   ... -SkipLinux | -SkipWindows        # intentional partial packaging
#
# Requirements: Windows with Inno Setup 6.6+ and cargo, and dedicated disposable
# Ubuntu 22.04 test distro (`flashserver_test_ubuntu22` by default) for Linux
# package build and isolated install smoke. Never use daily-use Ubuntu-22.04.

param(
    [string]$BuildDistro = $(if ($env:FLASHCLI_TEST_WSL_BUILD_DISTRO) { $env:FLASHCLI_TEST_WSL_BUILD_DISTRO } else { "flashserver_test_ubuntu22" }),
    [string]$SmokeDistro = $(if ($env:FLASHCLI_TEST_WSL_PACKAGE_DISTRO) { $env:FLASHCLI_TEST_WSL_PACKAGE_DISTRO } else { "flashserver_test_ubuntu22" }),
    [switch]$SkipWindows,
    [switch]$SkipLinux,
    [switch]$SkipBuild
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
# Derive the WSL path from this checkout instead of assuming D:\flashcli.
$wslRepo = $Root -replace "\\", "/"
if ($wslRepo -match "^([A-Za-z]):/(.*)$") {
    $wslRepo = "/mnt/" + $matches[1].ToLower() + "/" + $matches[2]
}
$LogDir = Join-Path $Root "dist"
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null
$Log = Join-Path $LogDir "install-smoke-unified.log"

function Test-Admin {
    $p = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    return $p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

if (-not (Test-Admin)) {
    $args = @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "`"$PSCommandPath`"",
              "-BuildDistro", $BuildDistro, "-SmokeDistro", $SmokeDistro)
    if ($SkipWindows) { $args += "-SkipWindows" }
    if ($SkipLinux) { $args += "-SkipLinux" }
    if ($SkipBuild) { $args += "-SkipBuild" }
    try {
        $p = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -ArgumentList $args
        exit $p.ExitCode
    } catch {
        Write-Error "elevation was cancelled: $_"
        exit 1
    }
}

$linuxSmokeStarted = $false
Start-Transcript -Path $Log -Force | Out-Null
try {
    $wslBase = "export PATH=/root/.cargo/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/lib/wsl/lib; cd '$wslRepo'"
    $fail = $false

    function Test-WslDistro([string]$Name) {
        $list = (& wsl.exe -l -q 2>$null) -replace "`0", ""
        return (($list -split "`r?`n") | ForEach-Object { $_.Trim() }) -contains $Name
    }
    if (-not $SkipBuild -and -not (Test-WslDistro $BuildDistro)) {
        throw "WSL build test distro '$BuildDistro' not found. Linux packages require a dedicated disposable Ubuntu 22.04 test distro; run the Python test runner to create flashserver_test_ubuntu22, or pass -BuildDistro (never a daily-use Ubuntu-22.04)."
    }
    if (-not $SkipLinux -and -not (Test-WslDistro $SmokeDistro)) {
        throw "WSL smoke test distro '$SmokeDistro' not found. Run the Python test runner to create flashserver_test_ubuntu22, or pass -SmokeDistro (never a daily-use Ubuntu-22.04)."
    }
    if ($BuildDistro -eq "Ubuntu-22.04" -or $SmokeDistro -eq "Ubuntu-22.04" -or $BuildDistro -eq "flashserver_ubuntu" -or $SmokeDistro -eq "flashserver_ubuntu") {
        throw "refusing to run Linux package/smoke in daily-use or host runtime distro; use a dedicated disposable 22.04 test distro"
    }

    if (-not $SkipBuild -and (-not $SkipWindows -or -not $SkipLinux)) {
        Write-Host "== build Go + Linux test packages ($BuildDistro) =="
        & wsl.exe -d $BuildDistro -u root -- bash -c "$wslBase && bash scripts/build_release.sh --linux --allow-partial"
        if ($LASTEXITCODE -ne 0) { throw "Linux package build failed" }
    }

    if (-not $SkipWindows) {
        if (-not $env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM) {
            throw "Windows desktop InstallSmoke requires FLASHCLI_WINDOWS_INSTALL_SMOKE_VM pointing at the clean Hyper-V VM; native and WSL installers are verified in clean-VM checkpoints only."
        }
        Write-Host "== Windows desktop InstallSmoke (clean VM: $($env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM)) =="
        & (Join-Path $Root "tests\release\windows_package.ps1") -InstallSmoke
        if ($LASTEXITCODE -ne 0) { throw "Windows desktop InstallSmoke failed" }
    }

    if (-not $SkipLinux) {
        Write-Host "== Linux desktop InstallSmoke ($SmokeDistro) =="
        # Installs the desktop package, checks the launcher and /health, and its
        # own trap removes the package/services/runtime state on exit/failure.
        $linuxSmokeStarted = $true
        & wsl.exe -d $SmokeDistro -u root -- bash -c "$wslBase && FLASHCLI_LINUX_INSTALL_SMOKE=1 bash tests/release/linux_package.sh --all --no-build"
        if ($LASTEXITCODE -ne 0) { throw "Linux install smoke failed" }
    }

    if ($SkipWindows -or $SkipLinux) {
        $selector = if ($SkipWindows) { "--linux" } else { "--windows" }
        Write-Host "== partial smoke requested; collecting the tested platform only ($selector) =="
        & wsl.exe -d $BuildDistro -u root -- bash -c "$wslBase && bash scripts/build_release.sh --collect-only $selector"
        if ($LASTEXITCODE -ne 0) { throw "partial release collection failed" }
        exit 0
    }

    Write-Host "== assemble final release directory =="
    & wsl.exe -d $BuildDistro -u root -- bash -c "$wslBase && bash scripts/build_release.sh --collect-only"
    if ($LASTEXITCODE -ne 0) { throw "release collection failed" }

    Write-Host "[ok] Windows + Linux installer smoke passed; release collected"
    exit 0
} catch {
    Write-Error $_
    exit 1
} finally {
    # Best-effort recovery if a Linux smoke was killed before its own trap ran.
    if ($linuxSmokeStarted) {
        & wsl.exe -d $SmokeDistro -u root -- bash -c "dpkg --purge flashcli-desktop flashserver >/dev/null 2>&1 || true; rm -rf /etc/flashserver /var/lib/flashserver /run/flashcli" 2>$null | Out-Null
    }
    Stop-Transcript | Out-Null
}
