package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/ref"
	"github.com/aodianyun/flashcli/go/internal/runtime"
	"github.com/aodianyun/flashcli/go/internal/system"
	"github.com/aodianyun/flashcli/go/internal/venv"
	"github.com/aodianyun/flashcli/go/internal/version"
	"github.com/aodianyun/flashcli/go/internal/weights"
)

func modelsCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "models",
		Short: "Model/bundle cache utilities",
	}
	root.AddCommand(modelsListCmd(), modelsShowCmd())
	return root
}

// bundleMarkers lists preset markers under Bundles().
func bundleMarkers() []map[string]any {
	return host.Markers()
}

func weightsCachedFor(p ref.Parsed, refStr string) bool {
	ver := p.Version
	if p.Local || ver == "" {
		ver = "local"
	}
	key := host.RefCacheKey(p)
	m, _, err := host.BundleManifestForDisplay(refStr)
	if err == nil {
		weightsKey := weights.StoreKeyFor(m, ver)
		cached, _, _, _ := host.WeightsInfo(m, weightsKey, p.Variant)
		return cached
	}
	// Marker-only fallback for offline/foreign caches: use the same readiness
	// check as `models list` and the daemon instead of a private path guess.
	if marker := markerForRef(refStr, key); marker != nil {
		return weightsCachedFromMarker(marker)
	}
	return false
}

func markerForRef(refStr, key string) map[string]any {
	for _, marker := range host.Markers() {
		if strOf(marker["ref"]) == refStr || strOf(marker["cache_key"]) == key {
			return marker
		}
	}
	return nil
}

func modelsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List locally synced bundles with bundle/runtime/weights disk usage",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			bundles, err := host.ListCachedBundles()
			if err != nil {
				return err
			}
			if len(bundles) == 0 {
				fmt.Fprintln(out, "No cached bundles. Run flashcli run <ref> or flashcli bundle sync <ref>.")
				return nil
			}
			w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "BUNDLE REF\tBUNDLE\tBUNDLE SIZE\tRUNTIME\tRUNTIME SIZE\tWEIGHTS\tWEIGHTS SIZE\tRUNTIME CACHE\tDIR")
			for _, bundle := range bundles {
				bundleState := "missing"
				if bundle.BundleCached {
					bundleState = "cached"
				}
				weightsState := "missing"
				if bundle.WeightsCached {
					weightsState = "cached"
				}
				dir := filepath.ToSlash(filepath.Join(cacheRootDisplay(), "models", filepath.FromSlash(bundle.WeightsKey)))
				runtimeCache := runtimeCacheSummary(bundle.RuntimeCacheBytes, bundle.RuntimeCacheCapacityBytes, bundle.RuntimeCacheOverCapacity)
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					bundle.Ref, bundleState, humanSize(bundle.BundleBytes),
					bundle.RuntimeID, humanSize(bundle.RuntimeBytes),
					weightsState, humanSize(bundle.WeightsBytes), runtimeCache, dir)
			}
			return w.Flush()
		},
	}
}

func cacheRootDisplay() string {
	home := paths.Home()
	if userHome, err := os.UserHomeDir(); err == nil && home == filepath.Join(userHome, ".flashcli") {
		return "~/.flashcli"
	}
	return filepath.ToSlash(home)
}

func weightsCachedFromMarker(m map[string]any) bool {
	key := fmt.Sprint(m["cache_key"])
	if key == "" || key == "<nil>" {
		return false
	}
	return host.WeightsCachedForMarker(m, key)
}

func modelsEnvsFromMarker(out interface{ Write([]byte) (int, error) }, refStr string, marker map[string]any, gpu *preflight.GpuInfo) {
	p, err := ref.Parse(refStr)
	if err != nil {
		fmt.Fprintf(out, "%s: invalid ref — %s\n", refStr, err)
		return
	}
	fmt.Fprintf(out, "bundle_ref: %s\n", refStr)
	fmt.Fprintf(out, "  repo: %s\n", repoURLFor(p))

	br := strOf(marker["bundle_root"])
	if br == "" {
		return
	}
	m, err := manifest.Load(br)
	if err != nil {
		return
	}
	modelsEnvBlock(out, m, gpu)
}

func modelsEnvBlock(out interface{ Write([]byte) (int, error) }, m *manifest.Manifest, gpu *preflight.GpuInfo) {
	abi := m.PythonABIOrEmpty()
	hostKey := preflight.HostEnvKey(gpu, abi)
	if abi == "" {
		fmt.Fprintf(out, "  this machine: %s (native, no python_abi)\n", hostKey)
	} else {
		fmt.Fprintf(out, "  this machine: %s (python_abi=%s)\n", hostKey, abi)
		if py, perr := venv.ResolveBasePython(abi); perr == nil {
			fmt.Fprintf(out, "  python 3.%s: %s\n", abi[1:], py)
		} else {
			fmt.Fprintf(out, "  python 3.%s: NOT FOUND (will auto-install on run, or set FLASHCLI_PY%s_BIN)\n", abi[1:], abi)
		}
	}
	keys := m.EnvironmentKeys()
	match, _ := m.ResolveEnvKey(hostKey)
	fmt.Fprintf(out, "  supported (%d):\n", len(keys))
	for _, k := range keys {
		mark := ""
		if k == match {
			mark = " ← match"
		}
		fmt.Fprintf(out, "    - %s%s\n", k, mark)
	}
}

func printSystemInfo(out interface{ Write([]byte) (int, error) }, m *manifest.Manifest, runtimeID string) {
	reqs := m.SystemRequires()
	if len(reqs) == 0 {
		return
	}
	python := ""
	if runtimeID != "" {
		if py, err := runtime.VenvPython(runtimeID); err == nil {
			python = py
		}
	}
	statuses, err := system.Check(context.Background(), reqs, python)
	if err != nil {
		fmt.Fprintf(out, "system:\n  [!] %s\n", err)
		return
	}
	fmt.Fprintln(out, "system:")
	for _, st := range statuses {
		state := "present"
		if !st.Checked {
			state = st.Detail
		} else if !st.Present {
			hint := system.PackageHint(st.Capability, m.PythonABIOrEmpty())
			state = "missing"
			if hint != "" {
				state += " (install: " + hint + ")"
			}
		}
		fmt.Fprintf(out, "  %-18s %s\n", st.Capability, state)
	}
}

func repoURLFor(p ref.Parsed) string {
	if p.Local {
		return "(local)"
	}
	u, err := flashhub.RepoURL(flashhub.APIBase(), p.Namespace, p.Name, p.Version)
	if err != nil {
		return ""
	}
	return u
}

func modelsShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [ref]",
		Short: "Show a cached bundle, runtime env, and paths (or list cached bundles)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			gpu := preflight.DetectGPU()
			if len(args) == 0 {
				return showCachedEnvs(out, gpu)
			}
			return showOne(out, args[0], gpu)
		},
	}
}

func showCachedEnvs(out interface{ Write([]byte) (int, error) }, gpu *preflight.GpuInfo) error {
	fmt.Fprintf(out, "FlashHub API: %s\n\n", flashhub.APIBase())
	if gpu == nil {
		fmt.Fprintln(out, "[!] No supported accelerator detected; only CPU/generic fallback environments can match.")
	}
	markers := bundleMarkers()
	if len(markers) == 0 {
		fmt.Fprintln(out, "No cached bundles. Pass a ref or run flashcli bundle sync <ref> first.")
		return nil
	}
	for _, marker := range markers {
		refStr := strOf(marker["ref"])
		if refStr == "" {
			refStr = fmt.Sprint(marker["cache_key"])
		}
		modelsEnvsFromMarker(out, refStr, marker, gpu)
		fmt.Fprintln(out, "")
	}
	return nil
}

func showOne(out interface{ Write([]byte) (int, error) }, refStr string, gpu *preflight.GpuInfo) error {
	p, err := ref.Parse(refStr)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "flashcli %s\n", version.Version)
	if !p.Local {
		fmt.Fprintf(out, "bundle_ref: %s\n", refStr)
	}
	if p.Variant != "" {
		fmt.Fprintf(out, "variant: %s\n", p.Variant)
	}
	key := refCacheKey(p)
	expectedRID := ""
	if p.Local {
		root, _, _ := ref.SplitVariant(refStr)
		abs, _ := filepath.Abs(root)
		fmt.Fprintf(out, "local_root: %s\n", abs)
		expectedRID = runtime.IDFromPath(abs, p.Name)
	} else {
		repoURL := repoURLFor(p)
		fmt.Fprintf(out, "repo: %s\n", repoURL)
		expectedRID = runtime.IDFromRepo(repoURL, p.Name)
	}
	if expectedRID != "" {
		fmt.Fprintf(out, "runtime_id: %s\n", expectedRID)
	}

	m, _, _ := host.BundleManifestForDisplay(refStr)
	if m != nil {
		if gpu == nil {
			fmt.Fprintln(out, "[!] No supported accelerator detected; showing CPU/generic fallback matching.")
		}
		fmt.Fprintln(out, "runtime env:")
		modelsEnvBlock(out, m, gpu)
	}
	if m != nil {
		printBuildInfo(out, m)
		printSystemInfo(out, m, expectedRID)
	}

	marker := runtime.ReadPresetMarker(key)
	if len(marker) == 0 {
		fmt.Fprintln(out, "cache: not prepared (run flashcli run/serve or bundle sync)")
	} else {
		fmt.Fprintln(out, "cache:")
		br := strOf(marker["bundle_root"])
		if p.Local {
			root, _, _ := ref.SplitVariant(refStr)
			if abs, _ := filepath.Abs(root); filepath.Clean(br) != filepath.Clean(abs) {
				fmt.Fprintf(out, "  bundle_root: %s\n", br)
			}
		} else if br != "" {
			fmt.Fprintf(out, "  bundle_root: %s\n", br)
		}
		if rid := strOf(marker["runtime_id"]); rid != "" && rid != expectedRID {
			fmt.Fprintf(out, "  runtime_id: %s (expected %s)\n", rid, expectedRID)
		}
		if source := strOf(marker["source"]); source != "" {
			fmt.Fprintf(out, "  source: %s\n", source)
		}
		if !p.Local {
			expected := repoURLFor(p)
			if cached := strOf(marker["repo_url"]); cached != "" && expected != "" && cached != expected {
				fmt.Fprintf(out, "  [!] cached repo differs from ref — run: flashcli bundle sync %s --force\n", p.Name)
			}
		}
	}

	printWeightsInfo(out, m, p.Variant, weightsCachedFor(p, refStr))
	printRuntimeCacheInfo(out, m, key)
	return nil
}

func runtimeCacheSummary(bytes, capacity int64, over bool) string {
	if bytes == 0 && capacity == 0 {
		return "-"
	}
	out := humanSize(bytes)
	if capacity > 0 {
		out += " / " + humanSize(capacity)
	}
	if over {
		out += " (over)"
	}
	return out
}

func runtimeCacheStatusWord(st host.RuntimeCacheStatus) string {
	if st.OverCapacity {
		return "over_capacity"
	}
	return "ok"
}

func displayCachePath(path string) string {
	if path == "" {
		return ""
	}
	home := filepath.Clean(paths.Home())
	clean := filepath.Clean(path)
	if rel, err := filepath.Rel(home, clean); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return filepath.ToSlash(filepath.Join(cacheRootDisplay(), rel))
	}
	return filepath.ToSlash(path)
}

func printRuntimeCacheInfo(out interface{ Write([]byte) (int, error) }, m *manifest.Manifest, key string) {
	if m == nil {
		fmt.Fprintln(out, "runtime_cache: not declared")
		return
	}
	st := host.RuntimeCacheStatusForDisplay(m, key)
	if !st.Declared {
		fmt.Fprintln(out, "runtime_cache: not declared")
		return
	}
	fmt.Fprintln(out, "runtime_cache:")
	if st.Path != "" {
		fmt.Fprintf(out, "  path: %s\n", displayCachePath(st.Path))
	}
	fmt.Fprintf(out, "  size: %s\n", humanSize(st.Bytes))
	if st.CapacityBytes > 0 {
		fmt.Fprintf(out, "  capacity: %s\n", humanSize(st.CapacityBytes))
	}
	fmt.Fprintf(out, "  status: %s\n", runtimeCacheStatusWord(st))
}

func printBuildInfo(out interface{ Write([]byte) (int, error) }, m *manifest.Manifest) {
	build, _ := m.Raw["build"].(map[string]any)
	if len(build) == 0 {
		return
	}
	fmt.Fprintln(out, "build:")
	if sources, ok := build["sources"].([]any); ok && len(sources) > 0 {
		for _, item := range sources {
			source, _ := item.(map[string]any)
			name := strOf(source["name"])
			repo := strOf(source["source"])
			commit := strOf(source["commit"])
			if name == "" && repo == "" && commit == "" {
				continue
			}
			fmt.Fprintf(out, "  %s: %s @ %s\n", name, repo, commit)
		}
		return
	}
	for _, key := range []string{"source", "commit", "flashrt_tag", "git_commit", "git_ref", "build_id", "native_artifact_tag"} {
		if value := strOf(build[key]); value != "" {
			fmt.Fprintf(out, "  %s: %s\n", key, value)
		}
	}
}

func manifestVariantNames(m *manifest.Manifest) []string {
	raw, _ := m.Raw["variants"].(map[string]any)
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func printWeightsInfo(out interface{ Write([]byte) (int, error) }, m *manifest.Manifest, variant string, cached bool) {
	if m == nil {
		fmt.Fprintln(out, "weights:")
		fmt.Fprintln(out, "  source: unknown (manifest unavailable)")
		fmt.Fprintf(out, "  status: %s\n", statusWord(cached))
		return
	}
	main, rel, extras, err := weights.ManifestSpecs(m, variant)
	if err != nil {
		if variant == "" {
			if names := manifestVariantNames(m); len(names) > 0 {
				fmt.Fprintln(out, "weights:")
				fmt.Fprintf(out, "  variant required: %s\n", strings.Join(names, ", "))
				for _, name := range names {
					spec, specRel, specExtras, specErr := weights.ManifestSpecs(m, name)
					if specErr != nil {
						continue
					}
					fmt.Fprintf(out, "  @%s:\n", name)
					printWeightsSpec(out, "    ", spec)
					if specRel != "" {
						fmt.Fprintf(out, "    checkpoint: %s\n", specRel)
					}
					printExtraWeights(out, "    ", specExtras)
				}
				return
			}
		}
		fmt.Fprintln(out, "weights:")
		fmt.Fprintf(out, "  source: unavailable (%v)\n", err)
		fmt.Fprintf(out, "  status: %s\n", statusWord(cached))
		return
	}
	if !main.HasSource() && len(extras) == 0 {
		fmt.Fprintln(out, "weights: none declared in flashcli-bundle.json")
		fmt.Fprintf(out, "status: %s\n", statusWord(cached))
		return
	}
	fmt.Fprintln(out, "weights:")
	printWeightsSpec(out, "  ", main)
	if rel != "" {
		fmt.Fprintf(out, "  checkpoint: %s\n", rel)
	}
	printExtraWeights(out, "  ", extras)
	fmt.Fprintf(out, "  status: %s\n", statusWord(cached))
}

func statusWord(ok bool) string {
	if ok {
		return "cached"
	}
	return "missing"
}

func printWeightsSpec(out interface{ Write([]byte) (int, error) }, indent string, spec weights.Spec) {
	fmt.Fprintf(out, "%ssource: %s\n", indent, spec.Source)
	if spec.Repo != "" {
		fmt.Fprintf(out, "%srepo: %s\n", indent, spec.Repo)
	}
	if spec.Revision != "" {
		fmt.Fprintf(out, "%srevision: %s\n", indent, spec.Revision)
	}
	if spec.URL != "" {
		fmt.Fprintf(out, "%surl: %s\n", indent, spec.URL)
	}
	if spec.RelativeDir != "" {
		fmt.Fprintf(out, "%srelative_dir: %s\n", indent, spec.RelativeDir)
	}
	if len(spec.AllowPatterns) > 0 {
		fmt.Fprintf(out, "%sallow_patterns: %s\n", indent, strings.Join(spec.AllowPatterns, ", "))
	}
	if len(spec.RequireAnyPatterns) > 0 {
		fmt.Fprintf(out, "%srequire_any_patterns: %s\n", indent, strings.Join(spec.RequireAnyPatterns, ", "))
	}
	if spec.RequireNormStats {
		fmt.Fprintf(out, "%srequire_norm_stats: true\n", indent)
	}
	if spec.Alternate != nil {
		fmt.Fprintf(out, "%salternates:\n", indent)
		printWeightSource(out, indent+"  ", *spec.Alternate)
	}
}

func printWeightSource(out interface{ Write([]byte) (int, error) }, indent string, spec weights.Spec) {
	fmt.Fprintf(out, "%ssource: %s\n", indent, spec.Source)
	if spec.Repo != "" {
		fmt.Fprintf(out, "%srepo: %s\n", indent, spec.Repo)
	}
	if spec.Revision != "" {
		fmt.Fprintf(out, "%srevision: %s\n", indent, spec.Revision)
	}
	if spec.Endpoint != "" {
		fmt.Fprintf(out, "%sendpoint: %s\n", indent, spec.Endpoint)
	}
}

func printExtraWeights(out interface{ Write([]byte) (int, error) }, indent string, extras map[string]weights.Spec) {
	if len(extras) == 0 {
		return
	}
	keys := make([]string, 0, len(extras))
	for k := range extras {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(out, "%sextra_weights:\n", indent)
	for _, k := range keys {
		fmt.Fprintf(out, "%s  %s:\n", indent, k)
		printWeightsSpec(out, indent+"    ", extras[k])
	}
}
