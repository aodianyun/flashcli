//go:build !linux && !windows

package setup

import "context"

// resolveDistro is a no-op on platforms without WSL. The package still builds
// (for example `go test ./...` on macOS) even though setup only supports Linux
// and Windows.
func resolveDistro(_ context.Context, _ Env, opts Options) Options { return opts }
