param([string]$CompilerPath)

$ErrorActionPreference = 'Stop'
$minimum = [version]'6.6.0'

if (-not $CompilerPath) {
    $command = Get-Command ISCC.exe -CommandType Application -ErrorAction SilentlyContinue
    if ($command) { $CompilerPath = $command.Source }
}
if (-not $CompilerPath) {
    foreach ($key in @(
        'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Inno Setup 6_is1',
        'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Inno Setup 6_is1',
        'HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Inno Setup 6_is1'
    )) {
        $install = Get-ItemProperty -Path $key -ErrorAction SilentlyContinue
        if ($install -and $install.InstallLocation) {
            $candidate = Join-Path $install.InstallLocation 'ISCC.exe'
            if (Test-Path -LiteralPath $candidate -PathType Leaf) {
                $CompilerPath = $candidate
                break
            }
        }
    }
}
if (-not $CompilerPath) {
    foreach ($root in @(${env:ProgramFiles(x86)}, $env:ProgramFiles)) {
        if (-not $root) { continue }
        $candidate = Join-Path $root 'Inno Setup 6\ISCC.exe'
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            $CompilerPath = $candidate
            break
        }
    }
}
if (-not $CompilerPath) {
    throw 'Inno Setup 6.6 or newer (ISCC.exe) is required; compiler not found'
}
$item = Get-Item -LiteralPath $CompilerPath -ErrorAction Stop
if ($item.PSIsContainer -or $item.Name -ine 'ISCC.exe') {
    throw "Inno Setup 6.6 or newer is required; invalid compiler path: $CompilerPath"
}
$info = $item.VersionInfo
if ($info.ProductName -notmatch '^Inno Setup(?:\s|$)' -or
    $info.FileDescription -notmatch '^Inno Setup Command-Line Compiler$') {
    throw "Inno Setup 6.6 or newer is required; cannot verify ISCC.exe identity at $($item.FullName)"
}
$probe = Join-Path $env:TEMP ('inno-version-probe-' + [guid]::NewGuid().ToString('N') + '.iss')
try {
    [IO.File]::WriteAllText($probe, '#error version probe', [Text.Encoding]::UTF8)
    $previousPreference = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $output = (& $item.FullName $probe 2>&1 | Out-String)
        $exit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previousPreference
    }
} finally {
    Remove-Item -LiteralPath $probe -ErrorAction SilentlyContinue
}
if ($exit -eq 0 -or $output -notmatch 'version probe' -or
    $output -notmatch 'Compiler engine version:\s*Inno Setup\s+(\d+\.\d+(?:\.\d+){0,2})') {
    throw "Inno Setup 6.6 or newer is required; cannot verify compiler engine version from $($item.FullName)"
}
try { $version = [version]$Matches[1] }
catch { throw "Inno Setup 6.6 or newer is required; invalid compiler engine version: $($Matches[1])" }
if ($version -lt $minimum) {
    throw "Inno Setup 6.6 or newer is required; $($item.FullName) is version $version"
}
@{ path = $item.FullName; version = $version.ToString() } | ConvertTo-Json -Compress
