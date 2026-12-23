# Windows installer

Two Windows UI entry points are published:

- `flashcli-desktop-setup-windows-amd64.exe` — **default**, native Windows runtime for the current
  user (no WSL dependency, no admin needed for the default `%LOCALAPPDATA%\Programs\flashcli-server`
  location). It bundles the native Windows payload (`flashserver.exe`,
  `flashserver-agent.exe`) and registers a hidden `wscript.exe` wrapper in the current user's
  `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` logon entry. It never probes or invokes WSL.
- `flashcli-desktop-setup-windows-wsl-amd64.exe` — optional Windows + WSL flavor. It bundles the
  Linux payload and drives `flashserver-setup --backend wsl` (admin required).

Both are thin wrappers around `flashserver-setup`; local builds keep the stable file names and
carry the release version in metadata. The two flavors cannot coexist: when the other flavor is
present, the installer wizard shows a dedicated choice page (uninstall and replace, or keep the
existing installation and cancel Setup) followed by a data-retention page, rather than blocking
before the main window appears. While the old flavor is being removed, the wizard shows a
percentage progress bar, elapsed time, stage numbers (1/2 and 2/2) and a live log tail; optional
data cleanup then uses the new setup engine's progress-file output for step progress and the live
log. The wrapper, progress and completion files live under
`%LOCALAPPDATA%\flashcli-desktop\logs` because the elevated WSL installer runs the per-user
uninstaller with the original token, which cannot write to Inno's protected temporary directory.
The complete log remains in `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`. The elevated WSL installer
runs the per-user native uninstaller with the original user's token; the native installer requests
elevation only for the machine WSL uninstaller. Trust only machine uninstall entries for the
elevated path.

## Build

On Windows, build the client, Go assets, and installer in one command:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1
```

Options: `-SkipClient`, `-SkipGo`, `-GoBin <dir>` (when `go` is not on PATH), `-OutDir <dir>`.

Requirements (checked by the script):

- Go >= 1.24 and Rust MSVC toolchain (`cargo`)
- Inno Setup 6.6+ (`ISCC.exe` on PATH, in its registered install location, or in the default Program Files location; the build checks the compiler engine version)

The outputs are written to `dist/windows/flashcli-desktop-setup-windows-amd64.exe` and
`dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe` and printed with their SHA256 hashes.
`scripts/build_windows_installer.ps1` accepts `-Flavor both|native|wsl`. The embed zip payload
contains both native Windows and Linux (WSL) binaries. The headless `-ServerOnly` build remains
only as a debug switch; headless installs are not published.

Release packaging is also verified without publishing. On Windows, `gate` and
`install_smoke` run their native Windows variants by default; `release` composes
both across all platforms (native Windows plus Linux in WSL). To build/verify
only the Windows installer, run `install_smoke`:

```powershell
python scripts/test.py install_smoke
# or the whole release composition on a Windows host with WSL:
python scripts/test.py release
```

It builds the real desktop release and both installers from `dist/go`, checks
the artifact names, PE/version metadata, and embedded input checksums, and
writes `dist/windows-package.json` (native, with embed hash) plus
`dist/windows-wsl-package.json` (WSL) evidence. `install_smoke` is clean-VM
only: set `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD` and run in an
elevated shell. It verifies the native installer in
`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` (default `clean-no-wsl-v3`,
no WSL) and the WSL installer in `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`
(default `wsl-ready-logon`). In the WSL checkpoint it also verifies WSL
reinstalled over WSL, WSL→native, and native→WSL, checking flavor, Agent-ready
health, payload hashes, uninstall, and cleanup at each phase before marking the
evidence records as install-smoke verified. `release_go.sh --upload` rejects an installer
whose evidence is missing, mismatched, or lacks install smoke.
`tests/e2e/windows/test_native_runtime_lifecycle.py` runs the isolated
non-admin native lifecycle (HKCU Run entry, Agent API stop/start, Job Object
crash cleanup, uninstall purge) on a normal Windows test host.

Manual/low-level path (after the client and `dist/go` assets already exist):

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build_windows_installer.ps1
```

## Runtime flow

```text
Native UI installer (current user, default)
  → install payload under %LOCALAPPDATA%\Programs\flashcli-server\payload
  → flashserver-setup.exe --backend native --bin-dir ... --progress-file ...
  → install flashserver binaries + config.json + bundled wheel under the server home
    (fresh installs: the program directory; old native upgrades inherit the previous home)
  → register hidden wscript wrapper in HKCU\...\Run (flashserver-agent)
  → Agent starts one per-user flashserver.exe inside a kill-on-close Job Object;
    model children re-exec `flashserver modelserve` (no flashcli binary)
  → wait for /health; launch flashcli-desktop.exe

WSL UI installer (admin)
  → install payload under %ProgramFiles%\flashcli-desktop\payload
  → flashserver-setup.exe --backend wsl --bin-dir ... --progress-file ...
  → [1/8] reuse or prepare WSL runtime (verified Store/WinGet route, then the supported CLI compatibility path)
  → [2/8] register the flashcli-desktop WSL distro (new: import as `flashserver_ubuntu`; legacy `Ubuntu` with config reused)
  → [3/8] enable systemd
  → [4/8] copy flashserver into /usr/bin and clean legacy /usr/local/bin/flashcli|flashserver
  → [5/8] write /etc/flashserver/config.json + systemd unit (fresh data /var/lib/flashserver/.flashcli; old installs inherit /root/.flashcli)
  → [6/8] start flashserver.service
  → [7/8] create the Windows ONLOGON keepalive task + model firewall rule
  → [8/8] wait for /health
  → launch flashcli-desktop.exe (desktop client, egui/eframe)
```

The progress page streams the setup engine's recent lines (current step, a
heartbeat during long WSL waits, and Ubuntu rootfs download progress) and has a
Cancel button. Cancelling signals the setup engine through a per-run temporary
cancel file. Closing the wizard during setup is intercepted instead of exiting.
Ubuntu import is allowed to finish before setup exits; a running Store
operation is left running when its completion is uncertain, and its state is
saved so a second WSL package installer is not started. If the engine does not
acknowledge cancellation within five minutes, the wizard leaves it running and
asks the user to inspect the log before retrying. It does not use `taskkill`.

The WSL runtime check accepts either a successful `wsl --status` or a successful
`wsl --list --quiet`; an empty distribution list is still a usable runtime. A
ready runtime is reused without installing or upgrading the package. If no
runtime or healthy WSL Store package is found, setup verifies the interactive
target SID, the current user's Microsoft App Installer identity, the
`winget.exe` Microsoft signature, and the required WinGet options before using
the `msstore` source and the official WSL product ID. `--no-upgrade` is added
only when the installed WinGet version advertises it. After WinGet starts, a
timeout, nonzero exit, or uncertain package/runtime check is recorded as
unresolved; setup does not start another WSL installer.

If WinGet cannot be safely started, setup rechecks WSL state before entering
the CLI compatibility path. It parses WSL options even when `wsl --help` exits
with code 1. When `--no-distribution` is advertised, it tries the default
install once, rechecks runtime state, then tries `--web-download` at most once
when advertised. On older CLIs it enables only Windows features confirmed
disabled and requests a restart; it does not automatically run `wsl --update`
because older versions can prompt interactively, and it never runs bare
`wsl --install`, which could add the default Ubuntu distribution.

Windows feature queries run one component at a time with bounded PowerShell
timeouts and retries. If PowerShell cannot confirm a state, setup uses a
read-only DISM query; conflicting or unknown results stop installation. DISM
enables only confirmed disabled features. Exit code 3010 requests a Windows
restart; setup never restarts Windows. The error dialog points to the full
`%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` (the current run; earlier runs
are archived as `setup-run-*.log`); per-run Store diagnostics are
saved as `wsl-store-*.log` in the same directory. Setup does not open a browser
or download/install an MSI.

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
`FLASHCLI_BUNDLE_PIP_SPEC` to the server home's `install.env`; bundle venv creation no
longer needs a GitHub clone from WSL. A wheel (not a source tree) also means the
venv install never builds inside the root-owned `/usr/local/share` directory,
which the `flashserver` service user cannot write.

WSL payload contents: `flashserver-setup.exe` (the setup engine),
`flashserver-linux-amd64` (it also provides `flashserver modelserve`),
`flashserver-agent-windows-amd64.exe` (installed as `flashserver-agent.exe`),
`sha256sums.txt` (a build-time subset manifest for the bundled binaries, not a
full payload manifest), and
the `flashcli_bundle-*.whl` wheel. The installer is x64-only
(`ArchitecturesAllowed=x64`) and WSL2 on x64 Windows is amd64, so the arm64 pair
is not bundled. Setup never downloads runtime binaries; it requires the bundled
`--bin-dir` payload.

The WSL flavor uninstall asks three optional cleanup checkboxes (model caches,
the client API URL, and the whole flashcli-desktop WSL distro) and passes them to
`flashserver-setup --uninstall` (`--purge-models`, `--purge-settings`,
`--purge-distro`). A select-all checkbox toggles all three;
selecting the distro forces (and disables) the model options because they
live inside it. Silent uninstall keeps model caches, the client API
URL, WSL ownership/recovery state, and logs; the WSL runtime service/config and
Windows logon/Agent state are always removed.
`--purge-distro` runs `wsl --unregister <distro>` (read from `distro.txt`): it
deletes the virtual disk and frees the space immediately, but everything inside
is lost. The other options only free space inside the VHDX (use `diskpart
compact` or move the distro to reclaim it). The setup engine runs from
`CurUninstallStepChanged` because `[UninstallRun]` constants are expanded at
install time; `--purge-settings` removes the client API URL but preserves the
WSL ownership marker, recovery records and diagnostic logs so an uncertain
Store or import operation cannot be bypassed by uninstalling. `--purge-models`
removes the WSL `FLASHCLI_HOME` (fresh default `/var/lib/flashserver/.flashcli`;
old WSL installs inherit `/root/.flashcli`).

The install wizard also asks for a **WSL data directory** (default: a sibling of
the install directory, e.g. `D:\software\flashcli-desktop-wsl` when installing to
`D:\software\flashcli-desktop`; `%LOCALAPPDATA%\flashcli-desktop-wsl` when installing under
`Program Files`) and passes it as `--wsl-dir`. The unchanged suggested path
is marked `--wsl-dir-default`: existing owned distributions stay at their
registered BasePath, while new distributions use the suggestion. A different
path entered by the user is an explicit request. Existing legacy or custom
distributions cannot be relocated by Setup; that request fails before WSL
installation. New custom distributions may be moved after registration and
ownership verification. If WSL runtime preparation
cannot complete, setup reports the specific failure and attempted commands in
the error dialog; review
`%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` for details. Separately, after the runtime is ready, setup
downloads the Ubuntu 24.04 cloud rootfs (Tsinghua/USTC mirrors, then
cloud-images.ubuntu.com) and imports it; `--distro-rootfs FILE` selects a local
tarball for offline distro installation. This rootfs is not the WSL runtime
installer. Model
weights and runtimes live inside the FlashServer-owned ext4.vhdx. A new
flashserver_ubuntu is imported directly into the selected directory with
wsl --import. An existing dedicated distro is reused at its registered path
when the wizard's suggested path was not changed. If the user explicitly
selects a different path for an owned `flashserver_ubuntu`, setup attempts a
target-only terminate followed by
wsl --manage <distro> --move <path>, then verifies the registered BasePath and
ext4.vhdx. If that move fails, setup stops with an error unless the user
explicitly selected the optional all-WSL shutdown checkbox. With that consent,
it checks the source and destination again, shuts down all distributions, and
retries once. A failed or unverified move never reports installation success.
Existing legacy Ubuntu distributions are reused only through the saved distro
marker or legacy keepalive record and a successful WSL2 Guest probe; they are
never automatically moved. The VHDX
does not shrink when files are deleted later; compact it using WSL tools.

The wizard sends cancellation through a per-run file instead of killing the
setup process tree. An active `wsl --import` or `wsl --manage --move` command
is allowed to return before setup checks registration and stops; later install
steps do not run. The wizard waits for the backend's final status after a
cancellation request, including during a long storage command. Inspect the
run log before restarting Setup. The same run lock prevents a concurrent
restart.

The installer shows a live progress page and parses the setup progress file
(`[n/8] step` lines plus a final `DONE <code>`). Exit codes: `0` ready, `3`
restart required to finish enabling WSL2, `2` error. On exit `3` the client is
not launched; restart Windows and run the installer again (setup is idempotent).
On success the finished page means the environment was verified (service active
and `/health` returning 200), not merely that files were copied.

If Windows requires a reboot to finish enabling WSL2, the first run stops at
step 1 with the restart message. Run the installer again after reboot.

## Clean Windows VM test

Run these checks on disposable Windows 10 2004+ / Windows 11 x64 VMs with
nested virtualization enabled. Keep separate VM snapshots for a machine without
WSL and a machine with a ready WSL runtime but no registered distributions.

0. Native smoke (`clean-no-wsl-v3`): run
   `flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART`
   with a temporary `/DIR`. Verify installer progress lines, payload hashes,
   `/health`, `agent\control.json` with `backend: native`, the HKCU Run value
   for `flashserver-agent` pointing at the hidden `flashserver-agent.vbs`, the
   enabled `%USERPROFILE%\.flashcli\flashserver\autostart` marker, and that
   no `flashserver-agent` scheduled task or `distro.txt` was created and the
   native setup log does not invoke `wsl.exe`. Uninstall silently and verify
   binaries, config, Agent state, HKCU entry, marker, processes, and port 8790
   are cleaned while logs are preserved.
1. On the no-WSL snapshot, verify both `wsl.exe --status` and
   `wsl.exe --list --quiet` fail. Run Setup under the interactive target user
   with elevation. Verify the Microsoft Store package is installed through the
   signed current-user WinGet executable, and verify package identity and the
   target SID before continuing. When optional features need enabling, restart
   when requested and run Setup again. A timeout or uncertain postcheck must
   preserve the transaction and must not start another installer.
2. On the ready-runtime snapshot, verify `wsl.exe --status` or
   `wsl.exe --list --quiet` succeeds while no Linux distribution is registered.
   Setup should reuse the runtime without installing or upgrading WSL and must
   proceed to create the FlashServer-owned distribution.
3. On a separate snapshot where WinGet is unavailable, verify setup rechecks
   runtime/package state before entering the WSL CLI compatibility path. Test a
   modern CLI and an older CLI; the latter must not run bare `wsl --install` or
   automatically run an interactive `wsl --update`.
4. With a disposable second distribution running, request a WSL data-directory
   move. Setup may move only the FlashServer target while the other distro runs. Without the explicit all-WSL shutdown checkbox it must not invoke global `wsl --shutdown`; a failed move must stop setup.
5. Check `logs\setup-run-*.log`, `logs\wsl-store-*.log`, and `logs\setup.log`:
   the run-specific logs retain one
   file per run, while the latter shows the current run for the Inno UI when
   the compatibility file can be safely updated. If not, Setup preserves the
   old file and reports the per-run log path. Start a second installer during
   a run and confirm it exits without changing the first run's logs or progress
   file.
6. Verify independently (the installer may have selected a port other than 8790):
   ```powershell
   $distro = (Get-Content "$env:LOCALAPPDATA\flashcli-desktop\distro.txt").Trim()
   wsl.exe -l -v
   wsl.exe -d $distro -u root systemctl is-active flashserver   # active
   $url = (Get-Content "$env:LOCALAPPDATA\flashcli-desktop\api-url.txt").Trim()
   (Invoke-WebRequest -UseBasicParsing "$url/health").StatusCode  # 200
   ```
7. Confirm the client opens, the overview shows the service running, and
   auto-start is enabled. Re-run the installer to cover the repair path.

## Notes

- The UI is only a wrapper; automation and troubleshooting should use
  `flashserver-setup.exe` directly.
- The desktop client (`flashcli-desktop.exe`) talks to the same HTTP/WebSocket API;
  its API reference is served at `http://localhost:8790/docs`.
