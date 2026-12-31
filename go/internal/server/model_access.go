package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/modelview"
	"github.com/aodianyun/flashcli/go/internal/version"
)

const (
	accessSourceVendor     = "vendor"
	accessSourceThirdParty = "third_party"

	accessScopeVendorOnly = "vendor_only"
	accessScopeThirdParty = "third_party"

	availabilityCompatible      = "compatible"
	availabilityIncompatible    = "incompatible"
	availabilityResourceUnavail = "resource_unavailable"
	availabilityUnknown         = "unknown"
	measurementMeasured         = "measured"
	measurementDeclared         = "declared"
	measurementEstimated        = "estimated"
	measurementUnknown          = "unknown"
)

// ModelAccess describes who may invoke a model and with which protocol
// methods. Bundles declare an optional `access` block in flashcli-bundle.json;
// the defaults keep existing bundles callable by third-party applications.
type ModelAccess struct {
	SourceType        string   `json:"source_type"`
	Scope             string   `json:"scope"`
	AllowedMethods    []string `json:"allowed_methods"`
	RestrictionReason string   `json:"restriction_reason,omitempty"`
}

// ModelAdaptation reports runtime and resource adaptation facts. Every value
// has an entry in Sources so callers can distinguish measured/declared values
// from estimates and unknown data.
type ModelAdaptation struct {
	Runtime              string            `json:"runtime"`
	RuntimeKeys          []string          `json:"runtime_keys,omitempty"`
	MinVersion           string            `json:"min_version"`
	DownloadBytes        int64             `json:"download_bytes"`
	TempSpaceBytes       int64             `json:"temp_space_bytes"`
	StartupPeakVRAMBytes int64             `json:"startup_peak_vram_bytes"`
	StartupPeakRAMBytes  int64             `json:"startup_peak_ram_bytes"`
	Sources              map[string]string `json:"sources"`
}

// ModelAvailability distinguishes incompatible bundles, temporary resource
// shortages, and models whose metadata is not known locally.
type ModelAvailability struct {
	State   string   `json:"state"`
	Reason  string   `json:"reason,omitempty"`
	Message string   `json:"message,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

func normalizeAccess(access ModelAccess, info BundleInfo, fallbackCaps []string) ModelAccess {
	block := map[string]any(nil)
	if info.Manifest != nil {
		block, _ = info.Manifest.Raw["access"].(map[string]any)
	}
	if access.SourceType == "" && block != nil {
		access.SourceType = stringField(block, "source_type", "source")
	}
	if access.Scope == "" && block != nil {
		access.Scope = stringField(block, "scope", "availability")
	}
	if len(access.AllowedMethods) == 0 && block != nil {
		access.AllowedMethods = stringListField(block, "allowed_methods", "methods")
	}
	if access.RestrictionReason == "" && block != nil {
		access.RestrictionReason = stringField(block, "restriction_reason", "reason")
	}
	access.SourceType = strings.ToLower(strings.TrimSpace(access.SourceType))
	switch access.SourceType {
	case accessSourceVendor, accessSourceThirdParty:
	default:
		access.SourceType = accessSourceThirdParty
	}
	scope := strings.ToLower(strings.TrimSpace(access.Scope))
	scope = strings.ReplaceAll(scope, "-", "_")
	switch scope {
	case accessScopeVendorOnly, "vendor", "vendor_only_use":
		access.Scope = accessScopeVendorOnly
	case accessScopeThirdParty, "public", "third_party_usable", "third_party_available":
		access.Scope = accessScopeThirdParty
	case "":
		access.Scope = accessScopeThirdParty
	default:
		access.Scope = accessScopeThirdParty
	}
	if len(access.AllowedMethods) == 0 {
		caps := append([]string(nil), fallbackCaps...)
		if len(caps) == 0 && info.Manifest != nil {
			caps = info.Manifest.ServeCapabilities()
		}
		if len(caps) == 0 {
			caps = append([]string(nil), info.Capabilities...)
		}
		access.AllowedMethods = normalizeMethodList(caps)
	} else {
		access.AllowedMethods = normalizeMethodList(access.AllowedMethods)
	}
	if access.Scope == accessScopeVendorOnly && strings.TrimSpace(access.RestrictionReason) == "" {
		access.RestrictionReason = "vendor_only"
	}
	return access
}

func normalizeMethodList(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func accessAllowsMethod(access ModelAccess, capability string) bool {
	if capability == "" || len(access.AllowedMethods) == 0 {
		return true
	}
	for _, method := range access.AllowedMethods {
		if method == capability {
			return true
		}
	}
	return false
}

func stringField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if raw, ok := m[key]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func stringListField(m map[string]any, keys ...string) []string {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok {
			continue
		}
		switch v := raw.(type) {
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			if len(out) > 0 {
				return out
			}
		case []string:
			if len(v) > 0 {
				return append([]string(nil), v...)
			}
		case string:
			if strings.TrimSpace(v) != "" {
				return []string{strings.TrimSpace(v)}
			}
		}
	}
	return nil
}

func int64Field(m map[string]any, keys ...string) (int64, bool) {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok {
			continue
		}
		switch n := raw.(type) {
		case float64:
			return int64(n), true
		case int:
			return int64(n), true
		case int64:
			return n, true
		case json.Number:
			if v, err := n.Int64(); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func adaptationFor(info BundleInfo, infoOK bool, m modelview.Model, haveModel bool) ModelAdaptation {
	adapt := ModelAdaptation{
		Sources: map[string]string{
			"runtime":                 measurementUnknown,
			"min_version":             measurementUnknown,
			"download_bytes":          measurementUnknown,
			"temp_space_bytes":        measurementUnknown,
			"startup_peak_vram_bytes": measurementUnknown,
			"startup_peak_ram_bytes":  measurementUnknown,
		},
	}
	var raw map[string]any
	var adaptBlock map[string]any
	if infoOK && info.Manifest != nil {
		raw = info.Manifest.Raw
		adaptBlock, _ = raw["adaptation"].(map[string]any)
	}
	if haveModel && strings.TrimSpace(m.RuntimeID) != "" {
		adapt.Runtime = m.RuntimeID
		adapt.Sources["runtime"] = measurementMeasured
	}
	if infoOK && info.Manifest != nil {
		keys := make([]string, 0, len(info.Manifest.RuntimeMap()))
		for key := range info.Manifest.RuntimeMap() {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		adapt.RuntimeKeys = keys
		if adapt.Runtime == "" {
			if len(keys) > 0 {
				adapt.Runtime = strings.Join(keys, ",")
				adapt.Sources["runtime"] = measurementDeclared
			} else if adaptBlock != nil {
				if rt := stringField(adaptBlock, "runtime"); rt != "" {
					adapt.Runtime = rt
					adapt.Sources["runtime"] = measurementDeclared
				}
			}
		}
	}
	declaredMinVersion := ""
	if raw != nil {
		declaredMinVersion = stringField(raw, "min_flashcli_version", "min_host_version", "min_server_version")
	}
	if declaredMinVersion == "" && adaptBlock != nil {
		declaredMinVersion = stringField(adaptBlock, "min_version")
	}
	if declaredMinVersion != "" {
		adapt.MinVersion = declaredMinVersion
		adapt.Sources["min_version"] = measurementDeclared
	} else if infoOK {
		// No bundle minimum is declared: the current host version is the
		// implied floor for a bundle that is already on disk.
		adapt.MinVersion = version.Version
		adapt.Sources["min_version"] = measurementMeasured
	}

	// Download size: cached byte sizes are measured; a manifest declaration is
	// declared; otherwise unknown (never invent a number).
	if haveModel {
		measured := m.BundleBytes + m.WeightsBytes + m.RuntimeBytes
		if measured > 0 {
			adapt.DownloadBytes = measured
			adapt.Sources["download_bytes"] = measurementMeasured
		}
	}
	if adapt.DownloadBytes == 0 && raw != nil {
		if n, ok := int64Field(raw, "download_bytes", "size_bytes"); ok && n > 0 {
			adapt.DownloadBytes = n
			adapt.Sources["download_bytes"] = measurementDeclared
		} else if adaptBlock != nil {
			if n, ok := int64Field(adaptBlock, "download_bytes"); ok && n > 0 {
				adapt.DownloadBytes = n
				adapt.Sources["download_bytes"] = measurementDeclared
			}
		}
	}
	if adaptBlock != nil {
		if n, ok := int64Field(adaptBlock, "temp_space_bytes"); ok && n > 0 {
			adapt.TempSpaceBytes = n
			adapt.Sources["temp_space_bytes"] = measurementDeclared
		}
	}
	if adapt.TempSpaceBytes == 0 && raw != nil {
		if n, ok := int64Field(raw, "temp_space_bytes"); ok && n > 0 {
			adapt.TempSpaceBytes = n
			adapt.Sources["temp_space_bytes"] = measurementDeclared
		}
	}
	if adapt.TempSpaceBytes == 0 && adapt.DownloadBytes > 0 {
		// Staging needs roughly one download-sized workspace for partial files
		// and extraction before weights move into the shared store.
		adapt.TempSpaceBytes = adapt.DownloadBytes
		adapt.Sources["temp_space_bytes"] = measurementEstimated
	}
	if adaptBlock != nil {
		if n, ok := int64Field(adaptBlock, "startup_peak_vram_bytes"); ok && n > 0 {
			adapt.StartupPeakVRAMBytes = n
			adapt.Sources["startup_peak_vram_bytes"] = measurementDeclared
		}
		if n, ok := int64Field(adaptBlock, "startup_peak_ram_bytes"); ok && n > 0 {
			adapt.StartupPeakRAMBytes = n
			adapt.Sources["startup_peak_ram_bytes"] = measurementDeclared
		}
	}
	if infoOK {
		res := info.Manifest.Resources()
		minVRAM, minRAM := res.MinVRAMMiB, res.MinRAMMiB
		if info.Manifest == nil {
			minVRAM, minRAM = info.MinVRAMMiB, info.MinRAMMiB
		}
		if adapt.StartupPeakVRAMBytes == 0 {
			if minVRAM > 0 {
				adapt.StartupPeakVRAMBytes = minVRAM * 1024 * 1024
				adapt.Sources["startup_peak_vram_bytes"] = measurementMeasured
			} else if info.Manifest != nil && len(info.Manifest.RuntimeMap()) > 0 {
				adapt.StartupPeakVRAMBytes = legacyVRAMFloorMiB * 1024 * 1024
				adapt.Sources["startup_peak_vram_bytes"] = measurementEstimated
			}
		}
		if adapt.StartupPeakRAMBytes == 0 && minRAM > 0 {
			adapt.StartupPeakRAMBytes = minRAM * 1024 * 1024
			adapt.Sources["startup_peak_ram_bytes"] = measurementMeasured
		}
	}
	return adapt
}

func (s *Server) placementInventory(ctx context.Context) DeviceInventory {
	if s.Scheduler != nil && s.Scheduler.opts.Inventory != nil {
		return s.Scheduler.opts.Inventory(ctx)
	}
	return s.inventory(ctx)
}

func availabilityFor(ref string, info BundleInfo, infoOK bool, inv DeviceInventory, headroomMiB int64, cpuDisabled bool) ModelAvailability {
	if !infoOK {
		return ModelAvailability{State: availabilityUnknown, Reason: "metadata_unavailable",
			Message: "bundle metadata is not available locally"}
	}
	if info.RunOnly || !info.EngineServe {
		return ModelAvailability{State: availabilityIncompatible, Reason: "not_servable",
			Message: "bundle has no python engine serve entry"}
	}
	if info.Manifest == nil {
		return ModelAvailability{State: availabilityUnknown, Reason: "manifest_unavailable",
			Message: "bundle manifest is unavailable"}
	}
	req := placementFor(ref, info.Manifest, inv, inv.CUDATag, headroomMiB)
	applyCPUPolicy(&req, cpuDisabled)
	switch {
	case len(req.GPUs) > 0:
		return ModelAvailability{State: availabilityCompatible, Devices: append([]string(nil), req.GPUs...)}
	case req.CPUAdmitted:
		return ModelAvailability{State: availabilityCompatible, Devices: []string{"cpu"}}
	case req.Reason == reasonNoCompatibleRuntime:
		return ModelAvailability{State: availabilityIncompatible, Reason: req.Reason,
			Message: "no runtime cell matches this host"}
	case req.Reason == reasonResourceExhausted:
		return ModelAvailability{State: availabilityResourceUnavail, Reason: req.Reason,
			Message: "insufficient free device or host memory"}
	default:
		return ModelAvailability{State: availabilityUnknown, Reason: req.Reason}
	}
}

func (s *Server) modelMetadata(ctx context.Context, ref string, m modelview.Model, haveModel bool, fallbackCaps []string, inv DeviceInventory) (ModelAccess, ModelAdaptation, ModelAvailability) {
	if strings.TrimSpace(ref) == "" {
		access := normalizeAccess(ModelAccess{}, BundleInfo{}, fallbackCaps)
		return access, adaptationFor(BundleInfo{}, false, m, haveModel), ModelAvailability{
			State: availabilityUnknown, Reason: "not_cached", Message: "model is not cached locally",
		}
	}
	info, err := s.inspectRef(ref)
	infoOK := err == nil
	access := normalizeAccess(ModelAccess{}, info, fallbackCaps)
	adapt := adaptationFor(info, infoOK, m, haveModel)
	avail := availabilityFor(ref, info, infoOK, inv, s.vramHeadroomMiB(), s.CPUFallback == "disabled")
	return access, adapt, avail
}

// modelMetaModelID returns a display model id for a ref when the row has none.
func modelMetaModelID(m modelview.Model, ref string) string {
	if id := modelview.PublicModelID(m); id != "" {
		return id
	}
	return ref
}
