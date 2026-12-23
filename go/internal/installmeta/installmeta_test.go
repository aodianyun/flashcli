package installmeta

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMarkerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "flashcli")
	want := Marker{Version: "1.2.3", InstallRoot: filepath.Join(dir, "root"), HomeDir: filepath.Join(dir, "home")}
	if err := Save(Path(exe), want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(Path(exe))
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != OwnerStandalone || got.Version != want.Version || got.InstallRoot != want.InstallRoot || got.HomeDir != want.HomeDir {
		t.Fatalf("marker = %+v", got)
	}
	if home := MarkerDirHome(exe); home != want.HomeDir {
		t.Fatalf("MarkerDirHome = %q", home)
	}
}

func TestMarkerRejectsForeignOwner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, MarkerName)
	if err := os.WriteFile(path, []byte(`{"schema":1,"owner":"flashserver"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("foreign marker accepted")
	}
}
