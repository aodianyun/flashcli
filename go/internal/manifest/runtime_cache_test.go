package manifest

import "testing"

func runtimeCacheManifest(block any, format int) *Manifest {
	return &Manifest{FormatVersion: format, Raw: map[string]any{"runtime_cache": block}}
}

func TestRuntimeCacheValid(t *testing.T) {
	for _, v := range []any{float64(1), float64(2048), 1, int64(100)} {
		m := runtimeCacheManifest(map[string]any{"capacity_bytes": v}, FormatVersionV4)
		if errs := validateRuntimeCacheBlock(m, ""); len(errs) != 0 {
			t.Fatalf("capacity=%v errors=%v", v, errs)
		}
		n, ok := m.RuntimeCacheCapacityBytes()
		if !ok || n <= 0 {
			t.Fatalf("capacity=%v -> %d %v", v, n, ok)
		}
	}
}

func TestRuntimeCacheAbsent(t *testing.T) {
	m := &Manifest{FormatVersion: FormatVersionV4, Raw: map[string]any{}}
	if errs := validateRuntimeCacheBlock(m, ""); len(errs) != 0 {
		t.Fatalf("absent block errors=%v", errs)
	}
	if m.HasRuntimeCache() {
		t.Fatal("absent block reported present")
	}
	if _, ok := m.RuntimeCacheCapacityBytes(); ok {
		t.Fatal("absent block reported capacity")
	}
}

func TestRuntimeCacheEnvironmentOverlayValidation(t *testing.T) {
	data := v4Fixture()
	defaults := data["defaults"].(map[string]any)
	defaults["runtime_cache"] = map[string]any{"capacity_bytes": float64(1024)}
	m, err := LoadData(data, "/tmp/demo")
	if err != nil {
		t.Fatal(err)
	}
	if errs := validateRuntimeCache(m); len(errs) != 0 {
		t.Fatalf("valid overlay errors=%v", errs)
	}
	envs := data["environments"].(map[string]any)
	linux := envs["linux"].(map[string]any)
	linux["runtime_cache"] = map[string]any{"capacity_bytes": float64(2048)}
	m, err = LoadData(data, "/tmp/demo")
	if err != nil {
		t.Fatal(err)
	}
	linuxManifest, err := m.ApplyEnv("linux")
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := linuxManifest.RuntimeCacheCapacityBytes(); !ok || n != 2048 {
		t.Fatalf("overlay capacity=%d ok=%v", n, ok)
	}
	linux["runtime_cache"] = map[string]any{"capacity_bytes": float64(0)}
	m, err = LoadData(data, "/tmp/demo")
	if err != nil {
		t.Fatal(err)
	}
	if !hasErr(validateRuntimeCache(m), "positive integer") {
		t.Fatalf("invalid overlay accepted: %v", validateRuntimeCache(m))
	}
}

func TestRuntimeCacheInvalid(t *testing.T) {
	cases := []struct {
		name   string
		block  any
		format int
		want   string
	}{
		{"v3", map[string]any{"capacity_bytes": float64(1)}, 3, "requires format_version 4"},
		{"not object", []any{map[string]any{"capacity_bytes": float64(1)}}, FormatVersionV4, "must be an object"},
		{"missing", map[string]any{}, FormatVersionV4, "capacity_bytes is required"},
		{"zero", map[string]any{"capacity_bytes": float64(0)}, FormatVersionV4, "positive integer"},
		{"negative", map[string]any{"capacity_bytes": float64(-1)}, FormatVersionV4, "positive integer"},
		{"float", map[string]any{"capacity_bytes": 1.5}, FormatVersionV4, "positive integer"},
		{"string", map[string]any{"capacity_bytes": "1024"}, FormatVersionV4, "positive integer"},
		{"bool", map[string]any{"capacity_bytes": true}, FormatVersionV4, "positive integer"},
		{"unknown field", map[string]any{"capacity_bytes": float64(1), "entries": map[string]any{}}, FormatVersionV4, "is not supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := runtimeCacheManifest(tc.block, tc.format)
			if !hasErr(validateRuntimeCacheBlock(m, ""), tc.want) {
				t.Fatalf("errors=%v want %q", validateRuntimeCacheBlock(m, ""), tc.want)
			}
		})
	}
}
