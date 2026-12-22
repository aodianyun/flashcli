param(
    [string]$DistDir = "dist\go",
    [string]$OutDir = "dist\windows",
    [ValidateSet("both", "native", "wsl")]
    [string]$Flavor = "both",
    [switch]$ServerOnly
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$Dist = if ([IO.Path]::IsPathRooted($DistDir)) { $DistDir } else { Join-Path $Root $DistDir }
$Out = if ([IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $Root $OutDir }
$NativeIss = Join-Path $Root "installer\windows\flashcli-native.iss"
$WslIss = Join-Path $Root "installer\windows\flashcli-desktop.iss"

$VersionLine = Select-String -Path (Join-Path $Root "pyproject.toml") -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1
if (-not $VersionLine) { throw "cannot read version from pyproject.toml" }
$Version = $VersionLine.Matches[0].Groups[1].Value
$CargoLine = Select-String -Path (Join-Path $Root "desktop\Cargo.toml") -Pattern '^version\s*=\s*"([^"]+)"' | Select-Object -First 1
if (-not $CargoLine) { throw "cannot read version from desktop/Cargo.toml" }
$CargoVersion = $CargoLine.Matches[0].Groups[1].Value
$PyShortVersion = (($Version -split '\.')[0..2] -join '.')
if ($CargoVersion -ne $PyShortVersion) {
    throw "desktop/Cargo.toml version $CargoVersion != pyproject version prefix $PyShortVersion; bump both before packaging"
}

$Iscc = (& (Join-Path $PSScriptRoot 'check_inno_setup.ps1') | ConvertFrom-Json).path
$ChecksumsPath = Join-Path $Dist "sha256sums.txt"
if (-not (Test-Path -LiteralPath $ChecksumsPath)) {
    throw "missing $ChecksumsPath; build the Go assets first"
}
$ChecksumEntries = @{}
foreach ($line in Get-Content -LiteralPath $ChecksumsPath) {
    if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$') {
        $ChecksumEntries[$Matches[2]] = $Matches[1].ToLowerInvariant()
    }
}

function Get-CheckedDistFile([string]$Name) {
    $src = Join-Path $Dist $Name
    if (-not (Test-Path -LiteralPath $src)) { throw "missing Go asset $src; run scripts/build_go.sh first" }
    if (-not $ChecksumEntries.ContainsKey($Name)) { throw "$Name is missing from $ChecksumsPath" }
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $src).Hash.ToLowerInvariant()
    if ($actual -ne $ChecksumEntries[$Name]) {
        throw "$Name SHA-256 mismatch: got $actual, expected $($ChecksumEntries[$Name]) from $ChecksumsPath"
    }
    return $src
}

function Copy-DesktopPayload([string]$Payload) {
    if ($ServerOnly) { return }
    $ClientExe = Join-Path $Root "desktop\target\release\flashcli-desktop.exe"
    if (-not (Test-Path -LiteralPath $ClientExe)) {
        throw "missing $ClientExe; run 'cargo build --release' in desktop/ first"
    }
    Copy-Item -LiteralPath $ClientExe -Destination (Join-Path $Payload "flashcli-desktop.exe")
}

function Add-BundleWheel([string]$Payload) {
    . (Join-Path $PSScriptRoot "bundle_wheel.ps1")
    Build-BundleWheel -SourceDir (Join-Path $Root "flashcli-bundle") -DestDir $Payload | Out-Null
}

function Build-Flavor([string]$Kind) {
    if ($Kind -eq "native") {
        if (-not (Test-Path -LiteralPath $NativeIss)) { throw "missing $NativeIss" }
    } else {
        if (-not (Test-Path -LiteralPath $WslIss)) { throw "missing $WslIss" }
    }
    $Payload = Join-Path $env:TEMP ("flashcli-" + $Kind + "-installer-payload-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $Payload | Out-Null
    try {
        $SetupSrc = Get-CheckedDistFile "flashserver-setup-windows-amd64.exe"
        Copy-Item -LiteralPath $SetupSrc -Destination (Join-Path $Payload "flashserver-setup-windows-amd64.exe")
        $AgentSrc = Get-CheckedDistFile "flashserver-agent-windows-amd64.exe"
        Copy-Item -LiteralPath $AgentSrc -Destination (Join-Path $Payload "flashserver-agent-windows-amd64.exe")
        Copy-DesktopPayload $Payload
        Add-BundleWheel $Payload

        if ($Kind -eq "native") {
            $payloadChecksums = @()
            foreach ($name in @(
                "flashcli-windows-amd64.exe",
                "flashserver-windows-amd64.exe",
                "flashserver-agent-windows-amd64.exe",
                "flashserver-setup-windows-amd64.exe"
            )) {
                $src = Get-CheckedDistFile $name
                Copy-Item -LiteralPath $src -Destination (Join-Path $Payload $name)
                $payloadChecksums += "$($ChecksumEntries[$name])  $name"
            }
            $wheel = Get-ChildItem -LiteralPath $Payload -Filter "flashcli_bundle-*.whl" | Select-Object -First 1
            if ($wheel) {
                $wh = (Get-FileHash -Algorithm SHA256 -LiteralPath $wheel.FullName).Hash.ToLowerInvariant()
                $payloadChecksums += "$wh  $($wheel.Name)"
            }
            [IO.File]::WriteAllLines((Join-Path $Payload "sha256sums.txt"), $payloadChecksums, [Text.Encoding]::ASCII)
            $Iss = $NativeIss
        } else {
            $payloadChecksums = @()
            foreach ($name in @("flashcli-linux-amd64", "flashserver-linux-amd64")) {
                $src = Get-CheckedDistFile $name
                Copy-Item -LiteralPath $src -Destination (Join-Path $Payload $name)
                $payloadChecksums += "$($ChecksumEntries[$name])  $name"
            }
            [IO.File]::WriteAllLines((Join-Path $Payload "sha256sums.txt"), $payloadChecksums, [Text.Encoding]::ASCII)
            $Iss = $WslIss
        }

        New-Item -ItemType Directory -Force -Path $Out | Out-Null
        $defines = @("/DAppVersion=$Version", "/DPayloadDir=$Payload", "/DOutputDir=$Out")
        if ($ServerOnly) { $defines += "/DServerOnly" }
        & $Iscc @defines $Iss
        if ($LASTEXITCODE -ne 0) { throw "ISCC ($Kind) failed with exit code $LASTEXITCODE" }
    } finally {
        Remove-Item -Recurse -Force $Payload -ErrorAction SilentlyContinue
    }
}

$flavors = if ($Flavor -eq "both") { @("native", "wsl") } else { @($Flavor) }
foreach ($kind in $flavors) {
    Build-Flavor $kind
}
$patterns = @()
if ($Flavor -in @("both", "native")) {
    $patterns += if ($ServerOnly) { "flashcli-server-setup-windows-amd64.exe" } else { "flashcli-desktop-setup-windows-amd64.exe" }
}
if ($Flavor -in @("both", "wsl")) {
    $patterns += if ($ServerOnly) { "flashcli-server-setup-windows-wsl-amd64.exe" } else { "flashcli-desktop-setup-windows-wsl-amd64.exe" }
}
foreach ($pattern in $patterns) {
    $found = Get-ChildItem -Path $Out -Filter $pattern -File -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $found) { throw "installer output not found in $Out`: $pattern" }
    $found | Select-Object Name, Length
}
