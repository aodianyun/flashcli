package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"

	"github.com/aodianyun/flashcli/go/internal/cuda"
	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/hostabi"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/native"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/progress"
	"github.com/aodianyun/flashcli/go/internal/ref"
	"github.com/aodianyun/flashcli/go/internal/runtime"
	"github.com/aodianyun/flashcli/go/internal/venv"
	"github.com/aodianyun/flashcli/go/internal/version"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

// BundleManifest returns the parsed bundle manifest without syncing the bundle
// tree. A cached FlashHub bundle is read locally; otherwise only
// flashcli-bundle.json is fetched to a temporary directory, so admission checks
// (VRAM/RAM/capabilities) can run before a large download.
func BundleManifest(refStr string) (*manifest.Manifest, string, error) {
	return bundleManifest(refStr, false)
}

// BundleManifestForDisplay is BundleManifest for a frontend that keeps using
// the parsed manifest after the call (help, `models show`). A downloaded
// manifest and its root are cached under cache/manifest instead of a temporary
// directory that is removed on return.
func BundleManifestForDisplay(refStr string) (*manifest.Manifest, string, error) {
	return bundleManifest(refStr, true)
}

func bundleManifest(refStr string, persist bool) (*manifest.Manifest, string, error) {
	body, _, err := ref.SplitVariant(refStr)
	if err != nil {
		return nil, "", err
	}
	if !ref.IsFlashHub(refStr) {
		abs, err := filepath.Abs(body)
		if err != nil {
			return nil, "", err
		}
		m, err := manifest.Load(abs)
		return m, abs, err
	}
	p, err := ref.Parse(body)
	if err != nil {
		return nil, "", err
	}
	repoURL, err := flashhub.RepoURL(flashhub.APIBase(), p.Namespace, p.Name, p.Version)
	if err != nil {
		return nil, "", err
	}
	cacheKey := weights.TreeKey(p.Name, p.Version)
	bundleDir := filepath.Join(paths.Bundles(), filepath.FromSlash(cacheKey))
	if bundleMarkerValid(filepath.Join(bundleDir, flashhub.MarkerName)) {
		m, err := manifest.Load(bundleDir)
		return m, bundleDir, err
	}
	// Legacy/synced caches may only have the preset marker; treat it as the
	// same local cache view the CLI exposes.
	if marker := runtime.ReadPresetMarker(cacheKey); marker != nil {
		if root := stringValue(marker["bundle_root"]); root != "" {
			if m, lerr := manifest.Load(root); lerr == nil {
				return m, root, nil
			}
		}
	}
	destDir := ""
	if persist {
		destDir = filepath.Join(paths.Cache(), "manifest")
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return nil, "", err
		}
	} else {
		tmp, err := os.MkdirTemp("", "flashcli-manifest-")
		if err != nil {
			return nil, "", err
		}
		defer os.RemoveAll(tmp)
		destDir = tmp
	}
	dest := filepath.Join(destDir, strings.ReplaceAll(cacheKey, "/", "_")+".json")
	client := flashhub.NewClient()
	client.UserAgent = "flashcli/" + version.Version
	data, err := client.DownloadManifest(context.Background(), repoURL, dest, false, true)
	if err != nil {
		return nil, "", err
	}
	m, err := manifest.LoadData(data, destDir)
	if err != nil {
		return nil, "", err
	}
	return m, destDir, nil
}

// EnsureBundle resolves a local path or FlashHub ref to a local bundle root,
// syncing the tree on first use.
func EnsureBundle(refStr string, quiet, force bool) (root, ver, variant string, err error) {
	return EnsureBundleContext(context.Background(), refStr, quiet, force)
}

// EnsureBundleContext is EnsureBundle with cancellation and progress context.
func EnsureBundleContext(ctx context.Context, refStr string, quiet, force bool) (root, ver, variant string, err error) {
	body, variant, err := ref.SplitVariant(refStr)
	if err != nil {
		return "", "", "", err
	}
	if !ref.IsFlashHub(refStr) {
		abs, err := filepath.Abs(body)
		if err != nil {
			return "", "", "", err
		}
		return abs, "local", variant, nil
	}
	p, err := ref.Parse(refStr)
	if err != nil {
		return "", "", "", err
	}
	repoURL, err := flashhub.RepoURL(flashhub.APIBase(), p.Namespace, p.Name, p.Version)
	if err != nil {
		return "", "", "", err
	}
	cacheKey := weights.TreeKey(p.Name, p.Version)
	bundleDir := filepath.Join(paths.Bundles(), filepath.FromSlash(cacheKey))
	manifestPath := filepath.Join(bundleDir, flashhub.ManifestPath)
	doneMarker := filepath.Join(bundleDir, flashhub.MarkerName)
	if !force && bundleMarkerValid(doneMarker) {
		return bundleDir, p.Version, variant, nil
	}
	client := flashhub.NewClient()
	client.UserAgent = "flashcli/" + version.Version
	manifestMap, err := client.DownloadManifest(ctx, repoURL, manifestPath, false, quiet)
	if err != nil {
		return "", "", "", err
	}
	m, err := manifest.LoadData(manifestMap, bundleDir)
	if err != nil {
		return "", "", "", err
	}
	if _, err := manifest.ResolveVariant(m, variant); err != nil {
		return "", "", "", err
	}
	envKey, err := resolveEnvKey(m)
	if err != nil {
		return "", "", "", fmt.Errorf("bundle %q has no runtime environment for this machine: %w", m.Name, err)
	}
	if envKey == "" {
		return "", "", "", fmt.Errorf("bundle %q has no runtime environment for this machine", m.Name)
	}
	if _, err := client.SyncBundle(ctx, repoURL, bundleDir, m.RuntimeMap()[envKey], runtimeRels(m), quiet); err != nil {
		return "", "", "", err
	}
	runtimeID := runtime.IDFromRepo(repoURL, p.Name)
	abi := m.PythonABIOrEmpty()
	if err := runtime.WriteMarker(runtimeID, map[string]any{
		"runtime_id":  runtimeID,
		"source":      "repo",
		"repo_url":    repoURL,
		"env_key":     envKey,
		"python_abi":  abi,
		"bundle_root": bundleDir,
		"preset":      m.Name,
		"variant":     variant,
	}); err != nil {
		return "", "", "", err
	}
	if err := flashhub.WriteMarker(bundleDir, map[string]any{
		"source":       "flashhub",
		"repo_url":     repoURL,
		"cache_key":    cacheKey,
		"env_key":      envKey,
		"bundle_root":  bundleDir,
		"ref":          refStr,
		"runtime_id":   runtimeID,
		"weights_key":  weights.StoreKeyFor(m, p.Version),
		"weights_keys": weights.CandidateStoreKeys(m, p.Version, variant),
		"variant":      variant,
	}); err != nil {
		return "", "", "", err
	}
	if !quiet {
		if progress.SinkFromContext(ctx) != nil {
			// Structured consumers (flashserver jobs, CLI pull) must not see the
			// internal bundle ref; the caller already named the external model id.
			progress.NoteCtx(ctx, "Synced bundle -> %s (env %s)", paths.Display(bundleDir), envKey)
		} else {
			fmt.Fprintf(os.Stderr, "Synced %s -> %s (env %s)\n", refStr, paths.Display(bundleDir), envKey)
		}
	}
	InvalidateCaches()
	return bundleDir, p.Version, variant, nil
}

// recordModelID stores the normalized external identity in an existing bundle
// marker. Bundle refs stay internal; /api/v1/models exposes model_name:version.
// model_ids keeps requested aliases for legacy lookup; it is not a cache key.
func recordModelID(bundleRoot, refStr, modelID, modelName, modelVersion, deviceTag string) error {
	// The caller owns model-id resolution; the shared host only writes the
	// identity it is given. CLI pulls pass no identity.
	modelName = strings.Trim(strings.TrimSpace(modelName), "/")
	modelVersion = strings.TrimSpace(modelVersion)
	if modelName == "" || modelVersion == "" {
		return nil
	}
	path := filepath.Join(bundleRoot, flashhub.MarkerName)
	blob, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var marker map[string]any
	if err := json.Unmarshal(blob, &marker); err != nil {
		return err
	}
	normalized := modelName + ":" + modelVersion
	requested := strings.TrimSpace(modelID)
	if requested == "" {
		requested = normalized
	}
	ids := make([]string, 0, 3)
	for _, raw := range modelAliases(marker) {
		ids = appendUniqueString(ids, raw)
	}
	ids = appendUniqueString(ids, stringValue(marker["model_id"]))
	ids = appendUniqueString(ids, requested)
	ids = appendUniqueString(ids, normalized)
	primary := normalized
	if primary == "" {
		primary = requested
	}
	if primary == "" {
		primary = strings.TrimSpace(stringValue(marker["model_id"]))
	}
	if strings.TrimSpace(stringValue(marker["model_name"])) == strings.TrimSpace(modelName) &&
		strings.TrimSpace(stringValue(marker["model_version"])) == strings.TrimSpace(modelVersion) &&
		strings.TrimSpace(stringValue(marker["device_tag"])) == strings.TrimSpace(deviceTag) &&
		strings.TrimSpace(stringValue(marker["model_id"])) == primary {
		return nil
	}
	marker["model_name"] = strings.TrimSpace(modelName)
	marker["model_version"] = strings.TrimSpace(modelVersion)
	marker["device_tag"] = strings.TrimSpace(deviceTag)
	marker["model_id"] = primary
	marker["model_ids"] = ids
	return flashhub.WriteMarker(bundleRoot, marker)
}

func appendUniqueString(items []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return items
	}
	for _, item := range items {
		if item == value {
			return items
		}
	}
	return append(items, value)
}

// bundleMarkerValid reports whether a sync marker is complete enough to skip
// a re-sync. A crash can leave an empty/truncated marker; treating it as valid
// would hide the bundle from /api/v1/models forever. Identity fields are
// required: a parseable object without them cannot be trusted or repaired.
func bundleMarkerValid(path string) bool {
	blob, err := os.ReadFile(path)
	if err != nil || len(blob) == 0 {
		return false
	}
	var marker map[string]any
	if json.Unmarshal(blob, &marker) != nil || len(marker) == 0 {
		return false
	}
	if stringValue(marker["ref"]) == "" || stringValue(marker["cache_key"]) == "" {
		return false
	}
	return stringValue(marker["bundle_root"]) != "" || stringValue(marker["repo_url"]) != ""
}

// WriteLocalMarkers records runtime + preset markers for a local bundle.
func WriteLocalMarkers(m *manifest.Manifest, root, variant string) (string, error) {
	runtimeID := runtime.IDFromPath(root, m.Name)
	envKey := ResolveEnvKey(m)
	if err := runtime.WriteMarker(runtimeID, map[string]any{
		"runtime_id":  runtimeID,
		"source":      "local",
		"local_root":  root,
		"bundle_root": root,
		"env_key":     envKey,
		"preset":      m.Name,
	}); err != nil {
		return "", err
	}
	key := weights.CacheKeyFor(m, "local")
	if err := runtime.WritePresetMarker(key, map[string]any{
		"source":      "local",
		"local_root":  root,
		"runtime_id":  runtimeID,
		"bundle_root": root,
		"env_key":     envKey,
		"ref":         m.Name,
	}); err != nil {
		return "", err
	}
	return runtimeID, nil
}

// ResolveEnvKey resolves the runtime cell for the current host. It supports v4
// exact matches, explicit fallback blocks, and FLASHCLI_RUNTIME_ENV_KEY.
func ResolveEnvKey(m *manifest.Manifest) string {
	key, err := resolveEnvKey(m)
	if err != nil {
		return ""
	}
	return key
}

// detectHostGPU is replaceable in tests.
var detectHostGPU = preflight.DetectGPU

// hostEnvResolver snapshots the host GPU facts at most once. ListBundleRows
// reuses one resolver across cached bundles so resolving every v4 overlay costs
// one GPU probe per list request instead of one probe per bundle. It is not a
// cache across requests: every new listing sees current host facts.
type hostEnvResolver struct {
	once sync.Once
	gpu  *preflight.GpuInfo
}

func (r *hostEnvResolver) hostGPU() *preflight.GpuInfo {
	r.once.Do(func() {
		r.gpu = detectHostGPU()
	})
	return r.gpu
}

// resolveEnvKey is ResolveEnvKey with the selection error preserved so callers
// can report why a bundle cannot run here (wrong SM, driver too old, ...).
func (r *hostEnvResolver) resolveEnvKey(m *manifest.Manifest) (string, error) {
	info := r.hostGPU()
	hostKey := preflight.HostEnvKey(info, m.PythonABIOrEmpty())
	return m.ResolveEnvKey(hostKey, preflight.RuntimeCapabilities(info)...)
}

func (r *hostEnvResolver) applyEnv(m *manifest.Manifest) (*manifest.Manifest, error) {
	if m.FormatVersion < manifest.FormatVersionV4 {
		return m, nil
	}
	key, err := r.resolveEnvKey(m)
	if err != nil {
		return nil, fmt.Errorf("bundle %q has no runtime environment for this host: %w", m.Name, err)
	}
	if key == "" {
		return nil, fmt.Errorf("bundle %q has no runtime environment for this host", m.Name)
	}
	return m.ApplyEnv(key)
}

func resolveEnvKey(m *manifest.Manifest) (string, error) {
	var resolver hostEnvResolver
	return resolver.resolveEnvKey(m)
}

// ApplyEnv applies the selected v4 environment overlay. v3 manifests are
// returned unchanged.
func ApplyEnv(m *manifest.Manifest) (*manifest.Manifest, error) {
	var resolver hostEnvResolver
	return resolver.applyEnv(m)
}

// PreflightBundle validates the selected runtime cell on this host.
func PreflightBundle(m *manifest.Manifest, root, venvPython string, quiet, autoInstall bool) (string, error) {
	if envBool("FLASHCLI_SKIP_PREFLIGHT") {
		return ResolveEnvKey(m), nil
	}
	info := preflight.DetectGPU()
	hostKey := preflight.HostEnvKey(info, m.PythonABIOrEmpty())
	envKey, err := m.ResolveEnvKey(hostKey, preflight.RuntimeCapabilities(info)...)
	if err != nil || envKey == "" {
		if info == nil {
			return "", errs.Envf("No supported GPU detected (NVIDIA/AMD/Intel probes unavailable). This bundle requires an accelerator runtime; host environment is %q.", hostKey)
		}
		return "", errs.Envf("Bundle %q does not support this machine's runtime environment %q. Supported: %s", m.Name, hostKey, strings.Join(m.EnvironmentKeys(), ", "))
	}
	rel := m.RuntimeMap()[envKey]
	if rel == "" {
		return envKey, nil
	}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	if !native.HasNativeArtifacts(dir) {
		// A declared runtime directory may be a pure-Python environment root;
		// no native artifacts are required when the entry does not use them.
		return envKey, nil
	}
	if len(native.DiscoverModuleBases(dir)) == 0 && !hasSubstrateNative(dir) {
		return "", errs.Envf("Bundle %s has native files under %s for environment %q but none are recognized. Check the native filename/build tag (.so/.pyd).", root, rel, envKey)
	}
	if goruntime.GOOS != "windows" {
		if err := hostabi.Ensure(native.NativeSOPaths(dir), quiet); err != nil {
			return "", err
		}
	}
	if venvPython != "" {
		if parsed, perr := preflight.ParseEnvKey(envKey); perr == nil && parsed.Vendor == "nvidia" && parsed.CudaTag != "" {
			if err := cuda.Ensure(context.Background(), venvPython, parsed.CudaTag, quiet, autoInstall, nil); err != nil {
				return "", err
			}
		}
	}
	return envKey, nil
}

// EnsureRuntime runs preflight, builds the bundle venv, then validates CUDA.
func EnsureRuntime(ctx context.Context, m *manifest.Manifest, bundleRoot, ver, variant string, quiet, noAutoInstall bool) (string, string, error) {
	return ensureRuntime(ctx, m, bundleRoot, ver, variant, quiet, noAutoInstall, false)
}

// EnsureRuntimeForRun is EnsureRuntime for an immediate Python exec. Under
// FLASHCLI_SKIP_VENV_SETUP it still returns the existing bundle interpreter (and
// keeps the remaining checks) instead of reporting "no Python"; callers that
// only prepare disk state use EnsureRuntime.
func EnsureRuntimeForRun(ctx context.Context, m *manifest.Manifest, bundleRoot, ver, variant string, quiet, noAutoInstall bool) (string, string, error) {
	return ensureRuntime(ctx, m, bundleRoot, ver, variant, quiet, noAutoInstall, true)
}

func ensureRuntime(ctx context.Context, m *manifest.Manifest, bundleRoot, ver, variant string, quiet, noAutoInstall, requirePython bool) (string, string, error) {
	var err error
	m, err = ApplyEnv(m)
	if err != nil {
		return "", "", err
	}
	runtimeID := runtime.IDFromPath(bundleRoot, m.Name)
	if ver != "local" {
		if marker := runtime.ReadPresetMarker(weights.CacheKeyFor(m, ver)); marker != nil {
			if rid := stringValue(marker["runtime_id"]); rid != "" {
				runtimeID = rid
			}
		}
	}
	if _, err := PreflightBundle(m, bundleRoot, "", quiet, !noAutoInstall); err != nil {
		return "", "", err
	}
	if !m.NeedsPythonVenv() {
		return runtimeID, "", nil
	}
	if envBool("FLASHCLI_SKIP_VENV_SETUP") && !requirePython {
		return runtimeID, "", nil
	}
	if err := EnsureSystemRequirements(ctx, m, "", quiet); err != nil {
		return "", "", err
	}
	python, err := venv.Ensure(ctx, runtimeID, m, venv.Options{
		SkipSetup:     envBool("FLASHCLI_SKIP_VENV_SETUP"),
		Force:         envBool("FLASHCLI_FORCE_VENV"),
		NoAutoInstall: noAutoInstall,
		Quiet:         quiet,
	})
	if err != nil {
		return "", "", err
	}
	if !envBool("FLASHCLI_SKIP_VENV_SETUP") {
		if err := venv.EnsureProtocolCacheSchema(ctx, python, venv.Options{
			Quiet:         quiet,
			NoAutoInstall: noAutoInstall,
		}); err != nil {
			return "", "", err
		}
	}
	if err := EnsureSystemRequirements(ctx, m, python, quiet); err != nil {
		return "", "", err
	}
	if _, err := PreflightBundle(m, bundleRoot, python, quiet, !noAutoInstall); err != nil {
		return "", "", err
	}
	InvalidateCaches()
	return runtimeID, python, nil
}

// Pull syncs the bundle, prepares the runtime, and downloads weights.
func Pull(ctx context.Context, refStr string, opts PullOptions) (res PullResult, err error) {
	// Progress text and errors are user-facing (CLI output, job events, app
	// logs). Name the external model id when the caller resolved one; the
	// internal bundle ref is only a cache/scheduler key.
	label := strings.TrimSpace(opts.ModelID)
	if label == "" {
		label = refStr
	}
	// Deep sync errors can still embed the repo URL or ref in a quoted message.
	// Redact it on the way out so a failed install cannot leak it either.
	defer func() {
		err = redactPullRef(err, refStr, label)
	}()
	var source string
	emitEvent := func(ev PullEvent) {
		ev.Ref = label
		if opts.Progress != nil {
			opts.Progress(ev)
		}
	}
	emit := func(phase, message string) {
		emitEvent(PullEvent{Phase: phase, Message: message})
	}
	emit("resolve", "resolving "+label)
	sink := func(u progress.Update) {
		if u.Stage == "note" {
			if u.Detail != "" {
				emit("runtime", u.Detail)
			}
			return
		}
		phase := u.Stage
		if phase == "sync" {
			phase = "bundle"
		}
		if phase == "python" {
			phase = "runtime"
		}
		if msg := formatPullUpdate(u); msg != "" {
			emitEvent(PullEvent{
				Phase:          phase,
				Message:        msg,
				CompletedBytes: u.Written,
				TotalBytes:     u.Total,
				FilesDone:      u.FilesDone,
				FilesTotal:     u.FilesTotal,
				SpeedBPS:       u.SpeedBPS,
				Source:         source,
			})
		}
	}
	ctx = progress.WithSink(ctx, sink)
	// A resync/override may replace the ref for one identity. Fail before
	// touching the cache if the old ref is still in use.
	oldRefs := opts.OldRefs
	if opts.Replace {
		for _, old := range oldRefs {
			if old != refStr && opts.Busy != nil && opts.Busy(old) {
				return PullResult{}, fmt.Errorf("model %s is in use; unload it before switching its cached bundle", label)
			}
		}
	}
	bundleRoot, ver, variant, err := EnsureBundleContext(ctx, refStr, opts.Quiet, opts.Force)
	if err != nil {
		return PullResult{}, fmt.Errorf("prepare bundle %s: %w", label, err)
	}
	if ver != "local" {
		if err := recordModelID(bundleRoot, refStr, opts.ModelID, opts.ModelName, opts.ModelVersion, opts.DeviceTag); err != nil {
			return PullResult{}, err
		}
	}
	m, err := manifest.Load(bundleRoot)
	if err != nil {
		return PullResult{}, err
	}
	m, err = ApplyEnv(m)
	if err != nil {
		return PullResult{}, err
	}
	if _, err := manifest.ResolveVariant(m, variant); err != nil {
		return PullResult{}, err
	}
	if _, err := EnsureRuntimeCache(m, ver); err != nil {
		return PullResult{}, fmt.Errorf("prepare runtime cache for %s: %w", label, err)
	}
	emit("runtime", "preparing Python runtime / dependencies")
	if _, _, err := EnsureRuntime(ctx, m, bundleRoot, ver, variant, opts.Quiet, opts.NoAutoInstall); err != nil {
		return PullResult{}, fmt.Errorf("prepare runtime for %s: %w", label, err)
	}
	emit("runtime", "runtime ready")
	if actual, srcErr := weights.ActiveSource(m, ver, variant); srcErr == nil {
		source = actual
	}
	emitEvent(PullEvent{Phase: "weights", Message: "downloading weights", Source: source})
	checkpoint, _, err := weights.PrepareBundle(ctx, m, ver, variant, opts.Quiet, opts.VerifyWeights)
	if err != nil {
		return PullResult{}, fmt.Errorf("download weights for %s: %w", label, err)
	}
	if actual, srcErr := weights.ActiveSource(m, ver, variant); srcErr == nil && actual != "" {
		source = actual
	}
	// Pull guarantees the model is visible in the local cache used by
	// /api/v1/models. Local bundle paths do not use the shared marker layout;
	// the test-only skip-weights switch intentionally leaves weights absent.
	if ref.IsFlashHub(refStr) && !envBool("FLASHCLI_SKIP_WEIGHTS") {
		if err := modelReady(refStr, label); err != nil {
			return PullResult{}, fmt.Errorf("verify prepared model %s: %w", label, err)
		}
	}
	for _, old := range oldRefs {
		if old == refStr || (opts.Busy != nil && opts.Busy(old)) {
			continue
		}
		_, _ = RemoveCachedRef(old)
	}
	emitEvent(PullEvent{Phase: "done", Message: "ready: " + checkpoint, Source: source})
	return PullResult{BundleRoot: bundleRoot, Version: ver, Variant: variant, Checkpoint: checkpoint}, nil
}

// redactedError keeps the original error chain while replacing the text that
// reaches users. Without Unwrap, errors.Is(err, context.Canceled) would stop
// working and a cancelled pull would be reported as a failed job.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// RedactRef replaces an internal bundle ref with the external model id in an
// error while preserving its chain (errors.Is/As still work).
func RedactRef(err error, refStr, label string) error {
	return redactPullRef(err, refStr, label)
}

// redactPullRef replaces the internal bundle ref with the external model id in
// user-facing errors. Some deep errors (for example a missing manifest) quote
// the FlashHub repo URL, which contains the ref.
func redactPullRef(err error, refStr, label string) error {
	if err == nil || label == "" || refStr == "" || label == refStr {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), refStr, label)
	if msg == err.Error() {
		return err
	}
	return &redactedError{msg: msg, err: err}
}

func formatPullUpdate(u progress.Update) string {
	parts := []string{}
	if u.Detail != "" && u.Stage != "sync" {
		parts = append(parts, shorten(u.Detail, 60))
	}
	if u.FilesTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d files", u.FilesDone, u.FilesTotal))
	}
	if u.Total > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s", progress.FormatBytes(u.Written), progress.FormatBytes(u.Total)))
	}
	if u.Percent >= 0 && (u.Total > 0 || u.FilesTotal > 0) {
		parts = append(parts, fmt.Sprintf("%d%%", u.Percent))
	}
	if u.SpeedBPS > 0 && !u.Done {
		parts = append(parts, progress.FormatRate(u.SpeedBPS))
	}
	if u.Done {
		parts = append(parts, "done")
	}
	return strings.Join(parts, "  ")
}

func shorten(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

func runtimeRels(m *manifest.Manifest) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(m.RuntimeMap()))
	for _, rel := range m.RuntimeMap() {
		rel = strings.Trim(strings.TrimSpace(rel), "/")
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

func hasSubstrateNative(dir string) bool {
	for _, suffix := range []string{".so", ".pyd"} {
		matches, _ := filepath.Glob(filepath.Join(dir, "substrate", "*"+suffix))
		if len(matches) > 0 {
			return true
		}
	}
	return false
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
