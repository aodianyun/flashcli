# flashcli <version>

<one-line overview; replace before publishing>

## Features

- **Shared runtime**: one `flashserver` instance per machine/user with a local
  `flashserver-agent` control API for ensure/start/stop/restart/status/events.
- **Linux desktop**: native Ubuntu client, `.deb` and portable package, systemd
  service control, and `--api-url` for shared runtimes.
- **Windows installers**: UI and headless installers both configure the shared
  WSL runtime and control agent.
- **Host embedding**: versionless embed packages let an application installer
  reuse the shared runtime and optionally add the desktop client.

## Fixes

- <only behavior broken in the previous published release>

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/vPREV...v<version>
