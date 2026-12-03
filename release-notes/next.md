# flashcli <version>

Shared runtime, Linux desktop, and Linux/Windows UI/headless installers.

## Features

- **Shared runtime**: one `flashserver` instance per machine/user with a local
  `flashserver-agent` control API for install/ensure/start/stop/restart/upgrade/
  status/events/logs.
- **Agent progress and compatibility**: phase/percent progress over JSON+SSE,
  real heartbeats, `min_compatible` negotiation, no accidental downgrades, and
  a cross-process operation lock.
- **Linux desktop**: native Ubuntu client, `.deb` and portable package, systemd
  service control, single-instance guard, and `--api-url` for shared runtimes.
- **Linux packages**: amd64 UI/headless and arm64 headless `.deb` plus embed
  packages, built on the Ubuntu 22.04 baseline.
- **Windows installers**: mutually exclusive UI and headless installers, both
  configuring the shared WSL runtime and control agent, plus a host-embed zip.
- **Host embedding**: versionless embed packages with optional `install-ui`
  helpers let an application installer reuse the shared runtime.

## Fixes

- Linux packages install the bundled `flashcli-bundle` source and run as the
  dedicated `flashserver` service user.
- Setup repairs/upgrades reuse the installed payload and refuse silent
  downgrades.
- The control endpoint is loopback-only, rejects cross-origin requests, and has
  configurable file permissions.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/vPREV...v<version>
