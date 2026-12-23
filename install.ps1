# flashcli standalone installer for Windows (PowerShell 5.1+).
#
# Installs one root directory: <root>\bin\flashcli.exe + bundle wheel + marker,
# with runtime data under -HomeDir (default: <root>). Existing native
# flashserver installs are never modified or detected as a source of truth.
#
# Usage:
#   irm https://cli.flashhub.top/flashcli/install | iex
#   .\install.ps1 [-Version V] [-InstallDir DIR] [-HomeDir DIR] [-Mirror] [-Force]
#
# Both -InstallDir and -HomeDir are optional. If only -InstallDir is supplied,
# data defaults to that same directory. Only the standalone bin directory is
# added to the current user's PATH.
param(
    [string]$Version = "",
    [string]$InstallDir = "",
    [string]$HomeDir = "",
    [switch]$Mirror,
    [switch]$Gitee,
    [switch]$Github,
    [switch]$NoModifyPath,
    [switch]$Force
)

$ErrorActionPreference = "Stop"
try { $ProgressPreference = "SilentlyContinue" } catch {}
try {
    if ([Net.ServicePointManager]::SecurityProtocol -eq 0) {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    }
} catch {}

function Fail([string]$Message) {
    Write-Error $Message
    exit 1
}

if ($env:PROCESSOR_ARCHITECTURE -notin @("AMD64")) {
    Fail "flashcli standalone is supported on Windows amd64 only (found $env:PROCESSOR_ARCHITECTURE)"
}
if ($env:LOCALAPPDATA) { $LocalAppData = $env:LOCALAPPDATA } else { $LocalAppData = Join-Path $env:USERPROFILE "AppData\Local" }
if (-not $InstallDir) { $InstallDir = Join-Path $LocalAppData "flashcli" }
if (-not $HomeDir) { $HomeDir = $InstallDir }
$InstallDir = [IO.Path]::GetFullPath([Environment]::ExpandEnvironmentVariables($InstallDir))
$HomeDir = [IO.Path]::GetFullPath([Environment]::ExpandEnvironmentVariables($HomeDir))
$BinDir = Join-Path $InstallDir "bin"

# Reject roots that belong to the native flashserver package. Read its recorded
# server home first; the legacy config log_dir is the fallback on old installs.
$serverHome = ""
$serverState = Join-Path $LocalAppData "flashcli-desktop"
$homeFile = Join-Path $serverState "server-home.txt"
if (Test-Path -LiteralPath $homeFile) {
    $serverHome = (Get-Content -LiteralPath $homeFile -Encoding UTF8 -ErrorAction SilentlyContinue | Select-Object -First 1)
}
if (-not $serverHome) {
    $cfgFile = Join-Path $serverState "config.json"
    if (Test-Path -LiteralPath $cfgFile) {
        try {
            $cfg = Get-Content -LiteralPath $cfgFile -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($cfg.log_dir) {
                $serverHome = Split-Path -Parent (Split-Path -Parent $cfg.log_dir)
            }
        } catch {}
    }
}
$serverPrefix = Join-Path $LocalAppData "Programs\flashcli-server"
function Test-UnderDir([string]$Path, [string]$Parent) {
    if (-not $Parent) { return $false }
    $p = [IO.Path]::GetFullPath($Path).TrimEnd("\") + "\"
    $q = [IO.Path]::GetFullPath($Parent).TrimEnd("\") + "\"
    return $p.StartsWith($q, [StringComparison]::OrdinalIgnoreCase)
}
function Test-BroadRoot([string]$Path) {
    $full = [IO.Path]::GetFullPath($Path).TrimEnd("\")
    $root = [IO.Path]::GetPathRoot($full).TrimEnd("\")
    if (-not $root -or $full -ieq $root) { return $true }
    $protected = @(
        $env:USERPROFILE,
        $env:LOCALAPPDATA,
        $env:APPDATA,
        $env:ProgramFiles,
        ${env:ProgramFiles(x86)},
        $env:ProgramData,
        $env:SystemRoot
    )
    foreach ($dir in $protected) {
        if (-not $dir) { continue }
        $resolved = [IO.Path]::GetFullPath($dir).TrimEnd("\")
        if ($full -ieq $resolved) { return $true }
        # Also reject ancestors such as C:\Users or C:\Program Files parents.
        if (Test-UnderDir $resolved $full) { return $true }
    }
    return $false
}
foreach ($candidate in @($InstallDir, $HomeDir)) {
    if (Test-BroadRoot $candidate) {
        Fail "refusing unsafe standalone path '$candidate'; choose a dedicated directory such as '$LocalAppData\flashcli'"
    }
}
if ($serverHome -and ((Test-UnderDir $InstallDir $serverHome) -or (Test-UnderDir $serverHome $InstallDir))) {
    Fail "install root '$InstallDir' overlaps the native flashserver data directory '$serverHome'"
}
if ($serverHome -and ((Test-UnderDir $HomeDir $serverHome) -or (Test-UnderDir $serverHome $HomeDir))) {
    Fail "home directory '$HomeDir' overlaps the native flashserver data directory '$serverHome'"
}
if ((Test-UnderDir $InstallDir $serverPrefix) -or (Test-UnderDir $serverPrefix $InstallDir) -or (Test-UnderDir $HomeDir $serverPrefix) -or (Test-UnderDir $serverPrefix $HomeDir)) {
    Fail "refusing to install into the native flashserver program directory '$serverPrefix'"
}
if ($HomeDir -ne $InstallDir -and (Test-UnderDir $InstallDir $HomeDir)) {
    Fail "the standalone data home '$HomeDir' must not contain the install root '$InstallDir'"
}

if (Test-Path -LiteralPath (Join-Path $BinDir "flashcli.exe")) {
    $existingMarker = Join-Path $BinDir ".flashcli-standalone.json"
    if (-not (Test-Path -LiteralPath $existingMarker) -and -not $Force) {
        Fail "unknown existing '$BinDir\flashcli.exe'; pass -Force to overwrite or choose another -InstallDir"
    }
}

New-Item -ItemType Directory -Force -Path $InstallDir, $BinDir, $HomeDir | Out-Null

$envMirrorText = ("" + $env:FLASHCLI_USE_MIRROR).Trim().ToLowerInvariant()
$envMirror = $envMirrorText -in @("1", "true", "yes", "on")
$useGitee = ($Mirror -or $Gitee -or $envMirror) -and -not $Github
if ($useGitee) {
    $ghBase = "https://gitee.com/aodiansoft/flashcli/releases/download"
    $altBase = "https://github.com/aodianyun/flashcli/releases/download"
    $api = "https://gitee.com/api/v5/repos/aodiansoft/flashcli/releases/latest"
    $altApi = "https://api.github.com/repos/aodianyun/flashcli/releases/latest"
    $repo = "https://gitee.com/aodiansoft/flashcli.git"
} else {
    $ghBase = "https://github.com/aodianyun/flashcli/releases/download"
    $altBase = "https://gitee.com/aodiansoft/flashcli/releases/download"
    $api = "https://api.github.com/repos/aodianyun/flashcli/releases/latest"
    $altApi = "https://gitee.com/api/v5/repos/aodiansoft/flashcli/releases/latest"
    $repo = "https://github.com/aodianyun/flashcli.git"
}
if ($env:FLASHCLI_GO_RELEASE_BASE) {
    $ghBase = $env:FLASHCLI_GO_RELEASE_BASE
    $altBase = $env:FLASHCLI_GO_RELEASE_BASE
}
if ($env:FLASHCLI_GO_RELEASE_API) { $api = $env:FLASHCLI_GO_RELEASE_API }

if (-not $Version) {
    $release = $null
    try { $release = Invoke-RestMethod -Uri $api -UseBasicParsing } catch {
        try { $release = Invoke-RestMethod -Uri $altApi -UseBasicParsing } catch {}
    }
    if (-not $release -or -not $release.tag_name) { Fail "could not resolve the latest release; pass -Version or check network access" }
    $Version = ([string]$release.tag_name).TrimStart("v")
}
if (-not $Version) { Fail "empty release version" }
$asset = "flashcli-windows-amd64.exe"
$temp = Join-Path ([IO.Path]::GetTempPath()) ("flashcli-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $temp | Out-Null
try {
    function Download-Asset([string]$Name, [string]$Dest) {
        $u1 = "$ghBase/v$Version/$Name"
        $u2 = "$altBase/v$Version/$Name"
        try {
            Invoke-WebRequest -Uri $u1 -OutFile $Dest -UseBasicParsing
        } catch {
            Invoke-WebRequest -Uri $u2 -OutFile $Dest -UseBasicParsing
        }
    }
    Download-Asset "sha256sums.txt" (Join-Path $temp "sha256sums.txt")
    $sums = @{}
    foreach ($line in Get-Content -LiteralPath (Join-Path $temp "sha256sums.txt")) {
        if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$') {
            $sums[$Matches[2]] = $Matches[1].ToLowerInvariant()
        }
    }
    if (-not $sums.ContainsKey($asset)) { Fail "$asset is not listed in sha256sums.txt for v$Version" }
    Download-Asset $asset (Join-Path $temp $asset)
    $have = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $temp $asset)).Hash.ToLowerInvariant()
    if ($have -ne $sums[$asset]) { Fail "checksum mismatch for $asset (have $have, want $($sums[$asset]))" }

    $wheelName = $null
    $bestVer = $null
    foreach ($name in $sums.Keys) {
        if ($name -notmatch '^flashcli_bundle-(.+?)-') { continue }
        $verText = $Matches[1]
        $ver = $null
        try { $ver = [version]$verText } catch {}
        if (-not $wheelName -or ($ver -and (-not $bestVer -or $ver -gt $bestVer)) -or (-not $ver -and -not $bestVer -and $name -gt $wheelName)) {
            $wheelName = $name
            $bestVer = $ver
        }
    }
    $wheelData = $null
    if ($wheelName) {
        if (-not $sums.ContainsKey($wheelName)) { Fail "$wheelName is missing from sha256sums.txt" }
        Download-Asset $wheelName (Join-Path $temp $wheelName)
        $have = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $temp $wheelName)).Hash.ToLowerInvariant()
        if ($have -ne $sums[$wheelName]) { Fail "checksum mismatch for $wheelName (have $have, want $($sums[$wheelName]))" }
        $wheelData = Join-Path $temp $wheelName
    }

    $target = Join-Path $BinDir "flashcli.exe"
    $staged = Join-Path $BinDir (".flashcli.new." + [Guid]::NewGuid().ToString("N"))
    Copy-Item -LiteralPath (Join-Path $temp $asset) -Destination $staged -Force
    try {
        if (Test-Path -LiteralPath $target) {
            try {
                Copy-Item -LiteralPath $staged -Destination $target -Force
                Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
            } catch {
                # Running executable: move it aside, install the new one, and let
                # the new binary clean <target>.old on its next launch.
                $old = "$target.old"
                Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue
                [IO.File]::Move($target, $old)
                [IO.File]::Copy($staged, $target, $true)
                Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
                Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue
            }
        } else {
            [IO.File]::Move($staged, $target)
        }
        if ($wheelData) {
            $wheelTarget = Join-Path $BinDir $wheelName
            Copy-Item -LiteralPath $wheelData -Destination $wheelTarget -Force
        }
        Get-ChildItem -LiteralPath $BinDir -Filter "flashcli_bundle-*.whl" -File -ErrorAction SilentlyContinue | ForEach-Object {
            if (-not $wheelName -or $_.Name -ne $wheelName) {
                Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue
            }
        }
    } catch {
        Fail "failed to install binaries: $($_.Exception.Message)"
    }

    # install.env keeps the previous git fallback for legacy releases without a
    # wheel and lets standalone upgrades keep the bundle source pinned.
    $installEnv = @(
        "FLASHCLI_INSTALL_REPO=$repo",
        "FLASHCLI_INSTALL_REF=v$Version"
    ) -join "`n"
    [IO.File]::WriteAllText((Join-Path $HomeDir "install.env"), $installEnv + "`n", (New-Object System.Text.UTF8Encoding($false)))
    if ($useGitee) {
        $pip = if ($env:PIP_INDEX_URL) { $env:PIP_INDEX_URL } else { "https://mirrors.aliyun.com/pypi/simple/" }
        $hostName = if ($env:PIP_TRUSTED_HOST) { $env:PIP_TRUSTED_HOST } else { "mirrors.aliyun.com" }
        $hf = if ($env:HF_ENDPOINT) { $env:HF_ENDPOINT } else { "https://hf-mirror.com" }
        $gitProxy = if ($env:FLASHCLI_GIT_PROXY) { $env:FLASHCLI_GIT_PROXY } else { "https://gh-proxy.com/" }
        $mirrorEnv = @(
            "FLASHCLI_USE_MIRROR=1",
            "PIP_INDEX_URL=$pip",
            "PIP_TRUSTED_HOST=$hostName",
            "HF_ENDPOINT=$hf",
            "FLASHCLI_PREFER_HF_MIRROR=1",
            "FLASHCLI_GIT_PROXY=$gitProxy"
        ) -join "`n"
        [IO.File]::WriteAllText((Join-Path $HomeDir "mirror.env"), $mirrorEnv + "`n", (New-Object System.Text.UTF8Encoding($false)))
    } elseif ($Github) {
        Remove-Item -LiteralPath (Join-Path $HomeDir "mirror.env") -Force -ErrorAction SilentlyContinue
    }

    $marker = [ordered]@{
        schema       = 1
        owner        = "standalone"
        version      = $Version
        install_root = $InstallDir
        home_dir     = $HomeDir
    }
    $markerJson = $marker | ConvertTo-Json -Depth 3
    [IO.File]::WriteAllText((Join-Path $BinDir ".flashcli-standalone.json"), $markerJson + "`n", (New-Object System.Text.UTF8Encoding($false)))

    if (-not $NoModifyPath) {
        # Add only the standalone bin directory to the current user's PATH,
        # ahead of any pre-existing manual entry so `flashcli` resolves here.
        $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
        $parts = @()
        if ($userPath) {
            foreach ($part in ($userPath -split ";")) {
                if (-not $part.Trim()) { continue }
                $trim = $part.Trim().TrimEnd("\")
                if ($trim -ieq $BinDir.TrimEnd("\")) { continue }
                $parts += $part
            }
        }
        [Environment]::SetEnvironmentVariable("Path", ((@($BinDir) + $parts) -join ";"), "User")
    }
    Write-Host "[ok] flashcli -> $target ($Version)"
    Write-Host "[i] data home: $HomeDir"
    if ($wheelName) {
        Write-Host "[i] bundle wheel: $wheelName"
    } else {
        Write-Host "[i] release v$Version has no flashcli_bundle wheel; using git/install.env fallback"
    }
    Write-Host "[i] reopen your terminal to use 'flashcli' from PATH"
} finally {
    Remove-Item -LiteralPath $temp -Recurse -Force -ErrorAction SilentlyContinue
}
