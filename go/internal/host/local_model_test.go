package host

import "testing"

func TestPickLocalModelVersionedAndVersionless(t *testing.T) {
	models := []Model{
		{ModelName: "model/one", ModelVersion: "1.0.1", Ref: "asr/one:1.0.1", BundleCached: true, WeightsCached: true},
		{ModelName: "model/one", ModelVersion: "1.0.3", Ref: "asr/one:1.0.3", BundleCached: true, WeightsCached: true},
	}
	got, ok := pickLocalModel(models, "model/one")
	if !ok || got.ModelVersion != "1.0.3" || got.Ref != "asr/one:1.0.3" {
		t.Fatalf("versionless = %+v ok=%v", got, ok)
	}
	got, ok = pickLocalModel(models, "model/one:1.0.1")
	if !ok || got.ModelVersion != "1.0.1" || got.Ref != "asr/one:1.0.1" {
		t.Fatalf("versioned = %+v ok=%v", got, ok)
	}
	if _, ok := pickLocalModel(models, "model/one:1.0.2"); ok {
		t.Fatal("missing version must not match")
	}
	notReady := []Model{
		{ModelName: "model/one", ModelVersion: "1.0.1", Ref: "asr/one:1.0.1", BundleCached: true, WeightsCached: true},
		{ModelName: "model/one", ModelVersion: "1.0.3", Ref: "asr/one:1.0.3", BundleCached: true},
	}
	got, ok = pickLocalModel(notReady, "model/one")
	if !ok || got.ModelVersion != "1.0.3" {
		t.Fatalf("versionless must pick the highest cached version: %+v ok=%v", got, ok)
	}
}
