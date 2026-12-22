package host

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// FileIdentity is an opaque, comparable key for the physical file backing a
// directory entry. Equal identities refer to the same file data reached
// through different paths (hard links). Adapters derive it from OS metadata:
// device and inode on Linux, volume serial and file index on Windows.
type FileIdentity struct {
	Device uint64
	File   uint64
}

// DiskUsageProvider is the platform adapter boundary for storage accounting.
// Implementations supply OS-specific facts; the accounting rules themselves
// (charged bytes, hard-link deduplication, cross-area sharing) are OS-neutral.
type DiskUsageProvider interface {
	// FileIdentity returns the key shared by hard links to one physical file.
	// ok=false means the identity is unavailable: the file is still charged
	// its allocated bytes, but it cannot be deduplicated.
	FileIdentity(path string, info os.FileInfo) (id FileIdentity, ok bool)
	// AllocatedBytes returns the bytes charged to the file on disk. Adapters
	// fall back to the logical size when allocation metadata is unavailable.
	AllocatedBytes(path string, info os.FileInfo) int64
}

// fileKey is the historical name for the deduplication key.
type fileKey = FileIdentity

// diskUsageMeter carries the shared dedup state for one accounting pass.
type diskUsageMeter struct {
	provider DiskUsageProvider
	seen     map[FileIdentity]bool
}

func newDiskUsageMeter(provider DiskUsageProvider) *diskUsageMeter {
	return &diskUsageMeter{provider: provider, seen: make(map[FileIdentity]bool)}
}

// measure charges each physical file under root at most once. Files with an
// unknown identity are always charged; entries that cannot be inspected are
// skipped, matching the historical bounded walk semantics.
func (m *diskUsageMeter) measure(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if id, ok := m.provider.FileIdentity(path, info); ok {
			if m.seen[id] {
				return nil
			}
			m.seen[id] = true
		}
		total += m.provider.AllocatedBytes(path, info)
		return nil
	})
	return total
}

// dirUsage sums allocated bytes while counting each physical file only once.
// Hardlinked files (uv cache <-> runtimes) would otherwise be double-counted
// across areas.
func dirUsage(root string, seen map[fileKey]bool) int64 {
	if seen == nil {
		seen = make(map[fileKey]bool)
	}
	meter := &diskUsageMeter{provider: defaultDiskUsageProvider, seen: seen}
	return meter.measure(root)
}

type storageItem struct {
	name string
	path string
}

// storageWith measures the local cache areas with an explicit platform
// provider. One meter is shared by every area, so a hardlinked file counts
// once across the whole report, including the grouped cache area.
func storageWith(provider DiskUsageProvider) []Area {
	items := []storageItem{
		{"bundles", paths.Bundles()},
		{"models", paths.Models()},
		{"runtimes", paths.Runtimes()},
		{"cache", filepath.Join(paths.Home(), "cache")},
		{"tools", filepath.Join(paths.Home(), "tools")},
		{"python", filepath.Join(paths.Home(), "python")},
	}
	bytes := map[string]int64{}
	meter := newDiskUsageMeter(provider)
	for _, item := range items {
		bytes[item.name] = meter.measure(item.path)
	}
	cacheRoot := filepath.Join(paths.Home(), "cache")
	return []Area{
		{Name: "bundles", Path: filepath.ToSlash(paths.Bundles()), Bytes: bytes["bundles"]},
		{Name: "models", Path: filepath.ToSlash(paths.Models()), Bytes: bytes["models"]},
		{Name: "runtimes", Path: filepath.ToSlash(paths.Runtimes()), Bytes: bytes["runtimes"]},
		{
			Name:  "cache",
			Path:  filepath.ToSlash(cacheRoot),
			Bytes: bytes["cache"] + bytes["tools"] + bytes["python"],
		},
	}
}

// Storage returns unique allocated disk usage for the local cache areas.
// Hardlinked files are counted once across all areas. AllocatedBytes is the
// disk allocation reported by the platform adapter, falling back to logical
// size where the OS offers no allocation metadata.
func Storage() []Area {
	return storageWith(defaultDiskUsageProvider)
}
