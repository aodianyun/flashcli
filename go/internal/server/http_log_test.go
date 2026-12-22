package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerLogPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flashserver.log")
	InitLogFile(path)
	defer InitLogFile("")
	serverLogf("api host=example.com method=POST status=202 path=/api/v1/apps/demo/setup duration=1ms bytes=10")
	serverLogf("setup workbuddy: done")

	// Simulate the next daemon process: re-init from the same file.
	InitLogFile(path)
	text := strings.Join(serverLogLines(20), "\n")
	if !strings.Contains(text, "path=/api/v1/apps/demo/setup") {
		t.Fatalf("api line lost: %q", text)
	}
	if !strings.Contains(text, "setup workbuddy: done") {
		t.Fatalf("setup line lost: %q", text)
	}
}

func TestRequestLogRedactsSecrets(t *testing.T) {
	InitLogFile("")
	defer InitLogFile("")
	s := &Server{Source: fakeSource{}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/preload",
		strings.NewReader(`{"model":"xym/demo:1.0.0","api_key":"super-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	text := strings.Join(serverLogLines(20), "\n")
	if !strings.Contains(text, "api host=") || !strings.Contains(text, "method=POST") {
		t.Fatalf("request line missing host/method: %q", text)
	}
	if !strings.Contains(text, "path=/api/v1/models/preload") {
		t.Fatalf("request path missing: %q", text)
	}
	for _, field := range []string{"status=", "duration=", "bytes=", "body=", "resp="} {
		if !strings.Contains(text, field) {
			t.Fatalf("request line missing %q: %q", field, text)
		}
	}
	if strings.Contains(text, "super-secret") {
		t.Fatalf("secret leaked into the log: %q", text)
	}
	if !strings.Contains(text, "***") {
		t.Fatalf("redaction marker missing: %q", text)
	}

	// PATCH settings must redact the license code before the request body is
	// persisted to the service log or exposed through the logs UI.
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	s = &Server{Source: fakeSource{}}
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/settings",
		strings.NewReader(`{"flashhub":{"license_code":"FH-SUPER-SECRET-0001"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	text = strings.Join(serverLogLines(40), "\n")
	if strings.Contains(text, "FH-SUPER-SECRET-0001") {
		t.Fatalf("license code leaked into the log: %q", text)
	}
	if !strings.Contains(text, `"license_code":"***"`) {
		t.Fatalf("license code redaction marker missing: %q", text)
	}

	// Status/log polling must not fill the service log.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	text = strings.Join(serverLogLines(20), "\n")
	if strings.Contains(text, "path=/api/v1/version") {
		t.Fatalf("successful poll was logged: %q", text)
	}
}

func TestLogSubscribersReceiveLines(t *testing.T) {
	InitLogFile("")
	defer InitLogFile("")
	ch, cancel := SubscribeLogs()
	defer cancel()
	serverLogf("live line")
	select {
	case line := <-ch:
		if !strings.HasSuffix(line, " live line") {
			t.Fatalf("line = %q", line)
		}
		if _, err := time.Parse(logTimeLayout, line[:len(logTimeLayout)]); err != nil {
			t.Fatalf("line has no standard timestamp: %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the line")
	}
}
