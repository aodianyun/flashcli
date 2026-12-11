# Clean host with Chinese-localized wsl.exe output. The inbox wsl.exe stub on
# this image hangs on --list/--status (it waits on a Store update), so the phase
# must not probe it directly: the installer's own bounded preflight is what
# exercises the localized "component not enabled / no distributions" matching.
# Setup must recognize the empty host and enable the components (exit 3).
$ErrorActionPreference = 'Continue'

& 'C:\flashcli-test\setup.exe' --backend wsl --bin-dir 'C:\flashcli-test\payload' `
    --progress-file 'C:\flashcli-test\progress-08.txt'
"setup_exit=$LASTEXITCODE"
exit $LASTEXITCODE
