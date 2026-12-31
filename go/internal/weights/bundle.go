package weights

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/postpull"
	"github.com/aodianyun/flashcli/go/internal/runtime"
)

// CacheKeyFor returns the protocol cache base key ("<name>/<version>") for a
// bundle, mirroring flashcli_bundle.preset_ref.cache_key:
//
//   - FlashHub ref: the **repo name** + version (the synced tree lives at
//     bundles/<repoName>/<version>, so the name is the tree's parent dir);
//   - local path: the local bundle id ("<name>-local-<sha12>") + "local".
//
// The manifest `name` is descriptive metadata: it is never used for the remote
// key, and only appears in the local id prefix (per the protocol).
func CacheKeyFor(m *manifest.Manifest, version string) string {
	root := filepath.Clean(m.Root)
	if version != "" && version != "local" && filepath.Base(root) == version {
		return TreeKey(filepath.Base(filepath.Dir(root)), version)
	}
	return TreeKey(runtime.IDFromPath(root, m.Name), "local")
}

var storeSafeRe = regexp.MustCompile(`[^A-Za-z0-9._+-]+`)

// StoreKeyFor returns the primary weights-store key for a bundle. v3 keeps
// the historical <name>/<version> layout; v4 derives a readable identity from
// source/repo/revision.
func StoreKeyFor(m *manifest.Manifest, version string) string {
	return StoreKeyForSpec(m, version, SpecFromMap(asStringMap(m.Raw["weights"])))
}

// StoreKeyForSpec returns the store key for one concrete source candidate.
// Each declared source (primary or alternate) has its own cache directory.
func StoreKeyForSpec(m *manifest.Manifest, version string, spec Spec) string {
	if m.FormatVersion < 4 {
		return CacheKeyFor(m, version)
	}
	source := strings.ToLower(strings.TrimSpace(spec.Source))
	if source == "" {
		source = "huggingface"
	}
	repo := strings.TrimSpace(spec.Repo)
	if repo == "" {
		repo = m.Name
	}
	rev := strings.TrimSpace(spec.Revision)
	if rev == "" {
		rev = "main"
	}
	readableRepo := strings.ReplaceAll(strings.Trim(repo, "/"), "/", "__")
	readableRepo = storeSafeRe.ReplaceAllString(readableRepo, "_")
	readableRev := storeSafeRe.ReplaceAllString(rev, "_")
	sum := sha256.Sum256([]byte(source + "\x00" + repo + "\x00" + rev))
	digest := hex.EncodeToString(sum[:])[:8]
	return "store/" + source + "/" + readableRepo + "@" + readableRev + "-" + digest
}

// CandidateStoreKeys returns every source-specific store key a manifest may
// use (primary + optional alternate), for markers and cache cleanup when the
// bundle tree may no longer be readable. v3 keeps its single historical key.
func CandidateStoreKeys(m *manifest.Manifest, version, variant string) []string {
	if m == nil {
		return nil
	}
	main, _, _, err := ManifestSpecs(m, variant)
	if err != nil {
		return []string{StoreKeyFor(m, version)}
	}
	out := make([]string, 0, 2)
	seen := map[string]bool{}
	for _, c := range main.CandidateSpecs() {
		key := StoreKeyForSpec(m, version, c)
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	if len(out) == 0 {
		return []string{StoreKeyFor(m, version)}
	}
	return out
}

// HasSource reports whether a spec declares any downloadable source.
func (s Spec) HasSource() bool {
	return s.Repo != "" || s.URL != "" || s.RelativeDir != ""
}

// ManifestSpecs resolves the main weights spec and extra_weights for a variant.
// weightsRel is the checkpoint-relative subdirectory ("checkpoint" by default).
func ManifestSpecs(m *manifest.Manifest, variant string) (Spec, string, map[string]Spec, error) {
	variants := variantBlocks(m)
	if len(variants) > 0 {
		key := strings.TrimSpace(variant)
		if key == "" {
			keys := make([]string, 0, len(variants))
			for k := range variants {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return Spec{}, "", nil, fmt.Errorf("Bundle %q has variants; add @variant (choose from: %s)", m.Name, strings.Join(keys, ", "))
		}
		block, ok := variants[key]
		if !ok {
			keys := make([]string, 0, len(variants))
			for k := range variants {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return Spec{}, "", nil, fmt.Errorf("Unknown model variant %q for bundle %q; choose from: %s", key, m.Name, strings.Join(keys, ", "))
		}
		rel := manifest.VariantWeightsRel(block, key)
		main := SpecFromMap(asStringMap(block["weights"]))
		extra := map[string]Spec{}
		for k, v := range asStringMap(block["extra_weights"]) {
			if sub, ok := v.(map[string]any); ok {
				extra[k] = SpecFromMap(sub)
			}
		}
		return main, rel, extra, nil
	}

	rel := "checkpoint"
	if r := strings.TrimSpace(str(m.Raw["weights_dir"])); r != "" {
		rel = strings.Trim(r, "/")
	} else if m.FormatVersion >= 4 {
		// v4 default: main weights live at the weights-store root.
		rel = ""
	}
	main := SpecFromMap(asStringMap(m.Raw["weights"]))
	extra := map[string]Spec{}
	for k, v := range asStringMap(m.Raw["extra_weights"]) {
		if sub, ok := v.(map[string]any); ok {
			spec := SpecFromMap(sub)
			if m.FormatVersion >= 4 && spec.WeightsDir == "" {
				spec.WeightsDir = "extra/" + k
			}
			extra[k] = spec
		}
	}
	return main, rel, extra, nil
}

// DownloadBundle fetches a bundle's main + extra weights into the cache.
// version feeds the cache key; use "local" for a bare local directory.
//
// Local-first resolution scans every declared source (primary + alternate):
// any complete ready source cache is reused without touching the network.
// Only when none is cached does the preferred source (FLASHCLI_WEIGHTS_SOURCE
// or the domestic-mirror switch) download into its own source-specific store.
func DownloadBundle(ctx context.Context, m *manifest.Manifest, version, variant string, quiet, verifyRemote bool) (string, error) {
	main, rel, extra, err := ManifestSpecs(m, variant)
	if err != nil {
		return "", err
	}
	var cacheDir string
	if main.HasSource() {
		chosen, dir, err := resolveMainCache(m, version, rel, main)
		if err != nil {
			return "", err
		}
		cacheDir = dir
		checkpoint := filepath.Join(cacheDir, filepath.FromSlash(rel))
		if err := Download(ctx, chosen, checkpoint, quiet, verifyRemote); err != nil {
			return "", err
		}
	} else {
		cacheDir = filepath.Join(paths.Models(), filepath.FromSlash(StoreKeyFor(m, version)))
	}
	checkpoint := filepath.Join(cacheDir, filepath.FromSlash(rel))

	for key, spec := range extra {
		spec = withBundleRoot(spec, m.Root)
		dest := ExtraWeightDest(checkpoint, m.Root, key, spec)
		if dest == "" {
			return "", fmt.Errorf("extra_weights.%s: cannot resolve destination", key)
		}
		chosen, err := resolveBlockCache(dest, spec)
		if err != nil {
			return "", fmt.Errorf("extra_weights.%s: %w", key, err)
		}
		if err := Download(ctx, chosen, dest, quiet, verifyRemote); err != nil {
			return "", err
		}
	}
	if err := WriteMarker(checkpoint, m.Name, checkpoint); err != nil {
		return "", err
	}
	return checkpoint, nil
}

// ActiveSource reports the source that DownloadBundle will use for the main
// weights: a locally cached candidate wins, otherwise the preferred source.
// It lets hosts surface the actual download source in job progress before the
// transfer starts.
func ActiveSource(m *manifest.Manifest, version, variant string) (string, error) {
	main, rel, _, err := ManifestSpecs(m, variant)
	if err != nil {
		return "", err
	}
	if !main.HasSource() {
		return "", nil
	}
	chosen, _, err := resolveMainCache(m, version, rel, main)
	if err != nil {
		return "", err
	}
	return chosen.Source, nil
}

// resolveMainCache returns the candidate spec and its source-specific cache
// directory: a locally cached candidate wins (offline guarantee); otherwise
// the preferred source is selected for a fresh download.
func resolveMainCache(m *manifest.Manifest, version, rel string, spec Spec) (Spec, string, error) {
	candidates, err := OrderedCandidates(spec)
	if err != nil {
		return Spec{}, "", err
	}
	for _, c := range candidates {
		dir := filepath.Join(paths.Models(), filepath.FromSlash(StoreKeyForSpec(m, version, c)))
		checkpoint := filepath.Join(dir, filepath.FromSlash(rel))
		if IsCached(checkpoint, c) {
			return c, dir, nil
		}
	}
	chosen := candidates[0]
	dir := filepath.Join(paths.Models(), filepath.FromSlash(StoreKeyForSpec(m, version, chosen)))
	// Another source's store directory is a separate source-specific cache and
	// may be shared by other bundles; never delete it here. Only the selected
	// directory is reconciled against the freshly listed file set.
	return chosen, dir, nil
}

// resolveBlockCache applies the same local-first rule to extra_weights /
// extra_pull blocks whose destination is shared across declared sources.
func resolveBlockCache(dest string, spec Spec) (Spec, error) {
	candidates, err := OrderedCandidates(spec)
	if err != nil {
		return Spec{}, err
	}
	for _, c := range candidates {
		if IsCached(dest, c) {
			return c, nil
		}
	}
	return candidates[0], nil
}

func withBundleRoot(spec Spec, root string) Spec {
	raw := make(map[string]any, len(spec.Raw)+1)
	for k, v := range spec.Raw {
		raw[k] = v
	}
	raw["_bundle_root"] = root
	spec.Raw = raw
	if spec.Alternate != nil {
		spec.Alternate.Raw = raw
	}
	return spec
}

// EnvMap returns manifest “env“ (variant-aware) with placeholders expanded.
func EnvMap(m *manifest.Manifest, variant string) map[string]string {
	var block map[string]any
	if variants := variantBlocks(m); len(variants) > 0 {
		if b, ok := variants[variant]; ok {
			block = asStringMap(b["env"])
		}
	} else {
		block = asStringMap(m.Raw["env"])
	}
	out := map[string]string{}
	for k, v := range block {
		s, ok := v.(string)
		if !ok {
			continue
		}
		s = strings.ReplaceAll(s, "{models_dir}", paths.Models())
		s = strings.ReplaceAll(s, "{bundle_root}", m.Root)
		out[k] = s
	}
	return out
}

// PrepareBundle downloads main + extra_weights + extra_pull, runs post_pull, and
// returns the checkpoint plus the manifest/post-pull env to pass to the entry.
func PrepareBundle(ctx context.Context, m *manifest.Manifest, version, variant string, quiet, verifyRemote bool) (string, map[string]string, error) {
	checkpoint, err := DownloadBundle(ctx, m, version, variant, quiet, verifyRemote)
	if err != nil {
		return "", nil, err
	}
	if extraPull, ok := m.Raw["extra_pull"].(map[string]any); ok {
		for key, v := range extraPull {
			specMap, ok := v.(map[string]any)
			if !ok {
				continue
			}
			spec := SpecFromMap(specMap)
			if !spec.HasSource() {
				continue
			}
			name := spec.CacheName
			if name == "" {
				name = key
			}
			dest := filepath.Join(paths.Models(), name)
			chosen, err := resolveBlockCache(dest, spec)
			if err != nil {
				return "", nil, fmt.Errorf("extra_pull.%s: %w", key, err)
			}
			if err := Download(ctx, chosen, dest, quiet, verifyRemote); err != nil {
				return "", nil, err
			}
		}
	}
	env := EnvMap(m, variant)
	steps, _ := m.Raw["post_pull"].([]any)
	postEnv, err := postpull.Run(ctx, steps, quiet)
	if err != nil {
		return "", nil, err
	}
	for _, kv := range postEnv {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	return checkpoint, env, nil
}

func variantBlocks(m *manifest.Manifest) map[string]map[string]any {
	raw, ok := m.Raw["variants"].(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]map[string]any{}
	for k, v := range raw {
		if block, ok := v.(map[string]any); ok {
			out[k] = block
		}
	}
	return out
}

func asStringMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}
