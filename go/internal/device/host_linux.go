//go:build linux

package device

import (
	"context"
	"os"
)

func resolveHostUUID(context.Context) HostUUID {
	for _, candidate := range []struct {
		path   string
		source string
	}{
		{"/sys/class/dmi/id/product_uuid", "smbios"},
		{"/etc/machine-id", "machine-id"},
	} {
		blob, err := os.ReadFile(candidate.path)
		if err != nil {
			continue
		}
		if got := cleanHostUUID(string(blob), candidate.source); got.Value != "" {
			return got
		}
	}
	return HostUUID{}
}
