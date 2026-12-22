//go:build windows

package setup

import (
	"context"
	"strings"
	"syscall"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// Real Windows host facts: the device id must be derived from the current
// machine's host UUID/CPU facts and accept the explicit override.
func TestWindowsDeviceIDMatchesHostFacts(t *testing.T) {
	ctx := context.Background()
	host := device.ResolveHostUUID(ctx)
	if host.Value == "" {
		if id := windowsDeviceID(ctx, "amd64"); id != "" {
			t.Fatalf("device id = %q without a host uuid", id)
		}
		return
	}
	id := windowsDeviceID(ctx, "amd64")
	if !device.ValidID(id) {
		t.Fatalf("device id = %q (host source %s)", id, host.Source)
	}
	if again := windowsDeviceID(ctx, "amd64"); again != id {
		t.Fatalf("device id is not idempotent: %q != %q", again, id)
	}
	t.Setenv("FLASHCLI_DEVICE_ID", "flc_custom_override")
	if got := windowsDeviceID(ctx, "amd64"); got != "flc_custom_override" {
		t.Fatalf("override device id = %q", got)
	}
}

// Real Win32 token boundary: the scheduled-task account comes from the process
// token SID and must not trust USERNAME/USERDOMAIN environment values.
func TestStartupTaskAccountComesFromProcessToken(t *testing.T) {
	t.Setenv("USERNAME", "untrusted-environment-user")
	t.Setenv("USERDOMAIN", "untrusted-environment-domain")
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	sid, err := tokenSID(process)
	if err != nil {
		t.Fatal(err)
	}
	want, err := qualifiedAccountForSID(sid)
	if err != nil {
		t.Fatal(err)
	}
	got, err := currentUserQualified()
	if err != nil {
		t.Fatalf("resolve current token account: %v", err)
	}
	if got != want || strings.Contains(strings.ToLower(got), "untrusted-environment") {
		t.Fatalf("qualified account=%q, want token account %q", got, want)
	}
}
