package manifest

import (
	"encoding/json"
	"fmt"
	"math"
)

// RuntimeCacheCapacityBytes returns the declared runtime-cache budget, if a
// valid runtime_cache block is present.
func (m *Manifest) RuntimeCacheCapacityBytes() (int64, bool) {
	if m == nil {
		return 0, false
	}
	block, ok := m.Raw["runtime_cache"].(map[string]any)
	if !ok {
		return 0, false
	}
	n, ok := positiveInt64(block["capacity_bytes"])
	return n, ok
}

// HasRuntimeCache reports whether the manifest declares runtime_cache.
func (m *Manifest) HasRuntimeCache() bool {
	if m == nil {
		return false
	}
	_, ok := m.Raw["runtime_cache"].(map[string]any)
	return ok
}

func positiveInt64(v any) (int64, bool) {
	switch t := v.(type) {
	case json.Number:
		n, err := t.Int64()
		return n, err == nil && n > 0
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t <= 0 || t != math.Trunc(t) || t > math.MaxInt64 {
			return 0, false
		}
		return int64(t), true
	case int:
		return int64(t), t > 0
	case int64:
		return t, t > 0
	default:
		return 0, false
	}
}

func validateRuntimeCache(m *Manifest) []string {
	if m.FormatVersion >= FormatVersionV4 {
		var errors []string
		for _, key := range m.EnvironmentKeys() {
			envManifest, err := m.ApplyEnv(key)
			if err != nil {
				errors = append(errors, err.Error())
				continue
			}
			errors = append(errors, validateRuntimeCacheBlock(envManifest, "environments."+key+": ")...)
		}
		return errors
	}
	return validateRuntimeCacheBlock(m, "")
}

func validateRuntimeCacheBlock(m *Manifest, prefix string) []string {
	raw, present := m.Raw["runtime_cache"]
	if !present {
		return nil
	}
	if m.FormatVersion < FormatVersionV4 {
		return []string{prefix + "runtime_cache requires format_version 4"}
	}
	block, ok := raw.(map[string]any)
	if !ok {
		return []string{prefix + "runtime_cache must be an object"}
	}
	var errors []string
	for key := range block {
		if key != "capacity_bytes" {
			errors = append(errors, prefix+fmt.Sprintf("runtime_cache.%s is not supported; only runtime_cache.capacity_bytes is allowed", key))
		}
	}
	value, ok := block["capacity_bytes"]
	if !ok {
		errors = append(errors, prefix+"runtime_cache.capacity_bytes is required")
		return errors
	}
	if _, ok := positiveInt64(value); !ok {
		errors = append(errors, prefix+"runtime_cache.capacity_bytes must be a positive integer")
	}
	return errors
}
