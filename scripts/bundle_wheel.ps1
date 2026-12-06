# Shared helper: build the flashcli-bundle wheel for the Windows payloads.
#
# A wheel is shipped instead of a source tarball because pip/uv build a local
# source directory in place; /usr/local/share/flashcli inside WSL is root-owned,
# so the flashserver user failed with
#   error: could not create 'src/flashcli_bundle.egg-info': Permission denied
# A prebuilt wheel needs no build step and stays read-only.

function Build-BundleWheel {
    param(
        [Parameter(Mandatory = $true)][string]$SourceDir,
        [Parameter(Mandatory = $true)][string]$DestDir
    )
    if (-not (Test-Path (Join-Path $SourceDir "pyproject.toml"))) {
        throw "missing $SourceDir/pyproject.toml"
    }
    New-Item -ItemType Directory -Force -Path $DestDir | Out-Null
    $stage = Join-Path ([System.IO.Path]::GetTempPath()) ("flashcli-wheel-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    try {
        # Native tools write progress/notices to stderr; with the caller's
        # $ErrorActionPreference = "Stop" PowerShell would turn that into a
        # NativeCommandError even on success. Check $LASTEXITCODE instead.
        $previous = $ErrorActionPreference
        try {
            $ErrorActionPreference = "Continue"
            $Uv = Get-Command uv -ErrorAction SilentlyContinue
            if ($Uv) {
                & $Uv.Source build --wheel --out-dir $stage $SourceDir | Out-Null
                $code = $LASTEXITCODE
            } else {
                $Python = Get-Command python -ErrorAction SilentlyContinue
                if (-not $Python) { throw "uv or python is required to build the flashcli-bundle wheel" }
                & $Python.Source -m pip wheel --no-deps --wheel-dir $stage $SourceDir | Out-Null
                $code = $LASTEXITCODE
            }
        } finally {
            $ErrorActionPreference = $previous
        }
        if ($code -ne 0) { throw "bundle wheel build failed with exit code $code" }
        $wheel = Get-ChildItem -Path $stage -Filter "flashcli_bundle-*.whl" | Sort-Object Name | Select-Object -Last 1
        if (-not $wheel) { throw "no flashcli_bundle wheel was produced" }
        Copy-Item $wheel.FullName (Join-Path $DestDir $wheel.Name) -Force
        return (Join-Path $DestDir $wheel.Name)
    } finally {
        Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
    }
}
