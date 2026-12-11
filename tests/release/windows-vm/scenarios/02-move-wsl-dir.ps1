# Moves the installed distribution to an explicit directory and asserts the
# registration now points there.
$ErrorActionPreference = 'Stop'

$target = 'C:\wsl-flashcli'
$name = (Get-Content (Join-Path $env:LOCALAPPDATA 'flashcli-desktop\distro.txt') -Raw).Trim()
if (-not $name) { throw 'distro.txt is empty; scenario 02 needs an installed distro' }

function Get-LxssEntry([string]$Distro) {
    Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss' -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath } |
        Where-Object { $_.DistributionName -and $_.DistributionName -eq $Distro } |
        Select-Object -First 1
}

function Show-Lxss {
    Get-ChildItem 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss' -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath } |
        Select-Object DistributionName, BasePath, Version |
        Format-Table -AutoSize | Out-String
}

'--- before ---'
Show-Lxss

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --wsl-dir $target --allow-global-wsl-shutdown `
    --progress-file 'C:\flashcli-test\progress-02.txt'
$code = $LASTEXITCODE
"setup_exit=$code"
if ($code -ne 0) { exit $code }

'--- after ---'
Show-Lxss
'--- target directory ---'
Get-ChildItem $target -Recurse -ErrorAction SilentlyContinue |
    Select-Object FullName, Length | Format-Table -AutoSize | Out-String

$entry = Get-LxssEntry $name
if (-not $entry) { throw "distribution $name is no longer registered" }
$actual = if ($entry.BasePath) { [IO.Path]::GetFullPath($entry.BasePath).TrimEnd('\') } else { '' }
$expected = [IO.Path]::GetFullPath($target).TrimEnd('\')
if (-not $actual -or -not $actual.Equals($expected, [StringComparison]::OrdinalIgnoreCase)) {
    throw "BasePath for $name is '$actual'; expected '$expected'"
}
"move_verified=$name base_path=$actual"
