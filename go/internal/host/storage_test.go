package host

import (
	"os"
	"path/filepath"
	"testing"
)

func writeStorageFixture(t *testing.T, home string) {
	t.Helper()
	for _, name := range []string{"cache", "python", "tools", "runtimes"} {
		path := filepath.Join(home, name, "payload.bin")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, 4096), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCleanSharedCaches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	writeStorageFixture(t, home)

	freed, err := CleanSharedCaches([]string{"cache"})
	if err != nil {
		t.Fatal(err)
	}
	if freed <= 0 {
		t.Fatalf("freed = %d", freed)
	}
	for _, name := range []string{"cache", "python", "tools"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "runtimes")); err != nil {
		t.Fatalf("runtimes removed unexpectedly: %v", err)
	}
	if _, err := CleanSharedCaches([]string{"runtimes"}); err == nil {
		t.Fatal("runtimes are model data and must use RemoveCachedRef")
	}
	if _, err := CleanSharedCaches([]string{"all"}); err == nil {
		t.Fatal("all is not a shared-cache target")
	}
	if _, err := CleanSharedCaches([]string{"unknown"}); err == nil {
		t.Fatal("expected unknown target error")
	}
	if _, err := CleanSharedCaches(nil); err == nil {
		t.Fatal("expected empty target error")
	}
}

func TestStorageGroupsCacheAreas(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	writeStorageFixture(t, home)

	var cacheBytes int64
	names := map[string]bool{}
	for _, area := range Storage() {
		names[area.Name] = true
		if area.Name == "cache" {
			cacheBytes = area.Bytes
		}
	}
	for _, want := range []string{"bundles", "models", "runtimes", "cache"} {
		if !names[want] {
			t.Fatalf("missing %s in %v", want, names)
		}
	}
	for _, hidden := range []string{"python", "tools"} {
		if names[hidden] {
			t.Fatalf("%s must be grouped into cache, got %v", hidden, names)
		}
	}
	if cacheBytes < 3*4096 {
		t.Fatalf("cache group bytes = %d, want cache+python+tools", cacheBytes)
	}
}

func TestRemovePathsWithoutAccountingValidatesAllBeforeDeleting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	writeStorageFixture(t, home)
	cache := filepath.Join(home, "cache")
	outside := filepath.Join(filepath.Dir(home), filepath.Base(home)+"-outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RemovePathsWithoutAccounting([]string{cache, outside}); err == nil {
		t.Fatal("path outside FLASHCLI_HOME must be refused")
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatalf("validation must finish before deleting any target: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside path was removed: %v", err)
	}
	if err := RemovePathsWithoutAccounting([]string{cache, filepath.Join(home, "python")}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache", "python"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "runtimes")); err != nil {
		t.Fatalf("unrelated area removed: %v", err)
	}
}

func TestRemovePathsWithProgressCompletesSynchronously(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLASHCLI_HOME", home)
	writeStorageFixture(t, home)
	cache := filepath.Join(home, "cache")
	// os.RemoveAll clears the Windows read-only attribute when retrying a
	// failed delete; the progress-reporting tree removal must preserve that.
	if err := os.Chmod(filepath.Join(cache, "payload.bin"), 0o444); err != nil {
		t.Fatal(err)
	}
	type sample struct{ done, total int64 }
	var samples []sample
	if err := RemovePathsWithProgress([]string{cache}, func(done, total int64) {
		samples = append(samples, sample{done, total})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("method returned before physical removal completed: %v", err)
	}
	if len(samples) < 3 || samples[0].done != 0 || samples[0].total == 0 {
		t.Fatalf("missing initial count: %v", samples)
	}
	last := samples[len(samples)-1]
	if last.done != last.total {
		t.Fatalf("last progress = %d/%d", last.done, last.total)
	}
	for i := 1; i < len(samples); i++ {
		if samples[i].done < samples[i-1].done || samples[i].total != samples[0].total {
			t.Fatalf("progress not monotonic: %v", samples)
		}
	}
}
