package main

import (
	"testing"

	"github.com/aodianyun/flashcli/go/internal/server"
)

func TestMergeConfigLicenseCode(t *testing.T) {
	base := server.Config{Addr: "127.0.0.1:8790", LicenseCode: "FH-CONFIG-0001"}
	if got := mergeConfig(base, server.Config{}); got.LicenseCode != "FH-CONFIG-0001" {
		t.Fatalf("empty override replaced config license_code: %q", got.LicenseCode)
	}
	if got := mergeConfig(base, server.Config{LicenseCode: "FH-FLAG-0001"}); got.LicenseCode != "FH-FLAG-0001" {
		t.Fatalf("--license-code override = %q", got.LicenseCode)
	}
}
