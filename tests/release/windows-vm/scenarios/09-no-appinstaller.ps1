# Removes Microsoft App Installer (and therefore winget) and proves Setup still
# installs through the documented fallback path.
$ErrorActionPreference = 'Continue'

$pkgs = @(Get-AppxPackage -AllUsers -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue)
foreach ($pkg in $pkgs) {
    try {
        Remove-AppxPackage -Package $pkg.PackageFullName -AllUsers -ErrorAction Stop
    } catch {
        "remove_failed=$($pkg.PackageFullName): $($_.Exception.Message)"
    }
}
"remaining_appinstaller=$(@(Get-AppxPackage -Name 'Microsoft.DesktopAppInstaller' -ErrorAction SilentlyContinue).Count)"
"winget_present=$([bool](Get-Command winget.exe -ErrorAction SilentlyContinue))"

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --distro-rootfs 'C:\flashcli-test\ubuntu-rootfs.tar.xz' `
    --progress-file 'C:\flashcli-test\progress-09.txt'
$code = $LASTEXITCODE
"setup_exit=$code"
exit $code
