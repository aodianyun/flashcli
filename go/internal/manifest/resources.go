package manifest

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// Resources is the model-agnostic resource contract declared by a bundle.
// Bundles never select devices or placement; flashserver decides those.
type Resources struct {
	Present    bool
	MinVRAMMiB int64
	MinRAMMiB  int64
	GPUCount   int
}

// resourceFields is the complete allowed set. Anything else (device ids,
// CUDA_VISIBLE_DEVICES, placement policy, ...) is rejected by validation.
var resourceFields = map[string]bool{
	"min_vram_mib": true,
	"min_ram_mib":  true,
	"gpu_count":    true,
}

// Resources reads the merged `resources` block (v4 defaults are already
// flattened into Raw). Missing values use the spec defaults: gpu_count=1.
func (m *Manifest) Resources() Resources {
	r := Resources{GPUCount: 1}
	if m == nil {
		return r
	}
	block, ok := m.Raw["resources"].(map[string]any)
	if !ok || block == nil {
		return r
	}
	r.Present = true
	if v, ok := intValue(block["min_vram_mib"]); ok && v > 0 {
		r.MinVRAMMiB = v
	}
	if v, ok := intValue(block["min_ram_mib"]); ok && v > 0 {
		r.MinRAMMiB = v
	}
	if v, ok := intValue(block["gpu_count"]); ok && v > 0 {
		r.GPUCount = int(v)
	}
	return r
}

func intValue(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		if n != float64(int64(n)) {
			return 0, false
		}
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

// validateResources rejects malformed fields and any attempt to encode device
// selection or placement. The presence of a `resources` block opts into the
// strict contract: a GPU runtime must then declare min_vram_mib. A manifest
// without the block is a legacy bundle and is only warned about (see
// ValidateWarnings), so already-published bundles keep running.
func validateResources(m *Manifest) []string {
	raw, exists := m.Raw["resources"]
	if !exists {
		return nil
	}
	block, ok := raw.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("Bundle %q resources must be an object", m.Name)}
	}
	var errors []string
	for key, value := range block {
		if !resourceFields[key] {
			errors = append(errors, fmt.Sprintf(
				"Bundle %q resources.%s is not allowed: bundles declare resource requirements only, never devices or placement",
				m.Name, key))
			continue
		}
		v, ok := intValue(value)
		if !ok {
			errors = append(errors, fmt.Sprintf("Bundle %q resources.%s must be an integer, got %v", m.Name, key, value))
			continue
		}
		if key == "gpu_count" && v < 1 {
			errors = append(errors, fmt.Sprintf("Bundle %q resources.gpu_count must be >= 1", m.Name))
		}
		if key != "gpu_count" && v < 0 {
			errors = append(errors, fmt.Sprintf("Bundle %q resources.%s must be >= 0", m.Name, key))
		}
	}
	if hasGPURuntime(m) && m.Resources().MinVRAMMiB == 0 {
		errors = append(errors, fmt.Sprintf(
			"Bundle %q declares resources but has a GPU runtime without resources.min_vram_mib",
			m.Name))
	}
	return errors
}

// ValidateWarnings reports advisories that do not fail validation. A legacy
// bundle with no `resources` block is admitted best-effort; adding the block
// opts into strict validation.
func ValidateWarnings(m *Manifest) []string {
	if m == nil {
		return nil
	}
	var warnings []string
	if !m.Resources().Present && hasGPURuntime(m) {
		warnings = append(warnings, fmt.Sprintf(
			"Bundle %q has a GPU runtime but no resources block; legacy bundles are admitted without a declared VRAM requirement. New bundles should add resources.min_vram_mib",
			m.Name))
	}
	for key, block := range m.Environments {
		match, _ := block["match"].(map[string]any)
		if match == nil || !matchHasValue(match["vendor"], "cpu") {
			continue
		}
		env, err := preflight.ParseEnvKey(key)
		if err != nil || strings.EqualFold(env.VendorName(), "cpu") {
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"Bundle %q environment %s uses the legacy match.vendor=cpu workaround for a non-CPU runtime cell; new bundles must use vendor=amd plus gfx/rocm",
			m.Name, key))
	}
	return warnings
}

func matchHasValue(raw any, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	switch v := raw.(type) {
	case string:
		return strings.EqualFold(strings.TrimSpace(v), want)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.EqualFold(strings.TrimSpace(s), want) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if strings.EqualFold(strings.TrimSpace(item), want) {
				return true
			}
		}
	}
	return false
}

func hasGPURuntime(m *Manifest) bool {
	for key := range m.RuntimeMap() {
		env, err := preflight.ParseEnvKey(key)
		if err != nil {
			continue
		}
		switch strings.ToLower(env.VendorName()) {
		case "", "cpu":
			if env.SM != "" || env.CudaTag != "" {
				return true
			}
		default:
			return true
		}
	}
	return false
}
