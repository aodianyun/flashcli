# Reproducible Windows UI acceptance for flashcli-desktop.
#
# Runs the real desktop client against a real flashserver and drives the real
# egui controls through Windows UI Automation (AccessKit). It does not use the
# HTML console or a mock HTTP server.
#
# Prerequisites:
#   * flashserver is running and reachable at -ApiUrl
#   * the server has at least one cached serve model
#   * desktop/target/release/flashcli-desktop.exe exists
#   * Windows PowerShell 5.1+ with UI Automation (built in)
#
# Typical run (safe: does not unload/delete anything):
#   powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_ui.ps1 `
#     -ApiUrl http://127.0.0.1:8793 `
#     -ModelRef xym/hunyuan_05b_instruct_rtx:1.0.0
#
# Optional real unload (use an isolated/copy home; this deletes the model cache):
#   ... -UnloadMode Graceful   # wait up to 30 s, then stop/delete
#   ... -UnloadMode Force      # cancel active requests and stop/delete
#
# The script uses a temporary LOCALAPPDATA so it never changes the normal
# desktop connection state. It writes PASS/FAIL lines and exits non-zero on
# failure.

param(
    [string]$ApiUrl = "http://127.0.0.1:8790",
    [string]$ModelRef = "",
    [string]$Exe = (Join-Path $PSScriptRoot "..\..\..\desktop\target\release\flashcli-desktop.exe"),
    [ValidateSet("None", "Cancel", "Graceful", "Force")]
    [string]$UnloadMode = "Cancel",
    [ValidateSet("all", "ui", "hub", "app", "models", "preload", "unload")]
    [string]$Flow = "all",
    [switch]$SkipLoad,
    [switch]$KeepOpen,
    [int]$StartupTimeoutSec = 15,
    [int]$ActionTimeoutSec = 20
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
Add-Type @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Text;
public class UiWin32 {
    [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int cx, int cy, uint flags);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int cmd);
    public delegate bool EnumProc(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc cb, IntPtr l);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] public static extern void mouse_event(uint flags, uint dx, uint dy, uint data, UIntPtr extra);
    public static void ClickAt(int x, int y) {
        SetCursorPos(x, y);
        mouse_event(0x0002, 0, 0, 0, UIntPtr.Zero);
        mouse_event(0x0004, 0, 0, 0, UIntPtr.Zero);
    }
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
    public static IntPtr FindAppWindow(uint targetPid, string title) {
        IntPtr found = IntPtr.Zero;
        EnumWindows(delegate(IntPtr h, IntPtr l) {
            uint pid;
            GetWindowThreadProcessId(h, out pid);
            if (pid == targetPid && IsWindowVisible(h)) {
                var sb = new StringBuilder(256);
                GetWindowText(h, sb, 256);
                if (sb.ToString() == title) { found = h; return false; }
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }
}
'@

$script:pass = 0
$script:fail = 0
$script:root = $null
$script:proc = $null
$script:hwnd = [IntPtr]::Zero
$script:timings = @()
$script:lastCheck = Get-Date

function U {
    param([string]$Hex)
    return -join ($Hex.Split(" ") | ForEach-Object { [char][Convert]::ToInt32($_, 16) })
}

function Check {
    param([string]$Name, [bool]$Ok, [string]$Detail = "")
    $now = Get-Date
    $elapsed = [math]::Round(($now - $script:lastCheck).TotalSeconds, 2)
    $script:lastCheck = $now
    $script:timings += [pscustomobject]@{ Name = $Name; Seconds = $elapsed }
    if ($Ok) {
        $script:pass++
        Write-Host ("PASS  {0} ({1:n2}s)" -f $Name, $elapsed) -ForegroundColor Green
    } else {
        $script:fail++
        Write-Host ("FAIL  {0} {1} ({2:n2}s)" -f $Name, $Detail, $elapsed) -ForegroundColor Red
    }
}

function Get-All {
    return $script:root.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
}

function Find-Name {
    param([string]$Name, [int]$TimeoutSec = 0)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $condition = New-Object System.Windows.Automation.PropertyCondition(
            [System.Windows.Automation.AutomationElement]::NameProperty, $Name)
        $el = $script:root.FindFirst([System.Windows.Automation.TreeScope]::Descendants, $condition)
        if ($null -ne $el) { return $el }
        if ($TimeoutSec -le 0) { break }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    return $null
}

function Find-Contains {
    param([string]$Text, [int]$TimeoutSec = 0)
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

function Click-El {
    param($Element)
    if ($null -eq $Element) { throw "element is null" }
    $patterns = $Element.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName }
    if ($patterns -contains "InvokePatternIdentifiers.Pattern") {
        $Element.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke()
        return
    }
    if ($patterns -contains "TogglePatternIdentifiers.Pattern") {
        $Element.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern).Toggle()
        return
    }
    if ($patterns -contains "SelectionItemPatternIdentifiers.Pattern") {
        $Element.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Select()
        return
    }
    throw "element '$($Element.Current.Name)' has no invokable pattern"
}

# Click the center of an element's rectangle. Used for custom widgets (app
# cards) that expose text but no Invoke pattern.
function Click-Point {
    param($Element)
    if ($null -eq $Element) { throw "element is null" }
    $rect = $Element.Current.BoundingRectangle
    if ($rect.Width -le 0 -or $rect.Height -le 0) { throw "element has no rectangle" }
    $x = [int]($rect.X + $rect.Width / 2)
    $y = [int]($rect.Y + $rect.Height / 2)
    [UiWin32]::SetForegroundWindow($script:hwnd) | Out-Null
    Start-Sleep -Milliseconds 120
    [UiWin32]::ClickAt($x, $y)
}

function Click-Name {
    param([string]$Name, [int]$TimeoutSec = 10)
    $el = Find-Name -Name $Name -TimeoutSec $TimeoutSec
    if ($null -eq $el) { throw "control not found: $Name" }
    Click-El $el
}

function Find-CanInvoke {
    param([string]$Name, [int]$TimeoutSec = 10, [switch]$ButtonOnly)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $all = Get-All
        for ($i = 0; $i -lt $all.Count; $i++) {
            $el = $all.Item($i)
            if ($el.Current.Name -ne $Name) { continue }
            if ($ButtonOnly -and $el.Current.ControlType.ProgrammaticName -ne "ControlType.Button") { continue }
            $patterns = $el.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName }
            if ($patterns -contains "InvokePatternIdentifiers.Pattern" -or
                $patterns -contains "SelectionItemPatternIdentifiers.Pattern" -or
                $patterns -contains "TogglePatternIdentifiers.Pattern") {
                return $el
            }
        }
        if ($TimeoutSec -le 0) { break }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    return $null
}function Find-Edit {
    param([int]$TimeoutSec = 10)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $condition = New-Object System.Windows.Automation.PropertyCondition(
            [System.Windows.Automation.AutomationElement]::ControlTypeProperty,
            [System.Windows.Automation.ControlType]::Edit)
        $el = $script:root.FindFirst([System.Windows.Automation.TreeScope]::Descendants, $condition)
        if ($null -ne $el) { return $el }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    return $null
}

function Set-EditText {
    param($Element, [string]$Text)
    if ($null -eq $Element) { throw "edit control is null" }
    try {
        $pattern = $Element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        $pattern.SetValue($Text)
        return
    } catch {
        [UiWin32]::SetForegroundWindow($script:hwnd) | Out-Null
        Click-El $Element
        Start-Sleep -Milliseconds 200
        [System.Windows.Forms.SendKeys]::SendWait("^a")
        [System.Windows.Forms.SendKeys]::SendWait($Text)
    }
}

function Wait-ModelReady {
    param([string]$Ref, [int]$TimeoutSec = 900)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            if ($null -ne $row -and $row.bundle_cached -and $row.weights_cached) {
                return $true
            }
        } catch { }
        Start-Sleep -Seconds 2
    } while ((Get-Date) -lt $deadline)
    return $false
}function Get-ModelDisplayName {
    param([string]$Ref)
    try {
        $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
        $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
        if ($null -ne $row -and -not [string]::IsNullOrWhiteSpace($row.weights_repo)) {
            return $row.weights_repo
        }
    } catch { }
    return ""
}

function Get-Buttons {
    param([string]$Name)
    $out = @()
    $all = Get-All
    for ($i = 0; $i -lt $all.Count; $i++) {
        $el = $all.Item($i)
        if ($el.Current.Name -eq $Name -and
            $el.Current.ControlType.ProgrammaticName -eq "ControlType.Button") {
            $out += $el
        }
    }
    return $out
}

function Row-Buttons {
    param([string]$Ref, [string]$Name)
    $row = Find-Name $Ref 10
    if ($null -eq $row) { return @() }
    $top = $row.Current.BoundingRectangle.Top
    $out = @()
    $all = Get-All
    for ($i = 0; $i -lt $all.Count; $i++) {
        $el = $all.Item($i)
        if ($el.Current.Name -ne $Name -or
            $el.Current.ControlType.ProgrammaticName -ne "ControlType.Button") { continue }
        if ([math]::Abs($el.Current.BoundingRectangle.Top - $top) -lt 24) { $out += $el }
    }
    return $out
}

function Click-RowButton {
    param([string]$Ref, [string]$Name, [int]$TimeoutSec = 5)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $el = Row-Buttons $Ref $Name | Select-Object -First 1
        if ($null -ne $el) {
            Click-El $el
            return $true
        }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    throw "row button '$Name' not found for $Ref"
}

function Click-LastButton {
    param([string]$Name, [int]$TimeoutSec = 5)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $buttons = @(Get-Buttons $Name)
        if ($buttons.Count -gt 0) {
            $el = $buttons | Sort-Object { $_.Current.BoundingRectangle.Top } | Select-Object -Last 1
            Click-El $el
            return $true
        }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-NameGone {
    param([string]$Name, [int]$TimeoutSec = 10)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        if ($null -eq (Find-Name $Name 0)) { return $true }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-AppState {
    param([string]$Ref, [string]$State, [int]$TimeoutSec = 180)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $st = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/apps/$Ref/status") -TimeoutSec 20
            if ($st.state -eq $State) { return $true }
            if ($st.state -eq "failed") { return $false }
        } catch {
            if ($State -eq "absent") { return $true }
        }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Select-StoppedModel {
    param([string]$Preferred)
    try {
        $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
        $row = @($payload.models) | Where-Object { $_.model -eq $Preferred } | Select-Object -First 1
        if ($null -ne $row -and $row.resident -eq "stopped" -and $row.weights_cached -and $row.bundle_cached) {
            return $Preferred
        }
    } catch { }
    return ""
}

function Wait-ModelResident {
    param([string]$Ref, [int]$TimeoutSec = 120)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            if ($null -ne $row -and $row.resident -ne "stopped") { return $true }
        } catch { }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-ServiceIdle {
    param([int]$TimeoutSec = 60)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $busy = @($payload.models | Where-Object {
                $_.preload -in @("preloading", "unloading") -or
                $_.resident -in @("starting", "stopping")
            })
            if ($busy.Count -eq 0) { return $true }
        } catch { }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Get-LogLines {
    try {
        return @((Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/logs?lines=200") -TimeoutSec 20).lines)
    } catch {
        return @()
    }
}

function Wait-NewLogLine {
    param([string]$Text, [int]$Seen = 0, [int]$TimeoutSec = 30)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $count = @((Get-LogLines) | Where-Object { $_ -and $_.Contains($Text) }).Count
        if ($count -gt $Seen) { return $true }
        Start-Sleep -Milliseconds 500
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-ModelRemoved {
    param([string]$Ref, [int]$TimeoutSec = 60)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            if ($null -eq $row -or -not $row.bundle_cached -or -not $row.weights_cached) {
                return $true
            }
        } catch { return $true }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-ModelWeightMissing {
    param([string]$Ref, [int]$TimeoutSec = 30)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            if ($null -ne $row -and -not $row.weights_cached) { return $true }
        } catch { }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Wait-ModelPreloaded {
    param([string]$Ref, [int]$TimeoutSec = 180)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        try {
            $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
            $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            if ($null -ne $row -and $row.bundle_cached -and $row.weights_cached -and
                $row.preload -eq "preloaded") {
                return $true
            }
        } catch { }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    return $false
}

function Ensure-ModelStopped {
    param([string]$Ref)
    try {
        $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
        $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
        if ($null -ne $row -and $row.resident -ne "stopped") {
            $body = @{ model = $Ref; force = $true } | ConvertTo-Json
            Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models/unload") `
                -Method Post -ContentType "application/json" -Body $body -TimeoutSec 60 | Out-Null
            $deadline = (Get-Date).AddSeconds(60)
            do {
                Start-Sleep -Seconds 1
                $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
                $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
            } while ($null -ne $row -and $row.resident -ne "stopped" -and (Get-Date) -lt $deadline)
        }
    } catch { }
}

# Remove one required weight file so the next preload/pull is a real remote
# fetch. Refresh it afterwards with the product's own pull path.
function Remove-ModelWeightFile {
    param([string]$Ref, [string]$Relative = "config.json")
    $payload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
    $row = @($payload.models) | Where-Object { $_.model -eq $Ref } | Select-Object -First 1
    if ($null -eq $row -or [string]::IsNullOrEmpty($row.weights_key)) { return $false }
    $distro = $env:FLASHCLI_DESKTOP_WSL_DISTRO
    $fcHome = $env:FLASHCLI_DESKTOP_WSL_HOME
    if (-not $distro -or -not $fcHome) {
        throw "weight-file mutation requires FLASHCLI_DESKTOP_WSL_DISTRO and FLASHCLI_DESKTOP_WSL_HOME (disposable daemon target)"
    }
    if ($env:FLASHCLI_ALLOW_HOST_DESKTOP -ne "1" -and
        ($distro -in @("flashserver_ubuntu", "Ubuntu", "Ubuntu-24.04", "Ubuntu-22.04") -or
         $fcHome.TrimEnd("/") -eq "/root/.flashcli")) {
        throw "refusing weight-file mutation outside a disposable daemon target (set FLASHCLI_ALLOW_HOST_DESKTOP=1 to override)"
    }
    & wsl -d $distro -u root -- bash -lc "rm -f '$fcHome/models/$($row.weights_key)/$Relative'"
    if ($LASTEXITCODE -ne 0) { throw "failed to remove weight file via disposable distro $distro" }
    Start-Sleep -Milliseconds 500
    return $true
}

function Click-Tab {
    param([string]$Name)
    Click-Name -Name $Name -TimeoutSec 10
    Start-Sleep -Milliseconds 500
}

function Assert-Control {
    param([string]$Name, [string]$Label = "")
    $el = Find-Name -Name $Name -TimeoutSec $ActionTimeoutSec
    Check -Name ("control: " + $(if ($Label) { $Label } else { $Name })) -Ok ($null -ne $el)
    return ($null -ne $el)
}

function Assert-Text {
    param([string]$Text, [string]$Label)
    $el = Find-Contains -Text $Text -TimeoutSec $ActionTimeoutSec
    Check -Name ("text: " + $(if ($Label) { $Label } else { $Text })) -Ok ($null -ne $el)
    return ($null -ne $el)
}

function Close-Dialog {
    $cancel = Find-Name -Name $script:T.cancel -TimeoutSec 3
    if ($null -ne $cancel) { Click-El $cancel; Start-Sleep -Milliseconds 300; return }
    $close = Find-Name -Name $script:T.close -TimeoutSec 3
    if ($null -ne $close) { Click-El $close; Start-Sleep -Milliseconds 300; return }
    $x = Find-Name -Name $script:T.x -TimeoutSec 3
    if ($null -ne $x) { Click-El $x; Start-Sleep -Milliseconds 300 }
}

function Wait-ForName {
    param([string]$Name, [int]$TimeoutSec = 20)
    if ($null -ne $script:proc -and $script:hwnd -ne [IntPtr]::Zero) {
        $script:root = [System.Windows.Automation.AutomationElement]::FromHandle($script:hwnd)
    }
    $el = Find-Name -Name $Name -TimeoutSec $TimeoutSec
    return ($null -ne $el)
}

function Wait-File {
    param([string]$Path, [int]$TimeoutSec = 15, [switch]$AllowEmpty)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        if (Test-Path $Path) {
            if ($AllowEmpty) { return $true }
            $item = Get-Item $Path -ErrorAction SilentlyContinue
            if ($null -ne $item -and $item.Length -gt 0) { return $true }
        }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    return $false
}

# --- layout assertions -----------------------------------------------------

function Assert-InWindow {
    param($Element, [string]$Label)
    if ($null -eq $Element) {
        Check "layout: $Label stays inside the window" $false "control missing"
        return
    }
    $r = $Element.Current.BoundingRectangle
    $w = $script:root.Current.BoundingRectangle
    # UIA's top-level window rectangle and AccessKit child coordinates can
    # differ by the Windows frame border/DWM shadow (a few px); allow that
    # frame slack while still catching real clipping.
    $slack = 8
    $ok = ($r.Width -gt 0) -and ($r.Height -gt 0) -and
        ($r.Left -ge $w.Left - $slack) -and ($r.Top -ge $w.Top - $slack) -and
        ($r.Right -le $w.Right + $slack) -and ($r.Bottom -le $w.Bottom + $slack)
    Check "layout: $Label stays inside the window" $ok ("rect={0},{1},{2},{3} window={4},{5},{6},{7}" -f $r.Left, $r.Top, $r.Width, $r.Height, $w.Left, $w.Top, $w.Width, $w.Height)
}

function Assert-Above {
    param($Top, $Bottom, [string]$Label)
    if ($null -eq $Top -or $null -eq $Bottom) {
        Check "layout: $Label" $false "control missing"
        return
    }
    Check "layout: $Label" ($Top.Current.BoundingRectangle.Bottom -le ($Bottom.Current.BoundingRectangle.Top + 3))
}

function Assert-NoOverlap {
    param($A, $B, [string]$Label)
    if ($null -eq $A -or $null -eq $B) {
        Check "layout: $Label do not overlap" $false "control missing"
        return
    }
    $ra = $A.Current.BoundingRectangle
    $rb = $B.Current.BoundingRectangle
    $overlap = -not (
        $ra.Right -le $rb.Left -or $rb.Right -le $ra.Left -or
        $ra.Bottom -le $rb.Top -or $rb.Bottom -le $ra.Top
    )
    Check "layout: $Label do not overlap" (-not $overlap)
}

# Chinese labels are built from code points so this file stays ASCII and is not
# affected by the Windows PowerShell file-encoding default.
$script:T = @{
    apps = U "5E94 7528"
    models = U "6A21 578B"
    overview = U "72B6 6001"
    logs = U "65E5 5FD7"
    settings = U "8BBE 7F6E"
    localModels = U "672C 5730 6A21 578B"
    flashHub = "FlashHub"
    compute = U "7B97 529B 8D44 6E90"
    gpu = U "663E 5361"
    cpu = U "5904 7406 5668"
    serviceState = U "670D 52A1 72B6 6001"
    serviceLog = U "670D 52A1 65E5 5FD7"
    refresh = U "5237 65B0"
    search = U "641C 7D22"
    use = U "4F7F 7528"
    more = U "66F4 591A"
    info = U "8BE6 60C5"
    viewLog = U "67E5 770B 65E5 5FD7"
    unload = U "5378 8F7D"
    cleanSelected = U "6E05 7406 6240 9009"
    load = U "52A0 8F7D"
    cancel = U "53D6 6D88"
    close = U "5173 95ED"
    x = [string][char]0x00D7
    waitUnload = U "7B49 5F85 7A7A 95F2 540E 5378 8F7D"
    forceUnload = U "5F3A 5236 5378 8F7D"
    cacheDialog = U "6E05 7406 7F13 5B58"
    clear = U "6E05 7A7A"
    stopService = U "505C 6B62 670D 52A1"
    cleanCache = U "6E05 7406 7F13 5B58 2026"
    dark = U "6DF1 8272"
    light = U "6D45 8272"
    quit = U "9000 51FA 5BA2 6237 7AEF"
    useEntry = U "4F7F 7528 6A21 578B"
    copyEndpoint = U "590D 5236 5730 5740"
    requestTest = U "8BF7 6C42 6D4B 8BD5"
    returnServiceLog = U "8FD4 56DE 670D 52A1 65E5 5FD7"
    modelLog = U "6A21 578B 65E5 5FD7"
    ready = U "5C31 7EEA"
    started = U "5DF2 542F 52A8"
    busy = U "63A8 7406 4E2D"
    starting = U "542F 52A8 4E2D"
    preload = U "51C6 5907 4E2D"
    missingWeights = U "7F3A 6743 91CD"
    missingBundle = U "7F3A 0042 0075 006E 0064 006C 0065"
    appsHint = U "9009 62E9 5DE6 4FA7 5E94 7528 67E5 770B 8BE6 60C5 3002"
    runInfo = U "8FD0 884C 4FE1 606F"
    unloadFail = U "5378 8F7D 5931 8D25"
    copyExample = U "590D 5236 793A 4F8B"
    console = U "672C 5730 63A7 5236 53F0"
    apiDoc = U "0041 0050 0049 0020 6587 6863"
    idleSave = U "4FDD 5B58 8C03 5EA6 8BBE 7F6E"
    idleSaved = U "8C03 5EA6 8BBE 7F6E 5DF2 4FDD 5B58"
    saveAs = U "53E6 5B58 4E3A 2026"
    latestLines = U "6700 65B0 0020 0033 0030 0030 0020 884C"
    applyWsl = U "5E94 7528 5E76 91CD 542F 0020 0057 0053 004C"
    forceUnload2 = U "5F3A 5236 5378 8F7D"
    cleanup = U "6E05 7406"
    confirm = U "786E 8BA4"
    clearNote = U "4EC5 663E 793A 6E05 7A7A 540E 7684 65B0 65E5 5FD7"
    deviceInfo = U "8BBE 5907 4FE1 606F"
    copyAll = U "590D 5236 5168 90E8"
    running = U "8FD0 884C 4E2D"
    startService = U "542F 52A8 670D 52A1"
    enableAutostart = U "542F 7528 5F00 673A 542F 52A8"
    disableAutostart = U "7981 7528 5F00 673A 542F 52A8"
    dark2 = U "6DF1 8272"
    light2 = U "6D45 8272"
    computeTitle = U "7B97 529B 8D44 6E90"
    wslTitle = U "0057 0053 004C 0020 8D44 6E90"
    serviceTitle = U "670D 52A1"
    modelCacheDialog = U "6E05 7406 6A21 578B 7F13 5B58"
    totalHeader = U "5408 8BA1"
    actionHeader = U "64CD 4F5C"
    download = U "4E0B 8F7D"
    preloadHub = U "9884 52A0 8F7D"
    copy = U "590D 5236"
    detail = U "8BE6 60C5"
    preloading = U "9884 52A0 8F7D 4E2D 2026"
    hubDetailTitle = U "0046 006C 0061 0073 0068 0048 0075 0062 0020 6A21 578B 8BE6 60C5"
    estimatedSize = U "9884 4F30 5927 5C0F"
    copyModel = U "590D 5236 6A21 578B 540D"
    versions = U "7248 672C"
    bundleSize = U "0042 0075 006E 0064 006C 0065 0020 5927 5C0F"
    resync = U "91CD 65B0 540C 6B65"
    resyncStart = U "5F00 59CB 91CD 65B0 540C 6B65"
    resyncHub = U "91CD 65B0 4ECE 0020 0046 006C 0061 0073 0068 0048 0075 0062 0020 89E3 6790 8BE5 6A21 578B"
    params = U "53C2 6570"
    modelDetail = U "6A21 578B 8BE6 60C5"
    runStatus = U "8FD0 884C 72B6 6001"
    restoreDefault = U "6062 590D 9ED8 8BA4"
    save = U "4FDD 5B58"
    appInstall = U "5B89 88C5"
    appReinstall = U "91CD 65B0 5B89 88C5"
    appRunScript = U "8FD0 884C 811A 672C 5E76 5B89 88C5"
    appStartInstall = U "5F00 59CB 5B89 88C5"
    appDownloadInstall = U "4E0B 8F7D 5E76 5B89 88C5"
    appDownloadPage = U "6253 5F00 4E0B 8F7D 9875"
    appApplyConfig = U "5E94 7528 914D 7F6E"
    appSkipScript = U "8DF3 8FC7 811A 672C 5E76 7EE7 7EED"
    appRunStart = U "6267 884C 5E76 7EE7 7EED"
    appRunConfig = U "6267 884C 914D 7F6E"
    appSkipInstall = U "8DF3 8FC7 811A 672C 5B89 88C5"
    appInstallTitle = U "5B89 88C5 5E94 7528"
    appStartTitle = U "914D 7F6E 5E94 7528"
    appUninstallTitle = U "5378 8F7D 5E94 7528"
    appUninstall = U "5378 8F7D"
    copyApp = U "590D 5236"
    fullLog = U "5B8C 6574 65E5 5FD7"
}

# --- preconditions ---------------------------------------------------------

if (-not (Test-Path $Exe)) {
    Write-Host "missing desktop binary: $Exe" -ForegroundColor Red
    exit 2
}
$health = $null
try { $health = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/health") -TimeoutSec 10 } catch { }
if ($null -eq $health -or $health.status -ne "ok") {
    Write-Host "flashserver is not healthy at $ApiUrl" -ForegroundColor Red
    exit 2
}
$modelsPayload = $null
try { $modelsPayload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20 } catch { }
if ($null -eq $modelsPayload -or @($modelsPayload.models).Count -eq 0) {
    Write-Host "flashserver has no cached serve model; preload one first" -ForegroundColor Red
    exit 2
}
if (-not $ModelRef) {
    $ModelRef = [string]$modelsPayload.models[0].model
}
$model = $modelsPayload.models | Where-Object { $_.model -eq $ModelRef } | Select-Object -First 1
if ($null -eq $model) {
    Write-Host "model not present on server: $ModelRef" -ForegroundColor Red
    exit 2
}

# Load once through the real gateway so the models page has a resident to show.
if (-not $SkipLoad) {
    $body = @{
        model = $ModelRef
        messages = @(@{ role = "user"; content = "ping" })
        max_tokens = 1
    } | ConvertTo-Json -Depth 5
    try {
        Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/v1/chat/completions") `
            -Method Post -ContentType "application/json" -Body $body -TimeoutSec 240 | Out-Null
    } catch {
        Write-Host ("WARN  gateway warmup failed: {0}" -f $_.Exception.Message) -ForegroundColor Yellow
    }
}

$tempBase = if ($env:FLASHCLI_DESKTOP_TEST_ROOT) { $env:FLASHCLI_DESKTOP_TEST_ROOT } else { [System.IO.Path]::GetTempPath() }
$tempLocal = Join-Path $tempBase ("flashcli-desktop-ui-" + [guid]::NewGuid().ToString("N"))
$stateDir = Join-Path $tempLocal "flashcli-desktop"
New-Item -ItemType Directory -Force -Path $stateDir | Out-Null
Set-Content -Path (Join-Path $stateDir "api-url.txt") -Value $ApiUrl.TrimEnd("/") -Encoding ASCII
# Test hooks: the external-link and log-export buttons run the real click and
# real job, but record the URL / write the file instead of opening a browser or
# a blocking native dialog.
$linkLog = Join-Path $tempLocal "links.txt"
$exportDir = Join-Path $tempLocal "exports"
New-Item -ItemType Directory -Force -Path $exportDir | Out-Null
$oldLinks = $env:FLASHCLI_DESKTOP_TEST_LINKS
$oldExport = $env:FLASHCLI_DESKTOP_TEST_EXPORT_DIR
$env:FLASHCLI_DESKTOP_TEST_LINKS = $linkLog
$env:FLASHCLI_DESKTOP_TEST_EXPORT_DIR = $exportDir
$oldLocal = $env:LOCALAPPDATA
$oldFlavorProbe = $env:FLASHCLI_WINDOWS_FLAVOR_PROBE
$env:LOCALAPPDATA = $tempLocal
$env:FLASHCLI_WINDOWS_FLAVOR_PROBE = "0"

try {
    $script:proc = Start-Process -FilePath $Exe -PassThru
    $deadline = (Get-Date).AddSeconds($StartupTimeoutSec)
    do {
        Start-Sleep -Milliseconds 250
        $script:hwnd = [UiWin32]::FindAppWindow([uint32]$script:proc.Id, "flashcli-desktop")
    } while ($script:hwnd -eq [IntPtr]::Zero -and (Get-Date) -lt $deadline)
    if ($script:hwnd -eq [IntPtr]::Zero) {
        throw "desktop window did not appear"
    }
    Start-Sleep -Seconds 2
    [UiWin32]::ShowWindow($script:hwnd, 9) | Out-Null
    [UiWin32]::SetWindowPos($script:hwnd, [IntPtr](-1), 20, 20, 2500, 1350, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 300
    [UiWin32]::SetWindowPos($script:hwnd, [IntPtr]::Zero, 20, 20, 2500, 1350, 0x0040) | Out-Null
    [UiWin32]::SetForegroundWindow($script:hwnd) | Out-Null
    Start-Sleep -Milliseconds 500
    $script:root = [System.Windows.Automation.AutomationElement]::FromHandle($script:hwnd)

    Check "main window and real API URL" (Wait-ForName $script:T.compute $StartupTimeoutSec)
    Assert-Control $script:T.gpu "overview GPU card"
    Assert-Control $script:T.cpu "overview CPU card"
    Assert-Control $script:T.serviceState "overview service card"

    # --- layout -----------------------------------------------------------
    $win = $script:root.Current.BoundingRectangle
    Check "layout: window is at least 1200x800" (($win.Width -ge 1200) -and ($win.Height -ge 800)) ("{0}x{1}" -f $win.Width, $win.Height)
    $navEls = @()
    foreach ($n in @($script:T.apps, $script:T.models, $script:T.overview, $script:T.logs, $script:T.settings)) {
        $el = Find-Name $n 5
        Assert-InWindow $el ("nav " + $n)
        if ($null -ne $el) { $navEls += $el }
    }
    Check "layout: all five nav items found" ($navEls.Count -eq 5)
    if ($navEls.Count -eq 5) {
        $x0 = $navEls[0].Current.BoundingRectangle.Left
        $aligned = $true
        for ($i = 1; $i -lt 5; $i++) {
            if ([math]::Abs($navEls[$i].Current.BoundingRectangle.Left - $x0) -gt 6) { $aligned = $false }
            if ($navEls[$i].Current.BoundingRectangle.Top -le $navEls[$i - 1].Current.BoundingRectangle.Top) { $aligned = $false }
        }
        Check "layout: nav items share a left column and are ordered" $aligned
    }
    $compute = Find-Name $script:T.computeTitle 10
    Assert-InWindow $compute "overview content title"
    if ($null -ne $compute -and $navEls.Count -gt 0) {
        Check "layout: content starts right of the sidebar" ($compute.Current.BoundingRectangle.Left -gt $navEls[0].Current.BoundingRectangle.Right)
    }
    $gpuCard = Find-Name $script:T.gpu 10
    $cpuCard = Find-Name $script:T.cpu 10
    $svcCard = Find-Name $script:T.serviceState 10
    Assert-InWindow $gpuCard "GPU card"
    Assert-InWindow $cpuCard "CPU card"
    Assert-InWindow $svcCard "service card"
    if ($null -ne $gpuCard -and $null -ne $cpuCard) {
        Assert-NoOverlap $gpuCard $cpuCard "GPU and CPU cards"
    }

    if ($Flow -eq "hub") {
        # --- real hub search and download ----------------------------------
        $granite = "xym/granite-4.0-h-350m:1.0.0"
        Check "weight file removed for a real hub pull" (Remove-ModelWeightFile $granite "config.json")
        Check "hub weight removal is visible to the server" (Wait-ModelWeightMissing $granite 30)
        Click-Tab $script:T.models
        Click-Name $script:T.flashHub 5
        Start-Sleep -Milliseconds 500
        $hubQuery = Find-Edit 10
        if ($null -ne $hubQuery) {
            Set-EditText $hubQuery "granite"
            Start-Sleep -Milliseconds 400
            Click-Name $script:T.search 5
            $repo = Find-Name "ibm-granite/granite-4.0-h-350m" 60
            Check "hub search finds the granite model" ($null -ne $repo)
            if ($null -ne $repo) {
                # Each row copies the model id or preloads its latest version;
                # once cached the action becomes 卸载, like the local list.
                Set-Clipboard -Value "sentinel"
                Click-RowButton "ibm-granite/granite-4.0-h-350m" $script:T.copy 5
                Start-Sleep -Milliseconds 300
                Check "hub copy model name" ((Get-Clipboard).Trim() -eq "ibm-granite/granite-4.0-h-350m") (Get-Clipboard)
                Click-RowButton "ibm-granite/granite-4.0-h-350m" $script:T.preloadHub 10
                $busyDeadline = (Get-Date).AddSeconds(10)
                $busyLabel = $false
                do {
                    if ((Row-Buttons "ibm-granite/granite-4.0-h-350m" $script:T.preloading).Count -gt 0) {
                        $busyLabel = $true
                        break
                    }
                    Start-Sleep -Milliseconds 150
                } while ((Get-Date) -lt $busyDeadline)
                Check "hub preload shows the in-progress label" $busyLabel
                Start-Sleep -Seconds 1
                Check "hub preload finishes and marks the model ready" (Wait-ModelReady $granite 900)
                Start-Sleep -Seconds 2
                Check "hub row offers unload after preload" ((Row-Buttons "ibm-granite/granite-4.0-h-350m" $script:T.unload).Count -gt 0)

                # Detail dialog: the list omits size/version, so the dialog
                # fetches them on demand and mirrors the copy/unload actions.
                Click-RowButton "ibm-granite/granite-4.0-h-350m" $script:T.detail 10
                Check "hub detail dialog opens" (Wait-ForName $script:T.hubDetailTitle 10)
                Check "hub detail shows the estimated size" (Wait-ForName $script:T.estimatedSize 20)
                Set-Clipboard -Value "sentinel"
                Click-Name $script:T.copyModel 5
                Start-Sleep -Milliseconds 300
                Check "hub detail copies the model name" ((Get-Clipboard).Trim() -eq "ibm-granite/granite-4.0-h-350m") (Get-Clipboard)
                Click-Name $script:T.unload 5
                Check "hub detail unload opens the confirmation" (Wait-ForName $script:T.waitUnload 10)
                Click-Name $script:T.cancel 5
                Click-Name $script:T.x 5
                Start-Sleep -Milliseconds 400
                Check "hub detail closes with the title-bar button" ($null -eq (Find-Name $script:T.hubDetailTitle 2))
            }
        } else {
            Check "hub search field" $false
        }
    } elseif ($Flow -eq "app") {
        # --- real application lifecycle ------------------------------------
        # list -> select -> install -> configure -> uninstall -> reinstall ->
        # configure -> uninstall. The install itself is a real daemon job; the
        # only fixture is the cleanup precondition below.
        # Applications are keyed by name; the publisher is display-only.
        $appKey = "openhands"
        $appVersion = "1.0.0"
        try {
            Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/apps/${appKey}?version=$appVersion") `
                -Method Delete -TimeoutSec 60 | Out-Null
        } catch { }
        Check "app flow starts uninstalled" (Wait-AppState $appKey "absent" 60)

        Click-Tab $script:T.apps
        Start-Sleep -Seconds 1
        Click-Name $script:T.refresh 5
        Start-Sleep -Seconds 1
        $card = Find-Contains "OpenHands" 20
        Check "app catalog lists OpenHands" ($null -ne $card)
        if ($null -ne $card) {
            Click-Point $card
            Start-Sleep -Milliseconds 1200

            $install = Find-CanInvoke $script:T.appInstall 10 -ButtonOnly
            Check "uninstalled app shows install" ($null -ne $install)
            if ($null -ne $install) {
                Click-El $install
                Check "install dialog opens" (Wait-ForName $script:T.appInstallTitle 10)
                Assert-Control $script:T.appSkipInstall "install dialog skip action"
                Assert-Control $script:T.appRunScript "install dialog run action"
                Assert-Control $script:T.x "install dialog close control"
                Click-Name $script:T.cancel 5
                Start-Sleep -Milliseconds 300
                Check "install dialog cancels" ($null -eq (Find-CanInvoke $script:T.appSkipInstall 2))

                $install = Find-CanInvoke $script:T.appInstall 5 -ButtonOnly
                if ($null -ne $install) {
                    Click-El $install
                    Start-Sleep -Milliseconds 400
                    Click-Name $script:T.appSkipInstall 5
                    Check "install (skip script) completes" (Wait-AppState $appKey "prepared" 180)
                    Start-Sleep -Seconds 1

                    # Full install/prepare log: copy, both close paths.
                    $fullLog = Find-CanInvoke $script:T.fullLog 10 -ButtonOnly
                    Check "installed app shows the full-log action" ($null -ne $fullLog)
                    if ($null -ne $fullLog) {
                        Click-El $fullLog
                        Check "app log dialog opens" (Wait-ForName $script:T.close 10)
                        Set-Clipboard -Value "flashcli-sentinel"
                        $logCopy = Find-CanInvoke $script:T.copyApp 5 -ButtonOnly
                        if ($null -ne $logCopy) {
                            Click-El $logCopy
                            Start-Sleep -Milliseconds 300
                            $logText = Get-Clipboard
                            Check "app log copy writes the real install log" ($logText -match "OpenHands") $logText
                        } else {
                            Check "app log copy control" $false
                        }
                        Click-Name $script:T.close 5
                        Start-Sleep -Milliseconds 300
                        Check "app log dialog closes" ($null -eq (Find-CanInvoke $script:T.close 2))

                        $fullLog = Find-CanInvoke $script:T.fullLog 5 -ButtonOnly
                        if ($null -ne $fullLog) {
                            Click-El $fullLog
                            Start-Sleep -Milliseconds 400
                            Click-Name $script:T.x 5
                            Start-Sleep -Milliseconds 300
                            Check "app log dialog closes with the title-bar button" ($null -eq (Find-CanInvoke $script:T.close 2))
                        }
                    }

                    # Configure (first run): cancel, close, then run the script.
                    $configs = @(Get-Buttons $script:T.appApplyConfig)
                    Check "installed app shows configuration" ($configs.Count -ge 1) ("count=" + $configs.Count)
                    if ($configs.Count -ge 1) {
                        $setup = $configs | Sort-Object { $_.Current.BoundingRectangle.Top } | Select-Object -First 1
                        Click-El $setup
                        Check "setup dialog opens" (Wait-ForName $script:T.appStartTitle 10)
                        Assert-Control $script:T.appRunStart "setup dialog run action"
                        Assert-Control $script:T.appSkipScript "setup dialog skip action"
                        Assert-Control $script:T.x "setup dialog close control"
                        Click-Name $script:T.cancel 5
                        Start-Sleep -Milliseconds 300
                        Check "setup dialog cancels" ($null -eq (Find-CanInvoke $script:T.appRunStart 2))

                        $setup = @(Get-Buttons $script:T.appApplyConfig) | Sort-Object { $_.Current.BoundingRectangle.Top } | Select-Object -First 1
                        Click-El $setup
                        Check "setup dialog reopens" (Wait-ForName $script:T.appRunStart 10)
                        Click-Name $script:T.appRunStart 5
                        Check "configure (first run) reaches ready" (Wait-AppState $appKey "ready" 180)
                        Start-Sleep -Seconds 1

                        # Configure (rerun): the ready app keeps the same primary
                        # 应用配置 action; clicking it reopens the run dialog.
                        $configs = @(Get-Buttons $script:T.appApplyConfig)
                        Check "ready app exposes rerun configuration" ($configs.Count -ge 1) ("count=" + $configs.Count)
                        if ($configs.Count -ge 1) {
                            $setup = $configs | Select-Object -First 1
                            Click-El $setup
                            Start-Sleep -Milliseconds 400
                            Check "rerun setup dialog opens" (Wait-ForName $script:T.appRunConfig 10)
                            Check "rerun setup hides the skip action" ($null -eq (Find-CanInvoke $script:T.appSkipScript 2))
                            Click-Name $script:T.appRunConfig 5
                            Check "configure (rerun) reaches ready" (Wait-AppState $appKey "ready" 180)
                            Start-Sleep -Seconds 1
                        }
                    }

                    # Uninstall: cancel first, then confirm.
                    $uninstall = Find-CanInvoke $script:T.appUninstall 5 -ButtonOnly
                    Check "installed app shows uninstall" ($null -ne $uninstall)
                    if ($null -ne $uninstall) {
                        Click-El $uninstall
                        Check "uninstall dialog opens" (Wait-ForName $script:T.appUninstallTitle 10)
                        Assert-Control $script:T.x "uninstall dialog close control"
                        Check "uninstall dialog offers cancel" ($null -ne (Find-CanInvoke $script:T.cancel 3))
                        Click-Name $script:T.cancel 5
                        Start-Sleep -Milliseconds 300
                        Check "uninstall cancels" ($null -ne (Find-CanInvoke $script:T.appApplyConfig 3))

                        Click-El (Find-CanInvoke $script:T.appUninstall 5 -ButtonOnly)
                        Start-Sleep -Milliseconds 400
                        Check "uninstall confirms" (Click-LastButton $script:T.appUninstall 5)
                        Check "uninstall completes" (Wait-AppState $appKey "absent" 120)
                        Start-Sleep -Seconds 1
                        Check "uninstalled app offers install again" ($null -ne (Find-CanInvoke $script:T.appInstall 10 -ButtonOnly))
                    }

                    # Reinstall, configure, uninstall again.
                    $install = Find-CanInvoke $script:T.appInstall 5 -ButtonOnly
                    if ($null -ne $install) {
                        Click-El $install
                        Start-Sleep -Milliseconds 400
                        Click-Name $script:T.appSkipInstall 5
                        Check "reinstall completes" (Wait-AppState $appKey "prepared" 180)
                        Start-Sleep -Seconds 1

                        $configs = @(Get-Buttons $script:T.appApplyConfig)
                        if ($configs.Count -ge 1) {
                            $setup = $configs | Sort-Object { $_.Current.BoundingRectangle.Top } | Select-Object -First 1
                            Click-El $setup
                            Start-Sleep -Milliseconds 400
                            Click-Name $script:T.appRunStart 5
                            Check "reconfigure reaches ready" (Wait-AppState $appKey "ready" 180)
                            Start-Sleep -Seconds 1

                            Click-El (Find-CanInvoke $script:T.appUninstall 5 -ButtonOnly)
                            Start-Sleep -Milliseconds 400
                            Click-LastButton $script:T.appUninstall 5 | Out-Null
                            Check "final uninstall completes" (Wait-AppState $appKey "absent" 120)
                        } else {
                            Check "reinstalled app shows configuration" $false
                        }
                    }
                }
            }
        }
    } elseif ($Flow -eq "models") {
        # --- model states: options only (never touches the cache) ---------
        $ModelRef = Select-StoppedModel $ModelRef
        Check "unloaded model available for state flow" ($ModelRef -ne "")
        if ($ModelRef -ne "") {
            Check "service is idle before state flow" (Wait-ServiceIdle 60)
            Check "model cache ready for state flow" (Wait-ModelReady $ModelRef 5)
            Click-Tab $script:T.models
            Check "models page for state flow" (Wait-ForName $script:T.localModels 10)
            Check "unloaded model row" (Wait-ForName $ModelRef 10)

            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.info 5
            Check "model detail opens" (Wait-ForName $script:T.params 10)
            Click-Name $script:T.params 5
            Check "options dialog opens" (Wait-ForName $script:T.restoreDefault 10)
            Assert-Control $script:T.save "options dialog save"
            Assert-Control $script:T.x "options dialog close control"
            Click-Name $script:T.x 5
            Start-Sleep -Milliseconds 300
            Check "options dialog closes with the title-bar button" (Wait-NameGone $script:T.restoreDefault 5)
            if ($null -ne (Find-CanInvoke $script:T.restoreDefault 0)) {
                Click-Name $script:T.x 5
                Start-Sleep -Milliseconds 300
            }

            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.info 5
            Check "model detail reopens" (Wait-ForName $script:T.params 10)
            Click-Name $script:T.params 5
            Check "options dialog reopens" (Wait-ForName $script:T.restoreDefault 10)
            Click-Name $script:T.restoreDefault 5
            # The settings page keeps its own "保存" control in the tree; the
            # options dialog's button is the lowest one on screen.
            Check "options save control is invokable" (Click-LastButton $script:T.save 5)
            Check "options save closes the dialog" (Wait-NameGone $script:T.restoreDefault 30)
            if ($null -ne (Find-CanInvoke $script:T.restoreDefault 0)) {
                Click-Name $script:T.x 5
                Start-Sleep -Milliseconds 300
            }
        }
    } elseif ($Flow -eq "unload") {
        # --- disk unload of the designated disposable model ---------------
        $target = $ModelRef
        Check "unload model is cached" (Wait-ModelReady $target 10)
        # The desktop exposes 卸载 only for a resident model. Load the
        # disposable model through the real gateway first; an OCR model may
        # answer 400 to a text prompt but is resident by then.
        $body = @{
            model = $target
            messages = @(@{ role = "user"; content = "ping" })
            max_tokens = 1
        } | ConvertTo-Json -Depth 5
        try {
            Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/v1/chat/completions") `
                -Method Post -ContentType "application/json" -Body $body -TimeoutSec 180 | Out-Null
        } catch { }
        Check "unload model is resident" (Wait-ModelResident $target 120)
        Click-Tab $script:T.models
        Check "models page for unload" (Wait-ForName $script:T.localModels 10)
        Check "unload model row" (Wait-ForName $target 10)
        Click-RowButton $target $script:T.more 5
        Start-Sleep -Milliseconds 300
        Click-Name $script:T.unload 5
        Check "unload dialog opens" (Wait-ForName $script:T.forceUnload 10)
        switch ($UnloadMode) {
            "Cancel" {
                Click-Name $script:T.cancel 5
                Start-Sleep -Milliseconds 300
                Check "unload cancels" (Wait-ModelReady $target 10)
            }
            "Graceful" {
                Click-Name $script:T.waitUnload 5
            }
            default {
                Click-Name $script:T.forceUnload 5
            }
        }
        if ($UnloadMode -ne "Cancel") {
            Check "unload removes the cache" (Wait-ModelRemoved $target 60)
        }
    } elseif ($Flow -eq "preload") {
        # --- preload/repair/resync (restores the cache; run before unload) --
        $ModelRef = Select-StoppedModel $ModelRef
        Check "model available for the preload flow" ($ModelRef -ne "")
        if ($ModelRef -ne "") {
            Check "service is idle before preload" (Wait-ServiceIdle 60)
            Check "model cache ready before preload" (Wait-ModelReady $ModelRef 5)
            Click-Tab $script:T.models
            Check "models page for preload" (Wait-ForName $script:T.localModels 10)
            Check "preload model row" (Wait-ForName $ModelRef 10)

            # Resync (ready, unloaded) performs a real forced preload and
            # refreshes the cached bundle tree.
            # Resync asks for confirmation. The FlashHub option is checked by
            # default, so this run re-resolves the model's bundle ref and
            # pulls the (unchanged) current version.
            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.resync 5
            Check "resync dialog opens" (Wait-ForName $script:T.resyncStart 10)
            Assert-Control $script:T.resyncHub "resync FlashHub ref option"
            Click-Name $script:T.x 5
            Check "resync dialog closes with the title-bar button" (Wait-NameGone $script:T.resyncStart 5)

            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.resync 5
            Check "resync dialog reopens" (Wait-ForName $script:T.resyncStart 10)
            Click-Name $script:T.cancel 5
            Check "resync dialog cancelled" (Wait-NameGone $script:T.resyncStart 5)

            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.resync 5
            Check "resync dialog confirm available" (Wait-ForName $script:T.resyncStart 10)
            $refreshLines = @((Get-LogLines) | Where-Object { $_ -and $_.Contains('"refresh":true') }).Count
            Click-Name $script:T.resyncStart 5
            # The click returns before the request thread posts, and the model
            # stays "preloaded" until the job starts, so a state check alone
            # can pass immediately. A new request log line proves the job was
            # sent, and Wait-ModelPreloaded then waits for it to finish.
            Check "resync refresh request sent" (Wait-NewLogLine '"refresh":true' $refreshLines 30)
            Check "resync finishes" (Wait-ModelPreloaded $ModelRef 600)
            Check "service is idle after resync" (Wait-ServiceIdle 120)
            Click-Tab $script:T.overview
            Click-Tab $script:T.models
            Check "models page after resync" (Wait-ForName $ModelRef 10)

            # Pull from the detail pane: same "load" action as the table button.
            Check "weight file removed for a real detail pull" (Remove-ModelWeightFile $ModelRef "config.json")
            Check "weight removal is visible to the server" (Wait-ModelWeightMissing $ModelRef 30)
            Click-Tab $script:T.overview
            Click-Tab $script:T.models
            Check "model row before detail pull" (Wait-ForName $ModelRef 10)
            Check "desktop shows the missing weights" (Wait-ForName $script:T.missingWeights 60)
            Start-Sleep -Seconds 1
            Click-RowButton $ModelRef $script:T.more 5
            Start-Sleep -Milliseconds 300
            Click-Name $script:T.info 5
            Check "model detail opens for a missing-weight model" (Wait-ForName $script:T.modelDetail 10)
            Check "detail load button pulls missing weights" (Click-LastButton $script:T.load 5)
            Check "detail pull restores the model" (Wait-ModelReady $ModelRef 120)
            if ($null -ne (Find-Name $script:T.modelDetail 0)) {
                Click-Name $script:T.x 5
                Start-Sleep -Milliseconds 300
            }

            # Manual load by model name from the local-models input. The field
            # accepts the visible model name (weights repo) or a FlashHub
            # namespace/model; the desktop resolves a cached row to its ref.
            $edit = Find-Edit 5
            Check "local model field" ($null -ne $edit)
            if ($null -ne $edit) {
                $loadText = Get-ModelDisplayName $ModelRef
                Check "local model field has the model name" (-not [string]::IsNullOrWhiteSpace($loadText) -and $loadText -ne $ModelRef)
                Set-EditText $edit $loadText
                Start-Sleep -Milliseconds 300
                Click-Name $script:T.load 5
                Check "manual load by model name finishes" (Wait-ModelPreloaded $ModelRef 300)
            }
        }
    } else {

    # Apps page loads FlashHub app data and exposes search/refresh.
    Click-Tab $script:T.apps
    Check "apps page" (Wait-ForName $script:T.refresh 15)
    Assert-Control $script:T.search "apps search"
    Assert-Control $script:T.refresh "apps refresh"
    Click-Name $script:T.refresh 5
    Start-Sleep -Milliseconds 500
    Check "apps refresh keeps the page rendered" (Wait-ForName $script:T.search 10)
    Click-Name $script:T.search 5
    Start-Sleep -Milliseconds 600

    # Select the first catalog card and open the install dialog, then cancel.
    # This never installs anything: it proves the catalog click, the install
    # entry point, and the dialog's cancel path are wired.
    $appsPayload = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/apps") -TimeoutSec 20
    $firstApp = @($appsPayload.apps) | Select-Object -First 1
    $appName = $null
    if ($null -ne $firstApp) {
        $appName = [string]$firstApp.display_name
        if (-not $appName) { $appName = [string]$firstApp.name }
    }
    if ($appName) {
        $card = Find-Contains $appName 15
        Check "apps catalog shows a card" ($null -ne $card)
        if ($null -ne $card) {
            Click-Point $card
            Start-Sleep -Milliseconds 1200
            $install = Find-Name $script:T.appInstall 5
            if ($null -eq $install) { $install = Find-Name $script:T.appReinstall 5 }
            Check "app detail exposes install" ($null -ne $install)
            if ($null -ne $install) {
                Click-El $install
                $dialogOk = (Wait-ForName $script:T.cancel 10)
                Check "app install dialog opens" $dialogOk
                if ($dialogOk) {
                    Assert-Control $script:T.x "app install dialog close control"
                    Check "app install dialog has an action" (
                        ($null -ne (Find-Name $script:T.appStartInstall 3)) -or
                        ($null -ne (Find-Name $script:T.appRunScript 3)) -or
                        ($null -ne (Find-Name $script:T.appDownloadInstall 3)) -or
                        ($null -ne (Find-Name $script:T.appDownloadPage 3))
                    )
                    Close-Dialog
                    Check "app install dialog cancelled" ($null -eq (Find-Name $script:T.appStartInstall 2))
                }
            }
            $appIdentifier = [string]$firstApp.name
            if ([string]$firstApp.version) { $appIdentifier = $appIdentifier + ":" + [string]$firstApp.version }
            Set-Clipboard -Value "flashcli-sentinel"
            $copy = Find-Name $script:T.copyApp 5
            if ($null -ne $copy) {
                Click-El $copy
                Start-Sleep -Milliseconds 400
                Check "app detail copy identifier writes clipboard" ((Get-Clipboard).Trim() -eq $appIdentifier) (Get-Clipboard)
            } else {
                Check "app detail copy identifier control" $false
            }
        }
    } else {
        Check "apps catalog is available" $false
    }

    # Models -> Local.
    Click-Tab $script:T.models
    Check "models page" (Wait-ForName $script:T.localModels 10)
    Check "cached model row" (Wait-ForName $ModelRef 10)
    $totalH = Find-Name $script:T.totalHeader 5
    $actionH = Find-Name $script:T.actionHeader 5
    Assert-InWindow $totalH "models total column header"
    Assert-InWindow $actionH "models action column header"
    if ($null -ne $totalH -and $null -ne $actionH) {
        Check "layout: models columns keep total left of actions" ($totalH.Current.BoundingRectangle.Left -lt $actionH.Current.BoundingRectangle.Left)
    }
    $statusNames = @($script:T.started, $script:T.busy, $script:T.ready, $script:T.starting, $script:T.preload, $script:T.missingWeights, $script:T.missingBundle)
    $statusOk = $false
    foreach ($s in $statusNames) { if ($null -ne (Find-Name $s 2)) { $statusOk = $true; break } }
    Check "model status is a known scheduler/cache state" $statusOk

    if ($null -ne (Find-Name $script:T.use 3)) {
        Click-Name $script:T.use 5
        Check "use dialog" (Wait-ForName $script:T.useEntry 10)
        Assert-Control $script:T.copyEndpoint "use dialog copy endpoint"
        Assert-Control $script:T.requestTest "use dialog request test"
        $dlgTitle = Find-Name $script:T.useEntry 3
        $dlgClose = Find-Name $script:T.x 3
        Assert-InWindow $dlgTitle "use dialog title"
        Assert-InWindow $dlgClose "use dialog close button"
        if ($null -ne $dlgTitle -and $null -ne $dlgClose) {
            Check "layout: use dialog close button is on the right" ($dlgClose.Current.BoundingRectangle.Left -gt ($dlgTitle.Current.BoundingRectangle.Left + 200))
        }

        Set-Clipboard -Value "flashcli-sentinel"
        Click-Name $script:T.copyEndpoint 5
        Start-Sleep -Milliseconds 400
        $expectedEndpoint = $ApiUrl.TrimEnd("/") + "/v1"
        Check "use dialog copy endpoint writes clipboard" ((Get-Clipboard).Trim() -eq $expectedEndpoint) (Get-Clipboard)

        Set-Clipboard -Value "flashcli-sentinel"
        Click-Name $script:T.copyExample 5
        Start-Sleep -Milliseconds 400
        Check "use dialog copy example writes clipboard" ((Get-Clipboard) -match "curl") (Get-Clipboard)
        Check "use dialog example is only the inference request" (-not (Get-Clipboard).Contains("/v1/models")) (Get-Clipboard)

        Click-Name $script:T.x 5
        Start-Sleep -Milliseconds 400
        Check "use dialog close button" ($null -eq (Find-Name $script:T.useEntry 2))
    } else {
        Check "use dialog available (resident model)" $false
    }

    if ($null -ne (Find-Name $script:T.more 3)) {
        Click-RowButton $ModelRef $script:T.more 5
        Start-Sleep -Milliseconds 300
        Click-Name $script:T.info 5
        Check "model info dialog" (Wait-ForName $script:T.runInfo 10)
        Click-Name $script:T.x 5
        Start-Sleep -Milliseconds 400
        Check "model info closes with the title-bar button" ($null -eq (Find-Name $script:T.runInfo 2))

        Click-RowButton $ModelRef $script:T.more 5
        Start-Sleep -Milliseconds 300
        Click-Name $script:T.viewLog 5
        Check "model log page" (Wait-ForName $script:T.modelLog 10)
        $modelLogPath = Join-Path $exportDir "model.log"
        if (Test-Path $modelLogPath) { Remove-Item $modelLogPath -Force }
        if ($null -ne (Find-Name $script:T.saveAs 3)) {
            Click-Name $script:T.saveAs 5
            Check "model log save-as writes model.log" (Wait-File -Path $modelLogPath -TimeoutSec 20 -AllowEmpty)
        } else {
            Check "model log save-as control" $false
        }
        Click-Tab $script:T.models
        Check "models page after log navigation" (Wait-ForName $script:T.localModels 10)
    } else {
        Check "model actions menu" $false
    }

    # Dialogs must shrink/scroll inside a small window instead of clipping.
    [UiWin32]::SetWindowPos($script:hwnd, [IntPtr]::Zero, 20, 20, 900, 600, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 600
    Click-Tab $script:T.models
    Click-RowButton $ModelRef $script:T.use 5
    Check "small window: use dialog opens" (Wait-ForName $script:T.useEntry 10)
    if ($null -ne (Find-Name $script:T.useEntry 2)) {
        Assert-InWindow (Find-Name $script:T.requestTest 2) "small window: use dialog footer inside"
        Click-Name $script:T.x 5
        Start-Sleep -Milliseconds 300
    }
    Click-RowButton $ModelRef $script:T.more 5
    Start-Sleep -Milliseconds 300
    Click-Name $script:T.info 5
    Check "small window: detail dialog opens" (Wait-ForName $script:T.modelDetail 10)
    if ($null -ne (Find-Name $script:T.modelDetail 2)) {
        # A resident model has a scrollable body and no disk-action footer;
        # the fixed title must stay inside the viewport.
        Assert-InWindow (Find-Name $script:T.modelDetail 2) "small window: detail header inside"
        Click-Name $script:T.x 5
        Start-Sleep -Milliseconds 300
    }
    [UiWin32]::SetWindowPos($script:hwnd, [IntPtr]::Zero, 20, 20, 2500, 1350, 0x0040) | Out-Null
    [UiWin32]::SetForegroundWindow($script:hwnd) | Out-Null
    Start-Sleep -Milliseconds 400

    # Model cleanup requires an explicit selection; the resident row is not
    # cleanable. The cleanup dialog itself is covered by the settings path.
    $cleanBtn = Find-CanInvoke $script:T.cleanSelected 5 -ButtonOnly
    Check "model cleanup action is present" ($null -ne $cleanBtn)

    # Unload dialog has both modes. Default cancels; optional modes exercise the
    # real server and are intended for an isolated cache copy.
    Click-RowButton $ModelRef $script:T.more 5
    Start-Sleep -Milliseconds 300
    Click-Name $script:T.unload 5
    Check "unload dialog has graceful and forced choices" ((Wait-ForName $script:T.waitUnload 10) -and (Wait-ForName $script:T.forceUnload 10))
    Assert-Control $script:T.forceUnload2 "unload dialog forced choice"
    switch ($UnloadMode) {
        "Graceful" {
            Click-Name $script:T.waitUnload 5
            Start-Sleep -Seconds 3
            Check "graceful unload completed" ((Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20).models.Count -eq 0)
        }
        "Force" {
            Click-Name $script:T.forceUnload 5
            Start-Sleep -Seconds 3
            Check "forced unload completed" ((Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20).models.Count -eq 0)
        }
        default {
            Close-Dialog
            Check "unload cancelled" ((Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20).models.Count -ge 1)
        }
    }

    # FlashHub tab is reachable; the catalog itself is an upstream dependency.
    Click-Tab $script:T.models
    Click-Name $script:T.flashHub 5
    Start-Sleep -Milliseconds 500
    Assert-Control $script:T.search "FlashHub search"
    Click-Name $script:T.search 5
    Start-Sleep -Milliseconds 800
    Check "FlashHub search re-runs the catalog query" (Wait-ForName $script:T.search 10)

    # Logs page and safe clear action. A model log opened earlier stays selected,
    # so switch back to the service log first.
    Click-Tab $script:T.logs
    $back = Find-Name $script:T.returnServiceLog 3
    if ($null -ne $back) { Click-El $back; Start-Sleep -Milliseconds 500 }
    Check "logs page" (Wait-ForName $script:T.serviceLog 10)
    Assert-Control $script:T.clear "logs clear"
    Click-Name $script:T.clear 5
    Start-Sleep -Milliseconds 300
    Check "logs page still rendered after clear" (Wait-ForName $script:T.serviceLog 5)
    Check "logs clear shows the new-lines note" ($null -ne (Find-Contains $script:T.clearNote 5))
    if ($null -ne (Find-Name $script:T.latestLines 3)) {
        Click-Name $script:T.latestLines 5
        Start-Sleep -Milliseconds 500
        Check "logs latest 300 resets the note" ($null -eq (Find-Contains $script:T.clearNote 2))
    } else {
        Check "logs latest 300 control" $false
    }
    $serviceLogPath = Join-Path $exportDir "flashserver.log"
    if (Test-Path $serviceLogPath) { Remove-Item $serviceLogPath -Force }
    Click-Name $script:T.saveAs 5
    Check "logs save-as writes flashserver.log" (Wait-File -Path $serviceLogPath -TimeoutSec 20)

    # Settings: presence of service controls, theme switch, cache dialog, quit dialog.
    Click-Tab $script:T.settings
    Check "settings page" (Wait-ForName $script:T.stopService 10)
    Check "settings idle stop control" (Wait-ForName $script:T.idleSave 10)
    Start-Sleep -Milliseconds 800
    Click-Name $script:T.idleSave 5
    Check "settings idle stop saved" (Wait-ForName $script:T.idleSaved 10)
    $svcPanel = Find-Name $script:T.serviceTitle 5
    $wslPanel = Find-Name $script:T.wslTitle 5
    Assert-Above $svcPanel $wslPanel "service panel is above WSL panel"
    Assert-Control $script:T.cleanCache "settings cache cleanup"
    Assert-Control $script:T.dark "settings dark theme"
    Assert-Control $script:T.light "settings light theme"
    if ($null -ne (Find-Name $script:T.light 3)) { Click-Name $script:T.light 5; Start-Sleep -Milliseconds 300 }
    if ($null -ne (Find-Name $script:T.dark 3)) { Click-Name $script:T.dark 5; Start-Sleep -Milliseconds 300 }
    Check "settings survived theme switch" (Wait-ForName $script:T.stopService 5)
    Click-Name $script:T.cleanCache 5
    Check "settings cache dialog" (Wait-ForName $script:T.cacheDialog 10)
    Assert-Control $script:T.cleanup "cache dialog cleanup action"
    Assert-Control $script:T.x "cache dialog close control"
    Close-Dialog

    $stop = Find-Name $script:T.stopService 3
    if ($null -ne $stop) {
        Click-El $stop
        $stopDlg = Wait-ForName $script:T.confirm 10
        Check "settings stop-service confirmation" $stopDlg
        if ($stopDlg) {
            Assert-Control $script:T.x "confirm dialog close control"
            Click-Name $script:T.cancel 5
            Start-Sleep -Milliseconds 400
            Check "settings stop-service cancelled" ($null -ne (Find-Contains $script:T.running 5))
        }
    } else {
        Check "settings stop-service control (service stopped)" ($null -ne (Find-Name $script:T.startService 3))
    }

    $auto = Find-Name $script:T.enableAutostart 2
    if ($null -eq $auto) { $auto = Find-Name $script:T.disableAutostart 2 }
    Check "settings autostart control" ($null -ne $auto)

    Click-Name $script:T.applyWsl 5
    Check "settings WSL restart confirmation" (Wait-ForName $script:T.confirm 10)
    if ($null -ne (Find-Name $script:T.confirm 2)) {
        Click-Name $script:T.cancel 5
        Start-Sleep -Milliseconds 400
        Check "settings WSL restart cancelled" ($null -ne (Find-Name $script:T.applyWsl 5))
    }

    Click-Name $script:T.deviceInfo 5
    Check "device info dialog opens" (Wait-ForName $script:T.copyAll 10)
    Assert-Control $script:T.refresh "device info dialog refresh"
    Assert-Control $script:T.copy "device info dialog copy control"
    if ($null -ne (Find-Name $script:T.copyAll 3)) {
        Assert-Control $script:T.close "device info dialog close control"
        Click-Name $script:T.close 5
        Start-Sleep -Milliseconds 300
        Check "device info dialog closes" (Wait-NameGone $script:T.copyAll 5)
    } else {
        Check "device info dialog closes" $false
    }

    Click-Name $script:T.apiDoc 5
    Start-Sleep -Milliseconds 500
    Check "settings API docs opens the link" ((Test-Path $linkLog) -and ((Get-Content $linkLog -Raw) -match "/docs"))

    Click-Name $script:T.console 5
    Start-Sleep -Milliseconds 500
    $consoleLink = if (Test-Path $linkLog) { (Get-Content $linkLog | Select-Object -Last 1) } else { "" }
    Check "settings local console opens the link" ($consoleLink.TrimEnd("/") -eq $ApiUrl.TrimEnd("/")) $consoleLink

    Click-Name $script:T.quit 5
    Check "quit confirmation dialog" (Wait-ForName $script:T.confirm 10)
    if ($null -ne (Find-Name $script:T.confirm 2)) {
        Click-Name $script:T.cancel 5
        Start-Sleep -Milliseconds 400
        Check "quit confirmation cancelled" ($null -ne (Find-Name $script:T.stopService 5))
    } else {
        Check "quit confirmation has a cancel path" $false
    }

    Click-Tab $script:T.overview
    Check "returned to overview" (Wait-ForName $script:T.compute 10)
    }
}
catch {
    $script:fail++
    Write-Host ("FAIL  unhandled: {0}" -f $_.Exception.Message) -ForegroundColor Red
}
finally {
    if ($null -ne $script:proc -and -not $script:proc.HasExited) {
        if ($KeepOpen) {
            Write-Host ("KEEP  pid={0} localappdata={1}" -f $script:proc.Id, $tempLocal)
        } else {
            Stop-Process -Id $script:proc.Id -Force -ErrorAction SilentlyContinue
        }
    }
    if (-not $KeepOpen) {
        $env:LOCALAPPDATA = $oldLocal
        if ($null -eq $oldFlavorProbe) { Remove-Item Env:FLASHCLI_WINDOWS_FLAVOR_PROBE -ErrorAction SilentlyContinue } else { $env:FLASHCLI_WINDOWS_FLAVOR_PROBE = $oldFlavorProbe }
        $env:FLASHCLI_DESKTOP_TEST_LINKS = $oldLinks
        $env:FLASHCLI_DESKTOP_TEST_EXPORT_DIR = $oldExport
        Remove-Item -Recurse -Force $tempLocal -ErrorAction SilentlyContinue
    }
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
