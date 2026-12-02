package device

import (
	"context"
	"strings"
)

// ResolveHostUUID returns the best stable host identity available on this OS.
// It does not write any state.
func ResolveHostUUID(ctx context.Context) HostUUID {
	return resolveHostUUID(ctx)
}

func cleanHostUUID(raw, source string) HostUUID {
	value := NormalizeUUID(raw)
	if value == "" || isPlaceholderUUID(value) {
		return HostUUID{}
	}
	return HostUUID{Value: value, Source: source}
}

func isPlaceholderUUID(value string) bool {
	compact := strings.ReplaceAll(value, "-", "")
	if compact == "" {
		return true
	}
	if strings.Trim(compact, "0") == "" || strings.Trim(strings.ToLower(compact), "f") == "" {
		return true
	}
	// Common virtual-machine/SMBIOS placeholders.
	switch value {
	case "03000200-0400-0500-0006-000700080009",
		"00020003-0004-0005-0006-000700080009":
		return true
	}
	return false
}
