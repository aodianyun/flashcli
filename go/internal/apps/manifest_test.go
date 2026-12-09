package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "workbuddy",
  "version": "1.0.0",
  "display_name": "WorkBuddy",
  "supported": {"os": ["windows"], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {"windows": "https://example.com/WorkBuddy.exe"}},
  "model": {"bundles": [
    {"model": "xym/gemma4_e2b_it:1.0.1", "default": true, "serve": {"options": {}}},
    {"bundle": "xym/spark_x26_4b:1.0.7", "default": false, "serve": {"options": {}}}
  ]},
  "config": []
}`

func TestParseAndValidate(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "workbuddy" || m.Version != "1.0.0" {
		t.Fatalf("manifest = %+v", m)
	}
	if !Supported(m, "windows", "amd64") {
		t.Fatal("windows/amd64 should be supported")
	}
	if Supported(m, "linux", "amd64") {
		t.Fatal("linux should not be supported")
	}
	if _, err := Parse([]byte(`{"format":"other"}`)); err == nil {
		t.Fatal("expected validation error")
	}
	if err := Validate(&Manifest{Format: "flashcli-application", AppFormatVersion: 2}); len(err) == 0 {
		t.Fatal("expected version error")
	}
}

func TestPlatformCommandPrefersArch(t *testing.T) {
	m := &Manifest{}
	m.Install.Commands = map[string]string{
		"darwin":       "curl -fsSL https://x/install.sh | bash",
		"darwin/arm64": "curl -fsSL https://x/install-arm.sh | bash",
		"linux":        "curl -fsSL https://x/install.sh | bash",
	}
	key, cmd, ok := PlatformCommand(m, "darwin", "arm64")
	if !ok || key != "darwin/arm64" || !strings.Contains(cmd, "install-arm") {
		t.Fatalf("got %q %q %v", key, cmd, ok)
	}
	if _, _, ok := PlatformCommand(m, "windows", "amd64"); ok {
		t.Fatal("windows should have no command")
	}
}

func TestModelAndBundleAreAliases(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Model.Bundles[0].Ref(); got != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("model ref = %q", got)
	}
	if got := m.Model.Bundles[1].Ref(); got != "xym/spark_x26_4b:1.0.7" {
		t.Fatalf("bundle alias ref = %q", got)
	}

	legacy, err := Parse([]byte(`{
	  "format":"flashcli-application","app_format_version":1,"protocol_version":1,
	  "name":"legacy","version":"1","supported":{"os":["linux"],"arch":["x86_64"]},
	  "install":{"commands":{"linux":"echo hi"}},
	  "model":{"bundles":[{"bundle":"a/b:1","default":true}]}
	}`))
	if err != nil || legacy.Model.Bundles[0].Ref() != "a/b:1" {
		t.Fatalf("bundle alias compatibility: %v %+v", err, legacy)
	}

	both, err := Parse([]byte(`{
	  "format":"flashcli-application","app_format_version":1,"protocol_version":1,
	  "name":"both","version":"1","supported":{"os":["linux"],"arch":["x86_64"]},
	  "install":{"commands":{"linux":"echo hi"}},
	  "model":{"bundles":[{"model":"a/model:1","bundle":"a/legacy:1","default":true}]}
	}`))
	if err != nil || both.Model.Bundles[0].Ref() != "a/model:1" {
		t.Fatalf("model must win: %v %+v", err, both)
	}

	_, err = Parse([]byte(`{
	  "format":"flashcli-application","app_format_version":1,"protocol_version":1,
	  "name":"missing","version":"1","supported":{"os":["linux"],"arch":["x86_64"]},
	  "install":{"commands":{"linux":"echo hi"}},
	  "model":{"bundles":[{"default":true}]}
	}`))
	if err == nil || !strings.Contains(err.Error(), ".model is required") {
		t.Fatalf("missing model error = %v", err)
	}
}

func TestDefaultBundles(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := DefaultBundles(m, nil); len(got) != 1 || got[0] != "xym/gemma4_e2b_it:1.0.1" {
		t.Fatalf("defaults = %v", got)
	}
	if got := DefaultBundles(m, []string{"a/b:1"}); len(got) != 1 || got[0] != "a/b:1" {
		t.Fatalf("override = %v", got)
	}
	multi := &Manifest{}
	multi.Model.Bundles = []Bundle{{Bundle: "a/one:1", Default: true}, {Bundle: "a/two:1", Default: true}}
	if got := DefaultBundles(multi, nil); len(got) != 2 {
		t.Fatalf("multi = %v", got)
	}
	none := &Manifest{}
	none.Model.Bundles = []Bundle{{Bundle: "a/only:1"}}
	if got := DefaultBundles(none, nil); len(got) != 1 || got[0] != "a/only:1" {
		t.Fatalf("fallback = %v", got)
	}
}

func TestURLShellAndModelName(t *testing.T) {
	if !IsURL("https://example.com/a.exe") || IsURL("curl -fsSL https://x | bash") {
		t.Fatal("URL detection wrong")
	}
	if name, args := ShellInvocation("linux", "echo hi"); name != "/bin/sh" || len(args) != 2 {
		t.Fatalf("linux shell = %s %v", name, args)
	}
	if name, _ := ShellInvocation("windows", "echo hi"); name != "powershell.exe" {
		t.Fatalf("windows shell = %s", name)
	}
	if got := ModelName("xym/gemma4_e2b_it:1.0.1"); got != "gemma4_e2b_it" {
		t.Fatalf("model name = %q", got)
	}
}

func TestRegistryRoundTrip(t *testing.T) {
	home := t.TempDir()
	reg := NewRegistry(home)
	err := reg.Update(func(m map[string]AppState) error {
		m["demo:1"] = AppState{Key: "demo:1", Version: "1", State: StateReady}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	st, ok, err := reg.Get("demo:1")
	if err != nil || !ok || st.State != StateReady {
		t.Fatalf("get = %+v ok=%v err=%v", st, ok, err)
	}
	if _, err := reg.Load(); err != nil {
		t.Fatal(err)
	}
}

func writeRegistry(t *testing.T, reg *Registry, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(reg.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reg.Path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 1.1.2 wrote namespaced keys (namespace/name:version). Loading must expose the
// current name:version identity so installed apps stay reachable after upgrade.
func TestRegistryMigratesLegacyOrgKeys(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	writeRegistry(t, reg, `{"apps":{
  "xym/demo:1.0.0":{"app":"xym/demo:1.0.0","version":"1.0.0","state":"ready"},
  "xym/other:2.0.0":{"app":"xym/other:2.0.0","version":"2.0.0","state":"failed"}
}}`)

	apps, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 2 {
		t.Fatalf("apps = %+v", apps)
	}
	for _, key := range []string{"demo:1.0.0", "other:2.0.0"} {
		st, ok := apps[key]
		if !ok {
			t.Fatalf("%s missing after migration: %+v", key, apps)
		}
		if st.Key != key {
			t.Fatalf("%s Key = %q", key, st.Key)
		}
	}
	if _, ok := apps["xym/demo:1.0.0"]; ok {
		t.Fatalf("legacy key survived: %+v", apps)
	}

	// The next update persists the normalized keys.
	if err := reg.Update(func(map[string]AppState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(reg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), "xym/") {
		t.Fatalf("legacy keys were not persisted away: %s", blob)
	}
}

func TestRegistryMigrationKeepsNewerRecord(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	writeRegistry(t, reg, `{"apps":{
  "xym/demo:1.0.0":{"app":"xym/demo:1.0.0","version":"1.0.0","state":"failed","updated_at":"2026-01-01T00:00:00Z"},
  "demo:1.0.0":{"app":"demo:1.0.0","version":"1.0.0","state":"ready","updated_at":"2026-02-01T00:00:00Z"}
}}`)
	apps, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 {
		t.Fatalf("apps = %+v", apps)
	}
	st := apps["demo:1.0.0"]
	if st.State != StateReady || st.Key != "demo:1.0.0" {
		t.Fatalf("merged state = %+v", st)
	}
}
