//go:build windows

package device

import (
	"os"
	"strings"
)

// hostCPUModel is a stable CPU fact for CPU-only device ids.
func hostCPUModel() string {
	return strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER"))
}
