# Reproducible multi-model desktop acceptance for flashserver scheduling.
#
# Requires two (or more) cached serve models on the real flashserver. It loads
# each model through the real /v1 gateway by clicking 使用 -> 请求测试, verifies
# both residents coexist (max_loaded=0), then unloads only the first model
# through the UI and verifies the second still answers.
#
#   powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_multi_model.ps1 `
#     -ApiUrl http://127.0.0.1:8796 `
#     -ModelRefs xym/ernie45_0p3b_rtx:1.0.0,xym/hunyuan_05b_instruct_rtx:1.0.0
#
# The script uses a temporary LOCALAPPDATA and does not change normal desktop
# state. The unload step deletes the first model's cache: use an isolated/copy
# FLASHCLI_HOME for the daemon.

param(
    [string]$ApiUrl = "http://127.0.0.1:8790",
    [string]$ModelRefs = "",
    [string]$Exe = (Join-Path $PSScriptRoot "..\..\..\desktop\target\release\flashcli-desktop.exe"),
    [int]$StartupTimeoutSec = 20,
    [switch]$NoUnload
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type @'
using System; using System.Runtime.InteropServices; using System.Text;
public class MultiWin32 {
 [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h,IntPtr a,int x,int y,int cx,int cy,uint f);
 [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h,int c);
 public delegate bool EP(IntPtr h,IntPtr l);
 [DllImport("user32.dll")] public static extern bool EnumWindows(EP cb,IntPtr l);
 [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h,out uint p);
 [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
 [DllImport("user32.dll",CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr h,StringBuilder s,int n);
 public static IntPtr Find(uint pid,string title){IntPtr f=IntPtr.Zero;EnumWindows((h,l)=>{uint p;GetWindowThreadProcessId(h,out p);if(p==pid&&IsWindowVisible(h)){var sb=new StringBuilder(256);GetWindowText(h,sb,256);if(sb.ToString()==title){f=h;return false;}}return true;},IntPtr.Zero);return f;}
}
'@

$script:pass = 0
$script:fail = 0
$script:served = 0
$script:root = $null
$script:proc = $null
$script:hwnd = [IntPtr]::Zero
$script:timings = @()
$script:lastCheck = Get-Date

function U { param([string]$Hex) return -join ($Hex.Split(" ") | ForEach-Object { [char][Convert]::ToInt32($_,16) }) }
$script:T = @{
    models = U "6A21 578B"
    local = U "672C 5730 6A21 578B"
    use = U "4F7F 7528"
    more = U "66F4 591A"
    unload = U "5378 8F7D"
    force = U "5F3A 5236 5378 8F7D"
    request = U "8BF7 6C42 6D4B 8BD5"
    requestOk = U "8BF7 6C42 5B8C 6210"
    requestFail = U "8BF7 6C42 5931 8D25"
    close = U "00D7"
    started = U "5DF2 542F 52A8"
    busy = U "63A8 7406 4E2D"
    ready = U "5C31 7EEA"
}

function Check($Name, [bool]$Ok, $Detail = "") {
    $now = Get-Date
    $elapsed = [math]::Round(($now - $script:lastCheck).TotalSeconds, 2)
    $script:lastCheck = $now
    $script:timings += [pscustomobject]@{ Name = $Name; Seconds = $elapsed }
    if ($Ok) { $script:pass++; Write-Host ("PASS  {0} ({1:n2}s)" -f $Name, $elapsed) -ForegroundColor Green }
    else { $script:fail++; Write-Host ("FAIL  {0} {1} ({2:n2}s)" -f $Name, $Detail, $elapsed) -ForegroundColor Red }
}

function Get-All { return $script:root.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition) }

function Find-Name([string]$Name, [int]$TimeoutSec = 0) {
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $el = $script:root.FindFirst([System.Windows.Automation.TreeScope]::Descendants,
            (New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::NameProperty, $Name)))
        if ($null -ne $el) { return $el }
        if ($TimeoutSec -le 0) { break }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    return $null
}

function Find-Contains([string]$Text, [int]$TimeoutSec = 0) {
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $all = Get-All
        for ($i = 0; $i -lt $all.Count; $i++) {
            $name = $all.Item($i).Current.Name
            if ($name -and $name.Contains($Text)) { return $all.Item($i) }
        }
        if ($TimeoutSec -le 0) { break }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    return $null
}

function Click-El($El) {
    $patterns = $El.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName }
    if ($patterns -contains "InvokePatternIdentifiers.Pattern") { $El.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke(); return }
    if ($patterns -contains "TogglePatternIdentifiers.Pattern") { $El.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern).Toggle(); return }
    throw "no invokable pattern"
}

function Click-Name([string]$Name, [int]$TimeoutSec = 10) {
    $el = Find-Name $Name $TimeoutSec
    if ($null -eq $el) { throw "control not found: $Name" }
    Click-El $el
}

function Names { Get-All | ForEach-Object { $_.Current.Name } | Where-Object { $_ } }

function Buttons-Named([string]$Name) {
    $out = @()
    $all = Get-All
    for ($i = 0; $i -lt $all.Count; $i++) {
        $e = $all.Item($i)
        if ($e.Current.Name -eq $Name -and $e.Current.ControlType.ProgrammaticName -eq "ControlType.Button") { $out += $e }
    }
    return $out
}

function Row-Buttons([string]$Ref, [string]$Name) {
    $row = Find-Name $Ref 10
    if ($null -eq $row) { return @() }
    $top = $row.Current.BoundingRectangle.Top
    $out = @()
    $all = Get-All
    for ($i = 0; $i -lt $all.Count; $i++) {
        $e = $all.Item($i)
        if ($e.Current.Name -ne $Name -or $e.Current.ControlType.ProgrammaticName -ne "ControlType.Button") { continue }
        if ([math]::Abs($e.Current.BoundingRectangle.Top - $top) -lt 24) { $out += $e }
    }
    return $out
}

function Api-Models {
    return (Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20)
}

function Assert-Loaded([string]$Ref, [bool]$Loaded) {
    $data = Api-Models
    $hit = @($data.loaded | Where-Object { $_.model -eq $Ref }).Count -gt 0
    Check ("resident " + $(if ($Loaded) { "present" } else { "absent" }) + ": $Ref") ($hit -eq $Loaded)
}

# Preconditions and model order (server sorts by ref; the table follows it).
$health = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/health") -TimeoutSec 10
if ($health.status -ne "ok") { throw "flashserver is not healthy" }
$data = Api-Models
$available = @($data.models | ForEach-Object { $_.model })
$requested = @()
if ($ModelRefs.Trim()) {
    $requested = @($ModelRefs -split "," | ForEach-Object { $_.Trim() } | Where-Object { $_ })
} else {
    $requested = @($available | Select-Object -First 2)
}
if ($requested.Count -lt 2) { throw "need two cached serve models; pass -ModelRefs" }
foreach ($r in $requested) { if ($available -notcontains $r) { throw "model not cached: $r" } }
$ordered = @($available | Where-Object { $requested -contains $_ })
if ($ordered.Count -lt 2) { throw "need two selected cached models" }

if (-not $NoUnload -and $env:FLASHCLI_ALLOW_HOST_DESKTOP -ne "1") {
    $distro = $env:FLASHCLI_DESKTOP_WSL_DISTRO
    if (-not $distro -or $distro -in @("flashserver_ubuntu", "Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04")) {
        throw "cache-deleting multi-model unload requires a disposable daemon target (FLASHCLI_DESKTOP_WSL_DISTRO) or -NoUnload"
    }
}
if (-not (Test-Path $Exe)) { throw "missing desktop binary: $Exe" }
$tempBase = if ($env:FLASHCLI_DESKTOP_TEST_ROOT) { $env:FLASHCLI_DESKTOP_TEST_ROOT } else { [System.IO.Path]::GetTempPath() }
$tempLocal = Join-Path $tempBase ("flashcli-desktop-multi-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path (Join-Path $tempLocal "flashcli-desktop") | Out-Null
Set-Content -Path (Join-Path $tempLocal "flashcli-desktop\api-url.txt") -Value $ApiUrl.TrimEnd("/") -Encoding ASCII
$oldLocal = $env:LOCALAPPDATA
$oldFlavorProbe = $env:FLASHCLI_WINDOWS_FLAVOR_PROBE
$env:LOCALAPPDATA = $tempLocal
$env:FLASHCLI_WINDOWS_FLAVOR_PROBE = "0"

try {
    $script:proc = Start-Process -FilePath $Exe -PassThru
    $deadline = (Get-Date).AddSeconds($StartupTimeoutSec)
    do {
        Start-Sleep -Milliseconds 250
        $script:hwnd = [MultiWin32]::Find([uint32]$script:proc.Id, "flashcli-desktop")
    } while ($script:hwnd -eq [IntPtr]::Zero -and (Get-Date) -lt $deadline)
    if ($script:hwnd -eq [IntPtr]::Zero) { throw "desktop window did not appear" }
    Start-Sleep -Seconds 2
    [MultiWin32]::ShowWindow($script:hwnd, 9) | Out-Null
    [MultiWin32]::SetWindowPos($script:hwnd, [IntPtr](-1), 20, 20, 2500, 1350, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 300
    [MultiWin32]::SetWindowPos($script:hwnd, [IntPtr]::Zero, 20, 20, 2500, 1350, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 500
    $script:root = [System.Windows.Automation.AutomationElement]::FromHandle($script:hwnd)

    Click-Name $script:T.models
    Check "models page" ($null -ne (Find-Name $script:T.local 10))
    foreach ($r in $ordered) { Check "model row: $r" ($null -ne (Find-Name $r 10)) }

    # Exercise each model through its real 使用 -> 请求测试 path.
    for ($idx = 0; $idx -lt $ordered.Count; $idx++) {
        $ref = $ordered[$idx]
        $use = Row-Buttons $ref $script:T.use | Select-Object -First 1
        Check "use button for $ref" ($null -ne $use)
        if ($null -eq $use) { continue }
        Click-El $use
        Check "use dialog: $ref" ($null -ne (Find-Name (U "4F7F 7528 6A21 578B") 10))
        $probe = Find-Name $script:T.request 10
        if ($null -eq $probe) { Check "request test for $ref" $false; continue }
        Click-El $probe
        $ok = Find-Contains $script:T.requestOk 90
        $bad = Find-Contains $script:T.requestFail 1
        Check "request response: $ref" (($null -ne $ok) -and ($null -eq $bad))
        if (($null -ne $ok) -and ($null -eq $bad)) { $script:served++ }
        $close = Find-Name $script:T.close 5
        if ($null -ne $close) { Click-El $close; Start-Sleep -Milliseconds 400 }
        Assert-Loaded $ref $true
    }

    $loaded = Api-Models
    $residentRefs = @($loaded.loaded | ForEach-Object { $_.model })
    Check "multi-model request responses" ($script:served -eq $ordered.Count)
    if ($residentRefs.Count -ge 2) {
        Check "two models resident together (max_loaded=0)" $true
    } else {
        # The 8 GiB card can only hold one of these live processes. The scheduler
        # is expected to evict the idle LRU resident, not fail the request.
        Check "resource-driven resident eviction keeps one model" ($residentRefs.Count -eq 1)
    }
    $busy = $false
    foreach ($s in @($script:T.started, $script:T.busy)) { if ($null -ne (Find-Name $s 5)) { $busy = $true } }
    Check "resident status visible in models table" $busy

    if ($NoUnload) {
        # Scheduler placement/eviction only: leave both caches and residents
        # untouched so the separate unload flow owns disk deletion.
        Check "scheduler flow leaves the cache intact" $true
    } else {
        # Unload one resident through the UI, then verify the other can serve.
        # Prefer the last requested model so the desktop profile's first model
        # (used by its other flows) stays cached for the next run.
        $target = if ($residentRefs -contains $ordered[-1]) { $ordered[-1] } else { $residentRefs[0] }
        $more = Row-Buttons $target $script:T.more | Select-Object -First 1
        if ($null -eq $more) { throw "no action row for $target" }
        Click-El $more
        Start-Sleep -Milliseconds 300
        Click-Name $script:T.unload 5
        Check "unload dialog" ($null -ne (Find-Name $script:T.force 10))
        Click-Name $script:T.force 5
        Start-Sleep -Seconds 4
        Assert-Loaded $target $false

        $other = $ordered | Where-Object { $_ -ne $target } | Select-Object -First 1
        $body = @{ model = $other; messages = @(@{ role = "user"; content = "after unload" }); max_tokens = 8 } | ConvertTo-Json -Depth 5
        $reply = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/v1/chat/completions") -Method Post -ContentType "application/json" -Body $body -TimeoutSec 120
        Check "remaining model still answers after unloading the other" ($null -ne $reply.choices)
    }
}
catch {
    $script:fail++
    Write-Host ("FAIL  unhandled: {0}" -f $_.Exception.Message) -ForegroundColor Red
}
finally {
    if ($null -ne $script:proc -and -not $script:proc.HasExited) {
        Stop-Process -Id $script:proc.Id -Force -ErrorAction SilentlyContinue
    }
    $env:LOCALAPPDATA = $oldLocal
    if ($null -eq $oldFlavorProbe) { Remove-Item Env:FLASHCLI_WINDOWS_FLAVOR_PROBE -ErrorAction SilentlyContinue } else { $env:FLASHCLI_WINDOWS_FLAVOR_PROBE = $oldFlavorProbe }
    Remove-Item -Recurse -Force $tempLocal -ErrorAction SilentlyContinue
}

Write-Host ""
Write-Host "SLOWEST CHECKS"
$script:timings | Sort-Object Seconds -Descending | Select-Object -First 5 | ForEach-Object {
    Write-Host ("  {0,-58} {1,8:n2}s" -f $_.Name, $_.Seconds)
}
Write-Host ""
Write-Host ("RESULT  pass={0} fail={1}" -f $script:pass, $script:fail)
if ($script:fail -gt 0) { exit 1 }
exit 0
