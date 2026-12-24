// Package preflight detects the host runtime environment key
// (sm{SM}-cu{CUDA}-{os}-{arch}-py{PY}) and matches it against a bundle's
// runtime map. Mirrors flashcli_bundle/runtime_env.py + detect.py.
package preflight

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

// GpuInfo is the detected host accelerator/runtime.
type GpuInfo struct {
	Vendor     string // nvidia | amd | ...
	Kind       string // cuda | rocm | ...
	SM         string // NVIDIA compute capability, e.g. "120"
	CudaTag    string // NVIDIA CUDA tag, e.g. "130"
	Accel      string // vendor accelerator id, e.g. "gfx1151"
	RuntimeTag string // vendor runtime tag, e.g. "102"
	OSName     string
	Arch       string
	TorchIndex string
	Driver     string
	GPUName    string
	// CUDARaw is the raw driver-supported CUDA version (for example "13.1")
	// when it was available from the static probe.
	CUDARaw string
	// Unified reports that this accelerator uses the host's shared memory pool
	// instead of a dedicated VRAM segment (integrated SoCs/APUs).
	Unified bool
}

// EnvKey is a parsed runtime environment key.
type EnvKey struct {
	PlatformTail string
	OSName       string
	Arch         string
	PythonMinor  string
	// Vendor, Accel and RuntimeTag are the vendor-neutral accelerator identity.
	Vendor     string
	Accel      string
	RuntimeTag string
	// SM and CudaTag are kept for NVIDIA compatibility.
	SM      string
	CudaTag string
}

// Name renders the catalog key.
func (e EnvKey) Name() string {
	base := e.PlatformTail + "-" + e.OSName + "-" + e.Arch
	if e.PythonMinor != "" {
		return base + "-py" + e.PythonMinor
	}
	return base
}

// VendorName returns the accelerator family for this key.
func (e EnvKey) VendorName() string {
	return e.normalized().Vendor
}

// normalized fills the vendor-neutral accelerator fields. Keys constructed by
// hand (tests, older callers) only set SM/CudaTag; keys parsed from a catalog
// set all fields. Keeping this fallback preserves the historical NVIDIA keys.
func (e EnvKey) normalized() EnvKey {
	vendor, accel, runtimeTag, sm, cuda := parseAccelSegments(e.PlatformTail)
	if e.Vendor == "" {
		e.Vendor = vendor
	}
	if e.Accel == "" {
		if e.SM != "" {
			e.Accel = e.SM
		} else {
			e.Accel = accel
		}
	}
	if e.RuntimeTag == "" {
		if e.CudaTag != "" {
			e.RuntimeTag = e.CudaTag
		} else {
			e.RuntimeTag = runtimeTag
		}
	}
	if e.SM == "" {
		e.SM = sm
	}
	if e.CudaTag == "" {
		e.CudaTag = cuda
	}
	return e
}

// parseAccelSegments recognizes the platform-tail tokens used by the host:
//
//	NVIDIA    sm{SM}-cu{CUDA}       e.g. sm120-cu130
//	AMD       gfx{arch}-rocm{ver}   e.g. gfx1151-rocm102
//	Iluvatar  ivcore{ver}-corex{ver}
//	CPU       cpu
//
// Unknown tokens stay empty so they never match an accelerator cell.
func parseAccelSegments(tail string) (vendor, accel, runtimeTag, sm, cuda string) {
	for _, part := range strings.Split(strings.ToLower(strings.TrimSpace(tail)), "-") {
		if part == "" {
			continue
		}
		switch {
		case strings.HasPrefix(part, "sm") && len(part) > 2:
			sm = part[2:]
			if vendor == "" {
				vendor = "nvidia"
			}
			if accel == "" {
				accel = sm
			}
		case strings.HasPrefix(part, "gfx") && len(part) > 3:
			if vendor == "" {
				vendor = "amd"
			}
			if accel == "" {
				accel = part
			}
		case strings.HasPrefix(part, "ivcore") && len(part) > 6:
			if vendor == "" {
				vendor = "iluvatar"
			}
			if accel == "" {
				accel = part
			}
		case strings.HasPrefix(part, "cu") && len(part) > 2:
			cuda = part[2:]
			if vendor == "" {
				vendor = "nvidia"
			}
			if runtimeTag == "" {
				runtimeTag = cuda
			}
		case strings.HasPrefix(part, "rocm") && len(part) > 4:
			if vendor == "" {
				vendor = "amd"
			}
			if runtimeTag == "" {
				runtimeTag = part[4:]
			}
		case strings.HasPrefix(part, "corex") && len(part) > 5:
			if vendor == "" {
				vendor = "iluvatar"
			}
			if runtimeTag == "" {
				runtimeTag = part[5:]
			}
		case part == "cpu":
			if vendor == "" {
				vendor = "cpu"
			}
		case part == "nvidia" || part == "rtx":
			if vendor == "" {
				vendor = "nvidia"
			}
		}
	}
	if vendor == "" {
		lower := strings.ToLower(tail)
		switch {
		case strings.Contains(lower, "nvidia") || strings.Contains(lower, "rtx"):
			vendor = "nvidia"
		case strings.Contains(lower, "amd") || strings.Contains(lower, "rocm") || strings.Contains(lower, "gfx"):
			vendor = "amd"
		case strings.Contains(lower, "npu") || strings.Contains(lower, "ascend"):
			vendor = "npu"
		}
	}
	return vendor, accel, runtimeTag, sm, cuda
}

var pySuffixRe = regexp.MustCompile(`^py(3\d{2})$`)

// ParseEnvKey parses an env key with tail ...-{os}-{arch}[-py{NNN}].
func ParseEnvKey(name string) (EnvKey, error) {
	parts := []string{}
	for _, p := range strings.Split(strings.TrimSpace(name), "-") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	pythonMinor := ""
	if len(parts) > 0 {
		if m := pySuffixRe.FindStringSubmatch(parts[len(parts)-1]); m != nil {
			pythonMinor = m[1]
			parts = parts[:len(parts)-1]
		}
	}
	if len(parts) < 3 {
		return EnvKey{}, fmt.Errorf("invalid catalog environment key: %q", name)
	}
	arch := parts[len(parts)-1]
	osName := parts[len(parts)-2]
	platformTail := strings.Join(parts[:len(parts)-2], "-")
	if platformTail == "" {
		return EnvKey{}, fmt.Errorf("invalid catalog environment key: %q", name)
	}
	vendor, accel, runtimeTag, sm, cuda := parseAccelSegments(platformTail)
	return EnvKey{
		PlatformTail: platformTail, OSName: osName, Arch: arch, PythonMinor: pythonMinor,
		Vendor: vendor, Accel: accel, RuntimeTag: runtimeTag, SM: sm, CudaTag: cuda,
	}, nil
}

// DetectGPU converts the shared GPU monitor's inventory into the host
// accelerator identity used for runtime env-key selection. It keeps no separate
// cache: gpu.ProbeHost owns static metadata caching and invalidation.
func DetectGPU() *GpuInfo {
	ctx := context.Background()
	devices, err := gpu.ProbeHost(ctx)
	if err != nil {
		return nil
	}
	return gpuInfoFromDevices(ctx, devices)
}

// GPUInfoFromDevices converts one gpu.ProbeHost snapshot into the host
// accelerator identity. Callers that also need the device inventory (for
// example device identity) should probe once and reuse the same snapshot.
func GPUInfoFromDevices(devices []gpu.Device) *GpuInfo {
	if len(devices) == 0 {
		return nil
	}
	return gpuInfoFromDevices(context.Background(), devices)
}

func gpuInfoFromDevices(ctx context.Context, devices []gpu.Device) *GpuInfo {
	for _, d := range devices {
		vendor := strings.ToLower(strings.TrimSpace(d.Vendor))
		kind := strings.ToLower(strings.TrimSpace(d.Kind))
		if vendor == "nvidia" || kind == "cuda" || (vendor == "" && kind == "") {
			return nvidiaGpuInfo(ctx, d)
		}
	}
	for _, d := range devices {
		vendor := strings.ToLower(strings.TrimSpace(d.Vendor))
		kind := strings.ToLower(strings.TrimSpace(d.Kind))
		if vendor == "amd" || kind == "rocm" {
			return &GpuInfo{
				Vendor:     "amd",
				Kind:       "rocm",
				Accel:      d.Accel,
				RuntimeTag: d.RuntimeTag,
				OSName:     strings.ToLower(runtime.GOOS),
				Arch:       normalizeArch(runtime.GOARCH),
				GPUName:    d.Name,
				Driver:     d.DriverVersion,
				Unified:    d.UnifiedMemory,
			}
		}
	}
	return nil
}

func nvidiaGpuInfo(ctx context.Context, d gpu.Device) *GpuInfo {
	sm := strings.TrimSpace(d.Accel)
	if sm == "" {
		sm = parseSM(d.ComputeCap)
	}
	cuda := cudaTagFromEnv()
	cudaRaw := ""
	if cuda == "" {
		// The env key describes what this machine can run, so prefer the
		// driver's CUDA capability over the locally installed toolkit (nvcc
		// is often whatever PyTorch ships and lags the driver).
		cudaRaw = strings.TrimSpace(d.CUDARaw)
		if cudaRaw == "" {
			if raw, err := gpu.CUDAVersion(ctx); err == nil {
				cudaRaw = strings.TrimSpace(raw)
			}
		}
		cuda = strings.TrimSpace(d.RuntimeTag)
		if cuda == "" && cudaRaw != "" {
			cuda = cudaTagFromRaw(cudaRaw)
		}
		if cuda == "" {
			cuda = detectCudaTagFromNvcc()
		}
		if cuda == "" {
			if sm == "120" || sm == "110" {
				cuda = "128"
			} else {
				cuda = "124"
			}
		}
	}
	return &GpuInfo{
		Vendor:     "nvidia",
		Kind:       "cuda",
		SM:         sm,
		CudaTag:    cuda,
		CUDARaw:    cudaRaw,
		Accel:      sm,
		RuntimeTag: cuda,
		OSName:     strings.ToLower(runtime.GOOS),
		Arch:       normalizeArch(runtime.GOARCH),
		TorchIndex: TorchIndexForTag(cuda),
		Driver:     strings.TrimSpace(d.DriverVersion),
		GPUName:    strings.TrimSpace(d.Name),
		Unified:    d.UnifiedMemory,
	}
}

// VariantDirName builds the host env key for this machine.
func VariantDirName(gpu *GpuInfo, pythonABI string) string {
	if gpu == nil {
		return HostEnvKey(nil, pythonABI)
	}
	if strings.EqualFold(gpu.Vendor, "amd") {
		return HostEnvKeyForAccel("amd", gpu.Accel, gpu.RuntimeTag, gpu.OSName, gpu.Arch, pythonABI)
	}
	return HostEnvKeyForOS(gpu.SM, gpu.CudaTag, gpu.OSName, gpu.Arch, pythonABI)
}

// HostEnvKey builds the host env key, including a CPU key when no GPU is
// available.
func HostEnvKey(gpu *GpuInfo, pythonABI string) string {
	if gpu != nil {
		return VariantDirName(gpu, pythonABI)
	}
	return EnvKey{
		PlatformTail: "cpu",
		Vendor:       "cpu",
		OSName:       strings.ToLower(runtime.GOOS),
		Arch:         normalizeArch(runtime.GOARCH),
		PythonMinor:  pythonABI,
	}.Name()
}

// HostEnvKeyFor builds a host env key for one explicit GPU compute capability
// (for example "89"), so flashserver can ask which runtime cell fits a
// particular device. An empty sm returns the CPU key.
func HostEnvKeyFor(sm, cudaTag, pythonABI string) string {
	return HostEnvKeyForOS(sm, cudaTag, runtime.GOOS, runtime.GOARCH, pythonABI)
}

// HostEnvKeyForOS is HostEnvKeyFor with an explicit target OS/arch. The Windows
// installer uses it to describe the WSL (linux) cell the host will run.
func HostEnvKeyForOS(sm, cudaTag, osName, goarch, pythonABI string) string {
	sm = strings.TrimSpace(sm)
	if sm == "" {
		return HostEnvKeyForAccel("cpu", "", "", osName, goarch, pythonABI)
	}
	return HostEnvKeyForAccel("nvidia", sm, strings.TrimSpace(cudaTag), osName, goarch, pythonABI)
}

// HostEnvKeyForAccel builds a host env key from an explicit vendor-neutral
// accelerator identity. It is shared by CLI, flashserver and the packaging
// helpers so the build host and the runtime host produce the same key.
func HostEnvKeyForAccel(vendor, accel, runtimeTag, osName, goarch, pythonABI string) string {
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	accel = strings.TrimSpace(accel)
	runtimeTag = strings.TrimSpace(runtimeTag)
	osName = strings.ToLower(strings.TrimSpace(osName))
	arch := normalizeArch(goarch)

	tail := ""
	switch vendor {
	case "nvidia":
		if accel != "" {
			tail = "sm" + accel
			if runtimeTag != "" {
				tail += "-cu" + runtimeTag
			}
		}
	case "amd":
		if accel != "" {
			tail = accel
			if runtimeTag != "" {
				tail += "-rocm" + runtimeTag
			}
		}
	case "iluvatar":
		if accel != "" {
			tail = accel
			if runtimeTag != "" {
				tail += "-corex" + runtimeTag
			}
		}
	}
	if tail == "" {
		vendor, accel, runtimeTag = "cpu", "", ""
		tail = "cpu"
	}
	return EnvKey{
		PlatformTail: tail,
		Vendor:       vendor,
		Accel:        accel,
		RuntimeTag:   runtimeTag,
		OSName:       osName,
		Arch:         arch,
		PythonMinor:  pythonABI,
	}.Name()
}

// HostEnvKeyForInfo renders the host key for a detected accelerator. It is the
// single helper used by device identity, setup and diagnostics.
func HostEnvKeyForInfo(info *GpuInfo, pythonABI string) string {
	if info == nil {
		return HostEnvKey(nil, pythonABI)
	}
	if strings.EqualFold(info.Vendor, "amd") {
		return HostEnvKeyForAccel("amd", info.Accel, info.RuntimeTag, info.OSName, info.Arch, pythonABI)
	}
	return HostEnvKeyForOS(info.SM, info.CudaTag, info.OSName, info.Arch, pythonABI)
}

// RuntimeCudaTag returns the CUDA tag for an environment key without manifest
// match metadata. Callers with a manifest should use
// RuntimeCudaTagFor(envKey, match) so symbolic fallback keys use their declared
// vendor/tag rather than guessing from the key text.
func RuntimeCudaTag(envKey string) string {
	return RuntimeCudaTagFor(envKey, nil)
}

// RuntimeCudaTagFor returns the CUDA tag needed by infer-side CUDA userland and
// torch wheel selection for a host-selected runtime environment. A canonical
// CUDA key carries its tag. Symbolic v4 fallback keys may carry that metadata
// in their manifest match block (vendor/cuda); only when neither key nor match
// identifies the accelerator does the host's authorized probe supply the tag.
func RuntimeCudaTagFor(envKey string, match map[string]any) string {
	envKey = strings.TrimSpace(envKey)
	if envKey == "" {
		return ""
	}
	parsed, parseErr := ParseEnvKey(envKey)
	if parseErr == nil {
		if parsed.Vendor == "nvidia" && parsed.CudaTag != "" {
			return parsed.CudaTag
		}
		if parsed.Vendor != "" && !strings.EqualFold(parsed.Vendor, "nvidia") {
			return ""
		}
	}
	vendors := lowerStrings(matchStringValues(match["vendor"]))
	if len(vendors) > 0 && !containsString(vendors, "nvidia") {
		return ""
	}
	cudaTags := make([]string, 0, len(matchStringValues(match["cuda"])))
	for _, tag := range matchStringValues(match["cuda"]) {
		if normalized := normalizeCudaTag(tag); normalized != "" {
			cudaTags = append(cudaTags, normalized)
		}
	}
	if len(cudaTags) == 1 {
		return cudaTags[0]
	}
	hostTag := ""
	if info := DetectGPU(); info != nil && strings.EqualFold(info.Vendor, "nvidia") {
		hostTag = normalizeCudaTag(info.CudaTag)
	}
	if len(cudaTags) > 0 {
		if hostTag != "" && containsString(cudaTags, hostTag) {
			return hostTag
		}
		return cudaTags[0]
	}
	declaredNVIDIA := parseErr == nil && strings.EqualFold(parsed.Vendor, "nvidia")
	if declaredNVIDIA || containsString(vendors, "nvidia") || (parseErr != nil && len(vendors) == 0) {
		return hostTag
	}
	return ""
}

func matchStringValues(raw any) []string {
	switch v := raw.(type) {
	case string:
		if value := strings.TrimSpace(v); value != "" {
			return []string{value}
		}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if strings.TrimSpace(item) != "" {
				out = append(out, strings.TrimSpace(item))
			}
		}
		return out
	}
	return nil
}

func lowerStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, strings.ToLower(strings.TrimSpace(value)))
	}
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func normalizeCudaTag(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	return strings.TrimPrefix(value, "cu")
}

// ResolveEnvironment resolves a v4 environment by exact key, then by explicit
// fallback match entries. Fallback entries with the same specificity that can
// match the same host are rejected during manifest validation.
func ResolveEnvironment(keys []string, matches map[string]map[string]any, host EnvKey, override string) (string, error) {
	return resolveEnvironment(keys, matches, host, override, "")
}

// ResolveEnvironmentWithDefault is ResolveEnvironment with an optional final
// fallback key. The fallback is used only when no usable runtime matches; an
// invalid override or ambiguous match still fails closed.
func ResolveEnvironmentWithDefault(keys []string, matches map[string]map[string]any, host EnvKey, override, defaultKey string) (string, error) {
	return resolveEnvironment(keys, matches, host, override, defaultKey)
}

func resolveEnvironment(keys []string, matches map[string]map[string]any, host EnvKey, override, defaultKey string) (string, error) {
	if override = strings.TrimSpace(override); override != "" {
		for _, key := range keys {
			if key == override {
				return key, nil
			}
		}
		return "", fmt.Errorf("FLASHCLI_RUNTIME_ENV_KEY %q is not declared in environments", override)
	}
	host = host.normalized()
	for _, key := range keys {
		if key == host.Name() {
			return key, nil
		}
	}

	type candidate struct {
		key         string
		specificity int
	}
	var best candidate
	found := false
	var ties []string
	for _, key := range keys {
		match, ok := matches[key]
		if !ok || len(match) == 0 {
			continue
		}
		if !matchHost(match, host) {
			continue
		}
		c := candidate{key: key, specificity: len(match)}
		if !found || c.specificity > best.specificity {
			best = c
			found = true
			ties = []string{key}
		} else if c.specificity == best.specificity {
			ties = append(ties, key)
		}
	}
	if !found {
		return resolveEnvironmentLoose(keys, host, defaultKey)
	}
	if len(ties) > 1 {
		sort.Strings(ties)
		return "", fmt.Errorf("ambiguous fallback environments for host %q: %s", host.Name(), strings.Join(ties, ", "))
	}
	return best.key, nil
}

// resolveEnvironmentLoose scores the declared cells when no exact key or
// explicit match block fits. A cell must agree on vendor/accelerator/OS/arch/
// Python (never run an sm89 binary on an sm86 GPU, or a gfx942 binary on
// gfx1151) and must not require a newer runtime than the host supports; the
// remaining cells are ranked with ScoreEnvKeyMatch.
func resolveEnvironmentLoose(keys []string, host EnvKey, defaultKey string) (string, error) {
	host = host.normalized()
	bestScore := 0
	bestKey := ""
	var ties []string
	var tooNew []string
	for _, key := range keys {
		artifact, err := ParseEnvKey(key)
		if err != nil {
			continue
		}
		artifact = artifact.normalized()
		if artifact.Vendor != host.Vendor || artifact.OSName != host.OSName ||
			artifact.Arch != host.Arch || artifact.PythonMinor != host.PythonMinor {
			continue
		}
		if host.Vendor != "" && host.Vendor != "cpu" && artifact.Accel != host.Accel {
			continue
		}
		if !runtimeCompatible(artifact.RuntimeTag, host.RuntimeTag) {
			tooNew = append(tooNew, key)
			continue
		}
		score := ScoreEnvKeyMatch(artifact, host)
		switch {
		case score > bestScore:
			bestScore = score
			bestKey = key
			ties = []string{key}
		case score == bestScore && score > 0:
			ties = append(ties, key)
		}
	}
	if bestScore > 0 {
		if len(ties) == 1 {
			return bestKey, nil
		}
		sort.Strings(ties)
		return "", fmt.Errorf("ambiguous environments for host %q: %s", host.Name(), strings.Join(ties, ", "))
	}
	if defaultKey != "" {
		return defaultKey, nil
	}
	if len(tooNew) > 0 {
		sort.Strings(tooNew)
		label, hostTag := "NVIDIA driver", host.RuntimeTag
		if host.Vendor == "amd" {
			label = "ROCm runtime"
		}
		return "", fmt.Errorf(
			"bundle runtime requires a newer %s (host %s %s, cells: %s)",
			label, host.Vendor, hostTag, strings.Join(tooNew, ", "))
	}
	return "", fmt.Errorf("no environment matches host %q", host.Name())
}

// runtimeCompatible reports whether a runtime cell can load on a host with the
// given runtime tag. Tags are "<major><minor>" (CUDA 124/128/130, ROCm 63/102),
// so a numeric comparison works; newer cells need a newer runtime.
func runtimeCompatible(cell, host string) bool {
	cell = strings.TrimSpace(cell)
	host = strings.TrimSpace(host)
	if cell == "" || host == "" {
		return true
	}
	c, err := strconv.Atoi(cell)
	if err != nil {
		return true
	}
	h, err := strconv.Atoi(host)
	if err != nil {
		return true
	}
	return c <= h
}

func matchHost(match map[string]any, host EnvKey) bool {
	host = host.normalized()
	for key, raw := range match {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "os":
			if !matchString(raw, host.OSName, "windows", "win32") {
				return false
			}
		case "arch":
			if !matchString(raw, host.Arch, "aarch64", "arm64") {
				return false
			}
		case "python_abi":
			if !matchPythonABI(raw, host.PythonMinor) {
				return false
			}
		case "vendor":
			if !matchString(raw, host.Vendor) {
				return false
			}
		case "sm":
			if !matchString(raw, host.SM) {
				return false
			}
		case "cuda":
			if !matchString(raw, host.CudaTag) {
				return false
			}
		case "gfx", "accel":
			if !matchString(raw, host.Accel) {
				return false
			}
		case "rocm", "runtime":
			if !matchString(raw, host.RuntimeTag) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func matchString(raw any, got string, aliases ...string) bool {
	got = strings.ToLower(strings.TrimSpace(got))
	switch v := raw.(type) {
	case string:
		want := strings.ToLower(strings.TrimSpace(v))
		if got == want {
			return true
		}
		for _, alias := range aliases {
			if got == alias {
				got = aliases[0]
			}
			if want == alias {
				want = aliases[0]
			}
		}
		return got == want
	case []any:
		for _, item := range v {
			if matchString(item, got, aliases...) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if matchString(item, got, aliases...) {
				return true
			}
		}
	}
	return false
}

func matchPythonABI(raw any, got string) bool {
	normalize := func(v string) string {
		v = strings.ToLower(strings.TrimSpace(v))
		return strings.TrimPrefix(v, "py")
	}
	got = normalize(got)
	switch v := raw.(type) {
	case string:
		return normalize(v) == got
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && normalize(s) == got {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if normalize(item) == got {
				return true
			}
		}
	}
	return false
}

// ResolveRuntimeEnvKey picks the best manifest runtime key (exact then fuzzy).
func ResolveRuntimeEnvKey(runtimeMap map[string]string, hostKey string) string {
	key, _ := ResolveRuntimeEnvKeyChecked(runtimeMap, hostKey)
	return key
}

// ResolveRuntimeEnvKeyChecked is ResolveRuntimeEnvKey with an explicit error
// for an invalid FLASHCLI_RUNTIME_ENV_KEY override. It never falls back past
// an override the user explicitly requested.
func ResolveRuntimeEnvKeyChecked(runtimeMap map[string]string, hostKey string) (string, error) {
	if override := strings.TrimSpace(os.Getenv("FLASHCLI_RUNTIME_ENV_KEY")); override != "" {
		if _, ok := runtimeMap[override]; ok {
			return override, nil
		}
		return "", fmt.Errorf("FLASHCLI_RUNTIME_ENV_KEY %q is not declared in runtime", override)
	}
	if _, ok := runtimeMap[hostKey]; ok {
		return hostKey, nil
	}
	host, err := ParseEnvKey(hostKey)
	if err != nil {
		return "", nil
	}
	bestKey := ""
	bestScore := 0
	for key := range runtimeMap {
		artifact, err := ParseEnvKey(key)
		if err != nil {
			continue
		}
		if score := ScoreEnvKeyMatch(artifact, host); score > bestScore {
			bestScore = score
			bestKey = key
		}
	}
	if bestScore > 0 {
		return bestKey, nil
	}
	return "", nil
}

// ScoreEnvKeyMatch ranks an artifact key against the host key (higher = better).
func ScoreEnvKeyMatch(artifact, host EnvKey) int {
	artifact, host = artifact.normalized(), host.normalized()
	if artifact.Vendor != host.Vendor ||
		artifact.PythonMinor != host.PythonMinor ||
		artifact.OSName != host.OSName || artifact.Arch != host.Arch {
		return 0
	}
	if host.Vendor != "" && host.Vendor != "cpu" && artifact.Accel != host.Accel {
		return 0
	}
	score := 20
	if artifact.PlatformTail == host.PlatformTail {
		return score + 15
	}
	if artifact.Accel != "" && host.Accel != "" {
		if artifact.Accel == host.Accel {
			score += 10
		} else {
			score += 6
		}
	}
	if artifact.RuntimeTag != "" && host.RuntimeTag != "" {
		if artifact.RuntimeTag == host.RuntimeTag {
			score += 5
		} else if runtimeFamily(artifact.Vendor, artifact.RuntimeTag) == runtimeFamily(host.Vendor, host.RuntimeTag) {
			score += 3
		}
	}
	return score
}

// TorchIndexForTag maps a CUDA tag to a PyTorch wheel index name.
func TorchIndexForTag(tag string) string {
	if strings.HasPrefix(tag, "13") || tag == "128" {
		return "cu128"
	}
	return "cu124"
}

// TorchIndexForRuntime maps a vendor runtime tag to a PyTorch wheel index name.
// NVIDIA keeps the historical cu124/cu128 mapping; AMD maps rocm{XY} to its
// PyTorch index name (rocm6.3, rocm7.2, rocm10.2, ...). The host tag always
// encodes a single-digit minor ({major}{minor}), so a real minor >= 10 must pin
// a dotted index in python_dependencies instead; see docs/runtime_matrix.md.
func TorchIndexForRuntime(vendor, tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.EqualFold(vendor, "amd") {
		if tag == "" {
			return ""
		}
		if strings.Contains(tag, ".") {
			return "rocm" + tag
		}
		if len(tag) > 1 {
			return "rocm" + tag[:len(tag)-1] + "." + tag[len(tag)-1:]
		}
		return "rocm" + tag
	}
	return TorchIndexForTag(tag)
}

func runtimeFamily(vendor, tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.EqualFold(vendor, "amd") {
		if strings.HasPrefix(tag, "10") {
			return "10"
		}
		if len(tag) >= 2 {
			return tag[:1]
		}
		return tag
	}
	return cudaFamily(tag)
}

func cudaFamily(tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "13") || tag == "130" {
		return "13"
	}
	if strings.HasPrefix(tag, "12") || tag == "124" || tag == "128" || tag == "120" {
		return "12"
	}
	if len(tag) >= 2 {
		return tag[:2]
	}
	return tag
}

func cudaTagFromEnv() string {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("FLASHCLI_CUDA_TAG")))
	raw = strings.TrimLeft(raw, "cu")
	return raw
}

var nvccReleaseRe = regexp.MustCompile(`release\s+([0-9]+)\.([0-9]+)`)

func detectCudaTagFromNvcc() string {
	path, err := exec.LookPath("nvcc")
	if err != nil {
		return ""
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return ""
	}
	m := nvccReleaseRe.FindStringSubmatch(string(out))
	if m == nil {
		return ""
	}
	return cudaTagFromVersion(m[1], m[2])
}

func cudaTagFromRaw(raw string) string {
	parts := strings.SplitN(strings.TrimSpace(raw), ".", 2)
	if len(parts) != 2 {
		return ""
	}
	return cudaTagFromVersion(parts[0], parts[1])
}

func cudaTagFromVersion(major, minor string) string {
	maj, _ := strconv.Atoi(major)
	min, _ := strconv.Atoi(minor)
	switch {
	case maj >= 13:
		return "130"
	case maj == 12 && min >= 8:
		return "128"
	case maj == 12 && min >= 4:
		return "124"
	case maj == 12:
		return "120"
	}
	return ""
}

func parseSM(computeCap string) string {
	parts := strings.Split(strings.TrimSpace(computeCap), ".")
	if len(parts) == 2 {
		a, _ := strconv.Atoi(parts[0])
		b, _ := strconv.Atoi(parts[1])
		return strconv.Itoa(a) + strconv.Itoa(b)
	}
	return strings.ReplaceAll(computeCap, ".", "")
}

func normalizeArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return goarch
}
