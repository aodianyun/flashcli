package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

func TestTailFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "model.log")
	blob := "one\ntwo\nthree\nfour\n"
	if err := os.WriteFile(path, []byte(blob), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, err := tailFile(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lines, ","); got != "three,four" {
		t.Fatalf("lines = %q", got)
	}
}

func TestServeLogName(t *testing.T) {
	got := serveLogName("flashcli-bundle/qwen3:1.0.0")
	want := "flashcli-bundle_qwen3_1.0.0.log"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestServerLogRing(t *testing.T) {
	logRingMu.Lock()
	logRing = nil
	logRingAt = nil
	logRingMu.Unlock()
	w := LogSink()
	for _, line := range []string{"a", "b", "c"} {
		if _, err := w.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	lines := serverLogLines(2)
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " b") || !strings.HasSuffix(lines[1], " c") {
		t.Fatalf("lines = %q", lines)
	}
	for _, line := range lines {
		if _, err := time.Parse(logTimeLayout, line[:len(logTimeLayout)]); err != nil {
			t.Fatalf("line has no standard timestamp: %q", line)
		}
	}
}

func TestServerLogRingHonorsSince(t *testing.T) {
	logRingMu.Lock()
	logRing = []string{"old", "new"}
	logRingAt = []time.Time{time.Unix(1000, 0), time.Unix(2000, 0)}
	logRingMu.Unlock()
	defer func() {
		logRingMu.Lock()
		logRing = nil
		logRingAt = nil
		logRingMu.Unlock()
	}()

	if got := strings.Join(serverLogLinesSince(10, 1500), ","); got != "new" {
		t.Fatalf("since 1500 = %q", got)
	}
	if got := strings.Join(serverLogLinesSince(10, 0), ","); got != "old,new" {
		t.Fatalf("no since = %q", got)
	}
	if got := serverLogLinesSince(10, 2500); len(got) != 0 {
		t.Fatalf("future since = %v", got)
	}
}

func TestGpuHistorySamples(t *testing.T) {
	util := 37
	s := &Server{GPU: func(context.Context) ([]gpu.Device, error) {
		return []gpu.Device{{Index: 0, MemoryUsed: 1024, UtilizationGPU: &util}}, nil
	}}
	s.sampleGPUHistory(context.Background())
	s.sampleGPUHistory(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/gpu/history?seconds=60", nil)
	rec := httptest.NewRecorder()
	s.gpuHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Samples []GpuSample `json:"samples"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Samples) != 2 {
		t.Fatalf("samples = %d", len(payload.Samples))
	}
	if got := payload.Samples[0].Devices[0].UtilizationGPU; got == nil || *got != 37 {
		t.Fatalf("util = %v", got)
	}
}

func TestConsoleServesEmbeddedAssets(t *testing.T) {
	h := (&Server{Token: "secret"}).Handler()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	for path, want := range map[string]string{
		"/console/":                      "text/html; charset=utf-8",
		"/console/index.html":            "text/html; charset=utf-8",
		"/console/app.js":                "application/javascript; charset=utf-8",
		"/console/vendor/markdown-it.js": "application/javascript; charset=utf-8",
		"/console/style.css":             "text/css; charset=utf-8",
		"/console/FlashCLI.svg":          "image/svg+xml",
		"/console/aihost.webp":           "image/webp",
		"/console/app-logos/chatbox.png": "image/png",
	} {
		rec := get(path)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s = %d (%d bytes)", path, rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Type"); got != want {
			t.Errorf("%s Content-Type = %q, want %q", path, got, want)
		}
	}
	if rec := get("/console"); rec.Header().Get("Location") != "/console/" {
		t.Errorf("/console = %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	for _, path := range []string{"/console/missing.js", "/console/vendor", "/console/..%5cui.go"} {
		if rec := get(path); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
	if rec := get("/consolex"); rec.Code != http.StatusUnauthorized {
		t.Errorf("/consolex = %d, want 401", rec.Code)
	}
}

func TestConsoleOverrideDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "console"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "console", "app.js"), []byte("override"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLASHCLI_WEB_DIR", dir)
	if blob, err := readConsole("app.js"); err != nil || string(blob) != "override" {
		t.Fatalf("override = %q, %v", blob, err)
	}
	if blob, err := readConsole("index.html"); err != nil || len(blob) == 0 {
		t.Fatalf("embedded fallback: %v (%d bytes)", err, len(blob))
	}
}
