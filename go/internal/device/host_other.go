//go:build !linux && !windows && !darwin

package device

import "context"

func resolveHostUUID(context.Context) HostUUID {
	return HostUUID{}
}
