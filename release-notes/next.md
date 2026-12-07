# flashcli 1.1.0.20261204

**Shared runtime and control agent**, a native Linux desktop, and
Linux/Windows UI/headless installers.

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
  `flashcli-bundle` wheel and run as the dedicated `flashserver` service user.
- **Windows installers**: mutually exclusive UI and headless installers, both
  configuring the shared WSL runtime and control agent, plus a host-embed zip.
- **Host embedding**: versionless embed packages and the documented loopback
  control API let an application installer reuse the shared runtime instead of
  bundling one.
- **App manifests**: `model.bundles[].model` is the canonical
  `namespace/name[:version]` model ref; `bundle` stays as a deprecated alias
  with identical semantics. Both resolve through the FlashHub model endpoint to
  a concrete bundle ref, and an unresolvable or bare value is an error (no
  search, guessing, or legacy bundle-ref pass-through).
- **Model alias cache**: the gateway and app installs share one model -> bundle
  ref cache, scoped and invalidated by the internal `device_id`.
- **Download feedback**: weight downloads show a windowed transfer rate plus
  aggregated file/byte progress in the CLI, job events, and the desktop status
  card.
- **Bundle-ref CLI**: `flashcli` is a bundle dev/test tool again. `run`, `serve`,
  `pull`, `bundle sync`, and `bundle clean` take bundle refs or local paths;
  model ids and app management live only in flashserver/desktop, so the CLI no
  longer resolves model ids or exposes app commands.
- **Device reporting**: flashserver reports the device with DMI
  vendor/model/serial; Windows-managed WSL passes the Windows values into the
  service, and direct WSL/Linux reads its local DMI. The internal `device_id`
  still selects the device catalog and is redacted from errors/logs and never
  returned by a public API.

## Fixes

- **OpenAI error contract**: every `/v1` error now returns the top-level
  `{"error": ...}` envelope with `X-Request-ID`; malformed requests return `400`
  (`invalid_json`) instead of `422`, a busy inference slot returns `429`
  (`rate_limit_exceeded` + `Retry-After`) so SDKs retry instead of raising an
  internal error, and `500` bodies never leak exception text.
- **GPU preflight**: use the same WSL `/usr/lib/wsl/lib/nvidia-smi` fallback as
  the status page, so models select the matching CUDA cell instead of `cpu`.
- **Install failures**: show the failing command and last output lines instead
  of only `exit 127`.
- **Clearer errors**: downloads classify the real cause (disk full, permission
  denied, DNS/timeout, connection reset, HTTP 401/403/404/429/5xx) and suggest
  the fix; large weight downloads check free space first, and the desktop shows
  one concise error line with the full detail in the log.
- **Port conflicts**: the Linux installer picks a free loopback API port when
  `8790` is taken, records it in world-readable `/etc/flashserver/api-url`, and
  the desktop reads that file. The agent's `--api-url` now follows the selected
  port too (it used to keep the pre-selection default). A bind failure names the
  port and the fix, and the install health check prints the service log tail
  instead of just timing out.
- **Packaged bundle install**: ship a prebuilt `flashcli-bundle` wheel instead of
  a source tree, so creating a bundle venv no longer fails with
  `could not create 'src/flashcli_bundle.egg-info': Permission denied` under the
  root-owned `/usr/local/share/flashcli`.
- **Linux package**: declare `pkexec`, CJK fonts, `xdg-utils`, and `systemd`
  dependencies so a clean Ubuntu install does not show tofu or missing-tool
  errors.
- **Python provisioning**: fetch python-build-standalone from the Gitee tools
  mirror when domestic mirrors are on and from the upstream GitHub release
  otherwise (SHA256SUMS verified), falling back to the other source. No more
  FlashHub dependency.
- **Host preflight**: inspect ELF version needs in-process, so a missing
  `binutils` package, a failed `apt-get update`, or WSL clock drift no longer
  blocks model preload.
- **Linux setup**: detect a host without systemd, install without a service, and
  print a prominent manual-start banner instead of leaving the user with a
  silent no-service install.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.0.13.20261202...v1.1.0.20261204
