package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func accessRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	switch path {
	case "/api/v1/access/capabilities":
		s.accessCapabilities(rec, req)
	case "/api/v1/access/check":
		s.accessCheck(rec, req)
	default:
		t.Fatalf("unexpected path %s", path)
	}
	return rec
}

func decodeAccess(t *testing.T, rec *httptest.ResponseRecorder) accessCheckResponse {
	t.Helper()
	var out accessCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestAccessCheckReportsReadableDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "model.bin")
	if err := os.WriteFile(file, []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{}

	rec := accessRequest(t, s, http.MethodPost, "/api/v1/access/check",
		`{"path":`+quoteJSON(dir)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("dir status = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeAccess(t, rec)
	if !got.Readable || !got.IsDir {
		t.Fatalf("dir = %+v", got)
	}

	rec = accessRequest(t, s, http.MethodPost, "/api/v1/access/check",
		`{"path":`+quoteJSON(file)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("file status = %d: %s", rec.Code, rec.Body.String())
	}
	got = decodeAccess(t, rec)
	if !got.Readable || got.IsDir {
		t.Fatalf("file = %+v", got)
	}
}

func TestAccessCheckReportsMissingPath(t *testing.T) {
	s := &Server{}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	rec := accessRequest(t, s, http.MethodPost, "/api/v1/access/check",
		`{"path":`+quoteJSON(missing)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeAccess(t, rec)
	if got.Readable || got.Writable || got.Reason == "" {
		t.Fatalf("missing = %+v", got)
	}
}

func TestAccessCheckRejectsRelativePath(t *testing.T) {
	s := &Server{}
	for _, body := range []string{`{"path":"relative/dir"}`, `{"path":""}`, `{}`, `not json`} {
		rec := accessRequest(t, s, http.MethodPost, "/api/v1/access/check", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%q: status = %d: %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestAccessRoutesAreLocalOnly(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/access/capabilities", ""},
		{http.MethodPost, "/api/v1/access/check", `{"path":"/tmp"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.RemoteAddr = "192.0.2.10:54321"
		rec := httptest.NewRecorder()
		if tc.path == "/api/v1/access/capabilities" {
			s.accessCapabilities(rec, req)
		} else {
			s.accessCheck(rec, req)
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d", tc.path, rec.Code)
		}
	}
}

func TestAccessCapabilitiesReportsServiceAccount(t *testing.T) {
	s := &Server{}
	rec := accessRequest(t, s, http.MethodGet, "/api/v1/access/capabilities", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out accessCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Platform == "" || out.ServiceUser == "" {
		t.Fatalf("capabilities = %+v", out)
	}
}
