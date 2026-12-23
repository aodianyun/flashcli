package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/inferexec"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/nativeabi"
	"github.com/aodianyun/flashcli/go/internal/nativeexec"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/postpull"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/ref"
)

func runCmd() *cobra.Command   { return runServeCmd("run") }
func serveCmd() *cobra.Command { return runServeCmd("serve") }

// resolveManifestOnly resolves just the bundle manifest for --help: a local
// path is read directly; a FlashHub ref downloads only flashcli-bundle.json
// (no bundle tree, weights, or runtime).
func resolveManifestOnly(refStr string) (*manifest.Manifest, string, error) {
	_, variant, err := ref.SplitVariant(refStr)
	if err != nil {
		return nil, "", err
	}
	m, _, err := host.BundleManifestForDisplay(refStr)
	if err != nil {
		return nil, "", err
	}
	return m, variant, nil
}

func runServeCmd(capability string) *cobra.Command {
	short := "Run a bundle once"
	if capability == "serve" {
		short = "Serve a bundle over HTTP"
	}
	return &cobra.Command{
		Use:                capability + " <ref> [OPTIONS]",
		Short:              short,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				fmt.Fprintf(cmd.OutOrStderr(), "usage: flashcli %s <ref> [OPTIONS]\n", capability)
				return ErrFailed
			}
			hf := peelHostFlags(args)
			if hf.Ref == "" {
				if hf.WantsHelp {
					fmt.Fprintf(cmd.OutOrStdout(), "Usage: flashcli %s REF[@variant] [OPTIONS]\nTry 'flashcli %s <ref> --help' for bundle-specific options.\n", capability, capability)
					return nil
				}
				fmt.Fprintf(cmd.OutOrStderr(), "usage: flashcli %s <ref> [OPTIONS]\n", capability)
				return ErrFailed
			}
			if err := runPrelude(cmd.Context(), capability, args, hf); err != nil {
				return failed(cmd, err)
			}
			return nil
		},
	}
}

func runPrelude(ctx context.Context, capability string, args []string, hf hostFlags) error {
	quiet := hf.Quiet || envBool("FLASHCLI_QUIET")
	progress.SetQuiet(quiet)
	// --help only needs the manifest (no bundle tree / weights / runtime).
	if hf.WantsHelp {
		m, variant, err := resolveManifestOnly(hf.Ref)
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stdout, bundleHelp(m, capability, variant))
		return nil
	}
	timer := newStartupTimer()
	bundleRoot, version, variant, err := ensureBundleRef(hf.Ref, quiet, false)
	if err != nil {
		return err
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil {
		return err
	}
	m, err = applyEnv(m)
	if err != nil {
		return err
	}
	if _, err := manifest.ResolveVariant(m, variant); err != nil {
		return err
	}
	spec := m.EntryFor(capability, variant)
	if spec == nil {
		return fmt.Errorf("bundle %q does not support %s", m.Name, capability)
	}
	if version == "local" {
		if _, err := writeLocalMarkers(m, bundleRoot, variant); err != nil {
			return err
		}
	}
	timer.mark("bundle")
	if _, err := preflightBundle(m, bundleRoot, "", quiet, !hf.NoAutoInstall); err != nil {
		return err
	}
	timer.mark("preflight")
	switch spec.Kind {
	case "native-exec":
		return runNativeExec(ctx, m, spec, bundleRoot, version, variant, capability, args, hf)
	case "native-abi":
		if nativeabi.HasSessionLibrary(spec) {
			return runNativeSession(ctx, m, spec, bundleRoot, version, variant, capability, args, hf)
		}
		return runNativeABI(capability)
	default:
		return runPythonBackend(ctx, m, bundleRoot, version, variant, capability, args, hf, timer)
	}
}

func runPythonBackend(ctx context.Context, m *manifest.Manifest, root, version, variant, capability string, args []string, hf hostFlags, timer *startupTimer) error {
	quiet := hf.Quiet || envBool("FLASHCLI_QUIET")
	// The host downloads weights into the documented cache layout
	// (models/<name>/<version>/<weights_dir>, bundle_publish_standard.md §4.4.1);
	// the infer process resolves them from there (FLASHCLI_CHECKPOINT in script
	// mode, load(checkpoint) in engine mode). Do not inject --checkpoint: it
	// would break script entries whose argparse does not accept it.
	_, _, extraEnv, err := resolveWeights(ctx, m, root, version, variant, quiet, hf)
	if err != nil {
		return err
	}
	timer.mark("weights")
	// Runtime preparation (preflight, system requirements, venv, protocol
	// schema, CUDA) is one shared pipeline. The loopback readiness switches
	// (FLASHCLI_SKIP_PREFLIGHT / FLASHCLI_SKIP_VENV_SETUP / FLASHCLI_FORCE_VENV)
	// are honored inside host.EnsureRuntime, not re-implemented here.
	runtimeID, python, err := host.EnsureRuntimeForRun(ctx, m, root, version, variant, quiet, hf.NoAutoInstall)
	if err != nil {
		return err
	}
	if python == "" {
		return fmt.Errorf("bundle %q has no Python runtime", m.Name)
	}
	timer.mark("runtime")

	// Forward the original argv (ref + flags) to infer, as reexec.py does.
	argv := inferexec.BuildArgv(python, capability, args)
	env := inferexec.BuildEnv(os.Environ(), runtimeID, root, filepath.Dir(filepath.Dir(python)))
	env = append(env, extraEnv...)
	env = append(env, runtimeInferEnv(resolveEnvKey(m))...)
	if spec := m.EntryFor(capability, variant); spec != nil && spec.Mode != "script" && hf.MTPCheckpoint != "" {
		env = append(env, "FLASHRT_QWEN36_MTP_CKPT_DIR="+hf.MTPCheckpoint)
	}
	if capability == "serve" {
		env = append(env, timer.env())
		if !quiet {
			// One line in the serve log so a slow start can be split into host
			// preparation and the infer process's own phases.
			fmt.Fprintln(os.Stderr, timer.line())
		}
	}
	return inferexec.Exec(python, argv, env)
}

// runtimeInferEnv is the host-owned runtime selection contract for the infer
// child. Symbolic v4 fallback keys have no CUDA syntax, so the host also
// injects the probe-derived CUDA tag when the selected environment is CUDA.
func runtimeInferEnv(envKey string) []string {
	envKey = strings.TrimSpace(envKey)
	if envKey == "" {
		return nil
	}
	out := []string{"FLASHCLI_RUNTIME_ENV_KEY=" + envKey}
	if cudaTag := preflight.RuntimeCudaTag(envKey); cudaTag != "" {
		out = append(out, "FLASHCLI_RUNTIME_CUDA_TAG="+cudaTag)
	}
	return out
}

func runNativeABI(capability string) error {
	if capability == "serve" {
		return errors.New("native-abi serve requires native.session_library (see docs/bundle_execution_abi.md §7.6)")
	}
	return errors.New("native-abi run requires native.session_library; the non-session capsule drive face is not implemented in the CLI yet")
}

func runtimeCacheDirFor(m *manifest.Manifest, version string) string {
	if m == nil || !m.HasRuntimeCache() {
		return ""
	}
	return host.RuntimeCacheDir(m, version)
}

func runtimeCacheCapacityFor(m *manifest.Manifest) string {
	if m == nil || !m.HasRuntimeCache() {
		return ""
	}
	capacity, ok := m.RuntimeCacheCapacityBytes()
	if !ok || capacity <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", capacity)
}

// resolveWeights delegates to the shared host weight preparation.
func resolveWeights(ctx context.Context, m *manifest.Manifest, abs, version, variant string, quiet bool, hf hostFlags) (string, map[string]string, []string, error) {
	checkpoint, extra, env, err := host.ResolveWeights(ctx, m, abs, version, variant, quiet, hf.Checkpoint)
	if err != nil {
		return "", nil, nil, err
	}
	return checkpoint, extra, mapEnv(env), nil
}

func mapEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func runNativeExec(ctx context.Context, m *manifest.Manifest, entry *manifest.EntrySpec, root, version, variant, capability string, args []string, hf hostFlags) error {
	spec, err := nativeexec.SpecFromEntry(entry)
	if err != nil {
		return err
	}
	quiet := hf.Quiet || envBool("FLASHCLI_QUIET")
	checkpoint, extra, extraEnv, err := resolveWeights(ctx, m, root, version, variant, quiet, hf)
	if err != nil {
		return err
	}
	_, rel, err := resolveRuntimeRel(m)
	if err != nil {
		return err
	}
	tokenizer := strings.TrimSpace(os.Getenv("FLASH_RT_PALIGEMMA_TOKENIZER"))
	if tokenizer == "" {
		tokenizer = postpull.DefaultPaligemmaPath()
	}
	opts := mergeOptions(optionDefaults(m, capability, variant), parseFlags(args))
	ph := nativeexec.Placeholders{
		Checkpoint:         checkpoint,
		BundleRoot:         root,
		ModelsDir:          paths.Models(),
		Preset:             m.Name,
		Variant:            variant,
		RuntimeDir:         filepath.Join(root, filepath.FromSlash(rel)),
		Tokenizer:          tokenizer,
		CacheDir:           runtimeCacheDirFor(m, version),
		CacheCapacityBytes: runtimeCacheCapacityFor(m),
		Extra:              extra,
		Options:            opts,
	}
	process, err := nativeexec.Start(ctx, spec, ph, extraEnv)
	if err != nil {
		return err
	}
	defer func() { _ = process.Close(context.Background()) }()

	// Payload = option defaults overlaid with CLI flags (the backend maps
	// option→port generically).
	payload := map[string]any{}
	for k, v := range opts {
		payload[k] = v
	}
	for k, v := range parseFlags(args) {
		payload[k] = v
	}

	if capability == "serve" {
		if spec.Transport == "http" {
			endpoint := process.Endpoint()
			progress.Note("native-exec serve: %s (no Python)", endpoint)
			waitForSignal()
			return nil
		}
		return fmt.Errorf("native-exec serve over stdio is not implemented yet")
	}

	out, err := process.Run(ctx, payload)
	if err != nil {
		return err
	}
	blob, _ := json.MarshalIndent(out, "", "  ")
	fmt.Fprintln(os.Stdout, string(blob))
	return nil
}

// parseFlags maps non-host --flags to a payload for native backends.
func parseFlags(args []string) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "--") {
			continue
		}
		key := strings.TrimPrefix(a, "--")
		if eq := strings.IndexByte(key, '='); eq >= 0 {
			if !hostFlagNames["--"+key[:eq]] {
				out[key[:eq]] = key[eq+1:]
			}
			continue
		}
		if hostFlagNames["--"+key] {
			if i+1 < len(args) && flagValue(args[i+1]) {
				i++
			}
			continue
		}
		if i+1 < len(args) && flagValue(args[i+1]) {
			out[key] = args[i+1]
			i++
		} else {
			out[key] = true
		}
	}
	return out
}

// flagValue distinguishes a value from the next known host short flag. Any
// other token — including a negative number or a value beginning with a single
// dash — is a value; `--long` always starts a new flag.
func flagValue(s string) bool {
	if s == "" {
		return false
	}
	if !strings.HasPrefix(s, "-") || s == "-" {
		return true
	}
	if strings.HasPrefix(s, "--") {
		return false
	}
	return s != "-q" && s != "-h"
}

func waitForSignal() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
