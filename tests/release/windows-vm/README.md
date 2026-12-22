# Windows VM acceptance (clean, no WSL)

<p align="right"><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>

This directory contains the reproducible Hyper-V based acceptance environment for
the Windows installer. It creates a clean Windows 11 Enterprise evaluation guest
with **no WSL**, then runs the installer scenarios against it.

The test guest is isolated: the setup scenarios never touch the host WSL
installation. Only answer-ISO creation uses host WSL, and it installs
`genisoimage` there if it is missing.

## Why this design

- Standard Hyper-V Gen2 VM with vTPM, Secure Boot and nested virtualization.
  Microsoft supports WSL2 inside a Hyper-V VM running nested on Hyper-V.
- Windows Sandbox is not used: it does not provide reliable nested virtualization
  or checkpoints.
- No third-party Ghost/ESD images. The image is the official Microsoft
  Windows 11 Enterprise evaluation ISO (90 days, no product key).
- The unattended answer file is based on the mature
  `StefanScherer/packer-windows` Windows 11 answer file, then trimmed for a clean
  baseline: no debloat, no Defender/update disabling, UAC stays enabled, no
  product key, Enterprise Evaluation image index 1.
- PowerShell Direct is used for guest automation; WinRM is not required.

## Process

Two phases, each with a one-command entry point. Both entry scripts request
administrator rights once and then run all of their steps in that single
elevated process.

### Phase A · environment

Recommended: boot from a prepared clean disk and build the baselines without
Windows Setup:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
  -VMName FLASHTEST-VHD `
  -VhdxPath D:\vm\golden\clean-no-wsl.vhdx `
  -WithBaseline `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload `
  -AppInstallerMsix D:\vm\winget\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle `
  -AppInstallerDepsDir D:\vm\winget\deps `
  -WslMsi D:\vm\winget\wsl.3.0.5.0.x64.msi
```

To build that clean disk from the ISO (one-time, section 7):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
  -VMName GOLDEN-BUILD `
  -IsoPath D:\vm\iso\win11-enterprise-eval-zh-cn.iso `
  -WithBaseline `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload `
  -AppInstallerMsix D:\vm\winget\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle `
  -AppInstallerDepsDir D:\vm\winget\deps `
  -WslMsi D:\vm\winget\wsl.3.0.5.0.x64.msi
```

- With `-VhdxPath`, the ISO and answer ISO stages are skipped and Windows boots
  directly; otherwise the script verifies the ISO hash, builds the answer ISO,
  and creates the Gen2/vTPM/nested VM from the ISO.
- Either path removes WSL and creates the pristine `clean-no-wsl-v2` checkpoint
  (WSL features disabled, no distro).
- `-WithBaseline` additionally installs the signed App Installer and the
  official WSL MSI, creates `clean-no-wsl-v3` (same WSL-free state plus those
  baseline packages), runs the installer once, and creates `installed-logon`
  and `wsl-ready-logon`. `clean-no-wsl-v3` is the default-install/clean-host
  checkpoint; `clean-no-wsl-v2` remains for the unresolved-recovery guard that
  must run before any WSL runtime is installed.
- On some Hyper-V hosts the ISO UEFI boot loader fails on a newly created Gen2
  VM even when the ISO hash is correct; use `-VhdxPath`, or repair/recreate the
  VM before retrying the ISO. A missed "press any key" prompt is a different
  failure and can be recovered with a console keypress.
- Stage state is stored in `<WorkDir>\windows-vm-<VMName>.json`: a rerun skips
  every `done` stage and retries only the failed/unfinished one. `-Plan` prints
  the stage plan without elevation.
- The per-step scripts (steps 1–5) remain for manual or partial runs.

### Phase B · tests

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-acceptance.ps1 `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload -Scenario all
```

- `-SetupExe` points at the setup binary to test; `-PayloadDir` must contain the
  Linux payload (`flashcli-linux-amd64`, `flashserver-linux-amd64`, and the
  agent when the scenario requests it). Releases do not publish
  `flashserver-setup.exe` on its own: take it from
  `flashserver-embed-windows-amd64.zip`, from the desktop installer package, or
  build it from the tag.
- Restores the checkpoint for each scenario, copies the setup/payload, runs the
  phase scripts in the guest, asserts exit codes, and writes evidence plus the
  append-only ledger.
- Reruns skip every scenario recorded as passed; failed/unfinished scenarios
  run again. Use `-RetryFailed` to rerun scenarios recorded as passed as well.
- `-ValidateOnly` prints the setup binary's reported version, checkpoints and
  ledger status without elevation or VM changes.

The harness is manual (Hyper-V, administrator rights, a guest desktop) and is
not a `scripts/test.sh` profile, so it does not run in CI. It drives the setup
engine scenarios and also runs the real Inno installer smoke through
`scripts/run-installer-smoke.ps1` (`tests/release/windows_package.ps1` invokes
it for the clean-VM checkpoints). VHDX/ISO artifacts stay outside git.

## Prerequisites

| Input | Clean environment | Baseline environment |
| --- | --- | --- |
| Windows 10/11 Pro/Enterprise + Hyper-V + `Default Switch` | required | required |
| Administrator rights | one UAC prompt | one UAC prompt |
| 8 GB+ RAM, 60 GB+ free disk | required | required |
| Official Windows 11 Enterprise Evaluation ISO | required unless `-VhdxPath` | required unless `-VhdxPath` |
| Answer ISO | built automatically | built automatically |
| Host WSL with `genisoimage` | required to build the answer ISO (not with `-VhdxPath`) | required to build the answer ISO (not with `-VhdxPath`) |
| `flashserver-setup.exe` + bin payload | optional | required |
| Official App Installer MSIX + x64 dependencies | optional | required |
| Official WSL MSI | optional | required |
| Ubuntu rootfs tarball | optional (required for scenario 06) | optional |

Running the test matrix additionally requires `-SetupExe` and `-PayloadDir`; the
baseline column describes what `-WithBaseline` needs. `New-AnswerIso.ps1` builds
the answer ISO through host WSL; use Windows ADK `oscdimg` manually when WSL is
unavailable.

The ISO link and SHA256 are in `versions.lock`; the App Installer and WSL MSI
entries there record the exact versions and hashes. Host WSL is used only to
run `genisoimage` for the answer ISO (the guest itself is WSL-free).

## Files

```text
answer/Autounattend.xml        # zh-CN, Enterprise Evaluation index 1, local admin
scripts/New-Environment.ps1    # one-command environment bring-up (resumable)
scripts/New-AnswerIso.ps1      # build the answer ISO via host WSL
scripts/New-TestVM.ps1         # create Gen2/vTPM/SecureBoot/nested VM (ISO or -VhdxPath)
scripts/Send-VMBootKey.ps1     # send the "press any key" boot key; -Restart retries boot
scripts/Wait-TestVM.ps1        # wait for PowerShell Direct and record guest state
scripts/New-VMCheckpoint.ps1   # create a named checkpoint (VM must be off)
scripts/Restore-VMCheckpoint.ps1 # stop, restore, optionally start
scripts/ensure-no-wsl.ps1      # guest: unregister distros, remove AppX, disable features
scripts/GuestLib.ps1           # PowerShell Direct helpers and interactive-task runner
scripts/collect-evidence.ps1   # copy guest state/logs into an evidence directory
scripts/run-acceptance.ps1     # scenario driver (resumable, -SetupExe)
scripts/run-installer-smoke.ps1 # native/WSL installer smoke in a clean checkpoint
scenarios/*.ps1                # guest-side phase scripts
versions.lock                  # ISO/VM/answer provenance and hashes
```

## 1. Place and verify the ISO

```powershell
$iso = 'D:\vm\iso\win11-enterprise-eval-zh-cn.iso'
Get-FileHash -Algorithm SHA256 $iso
# Compare with versions.lock
```

## 2. Build the answer ISO

The answer file is mounted as a second DVD; Windows Setup finds
`Autounattend.xml` at its root.

```bash
# In WSL (host only; not inside the guest)
cd /mnt/d/vm
mkdir -p answer
cp <this-repo>/tests/release/windows-vm/answer/Autounattend.xml answer/
genisoimage -quiet -o answer.iso -J -R -V ANSWER answer
```

`genisoimage` is in the `genisoimage` package (`apt-get install genisoimage`).

Alternatively, from an elevated PowerShell: `.\scripts\New-AnswerIso.ps1 -OutIso D:\vm\answer.iso`
(pass `-WslDistro` when the host's default WSL distribution is not the one to use).

## 3. Create and install the VM

Run from an **elevated** PowerShell (UAC must be approved):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-TestVM.ps1 `
  -VMName FLASHTEST-W11 `
  -Root D:\vm\vms `
  -IsoPath D:\vm\iso\win11-enterprise-eval-zh-cn.iso `
  -AnswerIso D:\vm\answer.iso `
  -MemoryGB 8 -CPU 4 -DiskGB 128
```

The script creates a Gen2 VM with vTPM, Secure Boot, nested virtualization, and
boots the ISO. Log: `D:\vm\vms\FLASHTEST-W11-create.log`.

The Windows ISO waits for a keypress (`Press any key to boot from CD or DVD`).
`New-TestVM.ps1` sends it through the Hyper-V console automatically. If the VM
stops at the UEFI boot summary, run elevated:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\Send-VMBootKey.ps1 -Restart
```

## 4. Wait for installation and inspect state

Run elevated:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\Wait-TestVM.ps1
```

It waits up to 45 minutes for PowerShell Direct (`vagrant` / `vagrant`), then
writes `D:\vm\vms\FLASHTEST-W11-state.txt` with OS build, WSL executable/package,
App Installer and `wsl --status`/`--list` output.

If it times out, open Hyper-V Manager / `vmconnect` and complete any OOBE prompt.

## 5. Remove WSL and create the baseline checkpoints

After first boot:

1. Run `scripts/ensure-no-wsl.ps1` inside the guest via PowerShell Direct.
2. Reboot and verify `wsl --status` and `wsl --list --quiet` fail, no WSL AppX
   package, no distributions.
3. Power the VM off and create the baseline checkpoint:

   ```powershell
   powershell -File .\scripts\New-VMCheckpoint.ps1 -VMName FLASHTEST-W11 -Name clean-no-wsl-v3 -Replace
   ```

Checkpoints used by the scenarios (create them once after the first successful
install; `scripts/run-acceptance.ps1` restores them before each scenario):

| Checkpoint | State |
| --- | --- |
| `clean-no-wsl-v2` | Pristine clean Windows: no WSL runtime update installed, no distro, features disabled |
| `clean-no-wsl-v3` | Same WSL-free state plus signed App Installer and official WSL MSI (installed by `-WithBaseline`) |
| `installed-logon` | default install succeeded (WSL runtime + distro + flashserver) |
| `wsl-ready-logon` | WSL runtime installed, features enabled, no distro |
| `wsl-ready-logon` with `-UbuntuRootfs` | the same checkpoint plus `C:\flashcli-test\ubuntu-rootfs.tar.xz` for scenario 06 |

The `-logon` checkpoints were captured with `AutoAdminLogon=1`, so restoring
them boots into an interactive `vagrant` session. A checkpoint captured after
the autologon count was consumed boots to the lock screen, and the scenario
runner then fails while waiting for the interactive session.

`scripts/Restore-VMCheckpoint.ps1 -VMName FLASHTEST-W11 -Name <checkpoint>`
stops the VM, restores the checkpoint, and optionally starts it.

The Evaluation image ships App Installer 1.21, whose `winget.exe` is unsigned, so
Setup deliberately rejects the Store path and the legacy `wsl.exe` stub then
requires a manual `wsl --update`. `New-Environment -WithBaseline` installs the
App Installer and official WSL MSI from `test_assets` in `versions.lock` before
capturing `clean-no-wsl-v3`; this is the same update Windows Update performs and
is part of the baseline, not a workaround. If you build checkpoints manually,
install those two packages first (and verify the winget signature is `Valid` and
the WSL CLI is the MSI version) before capturing the clean checkpoint.

## 6. Guest automation model

Setup refuses to run from a PowerShell Direct session: it verifies the
interactive Windows shell that owns the logon session. Scenario scripts are
therefore executed by a scheduled task (`FlashcliGuestTask`, interactive logon,
highest privileges) that `scripts/GuestLib.ps1` registers on first use. The task
runs the script in the `vagrant` console session and writes
`C:\flashcli-test\task.log` plus `task.exit`. `Invoke-GuestScript` copies the
script, triggers the task, waits for `task.exit`, and returns both values.

## 7. Golden VHDX reuse

A prepared clean Windows disk is the recommended input for a deterministic
one-shot environment:

- Build the disk once from the ISO (Phase A), power the VM off at the clean
  WSL-free state, and copy the **base `.vhdx`** (not the `.avhdx` checkpoint
  disks) to a stable location. Record its SHA256 in `versions.lock`.
- Start a new environment from it with the normal entry point:

  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
    -VMName FLASHTEST-VHD `
    -VhdxPath D:\vm\golden\clean-no-wsl.vhdx `
    -WithBaseline ...
  ```

  `New-Environment` copies the disk into the new VM, starts Windows directly,
  recreates `clean-no-wsl-v2` / `clean-no-wsl-v3`, and builds the baselines. No
  Windows Setup, ISO boot prompt, or OOBE is repeated.
- Keep the golden disk in local or internal storage with its SHA256. Do not
  publish it to a public CDN: it contains the test credentials and a Windows
  evaluation image. Rebuilding from the official ISO is the reproducible path;
  the VHDX is the fast, deterministic cache.
- A single VHDX does not carry checkpoints; they are recreated by
  `New-Environment`.
- Evaluation images expire after 90 days; rearm (`slmgr /rearm`, limited) or
  rebuild from the ISO. Keep the ISO because the media itself does not expire.

## 8. Run scenarios

Run from any PowerShell; the script requests administrator rights once:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-acceptance.ps1 `
  -SetupExe D:\vm\payload\flashserver-setup.exe `
  -PayloadDir D:\vm\payload `
  -Scenario all
```

Use `-ValidateOnly` to print the setup binary's reported version, the
checkpoints and the ledger status without changing anything.

`-Scenario` accepts one of the names below or `all`. Each scenario restores its
checkpoint, starts the VM, waits for PowerShell Direct, copies the setup binary
and payload, runs the phase scripts, asserts the exit code, and writes evidence
under `dist/windows-vm-evidence/<scenario>-<timestamp>/` (guest state, setup
logs, WinGet logs, progress files, recovery records).

| Scenario | Checkpoint | Phases | Expected |
| --- | --- | --- | --- |
| `01-default-install` | `clean-no-wsl-v3` | install, reboot, install | `3` then `0` |
| `02-move-wsl-dir` | `installed-logon` | `--wsl-dir C:\wsl-flashcli --allow-global-wsl-shutdown` | `0`, Lxss `BasePath` moved |
| `03-preflight-retry` | `clean-no-wsl-v2` | unresolved record, then `preflight-failed` | `2` then `3` |
| `04-legacy-reuse` | `installed-logon` | keepalive without marker | `0`, marker migrated |
| `05-vmp-recover` | `installed-logon` | disable VMP, reboot, install | `0` then `3` |
| `06-cancel-install` | `wsl-ready-logon` | cancel file mid-import | `2`, stops before later steps; a completed import is preserved with its recovery record and then cleaned up |
| `07-uninstall-purge` | `installed-logon` | `--uninstall --purge-settings` | `0`, WSL preserved |
| `08-clean-host-messages` | `clean-no-wsl-v3` | zh-CN clean host | `3` |
| `09-no-appinstaller` (opt-in) | `wsl-ready-logon` | remove App Installer, import rootfs | Setup exit code (the fallback path must still install) |

`-CleanCheckpoint` selects the baseline-prerequisite checkpoint (default
`clean-no-wsl-v3`) and `-PreflightCheckpoint` selects the pristine checkpoint
(default `clean-no-wsl-v2`) used by scenario 03.

### Clean VM installer smoke (release evidence)

The real Windows installer smoke can run inside the disposable VM while the
host still builds the installer and runs `gate` normally:

```powershell
$env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM = 'FLASHTEST-VHD'
# native: clean-no-wsl-v3 (default); WSL: wsl-ready-logon (default)
python scripts/test.py install_smoke
```

The host builds both installers, copies each installer and its expected payload
hashes into the guest, runs `scenarios/11-installer-smoke.ps1` (real silent
install, progress assertions, runtime/Agent/payload checks, uninstall, and
cleanup), and restores the checkpoint afterwards. The native checkpoint
verifies a clean native install. The WSL checkpoint verifies a clean WSL
install, then **reinstalls WSL over WSL**, switches **WSL→native**, switches
**native→WSL**, and checks flavor, Agent-ready health, payload hashes, and
cleanup at every phase. Native uses
`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` (default `clean-no-wsl-v3`);
the WSL flavor uses `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` (default
`wsl-ready-logon`). `dist/windows-package.json` and
`dist/windows-wsl-package.json` each record `host_install_override: false` and a
`clean_vm` block; do not set `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE` for clean
evidence. The host may use the local Ubuntu rootfs at
`D:\WSL\rootfs\noble-server-cloudimg-amd64-root.tar.xz` if the checkpoint does
not already stage it.
The Windows `install_smoke` step has a 1800s hard timeout (900s expected budget)
and each VM scenario defaults to a 1200s timeout.

`all` runs scenarios 01–08. Scenario 09 is opt-in because the Evaluation image
ships Microsoft App Installer as a Windows system component:
`Remove-AppxPackage` fails with `0x80070032`, so the "no App Installer" premise
cannot be established there. The no-WinGet fallback is covered by 01a/01b, where
the inbox App Installer 1.21 is rejected as unsigned.

The default install path depends on the image and network: the installer uses
WinGet through the Microsoft Store when the inbox App Installer has a valid
Microsoft `winget.exe`; otherwise it follows the documented compatibility path.
A clean Windows 11 image whose inbox `wsl.exe` is the legacy stub refuses
unattended `wsl --update`; update WSL manually (`wsl --update` from the owning
account) and rerun Setup, or install a current App Installer and retest.

### Store deployment stalls

On some networks the Microsoft Store WSL deployment never leaves
`Started MSStore package execution`: `winget` stays idle with no Store
connections, Setup hits the 30-minute WinGet timeout, records
`stage=unknown`, and leaves `winget` running. The inbox `wsl.exe` stub then
keeps spawning `wsl.exe --update --confirm --prompt-before-exit`, so
`--reset-wsl-recovery --confirm-store-idle` correctly refuses with
`Store/WSL installer processes are active`.

The test procedure used here:

1. Kill `winget` and the hung `wsl --update` children.
2. Install the signed WSL MSI (`test_assets.wsl_msi` in `versions.lock`) and
   verify its Authenticode signature; `wsl --version` must report 3.x.
3. If `--reset-wsl-recovery` still refuses because the runtime is already
   healthy, clear only the stale records with
   `scenarios/10b-manual-reset.ps1`.
4. Rerun Setup. For the default `flashserver_ubuntu` name the distro step
   imports the Ubuntu rootfs directly from the TUNA/USTC mirrors, so it does
   not depend on the Store; only a custom `--distro` uses `wsl --install -d`
   with the 90-second fallback to that rootfs.

## Troubleshooting

- **UAC canceled**: approve the single prompt raised by `New-Environment.ps1` or
  `run-acceptance.ps1`; the per-step scripts must be started from an elevated
  PowerShell.
- **Default Switch not found**: create a switch named `Default Switch`; the harness
  scripts currently hardcode it.
- **PowerShell Direct fails**: confirm the guest is fully booted, the local
  `vagrant` admin exists, and integration services are running.
- **OOBE stops**: attach `vmconnect` and complete language/account/network
  prompts; then re-run the wait script.
- **Store/WinGet unavailable**: record the network/proxy state; the installer
  may use the CLI compatibility path instead of the Store path.
- **Evaluation expired**: rearm or rebuild from the recorded ISO.

## Known limitations

- Test-only VM; `vagrant` password and autologon are intentionally weak.
- Some Hyper-V hosts fail to load the Windows ISO UEFI boot loader on a newly
  created Gen2 VM (`Virtual Machine Boot Summary: The boot loader failed`),
  even with a verified ISO; use `-VhdxPath` with a prepared clean disk, or
  repair/recreate the VM before retrying the ISO.
- Cloning without sysprep duplicates SIDs; acceptable for installer/VM tests,
  not for domain or production use. Use `sysprep /generalize` if required.
- Nested WSL2 depends on host CPU/firmware and Hyper-V configuration.
- The golden VHDX and ISO are large artifacts; keep them outside git.
