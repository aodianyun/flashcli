# Moves the installed distribution to an explicit directory and verifies the
# registration now points there.
$ErrorActionPreference = 'Continue'

function Show-Lxss {
    Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss' -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath } |
        Select-Object DistributionName, BasePath, Version |
        Format-Table -AutoSize | Out-String
}

'--- before ---'
Show-Lxss

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --wsl-dir 'C:\wsl-flashcli' --allow-global-wsl-shutdown `
    --progress-file 'C:\flashcli-test\progress-02.txt'
"setup_exit=$LASTEXITCODE"

'--- after ---'
Show-Lxss
'--- target directory ---'
Get-ChildItem 'C:\wsl-flashcli' -Recurse -ErrorAction SilentlyContinue |
    Select-Object FullName, Length | Format-Table -AutoSize | Out-String
