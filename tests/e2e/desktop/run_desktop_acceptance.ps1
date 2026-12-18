# Desktop profile wrapper: real Windows UI Automation against a running flashserver.
# Normally invoked by run_desktop_acceptance.py, which provisions, starts and
# cleans up the disposable Windows+WSL daemon automatically. Direct invocation
# uses explicit disposable-daemon mode and requires the environment below.
#
# Required environment:
#   FLASHCLI_DESKTOP_API_URL   e.g. http://127.0.0.1:8790
#   FLASHCLI_DESKTOP_MODELS    comma-separated model ids. The first two are the
#                              scheduler/UI pair; the third is the disposable
#                              model used by the unload flow.
# Optional:
#   FLASHCLI_DESKTOP_UNLOAD_MODE  Cancel|Graceful|Force (default Force)
#   FLASHCLI_DESKTOP_APPS=0       skip the real app install/configure/uninstall flow
#   FLASHCLI_DESKTOP_HUB=1        also run the heavy hub download flow
#   FLASHCLI_DESKTOP_WSL_HOME     flashcli home inside the server WSL distro
#   FLASHCLI_DESKTOP_MULTI=0      skip the scheduler + unload pair (and the third model)
#   FLASHCLI_DESKTOP_FLOW_TIMEOUT default per-flow timeout in seconds (240)
#
# Flow order (each is an independent desktop process with its own timeout):
#   preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler
# Preload/unload run first so scheduler placement/eviction starts from a known
# cache state. All flows must target a disposable daemon with a disposable cache
# copy; the scheduler flow uses -NoUnload and the ui flow cancels its unload dialog.

$ErrorActionPreference = "Stop"

$api = $env:FLASHCLI_DESKTOP_API_URL
$models = $env:FLASHCLI_DESKTOP_MODELS
if (-not $api) { throw "FLASHCLI_DESKTOP_API_URL is required" }
if (-not $models) { throw "FLASHCLI_DESKTOP_MODELS is required" }

$refs = @($models.Split(",") | ForEach-Object { $_.Trim() } | Where-Object { $_ })
if ($refs.Count -eq 0) { throw "FLASHCLI_DESKTOP_MODELS is empty" }
if (-not $env:FLASHCLI_DESKTOP_WSL_DISTRO -or -not $env:FLASHCLI_DESKTOP_WSL_HOME) {
    throw "FLASHCLI_DESKTOP_WSL_DISTRO and FLASHCLI_DESKTOP_WSL_HOME are required for the disposable desktop target"
}
if ($env:FLASHCLI_ALLOW_HOST_DESKTOP -ne "1" -and
    ($env:FLASHCLI_DESKTOP_WSL_DISTRO -in @("flashserver_ubuntu", "Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04") -or
     $env:FLASHCLI_DESKTOP_WSL_HOME.TrimEnd("/") -eq "/root/.flashcli")) {
    throw "refusing desktop acceptance outside a disposable daemon target (set FLASHCLI_ALLOW_HOST_DESKTOP=1 to override)"
}

$mode = if ($env:FLASHCLI_DESKTOP_UNLOAD_MODE) { $env:FLASHCLI_DESKTOP_UNLOAD_MODE } else { "Force" }
$defaultTimeout = if ($env:FLASHCLI_DESKTOP_FLOW_TIMEOUT) { [int]$env:FLASHCLI_DESKTOP_FLOW_TIMEOUT } else { 240 }
$exe = Join-Path $PSScriptRoot "..\..\..\desktop\target\release\flashcli-desktop.exe"
$ui = Join-Path $PSScriptRoot "verify_desktop_ui.ps1"
$request = Join-Path $PSScriptRoot "verify_desktop_request_test.ps1"
$multi = Join-Path $PSScriptRoot "verify_desktop_multi_model.ps1"

$script:failures = 0

function Invoke-Flow {
    param(
        [string]$Name,
        [string]$Script,
        [string[]]$Arguments,
        [int]$TimeoutSec = $defaultTimeout
    )
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = "powershell"
    $psi.Arguments = '-ExecutionPolicy Bypass -File "' + $Script + '" ' + ($Arguments -join " ")
    $psi.UseShellExecute = $false
    $psi.WorkingDirectory = (Get-Location).Path
    $proc = [System.Diagnostics.Process]::Start($psi)
    if (-not $proc.WaitForExit($TimeoutSec * 1000)) {
        Write-Host ("FAIL  flow {0} timed out after {1}s" -f $Name, $TimeoutSec) -ForegroundColor Red
        & taskkill /PID $proc.Id /T /F 2>$null | Out-Null
        $script:failures++
        return $false
    }
    if ($proc.ExitCode -ne 0) {
        Write-Host ("FAIL  flow {0} exited {1}" -f $Name, $proc.ExitCode) -ForegroundColor Red
        $script:failures++
        return $false
    }
    Write-Host ("PASS  flow {0}" -f $Name) -ForegroundColor Green
    return $true
}

$needPair = $env:FLASHCLI_DESKTOP_MULTI -ne "0"
if ($needPair -and $refs.Count -lt 3) {
    Write-Host "FLASHCLI_DESKTOP_MODELS needs at least three cached serve models: two for the scheduler/UI pair and one disposable model for the unload flow (or set FLASHCLI_DESKTOP_MULTI=0)." -ForegroundColor Red
    exit 2
}

$runRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("flashcli-desktop-run-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $runRoot | Out-Null
$oldTestRoot = $env:FLASHCLI_DESKTOP_TEST_ROOT
$env:FLASHCLI_DESKTOP_TEST_ROOT = $runRoot
try {
    # Model lifecycle first.
    Invoke-Flow "preload" $ui @(
        "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe, "-Flow", "preload", "-SkipLoad"
    ) 300 | Out-Null

    if ($needPair) {
        Invoke-Flow "unload" $ui @(
            "-ApiUrl", $api, "-ModelRef", $refs[2], "-Exe", $exe,
            "-Flow", "unload", "-UnloadMode", $mode
        ) 180 | Out-Null
    }

    # Non-destructive UI/API flows.
    Invoke-Flow "models" $ui @(
        "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe, "-Flow", "models", "-SkipLoad"
    ) 180 | Out-Null

    Invoke-Flow "request" $request @(
        "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe
    ) 180 | Out-Null

    if ($env:FLASHCLI_DESKTOP_APPS -ne "0") {
        Invoke-Flow "app" $ui @(
            "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe, "-Flow", "app", "-SkipLoad"
        ) 300 | Out-Null
    }

    # The ui flow never deletes: it only opens and cancels the unload dialog.
    Invoke-Flow "ui" $ui @(
        "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe, "-UnloadMode", "Cancel"
    ) 240 | Out-Null

    if ($env:FLASHCLI_DESKTOP_HUB -eq "1") {
        Invoke-Flow "hub" $ui @(
            "-ApiUrl", $api, "-ModelRef", $refs[0], "-Exe", $exe, "-Flow", "hub", "-SkipLoad"
        ) 600 | Out-Null
    }

    # Scheduler placement/eviction last; it never unloads or deletes.
    if ($needPair) {
        Invoke-Flow "scheduler" $multi @(
            "-ApiUrl", $api, "-ModelRefs", ($refs[0..1] -join ","), "-Exe", $exe, "-NoUnload"
        ) 300 | Out-Null
    }

} finally {
    if ($null -eq $oldTestRoot) { Remove-Item Env:FLASHCLI_DESKTOP_TEST_ROOT -ErrorAction SilentlyContinue } else { $env:FLASHCLI_DESKTOP_TEST_ROOT = $oldTestRoot }
    Remove-Item -Recurse -Force $runRoot -ErrorAction SilentlyContinue
}

if ($script:failures -gt 0) {
    Write-Host ("FAIL  desktop flows: {0} failed" -f $script:failures) -ForegroundColor Red
    exit 1
}
exit 0
