package device

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testFacts() Facts {
	return Facts{
		Host:     HostUUID{Value: "00112233-4455-6677-8899-aabbccddeeff", Source: "smbios"},
		CPUModel: "Test CPU",
		GPUModel: "sm89-cu130-linux-x86_64",
		GPUUUIDs: []string{"gpu-a"},
	}
}

func TestEnsureIdentityPersistsLegacyDerivedOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "flashserver", "device-id")
	facts := testFacts()
	want, err := Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	first, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: facts})
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != want.DeviceID || first.Source != SourcePersisted || first.Origin != OriginLegacyV1 {
		t.Fatalf("first identity = %+v, want id=%s persisted legacy-v1", first, want.DeviceID)
	}
	// Environment/hardware changes must not rotate an existing identity, while
	// the reported hardware fields still follow the current facts.
	changed := Facts{
		Host:     HostUUID{Value: "another-host", Source: "smbios"},
		CPUModel: "Different CPU",
		GPUModel: "sm120-cu130-linux-x86_64",
		GPUUUIDs: []string{"gpu-z"},
	}
	second, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: changed})
	if err != nil {
		t.Fatal(err)
	}
	if second.DeviceID != first.DeviceID {
		t.Fatalf("persisted id changed after facts changed: %s -> %s", first.DeviceID, second.DeviceID)
	}
	if second.GPUModel != "sm120-cu130-linux-x86_64" || second.CPUModel != "different cpu" {
		t.Fatalf("reported facts did not follow current environment: %+v", second)
	}
	rec, ok, err := ReadStore(path)
	if err != nil || !ok {
		t.Fatalf("ReadStore = %+v, %v, %v", rec, ok, err)
	}
	if rec.DeviceID != first.DeviceID || rec.Source != OriginLegacyV1 || rec.Version != StoreVersion {
		t.Fatalf("stored record = %+v", rec)
	}
}

func TestEnsureIdentityRecoversPersistedIDEvenIfFactsNoLongerDerive(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "device-id")
	first, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: testFacts()})
	if err != nil {
		t.Fatal(err)
	}
	// Empty facts historically returned "no stable device identity". Once the
	// identity is persisted it must remain available.
	second, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: Facts{}})
	if err != nil {
		t.Fatalf("persisted identity failed with empty facts: %v", err)
	}
	if second.DeviceID != first.DeviceID || second.Kind != "persisted" {
		t.Fatalf("result = %+v, want stable id %s", second, first.DeviceID)
	}
}

func TestEnsureIdentityEnvOverrideDoesNotPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	result, err := EnsureIdentity(context.Background(), EnsureOptions{
		Path:  path,
		EnvID: "flc_custom_override",
		Facts: testFacts(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID != "flc_custom_override" || result.Source != "env" || result.Origin != "env" {
		t.Fatalf("override result = %+v", result)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("env override created a persistent store: %v", err)
	}
}

func TestEnsureIdentityMigratesPreferredID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	oldID := "flc_1234567890abcdef1234567890abcdef"
	result, err := EnsureIdentity(context.Background(), EnsureOptions{
		Path:            path,
		Facts:           testFacts(),
		PreferredID:     oldID,
		PreferredSource: OriginMigratedUnitEnv,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID != oldID || result.Origin != OriginMigratedUnitEnv {
		t.Fatalf("migration result = %+v", result)
	}
	rec, ok, err := ReadStore(path)
	if err != nil || !ok || rec.DeviceID != oldID || rec.Source != OriginMigratedUnitEnv {
		t.Fatalf("stored migration record = %+v, ok=%v err=%v", rec, ok, err)
	}
	// A later preferred id must not replace the existing store.
	result, err = EnsureIdentity(context.Background(), EnsureOptions{
		Path:            path,
		Facts:           testFacts(),
		PreferredID:     "flc_ffffffffffffffffffffffffffffffff",
		PreferredSource: OriginMigratedOldDaemon,
	})
	if err != nil || result.DeviceID != oldID {
		t.Fatalf("existing store overwritten: %+v, %v", result, err)
	}
}

func TestEnsureIdentityFallsBackToRandomID(t *testing.T) {
	oldReader := randomReader
	randomReader = bytes.NewReader(bytes.Repeat([]byte{0xab}, 16))
	t.Cleanup(func() { randomReader = oldReader })

	path := filepath.Join(t.TempDir(), "device-id")
	result, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: Facts{}})
	if err != nil {
		t.Fatal(err)
	}
	want := IDPrefix + "abababababababababababababababab"
	if result.DeviceID != want || result.Origin != OriginRandomFallback {
		t.Fatalf("fallback result = %+v, want %s random-fallback", result, want)
	}
	rec, ok, err := ReadStore(path)
	if err != nil || !ok || rec.DeviceID != want || rec.Source != OriginRandomFallback {
		t.Fatalf("stored fallback = %+v, ok=%v err=%v", rec, ok, err)
	}
	// Even when facts become derivable later, the persisted random id wins.
	second, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: testFacts()})
	if err != nil || second.DeviceID != want {
		t.Fatalf("stored fallback replaced: %+v, %v", second, err)
	}
}

func TestEnsureIdentityFallsBackWhenRandomFails(t *testing.T) {
	oldReader := randomReader
	randomReader = errorReader{}
	t.Cleanup(func() { randomReader = oldReader })
	path := filepath.Join(t.TempDir(), "device-id")
	if _, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: Facts{}}); err == nil {
		t.Fatal("expected random generation failure")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed initialization left a store: %v", err)
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

var _ io.Reader = errorReader{}

func TestEnsureIdentityCorruptStoreFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	blob := []byte(`{"version":1,"device_id":"bad id","source":"legacy-v1"}`)
	if err := os.WriteFile(path, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: testFacts()}); err == nil {
		t.Fatal("invalid persisted device id was accepted")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("corrupt store was rewritten: %q, %v", got, err)
	}
	for _, tc := range []struct {
		name string
		blob string
	}{
		{"json", "not-json"},
		{"version", `{"version":2,"device_id":"flc_1234567890abcdef1234567890abcdef","source":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "device-id")
			if err := os.WriteFile(p, []byte(tc.blob), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := EnsureIdentity(context.Background(), EnsureOptions{Path: p, Facts: testFacts()}); err == nil {
				t.Fatal("corrupt store accepted")
			}
		})
	}
}

func TestEnsureIdentityRejectsNonRegularStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: testFacts()}); err == nil {
		t.Fatal("directory store path was accepted")
	}
}

func TestEnsureIdentityConcurrentInitialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	facts := testFacts()
	const workers = 8
	ids := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			res, err := EnsureIdentity(context.Background(), EnsureOptions{Path: path, Facts: facts})
			ids[index], errs[index] = res.DeviceID, err
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("worker %d id = %q, want %q", i, ids[i], ids[0])
		}
	}
}

func TestPreviewAndRefreshIdentityDeriveFromCurrentFacts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "device-id")
	factsA := testFacts()
	first, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: factsA})
	if err != nil {
		t.Fatal(err)
	}
	// Unchanged environment yields the stored id, so both preview and apply are
	// no-ops and the original origin is preserved.
	preview, err := PreviewRefreshIdentity(path, factsA)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Changed || preview.CurrentID != first.DeviceID || preview.DerivedID != first.DeviceID {
		t.Fatalf("unchanged preview = %+v", preview)
	}
	rec, changed, err := RefreshIdentity(ctx, path, factsA)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rec.DeviceID != first.DeviceID || rec.Source != OriginLegacyV1 {
		t.Fatalf("unchanged refresh = %+v changed=%v", rec, changed)
	}

	// A changed environment produces a deterministic new candidate; preview
	// does not write and apply replaces the store once.
	factsB := factsA
	factsB.GPUModel = "sm120-cu130-linux-x86_64"
	factsB.GPUUUIDs = []string{"gpu-b"}
	wantB, err := Derive(factsB)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = PreviewRefreshIdentity(path, factsB)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Changed || preview.CurrentID != first.DeviceID || preview.DerivedID != wantB.DeviceID {
		t.Fatalf("changed preview = %+v", preview)
	}
	stored, ok, err := ReadStore(path)
	if err != nil || !ok || stored.DeviceID != first.DeviceID {
		t.Fatalf("preview mutated store: %+v ok=%v err=%v", stored, ok, err)
	}
	rec, changed, err = RefreshIdentity(ctx, path, factsB)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || rec.DeviceID != wantB.DeviceID || rec.Source != OriginManualRefresh {
		t.Fatalf("changed refresh = %+v changed=%v", rec, changed)
	}
	stored, ok, err = ReadStore(path)
	if err != nil || !ok || stored.DeviceID != wantB.DeviceID || stored.Source != OriginManualRefresh {
		t.Fatalf("stored refresh = %+v ok=%v err=%v", stored, ok, err)
	}
	// Repeating the same refresh is now a no-op and preserves the store.
	rec, changed, err = RefreshIdentity(ctx, path, factsB)
	if err != nil || changed || rec.DeviceID != wantB.DeviceID || rec.Source != OriginManualRefresh {
		t.Fatalf("repeat refresh = %+v changed=%v err=%v", rec, changed, err)
	}
}

func TestPreviewAndRefreshIdentityInitializeMissingStore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "device-id")
	facts := testFacts()
	want, err := Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewRefreshIdentity(path, facts)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Changed || preview.CurrentID != "" || preview.DerivedID != want.DeviceID {
		t.Fatalf("missing-store preview = %+v", preview)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("preview created a store: %v", err)
	}
	rec, changed, err := RefreshIdentity(ctx, path, facts)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || rec.DeviceID != want.DeviceID || rec.Source != OriginManualRefresh {
		t.Fatalf("missing-store refresh = %+v changed=%v", rec, changed)
	}
	stored, ok, err := ReadStore(path)
	if err != nil || !ok || stored.DeviceID != want.DeviceID || stored.Source != OriginManualRefresh {
		t.Fatalf("stored missing-store refresh = %+v ok=%v err=%v", stored, ok, err)
	}
}

func TestRefreshIdentityPreservesLegacyManualResetOriginWhenUnchanged(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "device-id")
	facts := testFacts()
	want, err := Derive(facts)
	if err != nil {
		t.Fatal(err)
	}
	blob := []byte(`{"version":1,"device_id":"` + want.DeviceID + `","source":"manual-reset"}`)
	if err := os.WriteFile(path, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewRefreshIdentity(path, facts)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Changed || preview.CurrentID != want.DeviceID || preview.DerivedID != want.DeviceID {
		t.Fatalf("legacy origin preview = %+v", preview)
	}
	rec, changed, err := RefreshIdentity(ctx, path, facts)
	if err != nil {
		t.Fatal(err)
	}
	if changed || rec.DeviceID != want.DeviceID || rec.Source != OriginManualReset {
		t.Fatalf("legacy origin refresh = %+v changed=%v", rec, changed)
	}
}

func TestPreviewAndRefreshIdentityReportDerivationAndStoreErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-id")
	if _, err := PreviewRefreshIdentity(path, Facts{}); err == nil {
		t.Fatal("preview accepted facts with no stable identity")
	}
	if _, _, err := RefreshIdentity(context.Background(), path, Facts{}); err == nil {
		t.Fatal("refresh accepted facts with no stable identity")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed refresh created a store: %v", err)
	}
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewRefreshIdentity(path, testFacts()); err == nil {
		t.Fatal("preview accepted a corrupt store")
	}
	if _, _, err := RefreshIdentity(context.Background(), path, testFacts()); err == nil {
		t.Fatal("refresh accepted a corrupt store")
	}
}

func TestRestoreIdentityRestoresExistingOrRemovesMissingStore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "device-id")
	factsA := testFacts()
	first, err := EnsureIdentity(ctx, EnsureOptions{Path: path, Facts: factsA})
	if err != nil {
		t.Fatal(err)
	}
	previous, existed, err := ReadStore(path)
	if err != nil || !existed {
		t.Fatalf("ReadStore = %+v %v %v", previous, existed, err)
	}
	factsB := factsA
	factsB.GPUModel = "sm120-cu130-linux-x86_64"
	factsB.GPUUUIDs = []string{"gpu-b"}
	if _, _, err := RefreshIdentity(ctx, path, factsB); err != nil {
		t.Fatal(err)
	}
	if err := RestoreIdentity(ctx, path, previous, true); err != nil {
		t.Fatal(err)
	}
	restored, ok, err := ReadStore(path)
	if err != nil || !ok || restored.DeviceID != first.DeviceID {
		t.Fatalf("restored = %+v ok=%v err=%v, want %s", restored, ok, err, first.DeviceID)
	}
	missingPath := filepath.Join(t.TempDir(), "device-id")
	if _, _, err := RefreshIdentity(ctx, missingPath, factsB); err != nil {
		t.Fatal(err)
	}
	if err := RestoreIdentity(ctx, missingPath, StoreRecord{}, false); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadStore(missingPath); err != nil || ok {
		t.Fatalf("removed store still present: ok=%v err=%v", ok, err)
	}
}

func TestStorePathInHome(t *testing.T) {
	got := StorePathInHome(filepath.Join("tmp", "home"))
	want := filepath.Join("tmp", "home", "flashserver", "device-id")
	if got != want {
		t.Fatalf("StorePathInHome = %q, want %q", got, want)
	}
	if got := StorePathInHome("  "); got != "" {
		t.Fatalf("blank home path = %q", got)
	}
}
