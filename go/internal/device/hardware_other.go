//go:build !linux && !windows && !darwin

package device

import "context"

func hostHardware(context.Context) Hardware {
	return Hardware{}
}
