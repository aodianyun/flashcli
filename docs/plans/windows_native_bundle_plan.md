# Windows-native bundle support assessment

<p align="right"><strong>English</strong> · <a href="windows_native_bundle_plan.zh-CN.md">简体中文</a></p>

Status: **Native Windows full stack implemented on branch
`docs/windows-native-bundle-assessment` (2026-12-18; see section 12), with
clean-VM install smoke and native Windows gateway/scheduler tests now passing;
the review follow-ups listed in section 12 are fixed on this branch.**
A real model-request E2E through the native `flashserver` daemon and a native
desktop UI Automation target remain open (section 12).
Python infer (`entry.kind = python`) is the supported Windows inference path
(section 10); native-abi/native-exec Windows support remains deferred and fails
closed (section 8). The Windows-native `flashserver` daemon, Agent, Setup,
desktop mode, and dual native/WSL installers now exist; the Windows + WSL
flavor remains an explicit alternative. Sections 1–7 remain the native-lane
reference.

> Historical note: checklist rows below that mention Python `detect_gpu`,
> `detect_gpu_or_raise`, `runtime/detect.py` probing, or Python runtime-key
> scoring record the original delivery context. Those helpers have been
> removed; GPU probing and runtime-cell selection are owned by the Go host.
> Current contracts are in [architecture.md](../architecture.md) and
> [module_layers.md](../module_layers.md).

Scope (revised): **Windows-native is the default Windows delivery** and must
not probe or invoke WSL. Python bundles (`entry.kind = python`) remain the
supported execution path; sections 1–7 are retained as the reference for the
**deferred** experimental native lanes (`native-abi` / `native-exec`). The
Windows + WSL installer/runtime is the opt-in legacy flavor.

## 1. Conclusion

Running a Windows-native bundle is currently blocked before inference starts:

1. **The Go CLI does not build for Windows.** `GOOS=windows GOARCH=amd64 go
   build ./cmd/flashcli` fails in `go/internal/nativeabi` and
   `go/internal/cuda` because `purego v0.9.0` has no `Dlopen`/`Dlclose`/`RTLD_*`
   on Windows. There is also no published Windows `flashcli` CLI asset
   (`scripts/build_go.sh` defaults to Linux targets; `scripts/release_go.sh`
   deliberately copies only Linux CLI binaries).
2. **The native-abi loader is Unix-only.** `nativeabi.Open` / `OpenSession`
   call `purego.Dlopen` directly. Windows needs `LoadLibraryExW`,
   `GetProcAddress`, `FreeLibrary`, a DLL search directory for
   `runtime/<cell>/substrate/`, and canonical DLL names because Windows import
   tables resolve by DLL base name.
3. **The native-exec host has three Windows defects.** `argv[0]` is considered
   absolute when it contains `/` (wrong for Windows drive/UNC paths and
   backslash paths); HTTP serve shutdown calls `Process.Signal(os.Interrupt)`
   which Windows does not support; and manifest `cwd` validation only accepts
   `/`-prefixed paths.
4. **Artifact validation is `.so`-only.** Go `internal/native`, `host.PreflightBundle`,
   and Python `flashcli_bundle/native_naming.py` + `native_validate.py` do not
   recognize `.dll` or `substrate/*.dll`; `flashcli bundle validate` rejects a
   native-abi Windows cell and preflight does not validate it.
5. **Bundle/build/pack scripts are Linux-only** (`.so` staging, `uname` mapping
   `MINGW*` to `win` instead of `windows`, `ldd`, Linux Go binary for the
   bundle-owned native-exec server, `.so` deletion in `pack_bundle.sh`).

What already works or is mostly portable:

- Weights store/download (`weights`, `m314dl` has Windows assets), FlashHub
  bundle sync (`flashhub.SyncBundle`), cache paths, and post-pull tokenizer
  download are path-separator aware and do not require symlinks for the bundle/
  weights path.
- GPU environment-key detection works through the Windows `nvidia-smi` fallback:
  `gpu/nvml_windows.go` intentionally returns unavailable, `gpu.Probe` calls
  `nvidia-smi`, `gpu.ParseCUDAVersion` handles `CUDA UMD Version:`, and
  `preflight.HostEnvKey` produces `sm<SM>-cu<CUDA>-windows-x86_64` (native-only
  keys have no `-pyNNN` suffix). NVML in-process telemetry is optional for CLI.
- Native-only bundles need no Python venv: `Manifest.NeedsPythonVenv()` is false,
  `runNativeExec` / `runNativeSession` skip venv creation, and `host.Pull`
  skips the venv step.
- The `frt_model_runtime_v1` struct layout (`V1BaseSize == 128` on 64-bit) is
  compatible with Windows amd64/arm64 if FlashRT exports C symbols with the same
  ABI (use `extern "C"` / `__declspec(dllexport)`; default x64/arm64 calling
  convention). `purego.RegisterLibFunc` supports Windows amd64/arm64; only the
  loader calls need a Windows implementation.

## 2. Host changes

### 2.1 Make the Windows CLI buildable and distributable

| Area | Current code | Required change |
|---|---|---|
| Dynamic loader abstraction | `go/internal/nativeabi/nativeabi.go` (`Open`, `Close`, `resolveGlob`), `go/internal/nativeabi/session.go` (`OpenSession`, `Close`, `providerErr`), `go/internal/cuda/cuda.go` (`loadable`, `loadableBare`) | Add a small build-tagged loader package (or platform files) exposing `Open(path, global) (handle, error)` and `Close(handle) error`. Unix keeps `purego.Dlopen(..., RTLD_NOW\|RTLD_GLOBAL)` / `purego.Dlclose`. Windows uses `LoadLibraryExW(path, 0, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR\|LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)` (or equivalent) plus `GetProcAddress` via `purego.RegisterLibFunc` and `FreeLibrary`. |
| CUDA package on Windows | `go/internal/cuda/cuda.go` uses `LD_LIBRARY_PATH`, `.so.N` names, and Unix symlinks | Keep the package compiling on Windows (loader split or build-tagged Unix-only `loadable`); do not run Unix CUDA userland logic on Windows. If Windows CUDA DLL provisioning is required, add a separate Windows implementation. |
| Windows CLI asset | `scripts/build_go.sh` default targets `linux/amd64 linux/arm64`; `scripts/release_go.sh` skips non-Linux CLI assets; `selfupdate.AssetName` has no `.exe`; `selfupdate.Replace` renames over a running `.exe` | Either document local `go build -o flashcli.exe ./cmd/flashcli` as the supported developer path, or ship `flashcli-windows-amd64.exe` (add Windows target, release staging, checksum, install instructions). For `flashcli upgrade` on Windows, handle `.exe` asset naming and Windows' inability to replace a running executable (helper process / rename-and-restart or refuse with a clear message). |
| Install path | `install.sh` is POSIX shell only | State that Windows CLI use is source-build or a separate Windows binary distribution; do not assume `install.sh`. |

The mandatory check is `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli`
(and arm64 only if claimed supported); today it fails with `undefined:
purego.Dlopen` in `internal/cuda` and `internal/nativeabi`.

### 2.2 Native-abi loading on Windows

1. **Loader/search path.** Load `preload` in order, then the session/producer
   DLL. Because `substrate/` is not on the normal Windows search path, add the
   runtime directory with `SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)`
   + `AddDllDirectory(runtimeDir)` (or `SetDllDirectory`) and load with
   `LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR`. For a `native-exec` child process, put
   the runtime directory on the child's `PATH` or place DLLs next to the `.exe`;
   the executable's own directory is searched, `substrate/` is not.
2. **DLL base-name resolution.** On Linux `RTLD_GLOBAL` lets a later library
   resolve symbols from preloaded libraries regardless of filename. On Windows
   import tables reference a DLL base name (for example `flashrt_exec.dll`). A
   tagged artifact such as `libflashrt_exec-<abi>-<env>.dll` will not satisfy an
   import of `flashrt_exec.dll` just because it was preloaded. Define Windows
   packaging so DLL files in `substrate/` use the canonical import base names
   (for example `flashrt_exec.dll`, `flashrt_runtime.dll`,
   `flashrt_fa2_raw.dll`, `flashrt_cpp_<model>.dll`,
   `capsule_nexus_flashrt.dll`), or ship exact alias copies. If tagged names are
   kept for Windows, the build must match imports/aliases explicitly.
3. **Globs and placeholders.** `resolveGlob` substitutes `{runtime_dir}` (which
   contains Windows backslashes) and then calls `filepath.Glob`; normalize the
   resolved pattern with `filepath.FromSlash` (and clean mixed separators) and
   ensure patterns match Windows DLL names. Manifest environment overlays must
   supply `.dll` globs; do not hardcode extension rewriting in the host beyond
   the platform loader.
4. **Single-exec/session guard.** `loadedExec` keys by path and checks basename
   containing `libflashrt_exec`; also cover `flashrt_exec.dll` and normalize
   Windows paths case-insensitively. Keep the one-session-per-process rule.
5. **ABI/probing.** `OpenSession` and `Open` call `purego.RegisterLibFunc`, which
   resolves symbols through `GetProcAddress` on Windows and supports amd64/
   arm64. Keep the struct mirrors/`V1BaseSize` probe; add a Windows compile/run
   test asserting `V1BaseSize == 128`. Ensure FlashRT exports the factory/
   session symbols as C symbols (no C++ name mangling).
6. **Hardcoded provider error cleanup.** `providerErr` in `session.go` hardcodes
   `frt_pi05_native_open_last_error`, which is model-specific host code (a
   pre-existing architecture violation) and also reloads the producer with
   `purego.Dlopen`. Replace it with a generic error path (or drop the model
   symbol) while touching the loader.
7. **Host ABI and CUDA gates.** `host.PreflightBundle` calls
   `hostabi.Ensure` for recognized native artifacts. `hostabi` parses ELF
   `GLIBC_*`/`GLIBCXX_*` only and must be skipped on Windows (or replaced by an
   explicit PE import check if desired). Do not feed `.dll` files into the ELF
   parser. Native-only runs pass `venvPython == ""`, so `cuda.Ensure` is already
   skipped; decide whether Windows bundles ship CUDA runtime DLLs in
   `substrate/` (recommended: self-contained) or require an installed CUDA
   Toolkit, and document it.

### 2.3 Native-exec process handling on Windows

1. **`argv[0]` resolution.** In `go/internal/nativeexec/nativeexec.go` `Start`,
   replace `!strings.ContainsRune(argv[0], '/')` with `filepath.IsAbs` plus
   relative join against the bundle root; normalize `/` to `\` on Windows.
   Windows manifests must name the executable with `.exe` (for example
   `{runtime_dir}/bin/pi05_exec_server.exe`); validate or resolve `.exe` lookup
   explicitly. Do not call Unix `chmod`-style `ensureExecutable` on Windows
   (build-tag no-op is fine).
2. **Manifest `cwd` validation.** Go `manifest.validateNativeExec` and Python
   `_validate_native_exec_native` reject absolute paths unless they start with
   `/`. Accept platform-agnostic absolute paths (Windows drive `C:\...`, UNC
   `\\server\share`, rooted `/...`) or validate only "bundle" plus absolute
   forms; keep parity between both validators.
3. **Shutdown and signals.** `nativeexec.Close` for HTTP transport calls
   `cmd.Process.Signal(os.Interrupt)`, which fails on Windows; it then waits the
   full shutdown timeout and kills only the direct child. Define a Windows stop
   path: spawn in a new process/console group and send `CTRL_BREAK_EVENT` (or
   use a bundle-declared graceful HTTP shutdown if added), wait
   `shutdown_timeout_sec`, then `TerminateProcess`. Use a Job Object with
   `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` (or equivalent tree termination) so
   child processes are not orphaned. The stdio path (send `shutdown`, close
   stdin) is portable; still terminate the whole tree on timeout.
4. **Serve signals.** `waitForSignal` / `waitForSignalOrError` register
   `syscall.SIGINT, SIGTERM`; on Windows only `os.Interrupt` (Ctrl+C) is
   delivered. Keep Ctrl+C supported and make the contract explicitly say
   `SIGTERM` is Unix-only (or map console close events where practical).
5. **Mostly portable pieces.** NDJSON stdio framing, HTTP transport, env/Windows
   path values in `FLASHCLI_*`, `cmd.Dir` bundle root, and JSON payloads need no
   format change. Verify `\r\n` line endings are trimmed by the existing
   `strings.TrimSpace` / JSON decoder; add a Windows fixture test.

### 2.4 Environment-key selection and validation

1. **Use `windows` as the env-key OS segment.** `preflight.HostEnvKey` uses
   `runtime.GOOS`, so the host key is `sm<SM>-cu<CUDA>-windows-x86_64` (no
   `-pyNNN` for native-only). Exact key comparison is literal; `win32` is only
   aliased in `match.os` (`preflight.matchHost`), not in exact keys or
   `ScoreEnvKeyMatch`. Make `windows` canonical in bundle manifests, build
   scripts, and docs; optionally normalize `win32`/`windows` consistently in
   `ParseEnvKey`/scoring if bundles are expected to use either.
2. **Native-only fallback matches.** `manifest/env_fallback.go`
   (`validateEnvironmentFallbacks`) and `preflight.matchHost` require a
   non-empty `python_abi` dimension in every `match` block, so a native-only
   bundle cannot use fallback matching (exact environment key works). Allow
   native-only environments to omit `python_abi` (match host's empty Python
   minor) if fallback declarations are supported for them.
3. **Recognize Windows artifacts.** Update both host implementations:
   - Go `go/internal/native/native.go`: extend extension scanning beyond `.so`
     (`.dll` for native-only libraries; `.pyd` if Python Windows extensions are
     in scope), including `substrate/*.dll`; update `ParseFilename`,
     `ValidateRuntimeCell`, `HasNativeArtifacts`, `DiscoverModuleBases`,
     `NativeSOPaths`, and `ProbeRuntimeABI` (only probe Python-tagged `.pyd`
     on a matching platform; never probe raw native-only `.dll` as a Python
     extension).
   - `go/internal/host/bundle.go`: `PreflightBundle` message/`hasSubstrateSO`
     must recognize `.dll`; skip ELF `hostabi` on Windows.
   - `go/internal/cli/root.go` (`bundle validate`) will then accept Windows
     native-abi cells instead of failing "has no recognized native .so
     artifacts". Decide whether a cell's extension must match its OS env-key
     segment (`windows` -> `.dll`, Linux/macOS -> `.so`) or either is accepted;
     rejecting mismatched artifacts gives better diagnostics.
   - Python mirror `flashcli-bundle/src/flashcli_bundle/native_naming.py` and
     `native_validate.py` must match Go validation and naming for parity
     (`native_host_abi.py` is ELF-only; skip it on Windows; `runtime/detect.py`
     currently raises "Unsupported OS" for non-Linux in `detect_gpu_or_raise`
     — update if any Windows tooling calls it).
4. **Doctor/package env key.** `doctor.ReportHostWithPython` always appends the
   host Python ABI (`python3`/`python`) and the optional check reports `[ok]`
   even when not found; on Windows this prints `...-py312`, which does not match
   native-only cells (`host.ResolveEnvKey` uses `Manifest.PythonABIOrEmpty()`,
   so `run`/`serve` selects the correct key). Add a native/no-Python mode or
   make `doctor` clearly label the Python-ABI suffix; `pack_bundle.sh
   --env-key-from-host` defaults `PYTHON_ABI=312` and must not add `-py312` to
   native-only Windows cells.
5. **Local Windows paths (hardening).** `ref.Parse` marks Windows paths such as
   `C:\bundles\x` as local, but its `Name` split uses `/`; `models show` /
   cache helpers can derive a different local id than `run`. Test and fix
   local-path parsing for drive/UNC paths and backslashes; this is not an
   inference blocker if local `run` is given the path directly.

### 2.5 GPU/runtime notes specific to Windows native runs

- `gpu/nvml_windows.go` returns "NVML probe unavailable"; `gpu.ProbeHost`
  falls back to `nvidia-smi`. `SMIPath` looks on `PATH` and at
  `C:\Windows\System32\nvidia-smi.exe` (hardcoded system drive; consider
  `%SystemRoot%`). If `nvidia-smi` is found, `preflight` yields the correct
  Windows GPU cell; otherwise run fails with the existing "No supported GPU"
  error unless `FLASHCLI_SKIP_PREFLIGHT=1` / explicit
  `FLASHCLI_RUNTIME_ENV_KEY` is used.
- AMD probes return nil on non-Linux (`gpu/amd.go`); Windows AMD is out of
  scope for this assessment (NVIDIA/CUDA only).
- `cuda.Ensure` is not called for native-only runs; there is no Windows
  equivalent of `LD_LIBRARY_PATH`/compat symlinks. The Windows FlashRT runtime
  must either bundle its CUDA runtime DLLs (`cudart`, `cublas`, etc.) in the
  runtime cell or the deployment must install a matching CUDA Toolkit and expose
  its DLL directory. Document the chosen rule in the bundle standard.
- `postpull.DefaultPaligemmaPath` uses `~/.cache/flash_rt/...` on Windows too;
  it works as a normal path, but confirm that is the intended cache location
  (or switch to a Windows-appropriate default consistently).

## 3. Bundle, build, and packaging changes

### 3.1 Bundle manifest (example: `pi05_libero_nexus`)

Add a Windows environment alongside the Linux cell in a v4 manifest:

- `environments.<key>` with `<key>` using canonical `windows` OS segment, for
  example `sm120-cu130-windows-x86_64` and
  `runtime: "runtime/sm120-cu130-windows-x86_64"`.
- An environment-level `entry` override (v4 recursively merges
  `defaults.entry` with the environment overlay) for the Windows native spec:
  - `native.library` / `native.session_library` / `native.preload` globs point
    to `.dll` files with canonical Windows import names (not `.so`).
  - For `native-exec`, `native.command` points to the `.exe` server (for
    example `{runtime_dir}/bin/pi05_exec_server.exe`); the bundle ships the
    Windows-built server.
- Keep the Linux `.so` environment untouched; no model-specific host code is
  added. The host only needs generic Windows loader/extension support.

### 3.2 Build and pack pipeline

Current scripts and bundle build code are Linux-specific and need Windows work
(separate from host changes, but required to produce a runnable Windows bundle):

- `bundles/pi05_libero_nexus/_bundle_build.sh`: `detect_platform` maps
  `MINGW*|MSYS*|CYGWIN*` to `win`; this must be `windows` (or require an
  explicit `--os windows`), otherwise the generated key never matches the host.
  Staging hardcodes `libflashrt_exec.so`, `libflashrt_cpp_pi05_c.so`,
  `libcapsule_nexus_flashrt.so`, `libflashrt_runtime.so`,
  `libflashrt_fa2_raw.so`, `ldd`, and builds the native-exec server for the
  build host. Add a Windows build/stage path producing `.dll` + `.exe` (and
  the matching manifest overlay).
- `bundles/pi05_libero_nexus/native_exec/abi.go` also uses
  `purego.Dlopen` and therefore does not compile with `GOOS=windows`; update
  that bundle-owned driver to use the same Windows loader approach (or a
  bundle-local Windows loader) and build `pi05_exec_server.exe`.
- Windows DLL exports/imports: FlashRT/FlashRT-Nexus CMake targets must export
  the required C symbols and produce DLL names matching the manifest globs and
  import tables; link against the Windows CUDA runtime DLLs or bundle them.
- `scripts/lib/native_naming.sh` (`native_so_filename`, tags) and
  `scripts/pack_bundle.sh` (hardcoded `OS_NAME=linux`, `find ... -name '*.so'
  -delete`, `.so` ABI verification/listing), `scripts/generate_runtime_manifest.py`
  (`*.so`), `scripts/lib/verify_native_matrix.sh`/`verify_native_abi.sh` assume
  `.so`/ELF/Linux. Add extension-aware Windows handling, preserving `.dll` and
  `.exe` files in the publish tree and verifying the Windows cell/key.
- `scripts/lib/probe_native_abi.sh`, `verify_native_abi.sh`, and
  `native_validate` probe Python extension ABIs with `importlib`; Python
  packages/extensions on Windows are a separate scope. For native-only Windows
  cells there is no `-pyNNN` tag and no Python importlib probe.

## 4. Contract, docs, and tests

### 4.1 Authoritative docs to update

Update English and `.zh-CN.md` mirrors in the same change as the
implementation:

- `docs/bundle_execution_abi.md`: Windows artifact names/extension (`.dll` for
  native-abi substrate, `.pyd` only if Python Windows extensions are added),
  DLL search/dependency/import-name rules, `LoadLibrary` ABI/export rules,
  Windows native-exec executable + stop/signal contract, and `cwd` absolute
  paths.
- `docs/bundle_publish_standard.md`: Windows env-key OS segment (`windows`),
  Windows runtime cell layout/naming, allowed extensions per OS, and build
  provenance unchanged.
- `docs/runtime_matrix.md` / `docs/model_bundle_standard.md`: where `.so`/
  `linux-x86_64` is listed as the matrix; document Windows cells or state the
  new support matrix.
- `docs/cli_guide.md`, `docs/environment.md`, `docs/release_assets.md`, and
  `docs/installer_usage.md` if a Windows CLI binary/install/upgrade path is
  shipped; document `FLASHCLI_RUNTIME_ENV_KEY` behavior and Windows cache paths
  where relevant.
- Add this plan to `docs/README.md` and `docs/README.zh-CN.md`.

### 4.2 Required tests and acceptance gates

| Test | What it proves |
|---|---|
| `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli` (and `./...` as applicable) in the gate/CI | The CLI actually compiles for Windows; catches future Unix-only `purego`/`syscall` usage. |
| Windows `native-exec` e2e with a fixture `.exe` (stdio and HTTP), including `{runtime_dir}` and relative `bin/...exe` command paths | Path resolution, readiness, run payload, graceful stop/kill on Windows, Ctrl+C serve exit. |
| Windows `native-abi` conformance: compile `abi_echo.dll` (MSVC/clang-cl or CI Windows compiler), run `flashcli run` with `FLASHCLI_RUNTIME_ENV_KEY` / local bundle; check `kind`, `abi_version`, `struct_size` | Windows loader, DLL search path, C symbol resolution, `V1BaseSize`, glibc gate skipped. |
| Native-abi session-lane Windows test with a small fixture DLL (or FlashRT test build) | `session_library` + `loader_symbol`, preload ordering, single-exec guard, provider error path. |
| Validation tests: `.dll` cell in `substrate/`, tagged `.dll` naming, `windows` env key, native-only fallback if enabled, `cwd` absolute Windows paths; Go/Python parity tests | `flashcli bundle validate` accepts valid Windows cells and rejects malformed names; no regression for `.so` cells. |
| Bundle build/pack test on a Windows target or fixture tree | `pack` preserves `.dll`/`.exe`, emits `windows` env key, manifest environment overlay matches staged files. |
| Existing Linux unit/contract/e2e suites | Both platforms keep the same behavior; extension changes do not regress Linux `.so` handling. |

Update `tests/profiles.json` / `docs/development_verification_standard.md` (and
test runner) if the Windows CLI build/test runs under the native `windows`
target rather than the WSL Linux delegation used for Linux tests.

## 5. Suggested delivery order

**M0 — compile and launch (minimum to try a Windows bundle):**

1. Add build-tagged Windows dynamic loader and fix `internal/nativeabi` +
   `internal/cuda` Windows compilation.
2. Produce a local/CI `flashcli.exe` (and decide release asset/upgrade path).
3. Add the Windows environment to a test native bundle (manifest `.dll`/`.exe`
   env override) and fix native-exec path/cwd handling + shutdown.

**M1 — host correctness for both native lanes:**

4. `.dll` recognition in Go/Python native validation, preflight, and
   `bundle validate`; skip ELF host ABI on Windows; canonical `windows` env key
   and native-only fallback behavior; doctor/env-key cleanup.
5. Windows loader DLL directory/import-name handling and single-exec guard;
   bundle-owned native-exec driver Windows build.

**M2 — production support:**

6. Windows bundle build/stage/pack pipeline and manifest matrix release.
7. Windows CLI release/install/upgrade path (if distributed), docs and zh-CN
   mirrors, Windows CI/conformance coverage, optional NVML/PATH hardening.

## 6. Compliance rules

- Keep the host model-agnostic: only generic loader, extension, path, lifecycle,
  and validation logic in `go/`; model names/symbols/DLL lists stay in bundle
  manifests/build scripts (and remove the existing hardcoded provider-error
  symbol while touching `nativeabi`).
- Never silently run a Windows `.dll`/`.exe` cell as Python or silently accept
  wrong-OS/wrong-extension artifacts; fail closed with a clear message.
- Keep Go and Python protocol validation/naming in parity; update English docs
  and `.zh-CN.md` mirrors in the same change.
- Any behavior change must pass the existing release gate for Linux unchanged;
  Windows claims require a Windows build and Windows-native acceptance test, not
  a WSL proxy.

## 7. Detailed implementation checklist

| ID | Priority | Work item | Main locations | How to do it | Alternatives / recommendation | Acceptance |
|---|---|---|---|---|---|---|
| P0-1 | M0 | Make the Go CLI compile on Windows | `go/internal/nativeabi/*.go`, `go/internal/cuda/cuda.go`, new shared loader package | Add build-tagged `dl` helpers: Unix wraps `purego.Dlopen`/`Dlclose`; Windows wraps `LoadLibraryExW`/`FreeLibrary` and resolves symbols through `GetProcAddress` (keep `purego.RegisterLibFunc`/`SyscallN` for calls). Split `cuda.go` Unix-only calls behind build tags. | Upgrading purego alone does not solve it (Windows has no `Dlopen`); using `golang.org/x/sys/windows` is cleaner than raw `syscall` wrappers and is the recommended default. Do not introduce cgo. | `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli` succeeds; Linux build unchanged. |
| P0-2 | M0 | Produce/run a Windows `flashcli` binary | `scripts/build_go.sh`, `scripts/release_go.sh`, `go/internal/selfupdate/selfupdate.go` | Add a Windows build target and `.exe` naming. Decide M0 scope: local `go build -o flashcli.exe ./cmd/flashcli` first; add release asset and upgrade support in M2. | Options: (A) source-build only (fastest), (B) publish `flashcli-windows-amd64.exe` release asset (recommended for users), (C) ship it inside the Windows desktop installer. For self-update, either add a Windows-safe replace helper or make `upgrade` refuse/replace on next launch; renaming over a running `.exe` is not reliable. | Binary runs on Windows and `flashcli version`/`doctor` work. |
| P0-3 | M0 | Fix native-exec path and `cwd` handling | `go/internal/nativeexec/nativeexec.go` (`Start`, 195-200), `go/internal/manifest/manifest.go` (`validateNativeExec`), `flashcli-bundle/src/flashcli_bundle/manifest.py` | Replace the `/`-contains heuristic with `filepath.IsAbs` plus join against bundle root; normalize `/` to `\` on Windows. Require `.exe` in Windows manifests (optional convenience: append `.exe` only for bundle-relative commands if missing). Make `cwd` validation accept drive/UNC/rooted absolute paths on both Go and Python validators. | Option: host auto-appends `.exe` to extensionless commands; recommended to require explicit `.exe` in manifests and fail with a clear message. Keep `ensureExecutable` a no-op on Windows. | Windows `native-exec` fixture starts from both `bin/foo.exe` and `{runtime_dir}/bin/foo.exe`; `bundle validate` accepts Windows absolute `cwd`. |
| P0-4 | M0 | Implement the Windows native-abi loader | `go/internal/nativeabi/nativeabi.go`, `session.go` | Route `Open`, `OpenSession`, `Close`, and `providerErr` through the platform loader. Preserve preload order, only-one-exec guard, ABI prefix probing, and error handling. Verify `purego.RegisterLibFunc` on Windows amd64/arm64 with a compiled fixture DLL; add `V1BaseSize == 128` test on Windows. | Keep the generic wrapper shared with `cuda`; do not write separate ad-hoc loaders in each caller. If `RegisterLibFunc` has a Windows issue, fall back to `windows.GetProcAddress` + `SyscallN` directly. Remove/neutralize the hardcoded `frt_pi05_native_open_last_error` in `providerErr` (model-specific host code). | A compiled `abi_echo.dll` fixture opens, reports `kind`/`abi_version`/`struct_size`; session lane opens with `session_library`/`loader_symbol`. |
| P0-5 | M0 | Windows DLL search path and import names | `go/internal/nativeabi/*.go`, manifest `native` globs, bundle packaging | Call `SetDefaultDllDirectories` + `AddDllDirectory(runtimeDir)` before loading and use `LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR`; for `native-exec` children prepend runtime dir to child `PATH` or place DLLs next to the `.exe`. Package Windows DLLs with canonical import base names (for example `flashrt_exec.dll`, `capsule_nexus_flashrt.dll`) or exact alias copies. Normalize glob patterns with `filepath.FromSlash`; extend the exec guard to `flashrt_exec.dll` and case-insensitive paths. | Options: (A) canonical untagged DLL names in `substrate/` (recommended, simplest and matches Windows imports), (B) keep tagged names and create alias copies/hardlinks at pack/sync time (more complex), (C) set process `PATH` only (less reliable; search order issues). Avoid relying on `RTLD_GLOBAL` semantics. | Windows session loads all preloads + producer + Nexus DLL from `runtime/<cell>/substrate/` without PATH setup beyond the host. |
| P1-1 | M1 | Windows native-exec shutdown/signals | `go/internal/nativeexec/nativeexec.go` (`Close`), `go/internal/cli/runserve.go`, `go/internal/cli/native_session.go` | Put the child (and descendants) in a Job Object with `KILL_ON_JOB_CLOSE`; start with `CREATE_NEW_PROCESS_GROUP` if using `CTRL_BREAK_EVENT`; wait `shutdown_timeout_sec` then terminate the job/process tree. Keep stdio shutdown JSON + stdin close. Change serve signal handling to rely on `os.Interrupt`/Ctrl+C on Windows and document `SIGTERM` as Unix-only. | Options for graceful HTTP stop: (A) `CTRL_BREAK_EVENT` (recommended CLI-compatible analog), (B) add a bundle-declared HTTP graceful-shutdown endpoint (protocol addition; useful if bundles support it), (C) timeout + kill only (acceptable M0 fallback, risks unflushed state). Use A + Job Object; keep C as fallback. | Windows serve stops on Ctrl+C, HTTP child receives graceful signal when possible, timeout prevents hangs, no orphan child processes. |
| P1-2 | M1 | Recognize `.dll`/Windows artifacts in validation | `go/internal/native/native.go` (`soFiles`, `ParseFilename`, `HasNativeArtifacts`, `ValidateRuntimeCell`, `NativeSOPaths`, `ProbeRuntimeABI`), `go/internal/host/bundle.go`, `go/internal/cli/root.go`, `flashcli-bundle/src/flashcli_bundle/native_naming.py`, `native_validate.py` | Choose artifacts by env-key OS segment (or accept `.so`/`.dll` with warning); include `substrate/*.dll` for native-only cells; native-only DLLs need no Python ABI probe; `.pyd` importlib probing only for Python Windows cells if added. Update `PreflightBundle`/`hasSubstrateSO` and error text from `.so` to native. | Options: (A) strict OS-matched extension from env key (recommended: `windows` -> `.dll`, `linux` -> `.so`; catches wrong files when validating a multi-env bundle on Linux), (B) permissive either extension (simpler, weaker checks). Define tagged DLL naming only if native libraries need module discovery/probing; native-only `substrate/*.dll` can be untagged. | `flashcli bundle validate` accepts valid Windows native cells and rejects mixed/wrong extensions; existing `.so` tests stay green; Go/Python parity tests pass. |
| P1-3 | M1 | Windows host-ABI and CUDA gate behavior | `go/internal/host/bundle.go` (`PreflightBundle`), `go/internal/hostabi/*`, `go/internal/cuda/cuda.go`, `flashcli-bundle/src/flashcli_bundle/native_host_abi.py` | Skip ELF `hostabi` on Windows (only run on ELF `.so`); optionally report missing DLL imports from `LoadLibraryEx` errors. Keep `cuda.Ensure` Unix/Python-only; document that Windows bundles must ship CUDA runtime DLLs in the runtime cell or require an installed matching CUDA Toolkit. | Options: (A) skip host ABI + rely on loader errors (recommended minimal), (B) add PE import/VC++ runtime checks (more diagnostics but more code), (C) rely on user CUDA Toolkit installation only (least self-contained). Recommend A + self-contained CUDA DLL policy. | Windows run does not call `readelf`/glibc logic; missing DLL reports an actionable load error; Linux preflight unchanged. |
| P1-4 | M1 | Canonical Windows env key, fallback, doctor/pack | `go/internal/preflight/preflight.go`, `go/internal/manifest/env_fallback.go`, `go/internal/doctor/doctor.go`, `scripts/pack_bundle.sh` | Make `windows` the canonical env-key OS segment (`sm<SM>-cu<CUDA>-windows-x86_64`, no `-py` for native-only). Normalize `win32` in parsing/matching if legacy manifests should work, or reject it in publish validation. Allow native-only `match` blocks to omit `python_abi` (match empty host minor). Add native/no-Python mode to `doctor` and avoid appending `-pyNNN` in `pack_bundle.sh --env-key-from-host` for native-only cells. | Options: (A) canonical `windows` + normalize `win32` aliases during lookup (recommended for compatibility), (B) strict canonical only (simpler, clearer errors). For fallback: (A) optional `python_abi` for native-only (recommended), (B) require exact environment keys and reject fallback for native-only (minimal). | Host on Windows selects a `...-windows-x86_64` cell; `doctor --json` and pack show the same key; native-only fallback tests pass if enabled. |
| P1-5 | M1 | Python protocol parity and Windows detector | `flashcli-bundle/src/flashcli_bundle/native_naming.py`, `native_validate.py`, `native_host_abi.py`, `runtime/detect.py`, `manifest.py` | Mirror Go's extension-aware validation/naming and Windows `cwd` rule. Skip ELF host ABI on Windows. Let `detect_gpu_or_raise` accept `windows` if Python tooling calls it; keep `os_name = platform.system().lower()` (`windows`) consistent with Go `runtime.GOOS`. | Option: only update Go host and leave Python protocol Linux-only (not recommended: parity gate and packaging scripts use `flashcli_bundle`). Update both; no Python infer Windows execution needed for native-only. | `test_go_parity.py` / `test_execution_abi.py` extended for Windows fixtures and pass on both hosts. |
| P2-1 | M2 | Add the Windows environment to a native bundle | `bundles/pi05_libero_nexus/flashcli-bundle.json` (and any other native bundle) | Add `environments.sm120-cu130-windows-x86_64` with `runtime` + environment-level `entry` override: `.dll` globs, `session_library`/`preload`, and `.exe` native-exec command; keep the Linux cell unchanged. | Options: (A) same v4 bundle with environments (recommended; matches sharded runtime download and env selection), (B) separate Windows bundle (duplicates manifest/weights and does not use v4 environments). Recommend A. | `flashcli bundle validate` accepts the manifest; Windows selects the `.dll`/`.exe` cell and Linux still selects `.so`. |
| P2-2 | M2 | Build Windows DLLs and `.exe` server for the bundle | `bundles/pi05_libero_nexus/_bundle_build.sh`, `native_exec/abi.go`, FlashRT/Nexus CMake | Fix `detect_platform` to emit `windows` (not `win`); add CMake MSVC/clang-cl Windows build instructions and stage canonical `.dll` files; build `pi05_exec_server.exe` with `GOOS=windows`; make bundle-owned `native_exec/abi.go` use a Windows loader (bundle-local; do not import host internal packages). | Options: (A) keep bash + CMake/MSVC on Windows Git Bash (smaller diff), (B) add a PowerShell build script for Windows (better native UX). Recommendation: keep script portable and support explicit `--os windows`; do not try to produce Windows DLLs from WSL/Linux. | A Windows runtime cell tree contains `.dll` + `.exe` and runs on Windows; Linux build output unchanged. |
| P2-3 | M2 | Make pack/verify scripts extension-aware | `scripts/pack_bundle.sh`, `scripts/lib/native_naming.sh`, `scripts/generate_runtime_manifest.py`, `scripts/lib/verify_native_matrix.sh`, `verify_native_abi.sh` | Replace hardcoded `OS_NAME=linux` and `.so`-only glob/delete/verification paths with helpers that know extensions (`so`/`dll`, optional `pyd`) and OS segments; preserve `.dll`/`.exe` in `dist/`; verify Windows cell key/naming without ELF tools. | Option: create a separate Windows pack script (faster short-term, risks drift). Recommend refactoring shared shell/Python helpers used by both platforms. | `pack_bundle.sh --all-envs` produces both Linux and Windows cells; verification passes for both. |
| P2-4 | M2 | GPU/CUDA/NVML Windows hardening | `go/internal/gpu/gpu.go`, `nvml_windows.go`, `cuda/cuda.go`, docs/environment | Keep `nvidia-smi` fallback as M0 path; replace hardcoded `C:\Windows\System32` with `%SystemRoot%` lookup; optionally implement NVML loader via the shared Windows loader (bigger benefit for flashserver/telemetry; not required for CLI env-key detection). Document CUDA DLL requirements and missing-GPU behavior. | Options: (A) keep nvidia-smi fallback (recommended for CLI), (B) implement Windows NVML via shared `dl` package (optional later), (C) no CUDA runtime provisioning (bundle self-contained policy). | Windows host with `nvidia-smi` prints the expected `windows` env key; tests cover fallback and missing-GPU error. |
| P2-5 | M2 | Windows CLI upgrade/local-path hardening | `go/internal/selfupdate/selfupdate.go`, `go/internal/cli/upgrade.go`, `go/internal/ref/ref.go` | Add `.exe` to `AssetName` for Windows and a safe replace path (helper process or next-launch swap; otherwise clear manual-update message). Make local-path parsing handle `C:\...`/UNC paths in `ref.Parse` and display/cleanup helpers. | Option: document manual Windows upgrade instead of implementing self-replace (acceptable minimal); recommend safe helper if Windows CLI is a published product. Local-path parsing fix is low-risk and improves `models show`/cache diagnostics. | `flashcli upgrade` on Windows either succeeds safely or clearly refuses; local Windows paths display/clean the same cache identity as `run`. |
| P2-6 | M2 | Tests, CI, and docs | `tests/contract/conformance`, `tests/e2e`, `tests/profiles.json`, `scripts/test*`, `docs/*`, `docs/plans/*.zh-CN.md` | Add Windows compile gate; Windows-native e2e fixture `.exe` (stdio/HTTP) and compiled DLL (`abi_echo.dll`); validation/parity tests; Windows CI runner or native profile; update authoritative docs and zh-CN mirrors (execution ABI, publish standard, runtime matrix, CLI/release docs as applicable). | Option: manual Windows smoke script only (faster but regressions). Recommend cross-compile build gate in every profile + a native Windows acceptance profile; WSL cannot substitute for Windows-native DLL/EXE tests. | Gate fails on Windows build break; Windows native e2e passes; docs match behavior. |

## 8. Revision: Python infer is the primary Windows target

The native-abi/native-exec sections above remain a reference for the experimental
native lanes. The production inference path is `entry.kind = python` (bundle
venv re-exec into `python -m flashcli_bundle.infer`), so Windows support is
meaningful only if that path works end to end. **Priorities are therefore
revised: native-abi and native-exec Windows support is deferred (fail closed
with a clear message); Python infer on Windows is the primary deliverable.**

### 8.1 Concrete blockers specific to Python infer on Windows

| Area | Current code | Observed blocker |
|---|---|---|
| CLI binary build | `go/internal/nativeabi/*.go`, `go/internal/cuda/cuda.go` | `GOOS=windows go build ./cmd/flashcli` fails on Unix-only `purego.Dlopen`; native support can be stubbed on Windows so the CLI builds without implementing native loader. |
| Re-exec into infer | `go/internal/inferexec/exec.go` | `Exec` calls `syscall.Exec`, which is not implemented on Windows at runtime; Python would never start. Needs a Windows child-process implementation. |
| Venv interpreter path | `go/internal/runtime/runtime.go` (`VenvPython`), `flashcli-bundle/src/flashcli_bundle/infer/runtime/bundle_venv.py` (`venv_python`) | Hardcodes `venv/bin/python3` / `venv/bin/python`; Windows venvs use `venv/Scripts/python.exe`. |
| Base Python discovery | `go/internal/venv/venv.go` (`ResolveBasePython`), `go/internal/pythonprovision/pythonprovision.go` (`Resolve`, `Triplet`, `isExecutable`, `installedBin`) | Only searches `python3.12`/`python3` PATH names; `Triplet()` always returns `*-unknown-linux-gnu`; provisioned layout assumes `bin/python`; `isExecutable` checks Unix mode bits; `InstallStandalone` creates a Unix symlink; mirror script only publishes Linux assets. |
| `uv` provisioning | `go/internal/uv/uv.go` (`platformMatch`, `extractBinary`, `provisioned`, `githubArch`) | `platformMatch` accepts only `manylinux` wheels; extraction/provisioned paths expect a bare `uv` executable, not `uv.exe`; GitHub fallback rejects non-Linux. Default venv backend `uv` therefore fails on a clean Windows machine. |
| GPU detection in infer | `flashcli-bundle/src/flashcli_bundle/runtime/detect.py` | `detect_gpu_or_raise()` raises for any OS other than Linux; `nvidia-smi` lookup does not include the Go host's `%SystemRoot%\System32` fallback; CUDA tag parser does not recognise Windows `CUDA UMD Version:`. |
| Python native extensions | `flashcli-bundle/src/flashcli_bundle/native_naming.py`, `native.py`, `native_validate.py`, `native_host_abi.py`; Go `internal/native` | Only `.so` is discovered/parsed/loaded; Windows CPython extensions are `.pyd`. `runtime_has_native_artifacts` returns false for `.pyd`, so `ensure_bundle_importable` skips native registration; ELF host-ABI probing is Linux-only. |
| CUDA DLL loading | `flashcli-bundle/src/flashcli_bundle/cuda_userland.py`, `go/internal/cuda/cuda.go`, `go/internal/host/bundle.go` | Hardcoded `libcublas.so.*`/`LD_LIBRARY_PATH`/`nvidia/*/lib` pip layout. Windows needs `os.add_dll_directory` (keep handles alive) + `PATH` for children for `torch/lib`, `nvidia/*/bin`, runtime cell and/or `CUDA_PATH\bin`; Go `cuda.Ensure` must be Windows-safe/no-op or implement the same policy. |
| Torch index selection | `go/internal/venv/venv.go` (`TorchIndex`, `detectCudaTag`), `flashcli-bundle/src/flashcli_bundle/runtime/mirror.py` | `detectCudaTag` falls back to `nvcc` then `124`, ignoring the Windows driver CUDA tag from nvidia-smi; PyTorch Windows wheel index availability for `cu128`/`cu130` and mirror coverage must be verified; allow per-environment `python_dependencies.torch.index` override. |
| Python bundle artifacts | Bundle manifests/build (`bundles/<name>`, `scripts/lib/native_naming.sh`, `scripts/pack_bundle.sh`, `scripts/generate_runtime_manifest.py`, `scripts/lib/verify_native_abi.sh`) | Build/pack assume `.so`, Linux OS key and `OS_NAME=linux`; Windows cells need `sm<SM>-cu<CUDA>-windows-x86_64-py<P>`, `.pyd` artifacts (e.g. `flash_rt_kernels-{abi}-sm<SM>-cu<CUDA>-windows-x86_64-py312.pyd`), and a Windows FlashRT pybind build. |
| CLI distribution | `scripts/build_go.sh`, `scripts/release_go.sh`, `selfupdate` | No published Windows `flashcli.exe`; `AssetName` lacks `.exe`; running-exe replacement needs Windows handling. |

This table records the 2026-12-17 baseline blockers. Sections 10 and 12 record
which items are resolved and which validation remains open.

Already largely Windows-compatible in the Python path:

- `flashcli_bundle.infer.deps._venv_root_from_python` already recognises
  `Scripts`; `venv_purelib` uses `sysconfig` (works on Windows).
- `flashcli_bundle` infer stack dependencies (`typer`, `fastapi`, `uvicorn[standard]`,
  `pyyaml`, `packaging`, `python-multipart`, `tqdm`) have Windows wheels;
  `uvicorn` on Windows uses the Proactor/asyncio loop (no `uvloop`).
- FlashHub sync, weights/`m314dl` download, post-pull tokenizer, cache paths,
  `paths.py`, and new `host/runtime_cache` use `pathlib`/`filepath`; no bundle
  symlink requirement.
- Go `preflight.HostEnvKey` already yields
  `sm<SM>-cu<CUDA>-windows-x86_64-py<P>` when `python_abi` is declared, and
  `gpu` falls back to `nvidia-smi` with `CUDA UMD Version` parsing.

### 8.2 Revised implementation checklist (Python-first)

| ID | Priority | Work item | How | Alternatives / recommendation | Acceptance |
|---|---|---|---|---|---|
| PY-0 | M0 | Make `flashcli` compile on Windows | Build-tag stub/platform loader for `internal/nativeabi` and `internal/cuda`; native lanes return explicit "not supported on Windows in this version" errors; keep Linux behavior unchanged. | Stub is enough while native is deferred; a real loader can be added later behind the same interface. Do not omit the build-tag split even if native is out of scope. | `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli` succeeds. |
| PY-1 | M0 | Windows infer process execution | Split `inferexec.Exec`: Unix keeps `syscall.Exec`; Windows runs `exec.Command(argv[0], argv[1:]...)` with inherited stdio/env, waits, propagates child exit code (and handles Ctrl+C without killing the parent early). Strip `PYTHONHOME` in `BuildEnv` as well. | Optionally place the child in a Job Object for cleanup; no helper executable needed. Test both `run` exit codes and `serve` Ctrl+C. | Windows `flashcli run` reaches `python -m flashcli_bundle.infer` and returns its output/exit code; serve stops cleanly on Ctrl+C. |
| PY-2 | M0 | Venv path and base Python discovery on Windows | `runtime.VenvPython` and `bundle_venv.venv_python` check `Scripts/python.exe`; `ResolveBasePython` and `pythonprovision.Resolve` search `python`, `py -3.12` (resolve real executable), `FLASHCLI_PY312_BIN`/`FLASHCLI_BASE_PYTHON`; make `isExecutable` Windows-aware (file existence/`.exe`, not Unix mode bits). | M0 can require a system Python 3.12 or explicit `FLASHCLI_PY312_BIN` and defer standalone auto-install; full support fixes `pythonprovision.Triplet` (`x86_64-pc-windows-msvc`), `installedBin` layout (`python.exe` at prefix root), skip Unix symlink, and update `scripts/mirror_python_standalone.sh` Windows assets. Alternative: use `uv python install` to obtain standalone Python (reuses uv mirror; changes provisioning ownership). | A Windows bundle creates/reuses `venv/Scripts/python.exe`, passes `pythonMatches`, and runs infer. |
| PY-3 | M0 | Windows `uv` provisioning | Fix `uv.platformMatch` for `win_amd64`/`win_arm64`; load `uv.exe` from Windows wheels and write `uv.exe`; `provisioned()` checks `uv.exe`; add Windows GitHub zip fallback or clear error. Keep `FLASHCLI_VENV_BACKEND=pip` as escape hatch. | Options: (A) fix PyPI wheel provisioning (recommended, small), (B) require uv on PATH/`FLASHCLI_UV_BIN` in M0 and fix provisioning in M1, (C) ship `uv.exe` in the Windows package. Use A long-term; B is acceptable for first smoke test. | Clean Windows machine can create a bundle venv with uv; reused venv is detected; tests cover `win_amd64` wheel extraction. |
| PY-4 | M0 | Windows GPU/env-key detection in infer and host | Python `detect_gpu_or_raise` accepts `windows`; locate `nvidia-smi` via PATH and `%SystemRoot%\System32`; parse both `CUDA Version:` and `CUDA UMD Version:`; align `platform.system().lower()` with Go. `venv.TorchIndex` should use `preflight.DetectGPU().CudaTag` (not only nvcc/124 fallback); allow manifest per-env `python_dependencies.torch.index`. | Verify PyTorch Windows wheels exist for the chosen index (`cu124`/`cu128`/`cu130`) and mirror availability; if a mirror lacks Windows wheels, fall back to official PyTorch index or let the bundle pin `torch.index` per environment. | Windows host selects `sm<SM>-cu<CUDA>-windows-x86_64-py312`; Python infer detects the same GPU/CUDA tag; torch install uses a Windows-available wheel. |
| PY-5 | M0 | Native `.pyd` artifacts and Windows DLL directories | Add `.pyd` to Go `internal/native` and Python `native_naming.py`/`native_validate.py`/`native.py` (strip suffix, glob/list/parse/probe `.pyd`; skip ELF host-ABI on Windows); `runtime_has_native_artifacts` and `ensure_bundle_importable` must detect/register `.pyd`; load with `ExtensionFileLoader` when needed. Before probes/imports call `os.add_dll_directory()` (keep handles alive) on runtime dir, `torch/lib`, `nvidia/*/bin`, venv `Scripts`/`DLLs`; add same dirs to `PATH` for child processes. | Option A: tagged `.pyd` filenames under the selected env cell (consistent with `.so` naming, recommended). Option B: module-discovery via Python `.pth`/import hook (more magic). Cross-OS `bundle validate` must skip `.pyd` ABI probes on non-Windows hosts. | A Windows Python bundle with `.pyd` kernels imports them; `flashcli bundle validate` accepts Windows `.pyd` cells; Linux `.so` behavior unchanged. |
| PY-6 | M1 | Windows CUDA userland/DLL policy | Replace Linux-only `cuda_userland.py` expectations with Windows DLL discovery/preload (`cudart64_*.dll`, `cublas64_*.dll`, `cublasLt64_*.dll`); search runtime cell/substrate, `torch/lib`, `nvidia/*/bin`, `CUDA_PATH\bin`; register DLL dirs; preload with `ctypes.WinDLL`/absolute paths; clear error if missing. Make Go `cuda.Ensure` Windows-safe (no-op or matching check; do not call `libcublas.so`/symlinks). | Options: (A) bundle ships matching CUDA runtime DLLs in the runtime cell (recommended: self-contained and avoids torch/CUDA version mismatch), (B) rely on PyTorch Windows wheel DLLs (`torch/lib`; only safe when CUDA major/minor matches FlashRT tag), (C) require system CUDA Toolkit `CUDA_PATH` (least user-friendly). Also verify `cu130` vs PyTorch Windows index mapping; allow per-env override. | Windows infer loads FlashRT `.pyd` with matching CUDA DLLs; missing DLL gives actionable error; Linux path unchanged. |
| PY-7 | M1 | Manifest/build/pack support for Windows Python cells | Add Windows env key `sm<SM>-cu<CUDA>-windows-x86_64-py<P>` to Python bundles (v4 environment overlay may override `runtime`, `python_dependencies`, entry if needed); keep `flash_rt/` Python tree common. Build FlashRT pybind outputs as `.pyd` and name `{module}-{abi}-{env_key}.pyd`; fix `scripts/lib/native_naming.sh`, `pack_bundle.sh` (preserve `.pyd`, don't delete it with `.so`), `generate_runtime_manifest.py`, `verify_native_abi.sh`, `scripts/lib/bundle_build_python.sh`/`cmake_python.sh`, and bundle `detect_platform` (`windows` not `win`). `pack --env-key-from-host --python-abi 312` on Windows must produce the Windows key. Validate each target bundle's Windows `python_dependencies`/entry code (see 9.1). | Option A: same v4 bundle with Linux/Windows environments (recommended). Option B: separate Windows bundle (duplicate manifest/weights; only if Windows dependencies diverge completely). Build Windows `.pyd` on Windows (MSVC/clang-cl); WSL cannot produce Windows PEs. | `flashcli bundle validate` passes for both cells; `pack --all-envs` stages Linux `.so` and Windows `.pyd` cells; Windows run loads the `.pyd` cell. |
| PY-8 | M1 | Python tests and Windows acceptance | Make unit tests platform-aware where they hardcode `venv/bin/python` (`test_bundle_requirement_import.py`, `test_deps_torch_wheel_index.py`, etc.); add Windows tests for `uv`, `pythonprovision`, `venv`, `inferexec`, `native_naming`/`native_validate` `.pyd`; add Windows-native e2e: `flashcli run`/`serve` on `v4_python_echo` with system/uv Python, a simple Windows Python bundle, and a compiled `.pyd` fixture if a C compiler is available. | Option A: native Windows CI runner/profile (recommended; required to prove `.exe`, `Scripts\python.exe`, DLL search, Ctrl+C). Option B: manual Windows smoke only (not sufficient for release claim). WSL/Linux cross-compile can catch compile errors but not runtime behavior. | Windows compile gate + Windows Python e2e pass; no `.so` regressions on Linux. |
| PY-9 | M2 | Windows CLI release/install and docs | Publish `flashcli-windows-amd64.exe` (or document source build); add `.exe` asset naming/selfupdate handling; update `docs/architecture.md` (re-exec Windows venv path), `docs/bundle_publish_standard.md`/`runtime_matrix.md` (Windows `-py312` keys and `.pyd` naming), `cli_guide.md`/`environment.md`/`release_assets.md`/`installer_usage.md` as applicable, plus zh-CN mirrors. | Option: source-build only for M0/M1, release asset for end users in M2. Keep `install.sh` Linux-only; document Windows path separately. | Users can obtain `flashcli.exe`; docs match Windows behavior. |
| PY-10 | M2 | Deferred native lanes | Keep Windows native-abi/native-exec fail-closed with clear errors; manifest/env validation should not advertise them as supported on Windows. Revisit loader/process work (sections 2–7) only after Python infer is solid. | Do not block Python infer on Windows loader/process-tree work; only the compile-time stubs are required now. | CLI builds and reports clear unsupported errors if a Windows native cell is selected. |

### 8.3 Recommended minimum sequence

1. **PY-0 → PY-1 → PY-2 (M0 system Python / `FLASHCLI_PY312_BIN`) → PY-3 (or
   require uv on PATH first) → PY-4 → PY-5** to run a simple Python bundle on
   Windows with a local venv and `python -m flashcli_bundle.infer`.
2. Add **PY-6** CUDA DLL handling and a real FlashRT Windows `.pyd` test cell
   (**PY-7**) to run production FlashRT Python bundles.
3. Add **PY-8** Windows CI/e2e and **PY-9** release/docs. **PY-10** native support
   stays deferred.

## 9. Whole-project audit and plan corrections (2026-12-17)

Baseline audited: `dev` at `057807af22969ba63ac87aa81bbc927d977fd852`
(`origin/dev`, `gitee/dev`, and local `dev` matched; the branch was recreated from
this commit). The audit covered Go CLI/host/venv/provisioning packages, Python
`flashcli_bundle` protocol/infer code, bundle build/pack/verify scripts, test
profiles/capabilities, and the authoritative docs. The tables below record
confirmed facts, corrections to the earlier plan, and omissions that were added
back to the plan.

### 9.1 Confirmed facts and corrections

| Item | Audit finding | Plan correction |
|---|---|---|
| `syscall.Exec` on Windows | In Go's Windows syscall package `Exec` compiles and returns `EWINDOWS` at runtime. `inferexec` therefore compiles but every Windows `flashcli run/serve` fails before Python starts. | Keep PY-1 as a runtime blocker; state explicitly that this is not a compile error. The Windows wrapper must set `Stdin`/`Stdout`/`Stderr`, wait and propagate the child exit code, and handle Ctrl+C so the parent does not exit early. |
| Env filtering in `inferexec.BuildEnv` | Parent env keys are compared case-sensitively; Windows env names are case-insensitive. `requirements_spec.py` already strips `PYTHONHOME` for its probes, but `BuildEnv` does not. Go `os/exec` deduplicates env case-insensitively on Windows. | Strip `PYTHONPATH`, `PYTHONSAFEPATH`, `PYTHONHOME`, `PYTHONSTARTUP`, `PYTHONUSERBASE`, `VIRTUAL_ENV` and the `FLASHCLI_*` per-launch keys case-insensitively on Windows; keep the last occurrence semantics. |
| Venv `Scripts` support | `flashcli_bundle/infer/deps.py::_venv_root_from_python` already handles both `bin` and `Scripts`; `venv_purelib` uses `sysconfig.get_path('purelib')` (Windows-correct). Only `go/internal/runtime.VenvPython` and `infer/runtime/bundle_venv.py::venv_python` hardcode `bin`. | Do not duplicate purelib detection; fix only the two interpreter path resolvers plus `ResolveBasePython`/`pythonprovision`. |
| Windows standalone Python assets | GitHub `astral-sh/python-build-standalone` tag `20260602` publishes `cpython-3.12.13+20260602-x86_64-pc-windows-msvc-install_only.tar.gz` and `...-aarch64-pc-windows-msvc-install_only.tar.gz` (both plain and `_stripped`). `go/internal/pythonprovision` already selects `-<triplet>-install_only.tar.gz` from GitHub and strips a top-level `python/` prefix; `Triplet()`/`Resolve`/`installedBin`/`isExecutable`/symlink creation are still Linux-only. | Use `x86_64-pc-windows-msvc`/`aarch64-pc-windows-msvc` in `Triplet()`; verify archive layout (`python/python.exe`) with a test; update `Resolve` to `Root()/3.12/python.exe` and `installedBin` to prefix-root `python.exe`; skip Unix symlink creation; extend `scripts/mirror_python_standalone.sh` regex/count/manifest (currently expects exactly 10 Linux assets) or explicitly document Gitee mirror lacks Windows assets. |
| `uv` Windows provisioning | `uv.platformMatch` only accepts `manylinux`; `extractBinary` searches for bare `uv`; `provisioned()` checks `tools/uv/<version>/uv`; `githubArch` rejects non-Linux; wheel contents for `win_amd64` could not be verified here (PyPI timed out) and must be tested from a real wheel/known digest. `uv.Env()` sets `UV_LINK_MODE=hardlink`, which can fail across volumes/Windows ACLs. | Implement `win_amd64`/`win_arm64` matching, extract/write `uv.exe` (test the actual wheel entry path, e.g. `.data/scripts/uv.exe`), check `uv.exe` in `provisioned()`, add Windows GitHub zip fallback or clear error, and make `UV_LINK_MODE` Windows-safe (omit or fall back from hardlink). |
| CUDA/PyTorch mapping | `preflight.TorchIndexForTag`, `venv.torchIndexForTag`, and Python `runtime/detect.py::torch_index_for_cuda_tag` all map CUDA tag `130` to PyTorch index `cu128`. `venv.TorchIndex` uses `nvcc`-only `detectCudaTag()` (fallback `124`), ignoring the driver CUDA tag. `flashcli_bundle/cuda_userland.py` and `go/internal/cuda` implement duplicate Unix CUDA checks. | PY-4 must not assume `cu130` → `cu128` is valid on Windows: verify whether a Windows FlashRT `cu130` `.pyd` needs CUDA 13 DLLs and whether a matching PyTorch Windows wheel index exists; prefer per-environment `python_dependencies.torch.index` and self-contained CUDA DLL policy. Make Go preflight and Python activation agree on the Windows DLL policy (Go no-op + Python check, or shared behavior). |
| Windows `nvidia-smi` queries | Go `gpu.Probe` queries 18 fields including `persistence_mode,compute_mode,compute_cap,uuid`; Windows `nvidia-smi` support for every field must be validated, and `SMIPath` fallback hardcodes `C:\Windows\System32\nvidia-smi.exe`. Python `detect_cuda_tag_from_nvidia_smi` only matches `CUDA Version:` and `shutil.which("nvidia-smi")` has no System32 fallback. `doctor.ReportHostWithPython`/`pythonDetail`/`pythonABI` only look for `python3`/`python` (not `py`) and the Python check is always `OK` even when absent. | Add a Windows nvidia-smi smoke test (and fallback to a reduced query if a field is unsupported); use `%SystemRoot%\System32\nvidia-smi.exe` in both Go and Python; Python must parse both `CUDA Version:` and `CUDA UMD Version:`. Make `doctor` discover `py -3.x`/`python.exe`, report missing Python honestly, and print the same `-pyNNN` env key as `run`/`pack`. |
| `.pyd` probe/failure behavior | `native.py::_load_extension_from_path` uses `spec_from_file_location` (likely works for `.pyd` but should use explicit `ExtensionFileLoader` fallback); its `_cuda_runtime_load_error` tokens and hints are Linux-only (`libcublas`, `LD_LIBRARY_PATH`, `<venv>/bin/pip`). Go `native.ProbeRuntimeABI` runs a Python subprocess with `importlib` but does not call `os.add_dll_directory`; it ignores generic errors (including Windows DLL load failures). | PY-5/PY-6 must register DLL directories in both the Go probe script and Python validation, match Windows error text (`DLL load failed`, `cudart64_`, `cublas64_`, `cublasLt64_`, `cuda*.dll`), update Python hints, and keep cross-OS validation from probing Windows `.pyd` on Linux hosts. |
| `host.PreflightBundle` ordering | `PreflightBundle` returns early when `HasNativeArtifacts` is false; after adding `.pyd` detection it will call `hostabi.Ensure` and then `cuda.Ensure` when `venvPython != ""`. `hostabi` is ELF-only, and `cuda.Ensure` currently uses `LD_LIBRARY_PATH`/symlinks/pip `nvidia` layout. | Add explicit Windows guards in the same change as `.pyd` detection; otherwise enabling `.pyd` detection will make Windows preflight fail in ELF/CUDA code. |
| New `runtime_cache` feature on Windows | `host/runtime_cache.go` uses `filepath.EvalSymlinks`, symlink rejection, `safeUnder` relative checks, `diskfree.Free` (Windows `GetDiskFreeSpaceExW` takes `VolumeName(path)` and defaults to `C:` when empty), and injects `FLASHCLI_CACHE_DIR`/`FLASHCLI_CACHE_CAPACITY_BYTES` via `ResolveWeights`/`PrepareBundle`. `ResolveWeights` now calls `EnsureRuntimeCache`. | Add Windows tests for runtime-cache creation, symlink/junction rejection, non-C: drives/UNC paths, key validation, disk-free admission, `models show` display, and env propagation into Python infer; verify `FLASHCLI_CACHE_DIR` with backslashes is accepted by `flashcli_bundle` runtime cache. |
| Local-path/cache parity Go ↔ Python | Go `runtime.IDFromPath` hashes `filepath.Abs`/`EvalSymlinks`; Python `preset_ref.local_bundle_id` hashes `Path.resolve()`; `Go ref.Parse` splits local names on `/`, so a Windows `C:\...` local ref gets a different display/name than Python. v4 weights use source-specific `weights_store_keys`, but v3/local cache keys and runtime-cache keys use `CacheKeyFor`/local IDs. | Add a Go↔Python test for local bundle IDs/cache keys on Windows (drive-letter case, backslashes, UNC, symlinks) and fix `ref.Parse` local-name handling / path canonicalization so `models show`, weights lookup, and runtime-cache keys agree. |
| `system.requires` on Windows | Bundles currently declare no `system.requires`, so it does not block today. `system.Check` looks for `cc/gcc/clang` and `c++/g++/clang++`, not MSVC `cl`; `system.Install` uses Unix package managers and `os.Geteuid`. | Keep out of M0 for current bundles, but plan explicit Windows behavior: either check MSVC/Windows SDK/Python headers manually or fail with a clear unsupported message instead of claiming a missing Unix package. |
| `flashcli-bundle[infer]` source on Windows | Source checkout resolves local `flashcli-bundle` path; an installed standalone CLI otherwise falls back to `flashcli-bundle[infer] @ git+https://github.com/aodianyun/flashcli.git@...`, which requires `git` on the Windows machine. `flashcli_bundle/infer/deps.py` has the same fallback and uses `-e` for local paths; Go passes `dir[infer]` to `uv`/pip. | Correct the Windows distribution plan: either ship the `flashcli-bundle` wheel/sdist alongside the Windows CLI (or set `FLASHCLI_BUNDLE_PIP_SPEC`/install.env) or require and document Git for Windows. Test local path specs with spaces/backslashes under both Go and Python installers. |
| Test-suite portability | Profiles now expose explicit `platforms.linux` / `platforms.windows` variants; the runner defaults to the host OS and `--with-wsl` explicitly adds Linux/WSL coverage. Shared unit tests run natively on both platforms; Windows-runnable Go packages are in the Windows variants of `dev`/`pr`/`heavy`/`runtime`/`gate`. POSIX-only conformance/integration fixtures remain in Linux variants. | Keep shared tests dual-native; port remaining platform-independent fixtures rather than skipping. See `docs/development_verification_standard.md`, `docs/testing_standard.md`, and the AGENTS test note. |
| Bundle-specific Windows Python compatibility | Existing Python bundles declare Linux-only `python_dependencies` and Linux runtime cells (`bundles/*/release-matrix.env` all list `linux`/Docker images); some pinned packages/VCS extras (for example GR00T, `av`, `dm-tree`, `opencv-python-headless`, `torchvision`) and bundle `run.py`/`serve.py` code may lack Windows wheels or use POSIX-only behavior. The bundle build helpers (`scripts/lib/bundle_build_python.sh`, `cmake_python.sh`, bundle `build.sh`) resolve Unix Python headers, `id -u`/`HOME`, and `cmake` on Linux. | Add a per-bundle Windows audit to PY-7/PY-8: declare a Windows environment overlay with Windows-compatible `python_dependencies` (or prove each package has wheels), verify entry modules import on Windows, and provide Windows build support for the FlashRT Python extension alongside `.pyd` staging. Do not assume a manifest-only `runtime` addition makes every current Python bundle work on Windows. |
| Docs contradictions | `docs/architecture.md` shows the re-exec command as `bundle_venv/bin/python`; `docs/bundle_publish_standard.md` §5 is `.so`/Linux-only; `docs/runtime_matrix.md` states OS is `linux-x86_64`; `docs/release_assets.md` publishes only Linux CLI binaries and no Windows standalone CLI; `install.sh` is POSIX-only. | Add these to the PY-9 documentation/release workstream and keep English + `.zh-CN.md` mirrors in sync; update the plan index entries. |

### 9.2 Additional work items added by the audit

| ID | Priority | Work item | Details |
|---|---|---|---|
| PY-11 | M1 | cache/path parity and Windows runtime-cache coverage | Add Windows tests and fixes for Go/Python local bundle IDs, `ref.Parse` Windows paths, `runtime_cache` paths/symlink-or-junction checks/disk-free/UNC/drive behavior, and `FLASHCLI_CACHE_DIR` propagation. Include `host/models show`, `bundle clean`, and `pull` paths. |
| PY-12 | M1 | Windows `flashcli-bundle[infer]` source and installer contract | Decide and implement how a Windows CLI installation obtains `flashcli-bundle[infer]`: bundled wheel/sdist, local checkout/`FLASHCLI_BUNDLE_PIP_SPEC`, or Git dependency. Verify `uv`/pip local path quoting on Windows; update `build_windows_package.ps1`/release assets/`install.env` if the CLI is shipped with the Windows package; document the chosen route. |
| PY-13 | M2 | Windows system-capability behavior (`system.requires`) | Define Windows semantics for `c-compiler`, `cxx-compiler`, `python-headers` (MSVC/Windows SDK/Python headers) or a clear fail-closed diagnostic; no current bundle declares these, so keep it after the Python smoke path. Add tests/docs. |
| PY-14 | M1 | Native Windows platform variants, fixtures, and docs | Give profiles explicit `platforms.windows` variants (no OS+language profile), with shared tests, Go packages, `e2e/windows` run/serve and fail-closed lanes, capability probes, and updated test/verification docs + `AGENTS.md`. |

### 9.3 Implementation ↔ tests ↔ docs mapping (must ship together)

| Implementation area | Required tests | Required docs |
|---|---|---|
| CLI Windows compile stubs/loader split, `inferexec` Windows process wrapper | `GOOS=windows go build ./cmd/flashcli`; Windows unit test for stdout/stderr/exit-code/Ctrl+C behavior; `inferexec` tests on Windows and Linux | `docs/architecture.md` (re-exec flow + Windows venv path), `docs/cli_guide.md` (Windows usage/error semantics) |
| `runtime.VenvPython`, `bundle_venv.venv_python`, `ResolveBasePython`, `pythonprovision`, `uv` | Windows tests for `Scripts\python.exe`, `py`/`python` discovery, `uv.exe` extraction/provisioned path, Windows standalone triplets/layout, `UV_LINK_MODE`; Linux regression tests | `docs/environment.md`, `docs/cli_guide.md`, `docs/bundle_builder_guide.md` (build/provision env), `docs/plans/windows_native_bundle_plan.*` |
| GPU detection, env-key selection, `venv.TorchIndex` | Windows nvidia-smi fixture/unit tests (UMD version line, System32 fallback, unsupported query fields), Windows env-key (`-windows-x86_64-py312`) resolution, per-env torch-index tests | `docs/architecture.md`, `docs/runtime_matrix.md`, `docs/environment.md` |
| `.pyd` naming/validation/loading, Windows DLL directories, CUDA DLL handling | `.pyd` naming/validation tests Go+Python, cross-OS skip tests, Windows `.pyd` load test with DLL dirs, CUDA error classification tests, Linux `.so` regression | `docs/bundle_publish_standard.md` §4.2/§5/§6, `docs/bundle_execution_abi.md` (artifacts/extensions), `docs/runtime_matrix.md` |
| Windows Python bundle manifest/build/pack | `bundle validate` both cells, `pack --all-envs` fixture with `.so` + `.pyd`, verify scripts tests, manifest environment selection tests, `pytest` unit tests for `.pyd` naming | `docs/bundle_publish_standard.md`, `docs/runtime_matrix.md`, `docs/bundle_builder_guide.md`, bundle `README.md`/`BUILD.md` + zh-CN |
| Windows CLI release/install/distribution (`flashcli.exe`, `flashcli-bundle[infer]` source) | release/evidence/checksum tests, packaged smoke on Windows (`flashcli version`, `run`/`serve`, `upgrade` safe refusal/replacement), installer tests if packaged | `docs/release_assets.md`, `docs/installer_usage.md`, `docs/cli_guide.md`, `docs/release_verification_standard.md`, `docs/installation`/`README` docs + zh-CN |
| Test profile/docs-only changes | `scripts/test.py --list-steps` / profile capability tests, Windows profile e2e | `docs/development_verification_standard.md`, `docs/testing_standard.md`, `AGENTS.md` Windows test notes |

### 9.4 Audit conclusion

The Python-first plan is directionally correct, but before implementation it must
be treated as **PY-0…PY-14 with the corrections above**, not only PY-0…PY-10.
The highest-risk omissions are: Windows `inferexec` runtime semantics (not a
compile issue), `uv`/standalone Python Windows provisioning details, CUDA
tag↔PyTorch index/DLL alignment, `.pyd` probe/DLL-directory handling in both
implementations, the new `runtime_cache` path rules, the `flashcli-bundle[infer]`
distribution source on Windows, and the lack of a native Windows test profile.
All of these are accounted for in the revised checklist and mapping table.


## 10. Implementation status (2026-12-18)

The Python-first Windows path is implemented and exercised on native Windows
hosts (RTX 4060 / Python 3.11 / CUDA 130 and RTX 3060 / Python 3.12 / CUDA 130):
`dev`, `heavy`, and `gate` Windows variants pass natively (shared unit/contract
tests, Windows Go packages, native Python infer E2E, and cargo tests); Linux
variants retain their GPU-gated gate. Native Windows `native-abi`/`native-exec`
lanes remain deferred and fail closed. The old `windows-python` profile was
retired in favor of explicit platform variants; `--gpu` was removed (GPU blocks
are required by default and `--skip-gpu` is the explicit, recorded waiver).

| ID | Status | Landed / remaining |
|---|---|---|
| PY-0 | Done | `nativeabi` and `cuda` use build-tagged loaders; `cuda.Ensure` is a no-op on Windows; native lanes return explicit unsupported errors; cross-compile `GOOS=windows go build ./cmd/flashcli` passes. |
| PY-1 | Done | `inferexec` splits Unix `syscall.Exec` and Windows child process (inherited stdio, env, exit-code propagation, Ctrl+C handling); `BuildEnv` strips case-sensitive Windows keys plus `PYTHONHOME`/`PYTHONSTARTUP`/`PYTHONUSERBASE`; Windows tests cover exit code 0/7. |
| PY-2 | Done | `Scripts\python.exe` for bundle venvs; `py -3.x` preferred then `python` discovery; `pythonprovision` Windows triplets, root layout, file-existence executable check, symlink skip; mirror script requires Linux 10 + Windows x86_64 (9 assets for tag `20260602`: 3.10 aarch64 Windows is not published). |
| PY-3 | Done | uv resolves `win_amd64`/`win_arm64` wheels, writes `uv.exe`, supports the Windows GitHub zip fallback, and does not force `UV_LINK_MODE=hardlink` on Windows. Real Windows run provisioned uv 0.13.15 from the PyPI index. |
| PY-4 | Done | Python infer accepts `windows`, finds `nvidia-smi` via `%SystemRoot%\System32`, parses `CUDA UMD Version:`/`CUDA Version:`; Go `doctor` resolves `py -3.x`; `venv.TorchIndex` uses the detected CUDA tag. Verified host key `sm89-cu130-windows-x86_64-py311` on Windows. |
| PY-5 | Done | `.pyd` naming/validation/probe/load in Go + Python, Windows DLL directory registration (`os.add_dll_directory` + child `PATH`), ELF host-ABI skip on Windows, cross-OS extension skip; `bundle validate` now rejects `.so` in Windows cells and `.pyd` in Unix cells; tests added. |
| PY-6 | Done (verified on RTX 3060, packaging corrected) | Python activation discovers/preloads Windows CUDA DLLs (`cudart64_*`/`cublas64_*`/`cublasLt64_*`, runtime/substrate, `torch/lib`, `nvidia/*/bin`, `CUDA_PATH\bin`) with actionable errors; Go `cuda.Ensure` no-op on Windows. Verified on 2026-12-18 on a native Windows RTX 3060 host (SM86, Python 3.12, CUDA 130). The packaging audit found the initial `xym/OmniVoice:1.0.3` Windows cell carried PE images with `.so` names (violating the `.pyd` extension rule) and pycache in the working copy; the corrected 48-file bundle (4 environment cells, Windows `.pyd` names, Python-source-only `flash_rt/`, no `__pycache__`/`.pyc`) passes full `bundle validate`, `run` (10.40 s 24 kHz WAV, accuracy 0.99/seed 42, RTF 0.168, peak 2564 MiB) and `serve` `/health` + `/v1/audio/speech` with identical WAV SHA256 plus TTS negative checks. Evidence: `dist/acceptance/omnivoice-3060-compliant-20261218/`. FlashHub `1.0.3` still needs the bundle owner to republish this corrected tree. |
| PY-7 | Deferred (shared parts done) | Shared pack/verify/manifest scripts are `.pyd`/Windows-aware (and `pack_bundle.sh` accepts `--os-name/--arch`); the shared validators now enforce OS-matching `.so`/`.pyd` extensions; existing `bundles/` stay Linux-only with their POSIX build scripts. The dedicated Windows bundle example + MSVC/clang-cl FlashRT `.pyd` build flow is explicitly **not planned** in this delivery (maintainer decision, 2026-12-18). |
| PY-8 | Done | Platform-aware unit tests, Windows `.pyd`/DLL/uv/provision/venv tests, and native Windows E2E (`e2e/windows`: `flashcli run` + `serve` through real `Scripts\python.exe`, local bundle venv, `/health`) run through the Windows variants of `dev`/`heavy`/`gate`. |
| PY-9 | Done | `scripts/build_go.sh` builds `flashcli-windows-amd64.exe`; `scripts/release_go.sh` stages and uploads it in every full release; `selfupdate.AssetName` uses `.exe`; `flashcli upgrade` swaps a running Windows `.exe` via `.old` backup with next-launch cleanup; docs and release tests updated. |
| PY-10 | Done | Windows `native-abi` (loader/CLI errors) and `native-exec` (`nativeexec.Start`) fail closed with explicit unsupported errors; tests assert this. |
| PY-11 | Done | `ref.Parse` handles Windows drive/mixed-separator paths; Go/Python local bundle ID tests; `runtime_cache` rejects Windows junctions/reparse links (`isLinkLike`), and Windows runtime-cache/path/env-propagation tests pass (E2E asserts `FLASHCLI_CACHE_DIR` under `models/derived`). |
| PY-12 | Done | Standalone `flashcli-windows-amd64.exe` resolves `flashcli-bundle[infer]` from `FLASHCLI_BUNDLE_PIP_SPEC`, a local checkout, a prebuilt `flashcli_bundle-*.whl` beside the executable or under `FLASHCLI_HOME/lib`, then the configured git fallback. The desktop installer and Windows embed zip already ship the wheel under `payload/`. Verified a standalone copy outside the checkout (`version`, `doctor`, `run`) with the wheel next to the exe; unit tests cover both wheel locations. |
| PY-13 | Done | Windows system capabilities check `cl`/`clang-cl`/`clang`/`gcc`, give Visual Studio Build Tools hints, and fail closed for automatic installation; tests added. |
| PY-14 | Done (`.pyd` fixture optional) | Added explicit Windows platform variants, platform-aware capability probes, `e2e/windows` module/E2E, updated test/verification docs, and `AGENTS.md`. A compiled `.pyd` fixture remains optional until a C toolchain fixture is available. |

Verification commands:

```bash
python scripts/test.py dev
python scripts/test.py heavy
python scripts/test.py gate
```

Current verification state: the Windows `gate` variant runs the shared
unit/contract/parity tests, CLI integration and offline sync, native
`run`/`serve`/`upgrade` E2E, real GPU doctor acceptance, the Windows-runnable Go
packages, and cargo tests. The Linux `dev` variant passes through explicit WSL
execution. Default phase resumption is verified by rerunning `gate`;
`--with-wsl` aggregation and Linux release fail-closed behavior are covered by
runner tests and WSL verification. Ubuntu 22.04 package build (amd64 + arm64)
and the Linux amd64 install smoke have been exercised; the test standard now
requires that build/install smoke run in a dedicated disposable 22.04 test
distro/VM with full cleanup. The 3060 OmniVoice packaging audit and corrected-
tree re-run are recorded in `PY-6` above (`dist/acceptance/omnivoice-3060-compliant-20261218/compliance.json`
and `summary.json`); a FlashHub pull cache only downloads the selected
environment, so `bundle validate` on the cache directory reports the other
declared environments as missing entry files—validate the full bundle source
tree instead.
The clean Windows VM matrix (FLASHTEST-VHD, checkpoints
`clean-no-wsl-v2`/`clean-no-wsl-v3`/`installed-logon`/`wsl-ready-logon`) passes
scenarios 01-08 on 2026-12-18. Windows `install_smoke` builds both installer
flavors and writes `dist/windows-package.json` plus
`dist/windows-wsl-package.json`; clean-VM verification uses both checkpoints
(`clean-no-wsl-v3` for native, `wsl-ready-logon` for WSL) and requires an
elevated shell with `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD`. On
2026-12-21 both flavors passed on `FLASHTEST-VHD` on the final reviewed tree:
native used `clean-no-wsl-v3` and WSL used `wsl-ready-logon`; both evidence
records carry `install_smoke=true`, `cleanup_ok=true`,
`host_install_override=false` and `clean_vm.cleanup_ok=true`. Host smoke remains
a non-clean development fallback and is not release evidence.
The `desktop` profile auto-provisions a disposable `windows-wsl` daemon through
`tests/e2e/desktop/run_desktop_acceptance.py` (current Linux binaries, overlay
per-run home on a read-only base home in `flashserver_test_ubuntu24`, automatic
host loopback proxy only when WSL cannot reach FlashHub, stale-run cleanup, full
teardown including distro termination; native Windows/Linux auto targets remain
reserved). The single-model UI flows (preload/models/request/app/ui) pass
re-entrantly without manual daemon startup.
Native Windows implementation is now in section 12. The Windows `gate` variant
runs the platform-aware `internal/server` gateway/scheduler/API tests natively;
a real model-request E2E through the native `flashserver` daemon is still open.
Desktop UI Automation still
defaults to `windows-wsl`. The final fresh all-platform `release` (which
`scripts/test.py` refuses until the commit is on `origin/dev`) and the PR into
`dev` remain follow-ups.

## 11. Repository bundle Windows support matrix (2026-12-18)

Decision: the bundles checked into `bundles/` remain **Linux-only** for this
delivery. They declare only Linux environment keys, build FlashRT `.so` cells
with POSIX shell/CMake scripts, and their Windows dependency/runtime cells have
not been built or verified. The shared pack/manifest helpers are already
Windows-aware (`.pyd` or PE `.so` cells, `--os-name/--arch`), so a bundle can be
ported incrementally without adding model-specific logic to the Go host.

| Bundle | Entry / declared environment | Windows status | Main gap before Windows support |
|---|---|---|---|
| `groot_n16` | Python script, `sm120-cu130-linux-x86_64-py312` | Linux-only (not claimed) | Windows FlashRT cell, MSVC build output, Windows wheel audit for GR00T deps |
| `groot_n17` | Python script, `sm120-cu130-linux-x86_64-py310` | Linux-only (not claimed) | Same, plus `dm-tree`/`av`/OpenCV Windows wheel audit and POSIX build script |
| `higgs_audio` | Python engine, `sm120-cu130-linux-x86_64-py310` | Linux-only (not claimed) | Windows FlashRT cell and Windows bundle build flow |
| `pi05_libero` | Python engine, `sm120-cu130-linux-x86_64-py312` | Linux-only (not claimed) | Windows FlashRT cell, MSVC build output, POSIX build script |
| `pi05_libero_nexus` | native-abi, `sm120-cu130-linux-x86_64` | Fail-closed on Windows | Windows `native-abi` lane is deferred and fails closed |
| `qwen36_27b_nvfp4` | Python engine, `sm120-cu130-linux-x86_64-py312` | Linux-only (not claimed) | Windows FlashRT kernel/DLL cell and MSVC build flow |
| `qwen3_8b_nvfp4` | Python engine, `sm120-cu130-linux-x86_64-py312` | Linux-only (not claimed) | Same as `qwen36_27b_nvfp4` |
| `qwen3_vl_8b_nvfp4` | Python engine, `sm120-cu130-linux-x86_64-py312` | Linux-only (not claimed) | Same, plus vision dependency wheel audit |
| `wan22` | Python engine, `sm120-cu130-linux-x86_64-py310` | Linux-only (not claimed) | Windows FlashRT cell, Python 3.10/3.12 wheel audit, POSIX build script |
| `xym/OmniVoice:1.0.3` (external, not in `bundles/`) | Python engine, `sm86-cu130-windows-x86_64-py312` (+ Linux envs) | **Verified on RTX 3060 Windows after packaging correction** (2026-12-18) | Windows SM86 cell now uses `.pyd` names and has no pycache; FlashHub `1.0.3` still needs the owner to republish the corrected tree |

Verification for the external OmniVoice Windows cell is recorded in section 10;
the corrected tree passes the generic/TTS packaging checklist and the shared
`bundle validate` OS-extension rule.

## 12. Native Windows full-stack implementation status (2026-12-18)

The native Windows runtime/Agent/Setup/Desktop/installer path is now
implemented on branch `docs/windows-native-bundle-assessment` alongside the
existing WSL flavor:

- **Native daemon:** `flashserver-windows-amd64.exe` is a Go release build
  target (`build_go.sh`, `build_windows_package.ps1`), acquires a per-user
  single-instance lock under `FLASHCLI_HOME/flashserver/instance.lock`, serves
  `/health`, `/api/v1/*`, and `/v1/*` directly on Windows, and runs model
  children in kill-on-close Job Objects (`go/internal/winjob`,
  `go/internal/modelrun/process_windows.go`). It never probes or invokes WSL.
- **Native Agent:** `flashserver-agent --backend native` owns one per-user
  `flashserver.exe` inside a kill-on-close Job Object, consumes a one-shot
  `FLASHCLI_HOME/flashserver/start-once` marker for install/repair starts,
  reads the independent autostart marker
  (`FLASHCLI_HOME/flashserver/autostart`), and exposes native status/start/stop/
  restart/autostart/logs. It does not continuously restart a daemon that crashes
  while the Agent remains alive. `--backend wsl` retains the WSL/systemd adapter.
- **Native setup:** `flashserver-setup --backend native` is the default
  Windows backend: current-user install under
  `%LOCALAPPDATA%\Programs\flashcli-server`, config/client state under
  `%LOCALAPPDATA%\flashcli-desktop`, `FLASHCLI_HOME` under
  `%USERPROFILE%\.flashcli`, bundled protocol wheel copied to
  `FLASHCLI_HOME/lib`, hidden `wscript.exe` wrapper registered in the current
  user's `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` logon entry (an
  `ONLOGON` scheduled task requires admin rights and would break the no-admin
  contract), no UAC elevation for service control, and `--no-service`,
  `--start-service`, `--stop-service`, `--enable-autostart`/`--disable-autostart`,
  and `--uninstall --purge-*`. `Detect` no longer probes WSL.
- **Desktop:** Windows native mode is selected when `%LOCALAPPDATA%\
  flashcli-desktop\config.json` exists or the Agent reports `backend: native`;
  it hides WSL resource panels/checkboxes, never calls `wsl.exe`, and uses the
  Agent/setup native path for start/stop/autostart. WSL mode is preserved.
- **Installers:** two mutually exclusive Inno installers are built:
  `flashcli-desktop-setup-windows-amd64.exe` (default native, lowest
  privileges, `%LOCALAPPDATA%\Programs\flashcli-server`) and
  `flashcli-desktop-setup-windows-wsl-amd64.exe` (admin, WSL). Each detects the
  other flavor, offers to uninstall it first, and optionally cleans old data.
  The clean-VM smoke (`tests/release/windows-vm/scenarios/11-installer-smoke.ps1`)
  branches by flavor: native runs in a no-WSL checkpoint and verifies no
  `wsl.exe` use/scheduled task, the HKCU logon entry, Agent/daemon health, and
  cleanup; WSL keeps the existing disposable-distro flow. Evidence is split
  into `dist/windows-package.json` (native, includes embed hash) and
  `dist/windows-wsl-package.json` (WSL); `release_go.sh` verifies both, and
  the host-embed zip contains both native Windows and Linux (WSL) payloads.
- **Tests added:** Windows native adapter tests (`runtimecontrol`), native
  setup/no-service/asset/purge tests (`setup`), Windows Job Object tests
  (`winjob`), extended Windows setup package test script, installer/release
  static policy tests, and a real non-admin native lifecycle E2E
  (`tests/e2e/windows/test_native_runtime_lifecycle.py`) covering install,
  HKCU entry, autostart toggle, stop/start via Agent API, Agent crash cleanup
  via Job Objects, and uninstall purge. The lifecycle E2E passes on the Windows
  host without touching an existing host Agent; both installers compile with
  Inno Setup 6.7.3 and contain the expected payload assets.
- **Latest local verification (2026-12-21):** the native lifecycle E2E
  (`tests/e2e/windows/test_native_runtime_lifecycle.py`) plus unit/script
  policy/profile tests pass; `desktop` cargo tests pass (84 passed). The
  lifecycle E2E also covers repair with autostart disabled, cleanup of the VBS
  supervision loop, and Agent single-instance behavior. `internal/server`
  gateway/scheduler/API tests now use platform-aware fixtures and run natively
  through Windows `dev`/`pr`/`heavy`/`gate`; `flow_linux_test.go` remains
  Linux-only process-spawn coverage. The final Windows gate passed (480 pytest
  tests plus all Windows Go packages including `internal/server`, and 84 cargo
  tests); `go vet` on the changed Go packages also passed. `install_smoke` passed
  both clean-VM flavors on `FLASHTEST-VHD`: native on `clean-no-wsl-v3` and WSL
  on `wsl-ready-logon`, with `cleanup_ok=true` and
  `host_install_override=false`. The native clean-VM run exposed and fixed two
  defects in the smoke/installer path: `Start-Process -Wait` waited for the
  Agent/daemon descendants, and the native Inno progress parser included the
  PHASE message in the percentage token. The full `dev` profile was not rerun.
- **Review follow-up (2026-12-21, feature branch only):** moved portable
  `venv`/`pythonprovision` tests out of the `!windows` tag; recorded Windows PIDs
  are now checked against the expected executable before reuse or termination
  (`go/internal/winproc`, with stale/reused-PID tests); the `flashserver-setup`
  CLI rejects Windows install/repair that would mix native and WSL flavors using
  installed-product records, an installed-flavor marker, and on-disk state; and
  the native lifecycle E2E covers Agent-managed `/v1/runtime/ensure` (setup runs
  with `--agent-managed`, the running Agent is not replaced, the Agent starts
  the daemon, and a second ensure is idempotent). Targeted tests passed:
  `go test ./internal/venv ./internal/pythonprovision ./internal/winproc
  ./internal/runtimecontrol ./internal/setup ./cmd/flashserver-setup`, plus the
  two focused E2E tests in
  `tests/e2e/windows/test_native_runtime_lifecycle.py`. These code changes were
  not followed by a fresh full `gate` or clean-VM run; the full Windows
  gate/clean-VM evidence above was captured before this review follow-up
  (pre-consolidation history) and is recorded in the `dist/test-reports/` and
  `dist/windows*-package.json` evidence files.
- **Linux/WSL follow-up (2026-12-21):** running the affected packages under WSL
  (`flashserver_test_ubuntu24`, Linux amd64, Go 1.24.5) exposed a test-only
  compile break from the portable-test split: both `protocol_test.go` and
  `installer_test.go` declared `captureRunner`, and the Unix `venv_test.go`
  needed its `failRunner` restored. Fixed before consolidation; `go test -count=1
  ./internal/venv ./internal/pythonprovision ./internal/runtimecontrol
  ./internal/setup ./internal/winproc` now passes in WSL. Linux production code
  is unchanged; the Linux stub build still passes.
- **Remaining validation:** a real model-request E2E through the native Windows
  `flashserver` daemon and a native desktop UI Automation target remain open.
  The current RTX 4060 (SM89) host has no matching SM89 Windows cell or cached
  weights; the RTX 3060 (SM86) test host has the cached Windows OmniVoice
  bundle/runtime/weights, but the real-model run was paused while that host is
  in use by colleagues. It still needs a successful real request through the
  native daemon. Desktop UI Automation still defaults to `windows-wsl`; the
  native auto target remains unimplemented and needs native provisioning plus
  cached serve models. The full all-platform `release` (including its Linux/WSL
  half) still requires the commit to be on `origin/dev` via an approved PR;
  nothing was released and `main`/`dev` were not modified; the consolidated
  review-follow-up history is pushed to the remote feature branch only.
