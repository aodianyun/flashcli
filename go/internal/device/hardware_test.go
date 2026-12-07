package device

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReadTrimmed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmi")
	if err := os.WriteFile(path, []byte("  ASUSTeK COMPUTER INC.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readTrimmed(path); got != "ASUSTeK COMPUTER INC." {
		t.Fatalf("readTrimmed = %q", got)
	}
	if got := readTrimmed(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Fatalf("missing file = %q", got)
	}
}

// Windows-managed WSL injects the Windows DMI values; they must win over the
// virtual-machine DMI visible inside WSL.
func TestHardwareInfoEnvOverride(t *testing.T) {
	t.Setenv("FLASHCLI_HARDWARE_VENDOR", "ASUSTeK COMPUTER INC.")
	t.Setenv("FLASHCLI_HARDWARE_MODEL", "ESC4000A-E10")
	t.Setenv("FLASHCLI_HARDWARE_SERIAL", "SRV-ASUS-9001")
	got := HardwareInfo(context.Background())
	if got.Vendor != "ASUSTeK COMPUTER INC." || got.Model != "ESC4000A-E10" || got.Serial != "SRV-ASUS-9001" {
		t.Fatalf("HardwareInfo = %+v", got)
	}
}
