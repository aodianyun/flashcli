package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestQueryRunningDeviceIDReadsLoopbackSession(t *testing.T) {
	const wantID = "flc_0123456789abcdef0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device-info" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Flashcli-Token") != "secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"device_id":%q}`, wantID)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	blob, _ := json.Marshal(map[string]string{"addr": u.Host, "token": "secret-token"})
	if err := os.WriteFile(configPath, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := queryRunningDeviceID(context.Background(), configPath, "", ""); got != wantID {
		t.Fatalf("queryRunningDeviceID = %q, want %q", got, wantID)
	}
	// A wrong/missing token must not be treated as an old identity.
	if got := queryRunningDeviceID(context.Background(), configPath, "", "wrong"); got != wantID {
		// The config token takes precedence over the fallback token; this call
		// still authenticates with the config token.
		t.Fatalf("config token did not win: %q", got)
	}
	blob, _ = json.Marshal(map[string]string{"addr": u.Host, "token": "wrong-token"})
	if err := os.WriteFile(configPath, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := queryRunningDeviceID(context.Background(), configPath, "", ""); got != "" {
		t.Fatalf("wrong token returned id %q", got)
	}
}

func TestQueryRunningDeviceIDFallsBackToConfiguredAddress(t *testing.T) {
	const wantID = "flc_1234567890abcdef1234567890abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Flashcli-Token") != "fallback-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"device_id":%q}`, wantID)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// An existing config without addr/token falls back to CLI/default values.
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := queryRunningDeviceID(context.Background(), configPath, u.Host, "fallback-token")
	if got != wantID {
		t.Fatalf("queryRunningDeviceID = %q, want %q", got, wantID)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()
	if got := queryRunningDeviceID(context.Background(), configPath, closedAddr, ""); got != "" {
		t.Fatalf("unreachable daemon returned id %q", got)
	}
}

func TestQueryRunningDeviceIDIgnoresMissingConfig(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `{"device_id":"flc_1234567890abcdef1234567890abcdef"}`)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh install has no existing config and must not adopt an unrelated
	// loopback daemon identity.
	if got := queryRunningDeviceID(context.Background(), filepath.Join(t.TempDir(), "missing.json"), u.Host, "fallback-token"); got != "" {
		t.Fatalf("missing config returned id %q", got)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("missing config queried loopback daemon %d times", got)
	}
}

func TestQueryRunningDeviceIDRejectsInvalidID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"device_id":"bad id"}`))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := queryRunningDeviceID(context.Background(), filepath.Join(t.TempDir(), "missing.json"), u.Host, ""); got != "" {
		t.Fatalf("invalid old id accepted: %q", got)
	}
}

func TestSystemdUnitDeviceIDParseAndReplace(t *testing.T) {
	oldID := "flc_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newID := "flc_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	unit := "[Service]\nEnvironment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli\n" +
		"Environment=FLASHCLI_DEVICE_ID=" + oldID + "\nEnvironment=FLASHCLI_HARDWARE_MODEL=\"Dell\"\n" +
		"ExecStart=/usr/bin/flashserver --config /etc/flashserver/config.json\n"
	if got := systemdUnitDeviceID(unit); got != oldID {
		t.Fatalf("parsed device id = %q, want %q", got, oldID)
	}
	updated := replaceSystemdUnitDeviceID(unit, newID)
	if strings.Contains(updated, oldID) {
		t.Fatalf("old id remained in unit:\n%s", updated)
	}
	if !strings.Contains(updated, "Environment=FLASHCLI_DEVICE_ID="+newID+"\n") {
		t.Fatalf("new id missing from unit:\n%s", updated)
	}
	if !strings.Contains(updated, `Environment=FLASHCLI_HARDWARE_MODEL="Dell"`) ||
		!strings.Contains(updated, "ExecStart=/usr/bin/flashserver") {
		t.Fatalf("unrelated unit lines were not preserved:\n%s", updated)
	}
	if got := systemdUnitDeviceID(updated); got != newID {
		t.Fatalf("parsed updated id = %q, want %q", got, newID)
	}

	// Quoted value parsing.
	quoted := "Environment=FLASHCLI_DEVICE_ID=\"" + oldID + "\"\n"
	if got := systemdUnitDeviceID(quoted); got != oldID {
		t.Fatalf("quoted device id = %q, want %q", got, oldID)
	}
	// Insert when absent, after FLASHCLI_HOME.
	without := "[Service]\nEnvironment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli\nExecStart=/usr/bin/flashserver\n"
	inserted := replaceSystemdUnitDeviceID(without, newID)
	if got := systemdUnitDeviceID(inserted); got != newID {
		t.Fatalf("inserted device id = %q, want %q\n%s", got, newID, inserted)
	}
	if !strings.Contains(inserted, "Environment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli\nEnvironment=FLASHCLI_DEVICE_ID="+newID+"\n") {
		t.Fatalf("inserted line in wrong position:\n%s", inserted)
	}
	// Insert even without FLASHCLI_HOME.
	minimal := "[Service]\nExecStart=/usr/bin/flashserver\n"
	if got := systemdUnitDeviceID(replaceSystemdUnitDeviceID(minimal, newID)); got != newID {
		t.Fatalf("minimal unit insert = %q", got)
	}
	if got := systemdUnitDeviceID("[Service]\nExecStart=/usr/bin/flashserver\n"); got != "" {
		t.Fatalf("unit without device id returned %q", got)
	}
}
