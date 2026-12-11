# Installs the official Microsoft WSL MSI offline (the Store deployment is
# unusable on this network) and verifies the CLI version.
$ErrorActionPreference = 'Continue'

$msi = 'C:\flashcli-test\wsl.msi'
$sig = Get-AuthenticodeSignature -LiteralPath $msi
"msi_signature=$($sig.Status) signer=$($sig.SignerCertificate.Subject)"
if ($sig.Status -ne 'Valid') { throw "WSL MSI signature is not valid: $($sig.Status)" }

$p = Start-Process -FilePath "$env:SystemRoot\System32\msiexec.exe" `
    -ArgumentList '/i', "`"$msi`"", '/qn', '/norestart', '/l*v', 'C:\flashcli-test\wsl-msi.log' `
    -Wait -PassThru
"msi_exit=$($p.ExitCode)"

'--- installed files ---'
Test-Path 'C:\Program Files\WSL\wsl.exe'
'--- wsl --version ---'
$out = & "$env:SystemRoot\System32\wsl.exe" --version 2>&1 | Out-String
$out.Trim()
"wsl_exit=$LASTEXITCODE"
'--- package ---'
Get-AppxPackage -Name '*WindowsSubsystemForLinux*' -ErrorAction SilentlyContinue |
    Select-Object Name, Version, Status | Format-List | Out-String
