$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$result = Join-Path $root 'dist\windows-native-setup-go-tests.json'
Remove-Item -LiteralPath $result -ErrorAction SilentlyContinue
$go = if ($env:GO) { $env:GO } else { 'go' }
$packages = @(
    './cmd/flashserver',
    './cmd/flashserver-agent',
    './cmd/flashserver-setup',
    './internal/winjob',
    './internal/modelrun',
    './internal/runtimecontrol',
    './internal/setup'
)
& $go -C (Join-Path $root 'go') test -count=1 @packages
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
New-Item -ItemType Directory -Force -Path (Split-Path $result) | Out-Null
@{ packages = $packages; passed = $true } |
    ConvertTo-Json -Compress | Set-Content -LiteralPath $result -Encoding UTF8
