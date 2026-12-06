package modelref

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// CacheEntry is one resolved model alias. The cache key is
// (requested, version); ModelName/Version are the normalized identity and Repo
// is diagnostics only (a repo hint never creates a parallel entry).
type CacheEntry struct {
	Requested  string    `json:"requested"`
	ModelName  string    `json:"model_name,omitempty"`
	Ref        string    `json:"ref"`
	Owner      string    `json:"owner,omitempty"`
	Name       string    `json:"name,omitempty"`
	Version    string    `json:"version,omitempty"`
	Repo       string    `json:"repo,omitempty"`
	ResolvedAt time.Time `json:"resolved_at"`
}

// CacheFile is the on-disk alias cache.
type CacheFile struct {
	Version   int                   `json:"version"`
	DeviceTag string                `json:"device_tag,omitempty"`
	Models    map[string]CacheEntry `json:"models"`
}

// DefaultCachePath is shared by the CLI (app install) and flashserver.
func DefaultCachePath() string {
	return filepath.Join(paths.Home(), "flashserver", "model-aliases.json")
}

// DeviceTag hashes a device id so the cache can be invalidated on a device
// change without persisting the id itself.
func DeviceTag(deviceID string) string {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(deviceID))
	return hex.EncodeToString(sum[:8])
}

// Cache is a process-local view of the shared alias cache.
type Cache struct {
	mu        sync.Mutex
	path      string
	deviceTag string
	disabled  bool
	loaded    bool
	modTime   time.Time
	size      int64
	entries   map[string]CacheEntry
}

// OpenCache opens the shared alias cache. An empty device id disables caching:
// without it the cache cannot be invalidated on a device change.
func OpenCache(path, deviceID string) *Cache {
	return &Cache{
		path:      path,
		deviceTag: DeviceTag(deviceID),
		disabled:  strings.TrimSpace(deviceID) == "",
	}
}

// Get returns a cached resolution for requested/version. The repo hint is not
// part of the cache key: one model+version has one active ref.
func (c *Cache) Get(requested, version string) (CacheEntry, bool) {
	if c == nil || c.disabled {
		return CacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	entry, ok := c.entries[cacheKey(requested, version)]
	return entry, ok
}

// RequestedForRef returns a resolved model id that maps to ref. It is used to
// keep legacy app state (which only recorded the bundle ref) from leaking that
// internal ref into application configuration. Ties are resolved
// deterministically so repeated calls return the same id.
func (c *Cache) RequestedForRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if c == nil || c.disabled || ref == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	best := ""
	for _, entry := range c.entries {
		requested := strings.TrimSpace(entry.Requested)
		if entry.Ref != ref || requested == "" {
			continue
		}
		if best == "" || requested < best {
			best = requested
		}
	}
	return best
}

// LookupRequested returns a model id mapped to ref from an existing cache file.
// It is a read-only display helper (for example /api/v1/models) and ignores
// the device tag; callers must not use it for routing decisions.
func LookupRequested(path, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var file CacheFile
	if json.Unmarshal(blob, &file) != nil {
		return ""
	}
	best := ""
	for _, entry := range file.Models {
		requested := strings.TrimSpace(entry.Requested)
		if entry.Ref != ref || requested == "" {
			continue
		}
		if best == "" || requested < best {
			best = requested
		}
	}
	return best
}

// LookupRefForRequested returns the bundle ref recorded for a model id, using
// the newest entry. It is a read-only display helper (for example the model
// list, which must show the ref the daemon currently routes to) and ignores the
// device tag; callers must not use it for routing decisions.
func LookupRefForRequested(path, requested string) string {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return ""
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var file CacheFile
	if json.Unmarshal(blob, &file) != nil {
		return ""
	}
	best := ""
	var bestAt time.Time
	for _, entry := range file.Models {
		if strings.TrimSpace(entry.Requested) != requested || strings.TrimSpace(entry.Ref) == "" {
			continue
		}
		if best == "" || entry.ResolvedAt.After(bestAt) ||
			(entry.ResolvedAt.Equal(bestAt) && entry.Ref < best) {
			best = strings.TrimSpace(entry.Ref)
			bestAt = entry.ResolvedAt
		}
	}
	return best
}

// LookupRefForModel returns the newest ref for a normalized model name and
// version. An empty version picks the highest cached version for the name. It
// is a display/routing helper; repo hints are not part of the key.
func LookupRefForModel(path, name, version string) string {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	if name == "" {
		return ""
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var file CacheFile
	if json.Unmarshal(blob, &file) != nil {
		return ""
	}
	best := ""
	bestVersion := ""
	var bestAt time.Time
	for _, entry := range file.Models {
		entryName := strings.TrimSpace(entry.ModelName)
		entryVersion := strings.TrimSpace(entry.Version)
		if entryName == "" || entryVersion == "" {
			ns, model, ver, splitErr := Split(entry.Requested)
			if splitErr != nil {
				continue
			}
			if entryName == "" {
				entryName = ns + "/" + model
			}
			if entryVersion == "" {
				entryVersion = ver
			}
		}
		if entryName != name || entryVersion == "" || strings.TrimSpace(entry.Ref) == "" {
			continue
		}
		if version != "" && entryVersion != version {
			continue
		}
		if best == "" || compareVersions(entryVersion, bestVersion) > 0 ||
			(entryVersion == bestVersion && entry.ResolvedAt.After(bestAt)) {
			best = strings.TrimSpace(entry.Ref)
			bestVersion = entryVersion
			bestAt = entry.ResolvedAt
		}
	}
	return best
}

func compareVersions(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, aerr := strconv.Atoi(versionPart(as, i))
		bv, berr := strconv.Atoi(versionPart(bs, i))
		if aerr == nil && berr == nil {
			if av != bv {
				if av > bv {
					return 1
				}
				return -1
			}
			continue
		}
		x, y := versionPart(as, i), versionPart(bs, i)
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

func versionPart(parts []string, i int) string {
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// Put stores a resolution and persists the cache. Repo is diagnostics only and
// does not create a parallel key.
func (c *Cache) Put(requested, version string, entry CacheEntry) {
	if c == nil || c.disabled || strings.TrimSpace(entry.Ref) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	c.entries[cacheKey(requested, version)] = entry
	c.saveLocked()
}

func (c *Cache) loadLocked() {
	if !c.loaded {
		c.entries = map[string]CacheEntry{}
	}
	info, statErr := os.Stat(c.path)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			// A removed file is an empty cache, not a stale in-memory view.
			c.loaded = true
			c.entries = map[string]CacheEntry{}
			c.modTime = time.Time{}
			c.size = 0
		}
		return
	}
	if c.loaded && !info.ModTime().After(c.modTime) && info.Size() == c.size {
		return
	}
	blob, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var file CacheFile
	if json.Unmarshal(blob, &file) != nil {
		return
	}
	// A different non-empty device tag invalidates every alias. Files written
	// before device scoping have no tag; accept them and rewrite the tag on the
	// next save instead of losing the cache on upgrade.
	if file.DeviceTag != "" && file.DeviceTag != c.deviceTag {
		c.loaded = true
		c.entries = map[string]CacheEntry{}
		c.modTime = info.ModTime()
		c.size = info.Size()
		return
	}
	c.loaded = true
	c.modTime = info.ModTime()
	c.size = info.Size()
	if file.Models != nil {
		c.entries = file.Models
	}
}

func (c *Cache) saveLocked() {
	// The daemon and CLI app installs share this file. Merge entries written by
	// another process since this view was loaded instead of replacing them.
	merged := make(map[string]CacheEntry, len(c.entries))
	if blob, err := os.ReadFile(c.path); err == nil {
		var file CacheFile
		if json.Unmarshal(blob, &file) == nil && (file.DeviceTag == "" || file.DeviceTag == c.deviceTag) {
			for key, entry := range file.Models {
				merged[key] = entry
			}
		}
	}
	for key, entry := range c.entries {
		merged[key] = entry
	}
	blob, err := json.MarshalIndent(CacheFile{
		Version: 1, DeviceTag: c.deviceTag, Models: merged,
	}, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return
	}
	c.entries = merged
	if info, err := os.Stat(c.path); err == nil {
		c.modTime = info.ModTime()
		c.size = info.Size()
	}
}

func cacheKey(requested, version string) string {
	return strings.TrimSpace(requested) + "\x00" + strings.TrimSpace(version)
}
