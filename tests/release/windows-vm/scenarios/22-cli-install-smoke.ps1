# Clean-VM guest acceptance for the standalone flashcli Windows installer.
#
# The host stages real dist/go binary + built bundle wheel + installer script
# under C:\flashcli-test\cli-smoke. This script installs with the default
# %LOCALAPPDATA%\flashcli root (and real HKCU PATH modification), checks the
# installed binary through PATH, verifies uninstall keeps data, then reinstalls
# and verifies purge removes program + data.
$ErrorActionPreference = 'Stop'
$baseDir = 'C:\flashcli-test\cli-smoke'
$config = Get-Content -LiteralPath (Join-Path $baseDir 'config.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$version = [string]$config.version
$wheelName = [string]$config.wheel
$serverAsset = [string]$config.server
$port = [int]$config.port
$installScript = Join-Path $baseDir 'install.ps1'
$serverScript = Join-Path $baseDir 'http.ps1'
$releaseRoot = Join-Path $baseDir 'release'
$root = Join-Path $env:LOCALAPPDATA 'flashcli'
$binDir = Join-Path $root 'bin'
$binary = Join-Path $binDir 'flashcli.exe'
$wheel = Join-Path $binDir $wheelName
$markerPath = Join-Path $binDir '.flashcli-standalone.json'
$installEnvPath = Join-Path $root 'install.env'
$mirrorEnvPath = Join-Path $root 'mirror.env'
$serverExe = Join-Path $baseDir $serverAsset
$httpOut = Join-Path $baseDir 'http.out.log'
$httpErr = Join-Path $baseDir 'http.err.log'
$httpProc = $null

function Wait-ForPathGone([string]$Path, [int]$Seconds = 30) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if (-not (Test-Path -LiteralPath $Path)) { return $true }
        Start-Sleep -Milliseconds 300
    }
    return -not (Test-Path -LiteralPath $Path)
}

function Wait-ForHttp([int]$Port, [int]$Seconds = 20) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        $client = $null
        try {
            $client = New-Object System.Net.Sockets.TcpClient
            $client.Connect('127.0.0.1', $Port)
            return $true
        } catch {
            Start-Sleep -Milliseconds 250
        } finally {
            if ($client) { $client.Close() }
        }
    }
    return $false
}

function Run-Installer {
    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installScript -Version $version -Mirror
    if ($LASTEXITCODE -ne 0) {
        throw "install.ps1 exited $LASTEXITCODE"
    }
}

function Get-UserPath {
    return [Environment]::GetEnvironmentVariable('Path', 'User')
}

try {
    if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue }

    $httpProc = Start-Process -FilePath 'powershell.exe' -ArgumentList @(
        '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $serverScript,
        '-Port', $port, '-Root', $releaseRoot
    ) -WindowStyle Hidden -PassThru -RedirectStandardOutput $httpOut -RedirectStandardError $httpErr
    if (-not (Wait-ForHttp -Port $port)) {
        $serverLog = if (Test-Path -LiteralPath $httpErr) { Get-Content -LiteralPath $httpErr -Raw } else { '' }
        throw "CLI release HTTP fixture did not start: $serverLog"
    }
    $env:FLASHCLI_GO_RELEASE_BASE = "http://127.0.0.1:$port"
    $env:FLASHCLI_NO_MIRROR = ''
    $env:FLASHCLI_USE_MIRROR = '1'
    Run-Installer

    if (-not (Test-Path -LiteralPath $binary)) { throw "installed binary missing: $binary" }
    if (-not (Test-Path -LiteralPath $wheel)) { throw "installed wheel missing: $wheel" }
    $marker = Get-Content -LiteralPath $markerPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($marker.owner -ne 'standalone' -or $marker.version -ne $version) { throw "unexpected marker: $($marker | ConvertTo-Json -Compress)" }
    if ([IO.Path]::GetFullPath($marker.install_root) -ne [IO.Path]::GetFullPath($root)) { throw "unexpected install_root: $($marker.install_root)" }
    if ([IO.Path]::GetFullPath($marker.home_dir) -ne [IO.Path]::GetFullPath($root)) { throw "unexpected home_dir: $($marker.home_dir)" }
    $installEnv = Get-Content -LiteralPath $installEnvPath -Raw -Encoding UTF8
    if ($installEnv -notmatch 'FLASHCLI_INSTALL_REPO=https://gitee\.com/aodiansoft/flashcli\.git') { throw 'install.env did not record the mirror repo' }
    if ($installEnv -notmatch ('FLASHCLI_INSTALL_REF=v' + [regex]::Escape($version))) { throw 'install.env did not pin the installed version' }
    if ((Get-Content -LiteralPath $mirrorEnvPath -Raw -Encoding UTF8) -notmatch 'FLASHCLI_USE_MIRROR=1') { throw 'mirror.env missing mirror mode' }

    $userPath = Get-UserPath
    if (-not $userPath) { throw 'installer did not write HKCU user PATH' }
    $first = ($userPath -split ';')[0].Trim().TrimEnd('\')
    if ($first -ine $binDir.TrimEnd('\')) { throw "installer did not prepend its bin dir to HKCU PATH: $userPath" }

    $machinePath = [Environment]::GetEnvironmentVariable('Path', 'Machine')
    $env:Path = "$userPath;$machinePath"
    $resolved = (Get-Command flashcli -ErrorAction Stop).Source
    if ([IO.Path]::GetFullPath($resolved) -ne [IO.Path]::GetFullPath($binary)) { throw "PATH flashcli resolved to $resolved instead of $binary" }
    $verOut = & flashcli version
    if ($LASTEXITCODE -ne 0 -or ([string]$verOut).Trim() -ne $version) { throw "flashcli version mismatch: $verOut" }
    Write-Output '[ok] default install, marker, wheel, mirror env, HKCU PATH and flashcli version are active'

    $keep = Join-Path $root 'models\keep.txt'
    New-Item -ItemType Directory -Force -Path (Split-Path $keep -Parent) | Out-Null
    [IO.File]::WriteAllText($keep, 'keep', (New-Object Text.UTF8Encoding($false)))
    & $binary uninstall --yes
    if ($LASTEXITCODE -ne 0) { throw "flashcli uninstall exited $LASTEXITCODE" }
    if (-not (Wait-ForPathGone -Path $binDir -Seconds 30)) { throw 'uninstall left bin directory behind' }
    if (-not (Test-Path -LiteralPath $keep) -or -not (Test-Path -LiteralPath $installEnvPath)) { throw 'uninstall did not preserve data' }
    $afterUninstallPath = Get-UserPath
    if (($afterUninstallPath -split ';') | Where-Object { $_.Trim().TrimEnd('\') -ieq $binDir.TrimEnd('\') }) { throw 'uninstall left HKCU PATH entry behind' }
    Write-Output '[ok] uninstall removed program and PATH entry while preserving data'

    Run-Installer
    if (-not (Test-Path -LiteralPath $binary) -or -not (Test-Path -LiteralPath $keep)) { throw 'reinstall did not restore binary or unexpectedly removed data' }
    & $binary purge --yes
    if ($LASTEXITCODE -ne 0) { throw "flashcli purge exited $LASTEXITCODE" }
    if (-not (Wait-ForPathGone -Path $root -Seconds 30)) { throw 'purge left the standalone install root behind' }
    $afterPurgePath = Get-UserPath
    if (($afterPurgePath -split ';') | Where-Object { $_.Trim().TrimEnd('\') -ieq $binDir.TrimEnd('\') }) { throw 'purge left HKCU PATH entry behind' }
    Write-Output '[ok] purge removed program, data and PATH entry'

    $emptyPath = Join-Path $baseDir 'empty-path'
    New-Item -ItemType Directory -Force -Path $emptyPath | Out-Null
    $savedPath = $env:Path
    try {
        $env:Path = $emptyPath
        $helpOut = & $serverExe modelserve --help
        if ($LASTEXITCODE -ne 0 -or ([string]$helpOut) -notmatch 'Usage: flashcli serve') {
            throw "flashserver modelserve --help failed without flashcli on PATH: $helpOut"
        }
    } finally {
        $env:Path = $savedPath
    }
    Write-Output '[ok] flashserver modelserve entrypoint works without flashcli on PATH'
    Write-Output '[ok] clean VM CLI install smoke passed'
} finally {
    if ($httpProc -and -not $httpProc.HasExited) {
        Stop-Process -Id $httpProc.Id -Force -ErrorAction SilentlyContinue
    }
}
