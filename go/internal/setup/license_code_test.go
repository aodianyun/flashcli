package setup

import "testing"

func TestResolveLicenseCodePrefersExplicitAndPreservesExisting(t *testing.T) {
	if got := resolveLicenseCode("  FH-NEW  ", "FH-OLD"); got != "FH-NEW" {
		t.Fatalf("explicit license code = %q", got)
	}
	if got := resolveLicenseCode("   ", " FH-OLD "); got != "FH-OLD" {
		t.Fatalf("preserved license code = %q", got)
	}
	if got := resolveLicenseCode("", ""); got != "" {
		t.Fatalf("empty license code = %q", got)
	}
}

func TestConfigLicenseCode(t *testing.T) {
	if got := configLicenseCode([]byte(`{"addr":"127.0.0.1:8790","license_code":" FH-CONFIG-0001 "}`)); got != "FH-CONFIG-0001" {
		t.Fatalf("configLicenseCode = %q", got)
	}
	if got := configLicenseCode([]byte(`not json`)); got != "" {
		t.Fatalf("invalid config license code = %q", got)
	}
	if got := configLicenseCode([]byte(`{"addr":"127.0.0.1:8790"}`)); got != "" {
		t.Fatalf("absent config license code = %q", got)
	}
}

func TestSetLicenseCodeOnlyWhenPresent(t *testing.T) {
	config := map[string]any{"addr": "127.0.0.1:8790"}
	setLicenseCode(config, "  FH-CONFIG-0001 ")
	if config["license_code"] != "FH-CONFIG-0001" {
		t.Fatalf("config = %v", config)
	}
	empty := map[string]any{"addr": "127.0.0.1:8790"}
	setLicenseCode(empty, "  ")
	if _, ok := empty["license_code"]; ok {
		t.Fatalf("blank license_code written: %v", empty)
	}
}
