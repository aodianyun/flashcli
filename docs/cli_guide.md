# flashcli command guide

**English** · [简体中文](cli_guide.zh-CN.md)

`flashcli` is the host CLI for FlashRT Model Bundles. Bundle refs are either a FlashHub ref (`flashcli-bundle/<name>:<version>[@variant]`) or a local bundle directory containing `flashcli-bundle.json`.

Run `flashcli <command> --help` for the exact flags of a command. For `run`/`serve`, use `flashcli <command> <ref> --help` for the bundle-declared options.

## Command map

| Command | Purpose |
|---------|---------|
| `flashcli run <ref>` | Run a bundle once. Host flags: `--checkpoint`, `--mtp-checkpoint`, `--quiet`/`-q`, `--no-auto-install`, `--help`. |
| `flashcli serve <ref>` | Serve a bundle over HTTP. Same host flags plus bundle-declared serve options such as `--port`. |
| `flashcli pull <ref>` | Download a bundle tree, prepare its runtime, and download weights. |
| `flashcli bundle validate [path]` | Validate a local bundle manifest and declared serve methods. `--json`, `--execution-only`, `--skip-abi-probe`, `--skip-static-serve`. |
| `flashcli bundle sync <ref>` | Pre-fetch a FlashHub bundle tree and prepare its runtime (no weights). |
| `flashcli bundle install <path>` | Install a local bundle's Python dependencies into its venv. |
| `flashcli bundle clean [ref]` | Remove cached runtimes; `--runtime-cache` removes only the ref's derived runtime cache (or all derived caches without a ref); `--all` also removes the ref's bundle, weights, and derived cache, or resets all bundle data. `--orphans`, `--yes`. |
| `flashcli models list` | List cached bundles with bundle/runtime/weights and derived runtime-cache disk usage. |
| `flashcli models show [ref]` | Show a cached bundle, runtime env, paths, and runtime-cache stats; without a ref, list cached bundles. |
| `flashcli cache clean` | Remove shared caches (downloads, base Python, uv/m314dl). Model data is handled by `bundle clean`; stale/other-device model data is cleaned by flashserver/API. `--yes`. |
| `flashcli cache prune` | Prune unused uv cache entries. |
| `flashcli doctor` | Probe host capabilities and the accelerator env-key, grouped into host/accelerator/checks/warnings/mirror/tools sections (warnings only when present); only vendor-applicable checks are probed, and report the full user home and FlashCLI data home as display-path anchors. `--verbose` shows probe details, `--json` is structured, `--python-abi` overrides the ABI suffix. |
| `flashcli du` | Show unique disk usage for bundles, models, runtimes, and caches, plus the informational `runtime_cache` rollup (already included in `models`). |
| `flashcli upgrade` | Replace the running standalone CLI and the `flashcli_bundle-*.whl` in its own install directory; old releases without a wheel fall back to binary-only + `install.env`. `--check`, `--version`, `--base-url`, `--url`, `--sha256`, `--target`, `--insecure`. |
| `flashcli uninstall` | Uninstall the standalone CLI (program, wheel, marker, PATH entry/symlink) while keeping model, bundle, and runtime data. Interactive confirmation is required by default; `-y`/`--yes` skips it for scripts. |
| `flashcli purge` | Run uninstall and remove all flashcli data under the installation data home. Interactive confirmation is required by default; `-y`/`--yes` skips it for scripts. |
| `flashcli version` | Print the CLI version. |
| `flashcli completion <shell>` | Generate a shell completion script. Kept out of `flashcli -h`. |
| `flashcli help [command]` | Cobra's built-in help. |

`weights pull` was removed: use `flashcli pull <ref>` (local paths are accepted) for the single shared pull pipeline.

## Human-readable paths and confirmation

Human CLI status, path results, and desktop log views abbreviate absolute paths below the operating-system user home with `~` (for example `~/.flashcli/runtimes/...` on Linux or `~\AppData\Local\flashcli\runtimes\...` on Windows). JSON/API values, file operations, raw log files, and exported diagnostic logs retain full paths. `flashcli doctor --json` reports full `home` and `flashcli_home` fields so abbreviated paths can be resolved.

`uninstall` and `purge` ask for confirmation. Only `y`/`Y` proceeds; Enter, `n`, or any other answer prints `Aborted` and leaves everything intact with exit code 0. With no input (non-interactive EOF), the command fails with exit code 1 and suggests `--yes`. The flag skips only the prompt: marker validation, legacy-install refusal, and purge path-safety checks still run before any removal.

## Platform notes

Releases publish `flashcli-windows-amd64.exe`, the Linux binaries, and a versioned `flashcli_bundle-*.whl`. The standalone CLI uses one install root (default `%LOCALAPPDATA%\flashcli` on Windows, `~/.flashcli` on Linux) with the program and wheel in `bin/` and data below the same root. `install.ps1` / `install.sh` accept `-InstallDir`/`-HomeDir` and `--dir`/`--home`; only the standalone CLI enters PATH. `flashcli upgrade` verifies `sha256sums.txt` and replaces binary + wheel together (Windows uses a `.old` backup). A source build with `go build -o flashcli.exe ./cmd/flashcli` also works. Python bundles use the selected `...-windows-x86_64-py{PY}` runtime cell with `.pyd` native extensions and a bundle venv interpreter at `venv\Scripts\python.exe`; bundle validation rejects `.so` in Windows cells (the runtime loader keeps a compatibility fallback for already-published PE images that kept `.so` filenames). `run`/`serve` execute `python -m flashcli_bundle.infer` through a child process and propagate its exit code. A standalone Windows CLI resolves `flashcli-bundle[infer]` from `FLASHCLI_BUNDLE_PIP_SPEC`, a local checkout, a `flashcli_bundle-*.whl` beside the exe or under `%FLASHCLI_HOME%\lib`, then the git fallback. Existing bundle venvs only reinstall `flashcli-bundle[infer]` when `CACHE_SCHEMA_VERSION` is below the host's `RequiredCacheSchema`. Windows `native-exec`/`native-abi` bundles fail closed (not supported in this version).

flashserver/desktop packages no longer bundle `flashcli`; flashserver starts model children with the internal `flashserver modelserve <bundle-ref> ...` entry. WSL follows the same approach: `/usr/bin/flashserver` with support files in `/usr/lib/flashserver`.

## Shell completion

`completion` is generated by Cobra and intentionally hidden from top-level help. It is still available:

```bash
source <(flashcli completion bash)          # bash, current shell
flashcli completion zsh > "${fpath[1]}/_flashcli"
flashcli completion fish > ~/.config/fish/completions/flashcli.fish
flashcli completion powershell | Out-String | Invoke-Expression
```

## `run` and `serve`

The ref must be the first non-flag argument:

```bash
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0 --prompt "hi"
flashcli serve flashcli-bundle/qwen3_8b_nvfp4:1.0.0 --port 8000
```

Host options (`--checkpoint`, `--mtp-checkpoint`, `--quiet`, `--no-auto-install`) are peeled before the bundle sees argv. `--checkpoint` reads weights from a local path instead of the cache. `--help` resolves only the bundle manifest, so it does not download the bundle tree, weights, or runtime.

`bundle install` applies the selected v4 environment overlay before creating the venv. `bundle sync` prepares the runtime but never downloads weights; use `pull` or `run`/`serve` when weights are needed.

## Exit codes

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | Command failed (validation, IO, user abort, missing asset, ...) |
| `2` | Host environment problem (missing GPU/runtime/tooling) |

Errors are written to stderr. Use `--quiet`/`-q` where supported to suppress progress output.

## Environment

See [environment.md](environment.md) for `FLASHCLI_HOME`, mirror selection, `FLASHCLI_RUNTIME_ENV_KEY`, `FLASHCLI_SKIP_PREFLIGHT`, and the other host switches. `flashcli doctor --json` emits the same host summary used by packaging scripts.
