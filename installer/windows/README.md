# Windows installer

`flashcli-desktop-setup-windows-amd64.exe` is the published Windows UI entry point. It bundles the
Linux payload and invokes the same `flashserver-setup` engine used by the CLI. Local builds use
the same stable file name; version metadata carries the release version.

## Build

On Windows, build the client, Go assets, and installer in one command:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1
```

Options: `-SkipClient`, `-SkipGo`, `-ServerOnly`, `-GoBin <dir>` (when `go` is not on PATH), `-OutDir <dir>`.

Requirements (checked by the script):

- Go >= 1.24 and Rust MSVC toolchain (`cargo`)
- Inno Setup 6 (`ISCC.exe` on PATH or in the default Program Files location)

The UI output is written to `dist/windows/flashcli-desktop-setup-windows-amd64.exe`.
For the headless installer, pass `-ServerOnly -OutDir dist\windows-server`; that
writes `dist/windows-server/flashcli-server-setup-windows-amd64.exe`, the layout
`release_go.sh` expects. Both are printed with their SHA256.

Release packaging is also verified without publishing. On Windows, plain
`release` runs the Linux gate/packages inside WSL, then the native `windows`
package; `--target windows` runs only the native installer:

```powershell
python scripts/test.py release
# native package only:
python scripts/test.py release --target windows
```

It builds the real desktop release and installer from `dist/go`, checks the
artifact name, PE/version metadata, and embedded input checksums, and writes
`dist/windows-package.json` evidence. Run
`tests/release/windows_package.ps1 -InstallSmoke` from an elevated shell to
install the result, compare payload hashes, and mark the evidence as
install-smoke verified. `release_go.sh --upload` rejects an installer whose
evidence is missing, mismatched, or lacks install smoke.

Manual/low-level path (after the client and `dist/go` assets already exist):

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build_windows_installer.ps1
```

## Runtime flow

```text
UI installer (admin)
  → install payload under %ProgramFiles%\flashcli-desktop\payload
  → flashserver-setup.exe --backend wsl --bin-dir ... --progress-file ...
  → [1/8] check/enable WSL2 (`wsl --install --no-distribution`, DISM fallback)
  → [2/8] register the flashcli-desktop WSL distro (new: import as `flashserver_ubuntu`; legacy `Ubuntu` with config reused)
  → [3/8] enable systemd
  → [4/8] copy flashcli/flashserver into WSL
  → [5/8] write /etc/flashserver/config.json + systemd unit
  → [6/8] start flashserver.service
  → [7/8] create the Windows ONLOGON keepalive task + model firewall rule
  → [8/8] wait for /health
  → launch flashcli-desktop.exe (desktop client, egui/eframe)
```

The progress page streams the setup engine's recent lines (current step, a
heartbeat during long WSL waits, and Ubuntu rootfs download progress) and has a
Cancel button. Cancelling or closing the wizard stops the setup engine with
`taskkill`.

The API port defaults to `8790`. If Windows has that port in a Hyper-V/WinNAT
excluded range (bind fails with access denied), setup tries `18790`, `28790`,
and so on, writes the chosen port into the WSL config, and records the Windows
URL in `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`. The client and installer read
that file, so no manual port configuration is needed.

Windows-side state moved from `%LOCALAPPDATA%\FlashServer` to
`%LOCALAPPDATA%\flashcli-desktop`, and the default WSL data directory from
`FlashServerWSL` to `flashcli-desktop-wsl`. The setup engine renames the legacy
state directory on first run, so existing settings, the API URL, and the distro
marker are kept. An existing install keeps its previous directory on upgrade
(`UsePreviousAppDir=yes`); a clean install uses `%ProgramFiles%\flashcli-desktop`.

The payload also contains a prebuilt `flashcli_bundle-<version>-py3-none-any.whl`.
Setup copies it to `/usr/local/share/flashcli/` and writes
`FLASHCLI_BUNDLE_PIP_SPEC` to `~/.flashcli/install.env`; bundle venv creation no
longer needs a GitHub clone from WSL. A wheel (not a source tree) also means the
venv install never builds inside the root-owned `/usr/local/share` directory,
which the `flashserver` service user cannot write.

Payload contents: `flashserver-setup.exe` (the WSL setup engine),
`flashcli-linux-amd64`, `flashserver-linux-amd64`,
`flashserver-agent-windows-amd64.exe` (installed as `flashserver-agent.exe`), and
the `flashcli_bundle-*.whl` wheel. The installer is x64-only
(`ArchitecturesAllowed=x64`) and WSL2 on x64 Windows is amd64, so the arm64
pair and the network checksum file are not bundled; setup only downloads when
the matching `--bin-dir` assets are absent.

Uninstall asks four optional cleanup checkboxes (model caches, the `flashcli`
CLI, client settings, and the whole flashcli-desktop WSL distro) and passes them to
`flashserver-setup --uninstall` (`--purge-models`, `--remove-cli`,
`--purge-settings`, `--purge-distro`). A select-all checkbox toggles all four;
selecting the distro forces (and disables) the model/CLI options because they
live inside it. Silent uninstall keeps all data.
`--purge-distro` runs `wsl --unregister <distro>` (read from `distro.txt`): it
deletes the virtual disk and frees the space immediately, but everything inside
is lost. The other options only free space inside the VHDX (use `diskpart
compact` or move the distro to reclaim it). The setup engine runs from
`CurUninstallStepChanged` because `[UninstallRun]` constants are expanded at
install time; `--purge-settings` removes `%LOCALAPPDATA%\flashcli-desktop` (client
settings and `logs\setup.log`) after setup exits. `--purge-models` removes the
WSL `FLASHCLI_HOME` (default `/root/.flashcli`); Windows-side state under
`%LOCALAPPDATA%\flashcli-desktop` is removed by `--purge-settings`.

The install wizard also asks for a **WSL data directory** (default: a sibling of
the install directory, e.g. `D:\software\flashcli-desktop-wsl` when installing to
`D:\software\flashcli-desktop`; `%LOCALAPPDATA%\flashcli-desktop-wsl` when installing under
`Program Files`) and passes it as `--wsl-dir`. If `wsl --install`
cannot reach the Microsoft Store/GitHub, setup downloads the official Ubuntu
24.04 cloud rootfs (Tsinghua/USTC mirrors, then cloud-images.ubuntu.com) and
imports it; `--distro-rootfs FILE` selects a local tarball for offline
installs. Model
weights and runtimes live inside the flashcli-desktop `ext4.vhdx`, so this is the knob
for keeping C: free; the engine installs the distro and then moves it with
`wsl --manage <distro> --move`. The VHDX does not shrink when files are deleted
later; compact it with `wsl --manage <distro> --set-sparse true` (WSL 2.0+) or
`diskpart` after `wsl --shutdown`.

The installer shows a live progress page and parses the setup progress file
(`[n/8] step` lines plus a final `DONE <code>`). Exit codes: `0` ready, `3`
restart required to finish enabling WSL2, `2` error. On exit `3` the client is
not launched; restart Windows and run the installer again (setup is idempotent).
On success the finished page means the environment was verified (service active
and `/health` returning 200), not merely that files were copied.

If Windows requires a reboot to finish enabling WSL2, the first run stops at
step 1 with the restart message. Run the installer again after reboot.

## Clean Windows VM test

Use a Windows 10 2004+/Windows 11 x64 VM with internet access and nested
virtualization enabled (VT-x/AMD-V).

1. Confirm `wsl.exe --status` fails and `wsl.exe -l -v` lists no `flashserver_ubuntu` (or legacy `Ubuntu`).
2. Run the installer. The setup progress page must appear; the first run may
   stop at step 1 and ask for a restart.
3. Restart, run the installer again, and confirm steps 1-8 complete with
   "flashcli-desktop is installed and ready."
4. Verify independently (the installer may have selected a port other than 8790):
   ```powershell
   $distro = (Get-Content "$env:LOCALAPPDATA\flashcli-desktop\distro.txt").Trim()
   wsl.exe -l -v
   wsl.exe -d $distro -u root systemctl is-active flashserver   # active
   $url = (Get-Content "$env:LOCALAPPDATA\flashcli-desktop\api-url.txt").Trim()
   (Invoke-WebRequest -UseBasicParsing "$url/health").StatusCode  # 200
   ```
5. Confirm the client opens, the overview shows the service running, and
   auto-start is enabled. Re-run the installer to cover the repair path.

## Notes

- The UI is only a wrapper; automation and troubleshooting should use
  `flashserver-setup.exe` directly.
- The desktop client (`flashcli-desktop.exe`) talks to the same HTTP/WebSocket API;
  its API reference is served at `http://localhost:8790/docs`.
