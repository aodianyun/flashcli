package modelref

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheDeviceChangeInvalidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	first := OpenCache(path, "flc_first")
	if _, ok := first.Get("google/gemma", ""); ok {
		t.Fatal("empty cache returned a hit")
	}
	first.Put("google/gemma", "", CacheEntry{Ref: "xym/gemma:1.0.0"})
	if got, ok := first.Get("google/gemma", ""); !ok || got.Ref != "xym/gemma:1.0.0" {
		t.Fatalf("cache get = %+v ok=%v", got, ok)
	}

	second := OpenCache(path, "flc_second")
	if _, ok := second.Get("google/gemma", ""); ok {
		t.Fatal("a device change must invalidate the cache")
	}

	// A fresh process with the same device id still reads the persisted entry.
	third := OpenCache(path, "flc_first")
	if got, ok := third.Get("google/gemma", ""); !ok || got.Ref != "xym/gemma:1.0.0" {
		t.Fatalf("persisted cache = %+v ok=%v", got, ok)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestCacheAcceptsUntaggedLegacyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	first := OpenCache(path, "flc_first")
	first.Put("google/gemma", "", CacheEntry{Ref: "xym/gemma:1.0.0"})

	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file CacheFile
	if err := json.Unmarshal(blob, &file); err != nil {
		t.Fatal(err)
	}
	file.DeviceTag = ""
	blob, err = json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatal(err)
	}

	// A pre-device-tag file is accepted and upgraded on the next save.
	second := OpenCache(path, "flc_second")
	if got, ok := second.Get("google/gemma", ""); !ok || got.Ref != "xym/gemma:1.0.0" {
		t.Fatalf("untagged cache = %+v ok=%v", got, ok)
	}
}

func TestCacheForgetRefsDropsDanglingAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	c := OpenCache(path, "flc_first")
	c.Put("ns/model", "", CacheEntry{Ref: "flashrt/old:1.0.0", ModelName: "ns/model", Version: "1.0.0"})
	c.Put("ns/model:1.0.0", "", CacheEntry{Ref: "flashrt/old:1.0.0", ModelName: "ns/model", Version: "1.0.0"})
	c.Put("ns/other", "", CacheEntry{Ref: "xym/other:1.0.0", ModelName: "ns/other", Version: "1.0.0"})

	if got := c.ForgetRefs("flashrt/old:1.0.0", " "); got != 2 {
		t.Fatalf("forget removed %d entries, want 2", got)
	}
	if _, ok := c.Get("ns/model", ""); ok {
		t.Fatal("versionless alias still present")
	}
	if _, ok := c.Get("ns/model:1.0.0", ""); ok {
		t.Fatal("versioned alias still present")
	}
	if got, ok := c.Get("ns/other", ""); !ok || got.Ref != "xym/other:1.0.0" {
		t.Fatalf("unrelated alias = %+v ok=%v", got, ok)
	}

	// A fresh process sees the removal on disk.
	if got := OpenCache(path, "flc_first").ForgetRefs("flashrt/old:1.0.0"); got != 0 {
		t.Fatalf("already forgotten = %d", got)
	}
}

func TestCacheForgetRefsKeepsAnotherDevicesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	first := OpenCache(path, "flc_first")
	first.Put("ns/model", "", CacheEntry{Requested: "ns/model", ModelName: "ns/model", Version: "1.0.0", Ref: "xym/old:1.0.0"})

	// A forget from another device must not replace that device's file with an
	// empty cache written under the wrong tag.
	if got := OpenCache(path, "flc_second").ForgetRefs("xym/old:1.0.0"); got != 0 {
		t.Fatalf("foreign forget removed %d entries", got)
	}
	if got, ok := OpenCache(path, "flc_first").Get("ns/model", ""); !ok || got.Ref != "xym/old:1.0.0" {
		t.Fatalf("first device cache = %+v ok=%v", got, ok)
	}
}

func TestCacheSeesAnotherWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	c1 := OpenCache(path, "flc_first")
	c2 := OpenCache(path, "flc_first")
	// Prime c2 with the empty file so its in-memory view starts stale.
	if _, ok := c2.Get("prime", ""); ok {
		t.Fatal("empty cache returned a hit")
	}
	c1.Put("a", "", CacheEntry{Requested: "a", Ref: "x/a:1.0.0"})
	if got, ok := c2.Get("a", ""); !ok || got.Ref != "x/a:1.0.0" {
		t.Fatalf("writer 1 entry not visible = %+v ok=%v", got, ok)
	}
	c2.Put("b", "", CacheEntry{Requested: "b", Ref: "x/b:1.0.0"})

	third := OpenCache(path, "flc_first")
	for _, requested := range []string{"a", "b"} {
		if _, ok := third.Get(requested, ""); !ok {
			t.Fatalf("entry %q was lost across writers", requested)
		}
	}
}

func TestCacheRequestedForRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	c := OpenCache(path, "flc_first")
	c.Put("google/gemma-4-E2B-it:1.0.1", "", CacheEntry{
		Requested: "google/gemma-4-E2B-it:1.0.1", Ref: "xym/gemma4_e2b_it:1.0.1",
	})
	c.Put("other/alias", "", CacheEntry{
		Requested: "other/alias", Ref: "xym/gemma4_e2b_it:1.0.1",
	})
	if got := c.RequestedForRef("xym/gemma4_e2b_it:1.0.1"); got != "google/gemma-4-E2B-it:1.0.1" {
		t.Fatalf("RequestedForRef = %q", got)
	}
	if got := c.RequestedForRef("xym/unknown:1.0.0"); got != "" {
		t.Fatalf("unknown ref = %q", got)
	}
}

func TestLookupRefForModelUsesHighestVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	c := OpenCache(path, "flc_first")
	c.Put("Qwen/Qwen3-ASR-1.7B", "1.0.1", CacheEntry{
		Requested: "Qwen/Qwen3-ASR-1.7B", ModelName: "Qwen/Qwen3-ASR-1.7B", Version: "1.0.1",
		Ref: "xym/qwen3_asr_17b_rtx:1.0.1", ResolvedAt: time.Now().UTC().Add(-time.Hour),
	})
	c.Put("Qwen/Qwen3-ASR-1.7B", "1.0.3", CacheEntry{
		Requested: "Qwen/Qwen3-ASR-1.7B", ModelName: "Qwen/Qwen3-ASR-1.7B", Version: "1.0.3",
		Ref: "asr/qwen3_asr:1.0.3", ResolvedAt: time.Now().UTC(),
	})
	if got := LookupRefForModel(path, "Qwen/Qwen3-ASR-1.7B", ""); got != "asr/qwen3_asr:1.0.3" {
		t.Fatalf("latest = %q", got)
	}
	if got := LookupRefForModel(path, "Qwen/Qwen3-ASR-1.7B", "1.0.1"); got != "xym/qwen3_asr_17b_rtx:1.0.1" {
		t.Fatalf("pinned = %q", got)
	}
	if got := LookupRefForModel(path, "unknown/model", ""); got != "" {
		t.Fatalf("unknown model = %q", got)
	}
}

func TestCacheWithoutDeviceIDIsDisabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-aliases.json")
	c := OpenCache(path, "")
	c.Put("google/gemma", "", CacheEntry{Ref: "xym/gemma:1.0.0"})
	if _, ok := c.Get("google/gemma", ""); ok {
		t.Fatal("a cache without a device id must not be used")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("disabled cache wrote %s", path)
	}
}
