//go:build windows

package pythonprovision

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// platformLauncherPython resolves the Windows `py -3` launcher to its real
// executable so callers can invoke the interpreter path directly.
func platformLauncherPython() string {
	py, err := exec.LookPath("py")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-3", "-c", "import sys; print(sys.executable)").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
