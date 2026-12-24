package manifest

import (
	"fmt"
	"sort"
	"strings"
)

// runtimeEntryPath unwraps a legacy string runtime entry or a structured
// {path, default} entry. Validation reports malformed entries separately.
func runtimeEntryPath(value any) (string, bool) {
	switch entry := value.(type) {
	case string:
		return entry, true
	case map[string]any:
		path, ok := entry["path"].(string)
		return path, ok
	default:
		return "", false
	}
}

// parseRuntimeEntry validates one v3 runtime map value.
func parseRuntimeEntry(key string, value any) (path string, defaultSet, isDefault bool, err error) {
	switch entry := value.(type) {
	case string:
		return entry, false, false, nil
	case map[string]any:
		for field := range entry {
			if field != "path" && field != "default" {
				return "", false, false, fmt.Errorf("runtime.%s has unsupported field %q", key, field)
			}
		}
		rawPath, ok := entry["path"]
		if !ok {
			return "", false, false, fmt.Errorf("runtime.%s.path is required for an object entry", key)
		}
		path, ok = rawPath.(string)
		if !ok {
			return "", false, false, fmt.Errorf("runtime.%s.path must be a string", key)
		}
		rawDefault, ok := entry["default"]
		if !ok {
			return path, false, false, nil
		}
		flag, ok := rawDefault.(bool)
		if !ok {
			return "", false, false, fmt.Errorf("runtime.%s.default must be a boolean", key)
		}
		return path, true, flag, nil
	default:
		return "", false, false, fmt.Errorf("runtime.%s must be a path string or an object with path and optional default", key)
	}
}

func validateEnvironmentDefaults(envs map[string]map[string]any) (string, error) {
	keys := make([]string, 0, len(envs))
	for key := range envs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var defaults []string
	for _, key := range keys {
		raw, ok := envs[key]["default"]
		if !ok {
			continue
		}
		flag, ok := raw.(bool)
		if !ok {
			return "", fmt.Errorf("environments.%s.default must be a boolean", key)
		}
		if flag {
			defaults = append(defaults, key)
		}
	}
	if len(defaults) > 1 {
		return "", fmt.Errorf("multiple default runtimes (%s); only one environment may set default: true", strings.Join(defaults, ", "))
	}
	if len(defaults) == 1 {
		return defaults[0], nil
	}
	return "", nil
}

// DefaultRuntimeKey returns the single environment marked default:true. An
// empty key means no default was declared. More than one default is invalid.
func (m *Manifest) DefaultRuntimeKey() (string, error) {
	if m == nil {
		return "", nil
	}
	if m.FormatVersion >= FormatVersionV4 {
		return validateEnvironmentDefaults(m.Environments)
	}
	raw, _ := m.Raw["runtime"].(map[string]any)
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var defaults []string
	for _, key := range keys {
		_, _, isDefault, err := parseRuntimeEntry(key, raw[key])
		if err != nil {
			return "", err
		}
		if isDefault {
			defaults = append(defaults, key)
		}
	}
	if len(defaults) > 1 {
		return "", fmt.Errorf("multiple default runtimes (%s); only one runtime may set default: true", strings.Join(defaults, ", "))
	}
	if len(defaults) == 1 {
		return defaults[0], nil
	}
	return "", nil
}

func validateRuntimeDeclarations(m *Manifest) []string {
	if m.FormatVersion >= FormatVersionV4 {
		if _, err := m.DefaultRuntimeKey(); err != nil {
			return []string{err.Error()}
		}
		return nil
	}
	raw, _ := m.Raw["runtime"].(map[string]any)
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var errors []string
	for _, key := range keys {
		if _, _, _, err := parseRuntimeEntry(key, raw[key]); err != nil {
			errors = append(errors, err.Error())
		}
	}
	// parseRuntimeEntry already checked every bool/object; this still catches
	// duplicate true flags using the same single source of truth as selection.
	if len(errors) == 0 {
		if _, err := m.DefaultRuntimeKey(); err != nil {
			errors = append(errors, err.Error())
		}
	}
	return errors
}
