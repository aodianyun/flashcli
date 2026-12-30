// Package device manages the persistent FlashHub installation identity and the
// frozen legacy v1 derivation used only for first-time initialization.
//
// device_uuid is internal host identity material and is never sent to FlashHub.
// device_id is the opaque persistent identifier sent in /devices/{id} and
// /models?device_id=; once stored it is never recomputed automatically from
// host facts. An explicit refresh recomputes the derived value and changes the
// store only when that value differs.
package device

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"
)

const (
	IDPrefix = "flc_"
	version  = "flashcli-device-v1"
)

var pySuffix = regexp.MustCompile(`-py[0-9]+$`)

// HostUUID is one stable host identity fact.
type HostUUID struct {
	Value  string
	Source string
}

// Facts are the inputs used to derive device_id.
type Facts struct {
	Host     HostUUID
	GPUModel string
	GPUUUIDs []string
	CPUModel string
	// Integrated marks a unified-memory/integrated GPU (for example an AMD
	// APU) that exposes no stable per-GPU UUID. It allows deriving a device id
	// from host + gpu_model + cpu_model instead of failing.
	Integrated bool
}

// Result describes the derived id and where it came from.
type Result struct {
	DeviceID string
	Source   string // env | persisted | derived
	// Origin records how a persisted identity was initialized (legacy-v1,
	// random-fallback, migrated-old-daemon, migrated-unit-env, manual-refresh).
	Origin   string
	Kind     string // gpu | gpu-integrated | cpu | override | persisted
	Host     HostUUID
	GPUModel string
	GPUUUIDs []string
	CPUModel string
}

// NormalizeGPUModel removes the Python ABI suffix and normalizes case/space.
func NormalizeGPUModel(raw string) string {
	model := strings.ToLower(strings.TrimSpace(raw))
	return pySuffix.ReplaceAllString(model, "")
}

// NormalizeCPUModel keeps the comparison stable without inventing facts.
func NormalizeCPUModel(raw string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(raw))), " ")
}

// NormalizeUUID canonicalizes UUID-like input for hashing.
func NormalizeUUID(raw string) string {
	value := strings.TrimSpace(strings.Trim(raw, "{}"))
	value = strings.ReplaceAll(value, "\r", "")
	value = strings.ReplaceAll(value, "\n", "")
	return strings.ToLower(value)
}

func normalizeUUIDs(raw []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		value := NormalizeUUID(item)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// ValidID reports whether value is a legal FlashHub device_id.
func ValidID(value string) bool {
	if len(value) < 8 || len(value) > 64 {
		return false
	}
	for _, ch := range value {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

// Resolve returns an explicit FLASHCLI_DEVICE_ID override or the legacy v1
// derived result. Normal identity resolution goes through EnsureIdentity.
func Resolve(envID string, facts Facts) (Result, error) {
	if value := strings.TrimSpace(envID); value != "" {
		if !ValidID(value) {
			return Result{}, errors.New("FLASHCLI_DEVICE_ID is not a valid FlashHub device id")
		}
		return Result{
			DeviceID: value, Source: "env", Origin: "env", Kind: "override", Host: facts.Host,
			GPUModel: NormalizeGPUModel(facts.GPUModel), GPUUUIDs: normalizeUUIDs(facts.GPUUUIDs),
			CPUModel: NormalizeCPUModel(facts.CPUModel),
		}, nil
	}
	return Derive(facts)
}

// Derive evaluates the frozen legacy v1 algorithm on normalized GPU/CPU facts.
// It is used only when no persistent identity exists yet (or to describe the
// current environment), never to replace an existing stored id.
func Derive(facts Facts) (Result, error) {
	host := HostUUID{
		Value:  NormalizeUUID(facts.Host.Value),
		Source: strings.TrimSpace(strings.ToLower(facts.Host.Source)),
	}
	gpuModel := NormalizeGPUModel(facts.GPUModel)
	gpuUUIDs := normalizeUUIDs(facts.GPUUUIDs)
	cpuModel := NormalizeCPUModel(facts.CPUModel)

	var material, kind string
	switch {
	case gpuModel != "" || len(gpuUUIDs) > 0:
		if gpuModel == "" {
			return Result{}, errors.New("gpu_model is required when GPU UUIDs are present")
		}
		switch {
		case len(gpuUUIDs) > 0:
			kind = "gpu"
			material = strings.Join([]string{
				version,
				"kind=gpu",
				"device_uuid_source=" + host.Source,
				"device_uuid=" + host.Value,
				"gpu_model=" + gpuModel,
				"gpu_uuids=" + strings.Join(gpuUUIDs, ","),
			}, "\n")
		case facts.Integrated:
			kind = "gpu-integrated"
			material = strings.Join([]string{
				version,
				"kind=gpu-integrated",
				"device_uuid_source=" + host.Source,
				"device_uuid=" + host.Value,
				"gpu_model=" + gpuModel,
				"cpu_model=" + cpuModel,
			}, "\n")
		default:
			return Result{}, errors.New("gpu_uuid is required for a GPU device")
		}
	case host.Value != "" && cpuModel != "":
		kind = "cpu"
		material = strings.Join([]string{
			version,
			"kind=cpu",
			"device_uuid_source=" + host.Source,
			"device_uuid=" + host.Value,
			"cpu_model=" + cpuModel,
		}, "\n")
	case host.Value != "":
		return Result{}, errors.New("cpu_model is required for a CPU-only device")
	default:
		return Result{}, errors.New("no stable device identity is available")
	}

	sum := sha256.Sum256([]byte(material))
	return Result{
		DeviceID: IDPrefix + hex.EncodeToString(sum[:16]),
		Source:   "derived",
		Origin:   OriginLegacyV1,
		Kind:     kind,
		Host:     host,
		GPUModel: gpuModel,
		GPUUUIDs: gpuUUIDs,
		CPUModel: cpuModel,
	}, nil
}
