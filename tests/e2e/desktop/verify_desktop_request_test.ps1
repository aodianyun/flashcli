# Real Windows UI acceptance for the model "请求测试" interaction.
#
# Opens 模型 -> 使用 -> 请求测试 against a real flashserver and verifies that the
# full request-log dialog opens (request URL/body, response/error, elapsed) and
# can be copied/closed. Both outcomes are valid: a model-level error or a
# placement failure is still a complete response log.
#
#   powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_request_test.ps1 `
#     -ApiUrl http://127.0.0.1:8790 `
#     -ModelRef xym/LightOnOCR-2-1B:1.0.0

param(
    [string]$ApiUrl = "http://127.0.0.1:8790",
    [string]$ModelRef = "",
    [string]$Exe = (Join-Path $PSScriptRoot "..\..\..\desktop\target\release\flashcli-desktop.exe"),
    [int]$StartupTimeoutSec = 20,
    [int]$ActionTimeoutSec = 240
)

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public class RequestTestWin32 {
    [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr a, int x, int y, int cx, int cy, uint f);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int c);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
    public delegate bool EP(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] public static extern bool EnumWindows(EP cb, IntPtr l);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint p);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
    public static IntPtr Find(uint pid, string title) {
        IntPtr found = IntPtr.Zero;
        EnumWindows(delegate(IntPtr h, IntPtr l) {
            uint p;
            GetWindowThreadProcessId(h, out p);
            if (p == pid && IsWindowVisible(h)) {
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
    if ($script:hwnd -eq [IntPtr]::Zero) { return @() }
    $script:root = [System.Windows.Automation.AutomationElement]::FromHandle($script:hwnd)
    return $script:root.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
}

function Find-Name {
    param([string]$Name, [int]$TimeoutSec = 0)
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    do {
        $all = Get-All
        for ($i = 0; $i -lt $all.Count; $i++) {
            if ($all.Item($i).Current.Name -eq $Name) { return $all.Item($i) }
        }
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
    throw "element '$($Element.Current.Name)' has no invokable pattern"
}

function Click-Name {
    param([string]$Name, [int]$TimeoutSec = 10)
    $el = Find-Name -Name $Name -TimeoutSec $TimeoutSec
    if ($null -eq $el) { throw "control not found: $Name" }
    Click-El $el
}

function Buttons-Named {
    param([string]$Name)
    $out = @()
    $all = Get-All
    for ($i = 0; $i -lt $all.Count; $i++) {
        $e = $all.Item($i)
        if ($e.Current.Name -eq $Name -and $e.Current.ControlType.ProgrammaticName -eq "ControlType.Button") { $out += $e }
    }
    return $out
}

$T = @{
    models = U "6A21 578B"
    local = U "672C 5730 6A21 578B"
    use = U "4F7F 7528"
    useDialog = U "4F7F 7528 6A21 578B"
    request = U "8BF7 6C42 6D4B 8BD5"
    probeTitle = U "8BF7 6C42 65E5 5FD7"
    success = U "6210 529F"
    failure = U "5931 8D25"
    copy = U "590D 5236"
    close = U "5173 95ED"
    dismiss = U "5173 95ED 63D0 793A"
    responseLabel = U "54CD 5E94 003A"
    elapsedLabel = U "8017 65F6 003A"
    responseFail = U "54CD 5E94 003A 0020 5931 8D25"
    x = [string][char]0x00D7
    vramHint = U "663E 5B58 4E0D 8DB3"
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

# Preconditions.
try { $health = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/health") -TimeoutSec 10 } catch { throw "flashserver is not reachable at $ApiUrl" }
if ($health.status -ne "ok") { throw "flashserver is not healthy" }
$models = Invoke-RestMethod -Uri ($ApiUrl.TrimEnd("/") + "/api/v1/models") -TimeoutSec 20
$chat = @($models.models | Where-Object { @($_.capabilities) -contains "openai.chat" } | Select-Object -First 1)
if (-not $ModelRef) { $ModelRef = if ($chat.Count -gt 0) { [string]$chat[0].model } else { "" } }
if (-not $ModelRef) { throw "no cached chat model on flashserver; preload one first" }
if (@($models.models | Where-Object { $_.model -eq $ModelRef -and (@($_.capabilities) -contains "openai.chat") }).Count -eq 0) { throw "model not cached or not chat-capable: $ModelRef" }
if (-not (Test-Path $Exe)) { throw "missing desktop binary: $Exe" }

$tempBase = if ($env:FLASHCLI_DESKTOP_TEST_ROOT) { $env:FLASHCLI_DESKTOP_TEST_ROOT } else { [System.IO.Path]::GetTempPath() }
$tempLocal = Join-Path $tempBase ("flashcli-request-test-" + [guid]::NewGuid().ToString("N"))
$stateDir = Join-Path $tempLocal "flashcli-desktop"
New-Item -ItemType Directory -Force -Path $stateDir | Out-Null
Set-Content -Path (Join-Path $stateDir "api-url.txt") -Value $ApiUrl.TrimEnd("/") -Encoding ASCII
$oldLocal = $env:LOCALAPPDATA
$oldFlavorProbe = $env:FLASHCLI_WINDOWS_FLAVOR_PROBE
$env:LOCALAPPDATA = $tempLocal
$env:FLASHCLI_WINDOWS_FLAVOR_PROBE = "0"

try {
    $script:proc = Start-Process -FilePath $Exe -PassThru
    $deadline = (Get-Date).AddSeconds($StartupTimeoutSec)
    do {
        Start-Sleep -Milliseconds 250
        $script:hwnd = [RequestTestWin32]::Find([uint32]$script:proc.Id, "flashcli-desktop")
    } while ($script:hwnd -eq [IntPtr]::Zero -and (Get-Date) -lt $deadline)
    if ($script:hwnd -eq [IntPtr]::Zero) { throw "desktop window did not appear" }
    Start-Sleep -Seconds 2
    [RequestTestWin32]::ShowWindow($script:hwnd, 9) | Out-Null
    [RequestTestWin32]::SetWindowPos($script:hwnd, [IntPtr](-1), 20, 20, 2500, 1350, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 300
    [RequestTestWin32]::SetWindowPos($script:hwnd, [IntPtr]::Zero, 20, 20, 2500, 1350, 0x0040) | Out-Null
    [RequestTestWin32]::SetForegroundWindow($script:hwnd) | Out-Null
    Start-Sleep -Milliseconds 500

    Click-Name $T.models 10
    Check "models page" ($null -ne (Find-Name $T.local 15))

    $useButtons = @(Buttons-Named $T.use)
    if ($useButtons.Count -eq 0) { throw "no 使用 button on the model row" }
    Click-El $useButtons[0]
    Check "use dialog opens" ($null -ne (Find-Name $T.useDialog 10))

    $probe = Find-Name $T.request 10
    if ($null -eq $probe) { throw "no 请求测试 button in the use dialog" }
    Click-El $probe

    # The live window opens before the response arrives.
    Check "request log dialog opens" ($null -ne (Find-Name $T.probeTitle 5))
    Check "use dialog closes after 请求测试" (Wait-NameGone $T.useDialog 10)

    Set-Clipboard -Value "flashcli-sentinel"
    $copy = @(Buttons-Named $T.copy) | Select-Object -First 1
    if ($null -ne $copy) {
        Click-El $copy
        Start-Sleep -Milliseconds 300
    } else {
        Check "request log copy control" $false
    }
    $initial = Get-Clipboard
    Check "request log shows the request before the response" (
        ($initial -match "POST ") -and ($initial -match '"model"')
    ) $initial

    $okBadge = $null
    $failBadge = $null
    $deadline = (Get-Date).AddSeconds($ActionTimeoutSec)
    do {
        $okBadge = Find-Name $T.success 0
        $failBadge = Find-Name $T.failure 0
        if ($null -ne $okBadge -or $null -ne $failBadge) { break }
        Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    Check "request result badge" (($null -ne $okBadge) -or ($null -ne $failBadge))
    Check "request log stays open after completion" ($null -ne (Find-Name $T.probeTitle 0))

    $copy = @(Buttons-Named $T.copy) | Select-Object -First 1
    if ($null -ne $copy) {
        Click-El $copy
        Start-Sleep -Milliseconds 300
    }
    $clip = Get-Clipboard
    Check "request log copy writes the full transcript" ($clip -match "POST ") $clip
    # The UI label may be clipped in the accessibility tree; the copied log is
    # the authoritative full transcript.
    Check "request log has the full transcript" (
        ($clip -match "POST ") -and ($clip -match "/v1/chat/completions") -and
        ($clip -match $T.responseLabel) -and ($clip -match $T.elapsedLabel)
    ) $clip

    if ($null -ne $failBadge) {
        if ($clip -match "no_placement|resource_exhausted") {
            Check "placement failure has an actionable hint" ($clip -match $T.vramHint) $clip
        } else {
            Check "model-level failure is reported" ($clip -match $T.responseFail) $clip
        }
    }

    Click-Name $T.close 5
    Check "request log closes" (Wait-NameGone $T.probeTitle 10)

    if ($null -ne $failBadge) {
        # The status bar carries a short failure summary with a dismiss action.
        $dismiss = Find-Name $T.dismiss 5
        if ($null -ne $dismiss) {
            Click-El $dismiss
            Start-Sleep -Milliseconds 400
            Check "failure notice can be dismissed" ($null -eq (Find-Name $T.dismiss 2))
        } else {
            Check "failure notice can be dismissed" $false
        }
    }

    # Reopen and close with the title-bar × so both paths are real clicks.
    $useButtons = @(Buttons-Named $T.use)
    if ($useButtons.Count -gt 0) {
        Click-El $useButtons[0]
        $probe = Find-Name $T.request 10
        if ($null -ne $probe) {
            Click-El $probe
            Check "request log reopens" ($null -ne (Find-Name $T.probeTitle $ActionTimeoutSec))
            Click-Name $T.x 5
            Check "request log closes with the title-bar button" (Wait-NameGone $T.probeTitle 10)
        } else {
            Check "request test can be rerun" $false
        }
    } else {
        Check "use dialog can be reopened" $false
    }
}
finally {
    $env:LOCALAPPDATA = $oldLocal
    if ($null -eq $oldFlavorProbe) { Remove-Item Env:FLASHCLI_WINDOWS_FLAVOR_PROBE -ErrorAction SilentlyContinue } else { $env:FLASHCLI_WINDOWS_FLAVOR_PROBE = $oldFlavorProbe }
    if ($null -ne $script:proc) {
        try { $script:proc.Kill() } catch { }
    }
    Remove-Item -Recurse -Force $tempLocal -ErrorAction SilentlyContinue
}

Write-Host ""
Write-Host "SLOWEST CHECKS"
$script:timings | Sort-Object Seconds -Descending | Select-Object -First 5 | ForEach-Object {
    Write-Host ("  {0,-58} {1,8:n2}s" -f $_.Name, $_.Seconds)
}
Write-Host ""
Write-Host ("PASS={0} FAIL={1}" -f $script:pass, $script:fail)
if ($script:fail -gt 0) { exit 1 }
exit 0
