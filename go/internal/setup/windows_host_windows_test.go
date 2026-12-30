//go:build windows

package setup

import (
	"context"
	"strings"
	"syscall"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// Real Windows host facts initialize the persistent Windows-side identity once;
// later calls reuse the stored id and an explicit override still wins without
// rewriting the store.
func TestWindowsDeviceIDPersistsHostIdentity(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("FLASHCLI_DEVICE_ID", "")
	ctx := context.Background()
	id, err := ensureWindowsDeviceIdentity(ctx, "amd64", "", "")
	if err != nil {
		t.Fatalf("ensureWindowsDeviceIdentity: %v", err)
	}
	if !device.ValidID(id.DeviceID) || id.Source != device.SourcePersisted {
		t.Fatalf("device identity = %+v", id)
	}
	storePath := windowsDeviceStorePath()
	rec, ok, err := device.ReadStore(storePath)
	if err != nil || !ok || rec.DeviceID != id.DeviceID {
		t.Fatalf("stored identity = %+v, ok=%v err=%v", rec, ok, err)
	}
	if again := windowsDeviceID(ctx, "amd64"); again != id.DeviceID {
		t.Fatalf("device id is not stable: %q != %q", again, id.DeviceID)
	}
	t.Setenv("FLASHCLI_DEVICE_ID", "flc_custom_override")
	if got := windowsDeviceID(ctx, "amd64"); got != "flc_custom_override" {
		t.Fatalf("override device id = %q", got)
	}
	stored, _, err := device.ReadStore(storePath)
	if err != nil || stored.DeviceID != id.DeviceID {
		t.Fatalf("override rewrote persisted identity: %+v, %v", stored, err)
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
