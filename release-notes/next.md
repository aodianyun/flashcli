# flashcli 1.1.1.20261207

**Device-aware model resolution, a bundle-ref CLI, and a smaller release surface.**

## Features

- **Device-aware catalog and hardware reporting**: flashserver sends the
  internal `device_id` when resolving a model id, so FlashHub selects the bundle
  that matches this device. The device report adds raw DMI
  vendor/model/serial (vendor+model paired, serial optional); Windows setup
  forwards the Windows host DMI into WSL. These values are outbound-only and
  never exposed by public APIs.
- **Bundle-ref CLI**: `flashcli` takes bundle refs or local paths for
  `run`/`serve`/`pull`/`bundle sync`/`bundle clean`; `models list`/`models show`
  display bundle refs only. Model ids and app management live in
  flashserver/desktop, and the `flashcli app` commands are gone.
- **Smaller release surface**: releases publish only the CLI binaries, Linux
  desktop `.deb` packages, the Windows desktop installer, the
  `flashserver-embed-*` packages, and `sha256sums.txt`. Runtime binaries travel
  inside the packages; the headless `.deb`/installer and portable UI tarball are
  gone. The Linux desktop package replaces the legacy `flashserver` package;
  uninstall the legacy Windows headless installer before installing the desktop
  installer.
- **Installer-only runtime updates**: install the new platform package/installer
  to update the runtime. `flashserver-setup upgrade`/`upgrade-agent` and the
  Agent upgrade endpoint are removed; only `flashcli upgrade` self-updates the
  CLI. Setup requires its bundled payload and fails early when it is missing.

## Fixes

- **Device privacy**: FlashHub errors and logs redact the internal `device_id`
  in both `device_id=` query strings and `/devices/{id}` paths, and successful
  device reports no longer log the full id.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.1.0.20261204...v1.1.1.20261207
