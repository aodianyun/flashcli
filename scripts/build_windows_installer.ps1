param(
    [string]$DistDir = "dist\go",
    [string]$OutDir = "dist\windows",
    [ValidateSet("amd64", "arm64")][string]$Arch = "amd64",
    [string]$ClientExe = "",
    [string]$WheelDir = "",
    [switch]$ServerOnly
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$Dist = Join-Path $Root $DistDir
$Out = Join-Path $Root $OutDir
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

$SetupExe = Join-Path $Dist "flashserver-setup-windows-$Arch.exe"
if (-not (Test-Path $SetupExe)) {
    throw "missing $SetupExe; run scripts/build_go.sh first"
}
$AgentExe = Join-Path $Dist "flashserver-agent-windows-$Arch.exe"
if (-not (Test-Path $AgentExe)) {
    throw "missing $AgentExe; run scripts/build_go.sh first"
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
    Copy-Item $SetupExe (Join-Path $Payload "flashserver-setup-windows-$Arch.exe")
    if (-not $ServerOnly) {
        if (-not $ClientExe) {
            $ClientExe = Join-Path $Root "desktop\target\release\flashcli-desktop.exe"
        }
        if (-not (Test-Path $ClientExe)) {
            throw "missing $ClientExe; run 'cargo build --release' in desktop/ first"
        }
        Copy-Item $ClientExe (Join-Path $Payload "flashcli-desktop.exe")
    }
    # The WSL2 distro runs Linux for the host architecture, so the payload pairs
    # the Windows setup/agent with the matching Linux binaries. Setup picks
    # flashcli-linux-<arch>/flashserver-linux-<arch> from this directory, so no
    # network checksum file is needed.
    foreach ($name in @(
        "flashcli-linux-$Arch",
        "flashserver-linux-$Arch"
    )) {
        $src = Join-Path $Dist $name
        if (-not (Test-Path $src)) { throw "missing $src; run scripts/build_go.sh first" }
        Copy-Item $src (Join-Path $Payload $name)
    }
    Copy-Item $AgentExe (Join-Path $Payload "flashserver-agent-windows-$Arch.exe")

    # Bundle the protocol package as a prebuilt wheel so bundle venvs do not
    # need GitHub and never build inside the root-owned WSL share. -WheelDir
    # reuses a wheel built elsewhere (a cross-build host without uv/python).
    if ($WheelDir) {
        $wheel = Get-ChildItem -Path $WheelDir -Filter "flashcli_bundle-*.whl" -File |
            Sort-Object LastWriteTime -Descending | Select-Object -First 1
        if (-not $wheel) { throw "no flashcli_bundle-*.whl found in $WheelDir" }
        Copy-Item $wheel.FullName (Join-Path $Payload $wheel.Name)
    }
    else {
        . (Join-Path $PSScriptRoot "bundle_wheel.ps1")
        Build-BundleWheel -SourceDir (Join-Path $Root "flashcli-bundle") -DestDir $Payload | Out-Null
    }

    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    $defines = @("/DAppVersion=$Version", "/DPayloadDir=$Payload", "/DOutputDir=$Out", "/DInstallerArch=$Arch")
    if ($ServerOnly) { $defines += "/DServerOnly" }
    & $Iscc.Source @defines $Iss
    if ($LASTEXITCODE -ne 0) { throw "ISCC failed with exit code $LASTEXITCODE" }
    $pattern = if ($ServerOnly) { "flashcli-server-setup-windows-$Arch.exe" } else { "flashcli-desktop-setup-windows-$Arch.exe" }
    Get-ChildItem -Path $Out -Filter $pattern | Select-Object Name, Length
} finally {
    Remove-Item -Recurse -Force $Payload -ErrorAction SilentlyContinue
}
