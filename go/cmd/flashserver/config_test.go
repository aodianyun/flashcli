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

func TestMergeConfigManagementAuth(t *testing.T) {
	if mergeConfig(server.Config{}, server.Config{}).ManagementAuth {
		t.Fatal("management auth must stay off by default")
	}
	if !mergeConfig(server.Config{ManagementAuth: true}, server.Config{}).ManagementAuth {
		t.Fatal("absent flag must keep management_auth from the config")
	}
	if !mergeConfig(server.Config{}, server.Config{ManagementAuth: true}).ManagementAuth {
		t.Fatal("--management-auth must enable login sessions")
	}
}
