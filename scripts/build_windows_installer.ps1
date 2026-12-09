param(
    [string]$DistDir = "dist\go",
    [string]$OutDir = "dist\windows",
    [switch]$ServerOnly
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$Dist = Join-Path $Root $DistDir
$Out = if ([IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $Root $OutDir }
$Iss = Join-Path $Root "installer\windows\flashcli-desktop.iss"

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

$SetupExe = Join-Path $Dist "flashserver-setup-windows-amd64.exe"
if (-not (Test-Path $SetupExe)) {
    throw "missing $SetupExe; run scripts/build_go.sh first"
}

$Iscc = Get-Command iscc.exe -ErrorAction SilentlyContinue
if (-not $Iscc) {
    $Candidates = @(
        "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
        "$env:ProgramFiles\Inno Setup 6\ISCC.exe"
    )
    foreach ($c in $Candidates) {
        if (Test-Path $c) { $Iscc = Get-Command $c; break }
    }
}
if (-not $Iscc) {
    throw "Inno Setup 6 (ISCC.exe) not found; install from https://jrsoftware.org/isinfo.php"
}

$Payload = Join-Path $env:TEMP ("flashcli-desktop-installer-payload-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $Payload | Out-Null
try {
    Copy-Item $SetupExe (Join-Path $Payload "flashserver-setup-windows-amd64.exe")
    if (-not $ServerOnly) {
        $ClientExe = Join-Path $Root "desktop\target\release\flashcli-desktop.exe"
        if (-not (Test-Path $ClientExe)) {
            throw "missing $ClientExe; run 'cargo build --release' in desktop/ first"
        }
        Copy-Item $ClientExe (Join-Path $Payload "flashcli-desktop.exe")
    }
    # Only amd64 Linux binaries are shipped. Verify them against the build
    # manifest and include their checksums for payload inspection.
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
    $PayloadChecksums = @()
    foreach ($name in @(
        "flashcli-linux-amd64",
        "flashserver-linux-amd64"
    )) {
        $src = Join-Path $Dist $name
        if (-not (Test-Path -LiteralPath $src)) { throw "missing Linux payload $src" }
        if (-not $ChecksumEntries.ContainsKey($name)) { throw "$name is missing from $ChecksumsPath" }
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $src).Hash.ToLowerInvariant()
        if ($actual -ne $ChecksumEntries[$name]) {
            throw "$name SHA-256 mismatch: got $actual, expected $($ChecksumEntries[$name]) from $ChecksumsPath"
        }
        Copy-Item -LiteralPath $src -Destination (Join-Path $Payload $name)
        $PayloadChecksums += "$actual  $name"
    }
    [IO.File]::WriteAllLines((Join-Path $Payload "sha256sums.txt"), $PayloadChecksums, [Text.Encoding]::ASCII)
    $AgentExe = Join-Path $Dist "flashserver-agent-windows-amd64.exe"
    if (-not (Test-Path $AgentExe)) {
        throw "missing $AgentExe; run scripts/build_go.sh first"
    }
    Copy-Item $AgentExe (Join-Path $Payload "flashserver-agent-windows-amd64.exe")

    # Bundle the protocol package as a prebuilt wheel so bundle venvs do not
    # need GitHub and never build inside the root-owned WSL share.
    . (Join-Path $PSScriptRoot "bundle_wheel.ps1")
    Build-BundleWheel -SourceDir (Join-Path $Root "flashcli-bundle") -DestDir $Payload | Out-Null

    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    $defines = @("/DAppVersion=$Version", "/DPayloadDir=$Payload", "/DOutputDir=$Out")
    if ($ServerOnly) { $defines += "/DServerOnly" }
    & $Iscc.Source @defines $Iss
    if ($LASTEXITCODE -ne 0) { throw "ISCC failed with exit code $LASTEXITCODE" }
    $pattern = if ($ServerOnly) { "flashcli-server-setup-windows-amd64.exe" } else { "flashcli-desktop-setup-windows-amd64.exe" }
    Get-ChildItem -Path $Out -Filter $pattern | Select-Object Name, Length
} finally {
    Remove-Item -Recurse -Force $Payload -ErrorAction SilentlyContinue
}
