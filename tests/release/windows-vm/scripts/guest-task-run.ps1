$ErrorActionPreference = 'Continue'
$dir = 'C:\flashcli-test'
Remove-Item -LiteralPath "$dir\task.exit" -Force -ErrorAction SilentlyContinue
$LASTEXITCODE = 0
$code = 0
try {
    & "$dir\task-job.ps1" *>&1 | Out-File -FilePath "$dir\task.log" -Encoding utf8
    if ($null -ne $LASTEXITCODE) { $code = $LASTEXITCODE }
} catch {
    $_ | Out-String | Out-File -FilePath "$dir\task.log" -Encoding utf8 -Append
    $code = 1
}
Set-Content -LiteralPath "$dir\task.exit" -Value $code -Encoding ascii
