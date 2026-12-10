$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$result = Join-Path $root 'dist\windows-native-setup-go-tests.json'
Remove-Item -LiteralPath $result -ErrorAction SilentlyContinue
$go = if ($env:GO) { $env:GO } else { 'go' }
& $go -C (Join-Path $root 'go') test -count=1 ./cmd/flashserver-setup ./internal/setup
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
New-Item -ItemType Directory -Force -Path (Split-Path $result) | Out-Null
@{ packages = @('./cmd/flashserver-setup', './internal/setup'); passed = $true } |
    ConvertTo-Json -Compress | Set-Content -LiteralPath $result -Encoding UTF8
