package host

import (
	"os"
	"path/filepath"
	"testing"
)

// syntheticFileFact is one fake platform observation for a directory entry.
type syntheticFileFact struct {
	identity  FileIdentity
	known     bool
	allocated int64
}

// fakeDiskUsageProvider supplies synthetic file facts keyed by base name. It
// never inspects OS metadata, so the same contract cases run on every OS.
type fakeDiskUsageProvider struct {
	facts map[string]syntheticFileFact
}

func (f fakeDiskUsageProvider) FileIdentity(path string, _ os.FileInfo) (FileIdentity, bool) {
	fact, ok := f.facts[filepath.Base(path)]
	if !ok {
		panic("missing synthetic identity for " + filepath.Base(path))
	}
	return fact.identity, fact.known
}

func (f fakeDiskUsageProvider) AllocatedBytes(path string, _ os.FileInfo) int64 {
	fact, ok := f.facts[filepath.Base(path)]
	if !ok {
		panic("missing synthetic allocation for " + filepath.Base(path))
	}
	return fact.allocated
}

func writeUsageFiles(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		// Logical size deliberately differs from the synthetic allocation.
		if err := os.WriteFile(path, make([]byte, 17), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirUsageSyntheticFacts(t *testing.T) {
	tests := []struct {
		name   string
		facts  map[string]syntheticFileFact
		nested bool
		want   int64
	}{
		{
			name: "distinct identities charge allocated bytes not logical size",
			facts: map[string]syntheticFileFact{
				"a.bin": {identity: FileIdentity{Device: 1, File: 1}, known: true, allocated: 4096},
				"b.bin": {identity: FileIdentity{Device: 1, File: 2}, known: true, allocated: 12288},
			},
			want: 16384,
		},
		{
			name: "hardlink identity in one area counts once",
			facts: map[string]syntheticFileFact{
				"a.bin": {identity: FileIdentity{Device: 7, File: 42}, known: true, allocated: 8192},
				"b.bin": {identity: FileIdentity{Device: 7, File: 42}, known: true, allocated: 8192},
			},
			want: 8192,
		},
		{
			name: "same file index on another device is a different file",
			facts: map[string]syntheticFileFact{
				"a.bin": {identity: FileIdentity{Device: 1, File: 42}, known: true, allocated: 100},
				"b.bin": {identity: FileIdentity{Device: 2, File: 42}, known: true, allocated: 200},
			},
			want: 300,
		},
		{
			name: "unknown identity counts every entry",
			facts: map[string]syntheticFileFact{
				"a.bin": {known: false, allocated: 100},
				"b.bin": {known: false, allocated: 200},
			},
			want: 300,
		},
		{
			name: "zero allocation still records the identity",
			facts: map[string]syntheticFileFact{
				"a.bin": {identity: FileIdentity{Device: 3, File: 9}, known: true, allocated: 0},
				"b.bin": {identity: FileIdentity{Device: 3, File: 9}, known: true, allocated: 8192},
			},
			want: 0,
		},
		{
			name:   "nested entries follow the same rules",
			nested: true,
			facts: map[string]syntheticFileFact{
				"a.bin": {identity: FileIdentity{Device: 4, File: 1}, known: true, allocated: 512},
				"b.bin": {identity: FileIdentity{Device: 4, File: 1}, known: true, allocated: 4096},
				"c.bin": {identity: FileIdentity{Device: 4, File: 2}, known: true, allocated: 1024},
			},
			want: 1536,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			names := make([]string, 0, len(tc.facts))
			for name := range tc.facts {
				names = append(names, name)
			}
			writeUsageFiles(t, dir, names...)
			if tc.nested {
				nested := filepath.Join(dir, "nested")
				if err := os.MkdirAll(nested, 0o755); err != nil {
					t.Fatal(err)
				}
				oldPath := filepath.Join(dir, "c.bin")
				newPath := filepath.Join(nested, "c.bin")
				if err := os.Rename(oldPath, newPath); err != nil {
					t.Fatal(err)
				}
			}
			got := newDiskUsageMeter(fakeDiskUsageProvider{facts: tc.facts}).measure(dir)
			if got != tc.want {
				t.Fatalf("usage = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDirUsageSharesDedupAcrossAreas(t *testing.T) {
	base := t.TempDir()
	firstDir := filepath.Join(base, "first")
	secondDir := filepath.Join(base, "second")
	writeUsageFiles(t, firstDir, "shared-a.bin")
	writeUsageFiles(t, secondDir, "shared-b.bin", "unique.bin")
	facts := map[string]syntheticFileFact{
		"shared-a.bin": {identity: FileIdentity{Device: 1, File: 10}, known: true, allocated: 4096},
		"shared-b.bin": {identity: FileIdentity{Device: 1, File: 10}, known: true, allocated: 9999},
		"unique.bin":   {identity: FileIdentity{Device: 1, File: 11}, known: true, allocated: 1000},
	}
	provider := fakeDiskUsageProvider{facts: facts}
	meter := newDiskUsageMeter(provider)
	if got := meter.measure(firstDir); got != 4096 {
		t.Fatalf("first area = %d, want 4096", got)
	}
	if got := meter.measure(secondDir); got != 1000 {
		t.Fatalf("second area = %d, want 1000 (shared identity skipped)", got)
	}

	// A new accounting pass starts with fresh dedup state.
	if got := newDiskUsageMeter(provider).measure(secondDir); got != 10999 {
		t.Fatalf("fresh pass = %d, want 10999", got)
	}
}

func TestStorageContractWithSyntheticFacts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	t.Setenv("FLASHCLI_BUNDLES_DIR", "")
	t.Setenv("FLASHCLI_MODELS_DIR", "")
	t.Setenv("FLASHCLI_RUNTIMES_DIR", "")
	writeUsageFiles(t, home,
		"bundles/bundle.bin", "models/model.bin", "runtimes/runtime.bin",
		"cache/cache.bin", "tools/tool.bin", "python/python.bin")
	facts := map[string]syntheticFileFact{
		"bundle.bin":  {identity: FileIdentity{Device: 1, File: 10}, known: true, allocated: 100},
		"model.bin":   {identity: FileIdentity{Device: 1, File: 20}, known: true, allocated: 200},
		"runtime.bin": {identity: FileIdentity{Device: 1, File: 30}, known: true, allocated: 300},
		// Same physical file as models/model.bin: counted once, in models.
		"cache.bin": {identity: FileIdentity{Device: 1, File: 20}, known: true, allocated: 999},
		// Same physical file as bundles/bundle.bin: counted once, in bundles.
		"tool.bin":   {identity: FileIdentity{Device: 1, File: 10}, known: true, allocated: 777},
		"python.bin": {identity: FileIdentity{Device: 1, File: 40}, known: true, allocated: 400},
	}
	areas := storageWith(fakeDiskUsageProvider{facts: facts})
	want := []Area{
		{Name: "bundles", Bytes: 100},
		{Name: "models", Bytes: 200},
		{Name: "runtimes", Bytes: 300},
		{Name: "cache", Bytes: 400},
	}
	if len(areas) != len(want) {
		t.Fatalf("areas = %v, want %d rows", areas, len(want))
	}
	for i := range want {
		if areas[i].Name != want[i].Name || areas[i].Bytes != want[i].Bytes || areas[i].Rollup {
			t.Fatalf("area[%d] = %+v, want name=%s bytes=%d rollup=false", i, areas[i], want[i].Name, want[i].Bytes)
		}
	}
}
