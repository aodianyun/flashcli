# flashcli 1.1.0.20261204

Shared runtime and control agent, a native Linux desktop, and Linux/Windows
UI/headless installers.

## Features

- **Shared runtime**: one `flashserver` instance per machine/user with a local
  `flashserver-agent` control API for install/ensure/start/stop/restart/upgrade/
  status/events/logs. Mutations take a cross-process lock.
- **Agent progress and compatibility**: phase/percent progress over JSON+SSE,
  real heartbeats, `min_compatible` negotiation, no accidental downgrades, and
  an explicit `REBOOT_REQUIRED` result when Windows must restart.
- **Linux desktop**: native Ubuntu client, `.deb` and portable package, systemd
  service control, single-instance guard, and `--api-url` for shared runtimes.
- **Linux packages**: amd64 UI/headless and arm64 UI/headless `.deb` plus embed
  packages, built on the Ubuntu 22.04 baseline. Packages install the bundled
  `flashcli-bundle` source and run as the dedicated `flashserver` service user.
- **Windows installers**: mutually exclusive UI and headless installers, both
  configuring the shared WSL runtime and control agent, plus a host-embed zip.
- **Host embedding**: versionless embed packages and a host-side control client
  let an application installer reuse the shared runtime instead of bundling one.
- **App manifests**: `model.bundles[].bundle` accepts `[namespace/]name[:version]`
  model refs, resolves them through FlashHub to the concrete bundle ref, and
  keeps legacy bundle refs working.

## Fixes

- **GPU preflight**: use the same WSL `/usr/lib/wsl/lib/nvidia-smi` fallback as
  the status page, so models select the matching CUDA cell instead of `cpu`.
- **Install failures**: show the failing command and last output lines instead
  of only `exit 127`.
- **Linux package**: declare `pkexec`, CJK fonts, `xdg-utils`, and `systemd`
  dependencies so a clean Ubuntu install does not show tofu or missing-tool
  errors.
- **Python provisioning**: fall back to the upstream python-build-standalone
  release (SHA256SUMS verified) when the FlashHub mirror is unavailable.
- **Host preflight**: inspect ELF version needs in-process, so a missing
  `binutils` package, a failed `apt-get update`, or WSL clock drift no longer
  blocks model preload.
- **Linux setup**: detect a host without systemd, install without a service, and
  print a prominent manual-start banner instead of leaving the user with a
  silent no-service install.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.0.13.20261202...v1.1.0.20261204
