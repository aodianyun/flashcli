package uv

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAtLeast(t *testing.T) {
	cases := []struct {
		v, min string
		want   bool
	}{
		{"0.9.3", "0.5.0", true},
		{"0.5.0", "0.5.0", true},
		{"0.4.9", "0.5.0", false},
		{"v1.2.3", "0.9.9", true},
		{"bogus", "0.5.0", false},
	}
	for _, c := range cases {
		if got := AtLeast(c.v, c.min); got != c.want {
			t.Errorf("AtLeast(%q,%q)=%v want %v", c.v, c.min, got, c.want)
		}
	}
}

func TestWheelMatch(t *testing.T) {
	amd := "uv-0.9.9-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl"
	m := wheelRe.FindStringSubmatch(amd)
	if m == nil || m[1] != "0.9.9" {
		t.Fatalf("wheelRe=%v", m)
	}
	if !platformMatchFor("linux", "amd64", m[2]) {
		t.Fatal("linux amd64 wheel should match")
	}
	if platformMatchFor("linux", "amd64", "win_amd64") {
		t.Fatal("windows wheel must not match linux host")
	}
	if !platformMatchFor("windows", "amd64", "win_amd64") {
		t.Fatal("win_amd64 wheel should match windows amd64")
	}
	if !platformMatchFor("windows", "arm64", "win_arm64") {
		t.Fatal("win_arm64 wheel should match windows arm64")
	}
	if platformMatchFor("windows", "amd64", "win_arm64") {
		t.Fatal("win_arm64 wheel must not match windows amd64")
	}
	if wheelRe.MatchString("uv-0.9.9-py3-none-manylinux_2_17_aarch64.whl") == false {
		t.Fatal("aarch64 wheel must parse")
	}
	if wheelRe.MatchString("uv-0.9.9rc1-py3-none-manylinux_2_17_x86_64.whl") {
		t.Fatal("pre-release wheel must not match the stable regex")
	}
}

func TestUVBinaryNameAndArch(t *testing.T) {
	if uvBinaryNameFor("windows") != "uv.exe" || uvBinaryNameFor("linux") != "uv" {
		t.Fatal("uv binary names wrong")
	}
	if _, err := githubArchFor("windows", "amd64"); err != nil {
		t.Fatalf("windows github arch: %v", err)
	}
	if arch, err := githubArchFor("windows", "arm64"); err != nil || arch != "aarch64" {
		t.Fatalf("windows arm64 = %q, %v", arch, err)
	}
	if _, err := githubArchFor("darwin", "amd64"); err == nil {
		t.Fatal("darwin should remain unsupported for the GitHub fallback")
	}
}

func TestExtractZipBinaryFromWindowsArchive(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "uv.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("uv-x86_64-pc-windows-msvc/uv.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("MZfake")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	bin, err := extractZipBinary(archive, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(bin)
	if err != nil || string(blob) != "MZfake" {
		t.Fatalf("extracted %q, %v", blob, err)
	}
}

func TestExtractBinary(t *testing.T) {
	dir := t.TempDir()
	wheel := filepath.Join(dir, "uv.whl")
	f, err := os.Create(wheel)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("uv-0.9.9.data/scripts/uv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("#!/bin/sh\necho uv\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	bin, err := extractBinary(wheel, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		t.Fatalf("extracted binary is not executable: %v", info.Mode())
	}
	blob, _ := os.ReadFile(bin)
	if !strings.Contains(string(blob), "echo uv") {
		t.Fatalf("unexpected binary contents: %q", blob)
	}
}

func TestEnvDefaults(t *testing.T) {
	t.Setenv("UV_CACHE_DIR", "")
	t.Setenv("UV_LINK_MODE", "")
	t.Setenv("UV_INDEX_URL", "")
	t.Setenv("PIP_INDEX_URL", "https://mirrors.aliyun.com/pypi/simple/")
	env := strings.Join(Env(), "\n")
	wants := []string{
		"UV_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/",
		"UV_CACHE_DIR=",
	}
	if runtime.GOOS != "windows" {
		wants = append(wants, "UV_LINK_MODE=hardlink")
	}
	for _, want := range wants {
		if !strings.Contains(env, want) {
			t.Fatalf("Env missing %q:\n%s", want, env)
		}
	}
}

func TestFirstSHA256(t *testing.T) {
	h := strings.Repeat("a1", 32)
	if got := firstSHA256(h + "  uv-x86_64.tar.gz\n"); got != h {
		t.Fatalf("got %q want %q", got, h)
	}
	if got := firstSHA256("no hash here"); got != "" {
		t.Fatalf("got %q want empty", got)
	}
}

func TestExtractTarGzBinary(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "uv.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho uv2\n")
	if err := tw.WriteHeader(&tar.Header{Name: "uv-x86_64-unknown-linux-gnu/uv", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	bin, err := extractTarGzBinary(archive, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		t.Fatalf("not executable: %v", info.Mode())
	}
	blob, _ := os.ReadFile(bin)
	if !strings.Contains(string(blob), "echo uv2") {
		t.Fatalf("unexpected contents: %q", blob)
	}
}
