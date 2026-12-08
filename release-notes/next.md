# flashcli 1.1.2.20261208

**Device diagnostics, predictable single-slot inference, cleaner logs, and reliable installer checksums.**

## Features

- **Device info dialog**: Settings > About > Device info shows `device_id`, `gpu_model` and the exact FlashHub device-report fields (device name, client version, optional DMI hardware) from the loopback-only `GET /api/v1/device-info`. Remote callers get `403`; inference requests and responses still never carry these values.
- **Single-slot inference queue**: a Python engine with `serve.concurrency == 1` queues extra requests FIFO at the gateway (bounded by `queue_max`, default 64) instead of returning 429 immediately. `serve.concurrency > 1` bypasses the host queue and is admitted by the bundle's serve gate.
- **Log search and format**: the desktop Logs page has a case-insensitive search box. Every daemon line uses one timestamp prefix, and API lines use key=value fields (`host`, `method`, `status`, `path`, `duration`, `bytes`, `body`, `resp`).
- **Linux launcher icon**: the desktop window sets the Wayland `app_id`, and the `.deb` depends on the icon theme/cache tools so the launcher and dock use the installed icon.

## Fixes

- **Log clear**: clearing the server log then navigating away and back no longer restores the cleared lines; the `since` filter is applied to the in-memory ring.
- **App install polling**: the desktop no longer probes `/status` for an uninstalled app or while a desktop job is already reporting progress, removing repeated expected 404s.
- **Model log polling**: serve logs are refreshed only while the model is active; a missing log no longer produces a 404 every second.
- **Desktop layout and cursor**: action buttons use consistent sizes, constrained panes/table columns stay inside narrow and high-DPI windows, and the OS cursor stays visible while it is over the window.
- **Installer checksums**: `install.sh` and `install_linux.sh` accept binary-mode `sha256sum` lines (`hash *name`), and release/build manifests are normalized, so a Windows-built manifest no longer fails installation because the asset is "not listed in sha256sums.txt".

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.1.1.20261207...v1.1.2.20261208
