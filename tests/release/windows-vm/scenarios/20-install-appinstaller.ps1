# Installs the Microsoft App Installer and its x64 dependencies from the staged
# files, then verifies that winget.exe is signed by Microsoft.
$ErrorActionPreference = 'Continue'

$deps = @(Get-ChildItem 'C:\flashcli-test\winget\deps\*.appx' -ErrorAction SilentlyContinue)
foreach ($dep in $deps) {
    "adding $($dep.Name)"
    try {
        Add-AppxPackage -Path $dep.FullName -ForceApplicationShutdown -ErrorAction Stop
    } catch {
        if ($_.Exception.Message -notmatch '0x80073D06|already installed|higher version') { throw }
    }
}
try {
    Add-AppxPackage -Path 'C:\flashcli-test\winget\appinstaller.msixbundle' `
        -ForceApplicationShutdown -ErrorAction Stop
} catch {
    if ($_.Exception.Message -notmatch '0x80073D06|already installed|higher version') { throw }
}

$pkg = Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue
if (-not $pkg) { throw 'Microsoft App Installer is not registered' }
$exe = Join-Path $pkg.InstallLocation 'winget.exe'
$sig = Get-AuthenticodeSignature -LiteralPath $exe
$version = (& $exe --version 2>&1 | Out-String).Trim()
"app_installer=$($pkg.Version) signature=$($sig.Status) winget=$version"
if ($sig.Status -ne 'Valid') { throw "winget.exe signature is $($sig.Status)" }
exit 0
