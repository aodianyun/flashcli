//go:build linux

package setup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withRoot fakes a root install and restores the real check afterwards.
func withRoot(t *testing.T) {
	t.Helper()
	old := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = old })
}

// fakeSystemctl puts a no-op systemctl first on PATH and returns its log file.
func fakeSystemctl(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

type linuxInstall struct {
	dir    string
	bin    string
	prefix string
	home   string
	config string
	opts   Options
}

func prepareLinuxInstall(t *testing.T) linuxInstall {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flashcli", "flashserver", "flashserver-agent", "flashserver-setup"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	li := linuxInstall{
		dir:    dir,
		bin:    bin,
		prefix: filepath.Join(dir, "prefix"),
		home:   filepath.Join(dir, "home"),
		config: filepath.Join(dir, "etc", "flashserver", "config.json"),
	}
	// Tests pin the address instead of probing real ports.
	oldSelect := selectAddrLinux
	selectAddrLinux = func(addr string) (string, error) { return addr, nil }
	t.Cleanup(func() { selectAddrLinux = oldSelect })
	li.opts = Options{
		Backend:     "native",
		BinDir:      bin,
		Prefix:      li.prefix,
		Home:        li.home,
		User:        "root",
		ServiceName: "flashserver-unittest",
		ConfigPath:  li.config,
		Addr:        "127.0.0.1:18790",
		Token:       "unit-token",
		NoService:   true,
	}
	return li
}

func TestRunDiagDecodesChildOutput(t *testing.T) {
	var buf bytes.Buffer
	oldDiag := diag
	SetLog(&buf)
	t.Cleanup(func() { diag = oldDiag })

	i := installer{env: Env{OS: "linux", Arch: "amd64"}, out: io.Discard}
	if err := i.runDiag(context.Background(), "sh", "-c", `printf 'a\000b\000'`); err != nil {
		t.Fatalf("runDiag: %v", err)
	}
	if got := buf.String(); got != "ab" {
		t.Fatalf("diag = %q", got)
	}
	if err := i.runDiag(context.Background(), "sh", "-c", `printf 'plain'`); err != nil {
		t.Fatalf("runDiag: %v", err)
	}
	if got := buf.String(); got != "abplain" {
		t.Fatalf("diag after plain output = %q", got)
	}
}

func TestInstallLinuxNoService(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	for _, name := range []string{"flashcli", "flashserver"} {
		path := filepath.Join(li.prefix, "bin", name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("%s mode = %v", path, info.Mode().Perm())
		}
	}
	if !strings.Contains(out.String(), "service install skipped") {
		t.Fatalf("output missing NoService hint:\n%s", out.String())
	}

	blob, err := os.ReadFile(li.config)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(blob, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, blob)
	}
	if cfg["addr"] != "127.0.0.1:18790" || cfg["token"] != "unit-token" {
		t.Fatalf("config = %v", cfg)
	}
	// Clients discover the selected port from this 0644 file.
	apiURL, err := os.ReadFile(filepath.Join(filepath.Dir(li.config), "api-url"))
	if err != nil {
		t.Fatalf("api-url: %v", err)
	}
	if strings.TrimSpace(string(apiURL)) != "http://127.0.0.1:18790" {
		t.Fatalf("api-url = %q", apiURL)
	}
	if cfg["flashcli_bin"] != filepath.Join(li.prefix, "bin", "flashcli") {
		t.Fatalf("flashcli_bin = %v", cfg["flashcli_bin"])
	}
	info, err := os.Stat(li.config)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %v (%v)", info, err)
	}

	env, err := os.ReadFile(filepath.Join(li.home, "mirror.env"))
	if err != nil {
		t.Fatalf("mirror.env: %v", err)
	}
	if !strings.Contains(string(env), "PIP_INDEX_URL=") || !strings.Contains(string(env), "FLASHCLI_USE_MIRROR=1") {
		t.Fatalf("mirror.env = %s", env)
	}
}

func TestUninstallLinuxKeepsModelData(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	li := prepareLinuxInstall(t)

	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("install: %v", err)
	}

	opts := li.opts
	opts.Uninstall = true
	opts.RemoveCLI = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(li.config); !os.IsNotExist(err) {
		t.Fatalf("config still exists: %v", err)
	}
	for _, name := range []string{"flashcli", "flashserver"} {
		if _, err := os.Stat(filepath.Join(li.prefix, "bin", name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(li.home, "mirror.env")); err != nil {
		t.Fatalf("model data was not kept: %v", err)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	if !strings.Contains(string(log), "disable --now flashserver-unittest") {
		t.Fatalf("systemctl calls = %s", log)
	}
}

func TestLinuxServiceControlWritesMarker(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	marker := filepath.Join(t.TempDir(), "autostart")
	oldMarker := autostartMarker
	autostartMarker = marker
	t.Cleanup(func() { autostartMarker = oldMarker })

	li := prepareLinuxInstall(t)
	env := Env{OS: "linux", Arch: "amd64"}

	run := func(mutate func(*Options), wantMarker string) string {
		t.Helper()
		opts := li.opts
		mutate(&opts)
		var out bytes.Buffer
		if err := Run(context.Background(), env, opts, &out); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		blob, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("marker: %v", err)
		}
		if strings.TrimSpace(string(blob)) != wantMarker {
			t.Fatalf("marker = %q, want %q", blob, wantMarker)
		}
		return out.String()
	}

	run(func(o *Options) { o.StopService = true }, "disabled")
	run(func(o *Options) { o.EnableAutostart = true }, "enabled")
	run(func(o *Options) { o.DisableAutostart = true }, "disabled")
	out := run(func(o *Options) { o.StartService = true }, "enabled")
	if !strings.Contains(out, "Console:") {
		t.Fatalf("start output = %s", out)
	}

	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	for _, want := range []string{
		"disable --now flashserver-unittest",
		"enable flashserver-unittest",
		"disable flashserver-unittest",
		"enable --now flashserver-unittest",
	} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("systemctl calls missing %q:\n%s", want, log)
		}
	}
}

func TestAgentSystemdUnit(t *testing.T) {
	opts := Options{
		AgentListen:      "127.0.0.1:0",
		AgentControlFile: "/run/flashcli/control.json",
		ServiceName:      "flashserver",
		AgentAPIURL:      "http://127.0.0.1:8790",
		Home:             "/var/lib/flashserver/.flashcli",
		Token:            "unit-token",
	}
	unit := agentSystemdUnit(opts, "/usr/local/bin")
	for _, want := range []string{
		"ExecStart=/usr/local/bin/flashserver-agent",
		"--listen 127.0.0.1:0",
		"--control-file /run/flashcli/control.json",
		"--service flashserver",
		"--api-url http://127.0.0.1:8790",
		"Environment=FLASHCLI_HOME=/var/lib/flashserver/.flashcli",
		"Environment=HOME=/var/lib/flashserver",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("agent unit missing %q:\n%s", want, unit)
		}
	}
	// The unit is world-readable; a token here would hand the full management
	// API to any local user. /health is auth-exempt, so the Agent does not need it.
	for _, forbidden := range []string{"--api-token", "unit-token"} {
		if strings.Contains(unit, forbidden) {
			t.Fatalf("agent unit exposes %q:\n%s", forbidden, unit)
		}
	}
}

func TestInstallLinuxAgentNoService(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.Agent = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	path := filepath.Join(li.prefix, "bin", "flashserver-agent")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("missing agent %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("agent mode = %v", info.Mode().Perm())
	}
}

func TestUpgradeAgentOnly(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	unitDir := filepath.Join(t.TempDir(), "systemd")
	oldUnitDir := systemdUnitDir
	systemdUnitDir = unitDir
	t.Cleanup(func() { systemdUnitDir = oldUnitDir })

	opts := li.opts
	opts.NoService = false
	opts.Agent = true
	opts.AgentServiceName = "flashserver-agent-unittest"
	opts.AgentControlFile = filepath.Join(t.TempDir(), "control.json")
	var out bytes.Buffer
	if err := upgradeAgent(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("upgradeAgent: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(li.prefix, "bin", "flashserver-agent")); err != nil {
		t.Fatalf("agent binary: %v", err)
	}
	unit, err := os.ReadFile(filepath.Join(unitDir, "flashserver-agent-unittest.service"))
	if err != nil {
		t.Fatalf("agent unit: %v", err)
	}
	for _, want := range []string{
		"--install-bin-dir " + li.bin,
		"--prefix " + li.prefix,
		"--home " + li.home,
		"--config " + li.config,
		"--addr 127.0.0.1:18790",
	} {
		if !strings.Contains(string(unit), want) {
			t.Fatalf("agent unit missing %q:\n%s", want, unit)
		}
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("systemctl log: %v", err)
	}
	if !strings.Contains(string(log), "restart flashserver-agent-unittest") {
		t.Fatalf("agent was not restarted:\n%s", log)
	}
	if strings.Contains(string(log), "restart flashserver-unittest") {
		t.Fatalf("runtime service was restarted by upgrade-agent:\n%s", log)
	}
}

func TestRepairUsesLocalBinaries(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	opts := li.opts
	opts.Action = "repair"
	opts.NoService = true
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("repair: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(li.prefix, "bin", "flashserver")); err != nil {
		t.Fatalf("runtime missing after repair: %v", err)
	}
}

func TestUpgradeAgentDownloadsRelease(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	t.Setenv("FLASHCLI_NO_MIRROR", "1")
	assets := map[string][]byte{
		"flashserver-agent-linux-amd64": []byte("agent-1.0.1"),
		"flashserver-setup-linux-amd64": []byte("setup-1.0.1"),
	}
	var sums strings.Builder
	for name, data := range assets {
		sum := sha256.Sum256(data)
		sums.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0.1/sha256sums.txt" {
			_, _ = io.WriteString(w, sums.String())
			return
		}
		data, ok := assets[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	dir := t.TempDir()
	bin := filepath.Join(dir, "empty")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Action:               "upgrade-agent",
		Backend:              "native",
		BinDir:               bin,
		Prefix:               filepath.Join(dir, "prefix"),
		Home:                 filepath.Join(dir, "home"),
		User:                 "root",
		ServiceName:          "flashserver-unittest",
		AgentServiceName:     "flashserver-agent-unittest",
		ConfigPath:           filepath.Join(dir, "etc", "config.json"),
		AgentControlFile:     filepath.Join(dir, "control.json"),
		ReleaseBase:          srv.URL,
		ReleaseAPI:           srv.URL + "/api",
		ReleaseVersion:       "1.0.1",
		NoService:            true,
		MinCompatible:        "1.0.0",
		AgentControlFileMode: "0644",
	}
	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, opts, &out); err != nil {
		t.Fatalf("upgrade-agent: %v\n%s", err, out.String())
	}
	gotAgent, err := os.ReadFile(filepath.Join(opts.Prefix, "bin", "flashserver-agent"))
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	if string(gotAgent) != "agent-1.0.1" {
		t.Fatalf("agent = %q", gotAgent)
	}
	gotSetup, err := os.ReadFile(filepath.Join(opts.Prefix, "bin", "flashserver-setup"))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if string(gotSetup) != "setup-1.0.1" {
		t.Fatalf("setup = %q", gotSetup)
	}
}

func TestInstallLinuxBundleSource(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	body := []byte(`name = "flashcli-bundle"` + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: "flashcli-bundle/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "flashcli-bundle/pyproject.toml", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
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
	if err := os.WriteFile(filepath.Join(bin, "flashcli-bundle.tar.gz"), archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })

	opts := Options{BinDir: bin, Home: home}
	i := installer{opts: opts, out: io.Discard}
	if err := installBundleSourceLinux(opts, i); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "flashcli-bundle", "pyproject.toml")); err != nil {
		t.Fatalf("bundle was not extracted: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(home, "install.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "FLASHCLI_BUNDLE_PIP_SPEC="+bundleDir+"/flashcli-bundle[infer]") {
		t.Fatalf("install.env = %q", env)
	}
}

func TestInstallLinuxBundleSourceRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{Name: "../../escape.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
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
	if err := os.WriteFile(filepath.Join(bin, "flashcli-bundle.tar.gz"), archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })

	opts := Options{BinDir: bin, Home: filepath.Join(dir, "home")}
	err := installBundleSourceLinux(opts, installer{opts: opts, out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "unsafe bundle path") {
		t.Fatalf("error = %v, want unsafe bundle path", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "escape.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("path traversal wrote outside the bundle dir")
	}
}

func TestInstallLinuxBundleWheel(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "assets")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	wheel := "flashcli_bundle-0.3.3-py3-none-any.whl"
	writeTestWheel(t, filepath.Join(bin, wheel), "Wheel-Version: 1.0\nTag: py3-none-any\n")

	bundleDir := filepath.Join(dir, "bundle-share")
	oldBundleDir := linuxBundleDir
	linuxBundleDir = bundleDir
	t.Cleanup(func() { linuxBundleDir = oldBundleDir })
	// A stale source tree from an older payload must not survive.
	stale := filepath.Join(bundleDir, "flashcli-bundle", "src")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}

	opts := Options{BinDir: bin, Home: home}
	i := installer{opts: opts, out: io.Discard}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	// A previous install left blank lines behind; they must not accumulate.
	if err := os.WriteFile(filepath.Join(home, "install.env"), []byte("FLASHCLI_MIRROR=1\n\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installBundleSourceLinux(opts, i); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bundleDir, wheel)
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("wheel was not installed: %v", err)
	}
	if err := validateWheel(target); err != nil {
		t.Fatalf("installed wheel is invalid: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "flashcli-bundle")); !os.IsNotExist(err) {
		t.Fatalf("stale source tree still present: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(home, "install.env"))
	if err != nil {
		t.Fatal(err)
	}
	want := "FLASHCLI_BUNDLE_PIP_SPEC=" + filepath.Join(bundleDir, wheel) + "[infer]"
	if !strings.Contains(string(env), want) {
		t.Fatalf("install.env = %q, want %q", env, want)
	}
	if strings.Count(string(env), "\n\n") != 0 {
		t.Fatalf("install.env accumulated blank lines: %q", env)
	}
}

func TestInstallLinuxReusesConfiguredPort(t *testing.T) {
	withRoot(t)
	fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.NoService = true
	li.opts.Addr = "127.0.0.1:8790"

	var requested string
	selectAddrLinux = func(addr string) (string, error) {
		requested = addr
		return addr, nil
	}
	if err := os.MkdirAll(filepath.Dir(li.config), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := `{"addr":"127.0.0.1:28790"}`
	if err := os.WriteFile(li.config, []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if requested != "127.0.0.1:28790" {
		t.Fatalf("probed %q, want the port from the existing config", requested)
	}
	blob, err := os.ReadFile(li.config)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(blob, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["addr"] != "127.0.0.1:28790" {
		t.Fatalf("config addr = %v, want the reused port", cfg["addr"])
	}
}

func TestInstallLinuxSystemdService(t *testing.T) {
	withRoot(t)
	calls := fakeSystemctl(t)
	li := prepareLinuxInstall(t)
	li.opts.NoService = false
	li.opts.Agent = true
	li.opts.AgentServiceName = "flashserver-agent-unittest"
	li.opts.AgentControlFile = filepath.Join(t.TempDir(), "control.json")

	unitDir := filepath.Join(t.TempDir(), "systemd")
	oldUnitDir := systemdUnitDir
	systemdUnitDir = unitDir
	t.Cleanup(func() { systemdUnitDir = oldUnitDir })

	oldAvailable := systemdAvailable
	systemdAvailable = func() bool { return true }
	t.Cleanup(func() { systemdAvailable = oldAvailable })

	marker := filepath.Join(t.TempDir(), "autostart")
	oldMarker := autostartMarker
	autostartMarker = marker
	t.Cleanup(func() { autostartMarker = oldMarker })

	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer health.Close()
	li.opts.Addr = health.Listener.Addr().String()

	var out bytes.Buffer
	if err := Run(context.Background(), Env{OS: "linux", Arch: "amd64"}, li.opts, &out); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	for _, name := range []string{"flashserver-unittest.service", "flashserver-agent-unittest.service"} {
		if _, err := os.Stat(filepath.Join(unitDir, name)); err != nil {
			t.Fatalf("missing unit %s: %v\n%s", name, err, out.String())
		}
	}
	// The agent must follow the final port, not the pre-selection default.
	agentUnit, err := os.ReadFile(filepath.Join(unitDir, "flashserver-agent-unittest.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentUnit), "--api-url http://"+li.opts.Addr) {
		t.Fatalf("agent unit does not use %s:\n%s", li.opts.Addr, agentUnit)
	}
	if strings.Contains(string(agentUnit), "unit-token") {
		t.Fatalf("agent unit leaks the API token:\n%s", agentUnit)
	}
	blob, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(blob)) != "enabled" {
		t.Fatalf("autostart marker = %q, %v", blob, err)
	}
	log, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"daemon-reload",
		"enable flashserver-unittest",
		"restart flashserver-unittest",
		"enable flashserver-agent-unittest",
		"restart flashserver-agent-unittest",
	} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("systemctl calls missing %q:\n%s", want, log)
		}
	}
}

func TestChownHomeValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := chownHome(dir, "root"); err != nil {
		t.Fatalf("root chown: %v", err)
	}
	if err := chownHome(dir, "definitely-no-such-user-xyz"); err == nil {
		t.Fatal("expected an error for an unknown user")
	}
}
