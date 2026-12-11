param(
    [string]$AnswerDir = (Join-Path $PSScriptRoot '..\answer'),
    [string]$OutIso = 'D:\vm\answer.iso',
    [string]$WslDistro = ''
)

$ErrorActionPreference = 'Stop'
$answer = (Resolve-Path -LiteralPath $AnswerDir).Path
$outDir = Split-Path -Parent $OutIso
New-Item -ItemType Directory -Force -Path $outDir | Out-Null

$distroArgs = @()
if ($WslDistro) { $distroArgs = @('-d', $WslDistro) }

$wslAnswer = (& wsl.exe -u root @distroArgs wslpath -a $answer | Out-String).Trim()
$wslOut = (& wsl.exe -u root @distroArgs wslpath -a $OutIso | Out-String).Trim()
if (-not $wslAnswer -or -not $wslOut) { throw 'wslpath failed' }

$script = "command -v genisoimage >/dev/null || (apt-get update -qq && apt-get install -y -qq genisoimage); cd '$wslAnswer' && genisoimage -quiet -o '$wslOut' -J -R -V ANSWER ."
& wsl.exe -u root @distroArgs bash -lc $script
if ($LASTEXITCODE -ne 0) { throw "genisoimage failed with exit $LASTEXITCODE" }
Get-Item -LiteralPath $OutIso | Select-Object FullName, Length
