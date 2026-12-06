package weights

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHFDownloadDoesNotFallbackAfterPartialWrite(t *testing.T) {
	data := []byte("12345678")
	var alt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tree/main"):
			_, _ = fmt.Fprintf(w, `[{"type":"file","path":"a.bin","size":%d}]`, len(data))
		case strings.HasSuffix(r.URL.Path, "/a.bin"):
			if r.URL.Query().Get("download") == "true" {
				alt.Add(1)
				_, _ = w.Write(data)
				return
			}
			// Claim the full size, write half, then close the connection. The
			// partial file must suppress the inline ?download=true fallback;
			// otherwise the same bytes are reported twice in one progress stage.
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			_, _ = w.Write(data[:4])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := t.TempDir()
	spec := Spec{Repo: "x/y", Revision: "main", AllowPatterns: []string{"a.bin"}}
	err := hfDownloadOnce(context.Background(), srv.URL, spec, dest, nil, "main", true, true)
	if err == nil {
		info, _ := os.Stat(filepath.Join(dest, "a.bin"))
		t.Fatalf("expected the truncated response to fail (alt=%d file=%v)", alt.Load(), info)
	}
	if alt.Load() != 0 {
		t.Fatalf("fallback ran after a partial write (alt=%d)", alt.Load())
	}
	if info, err := os.Stat(filepath.Join(dest, "a.bin.incomplete")); err != nil || info.Size() != 4 {
		t.Fatalf("partial file = %v, %v", info, err)
	}
}

func TestHFDownloadRejectsLFSHashMismatch(t *testing.T) {
	good := []byte(`0123456789`)
	bad := []byte(`9876543210`) // same length, different bytes
	sum := sha256.Sum256(good)
	oid := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tree/main"):
			_, _ = fmt.Fprintf(w, `[{"type":"file","path":"a.json","size":%d,"lfs":{"oid":%q}}]`, len(good), oid)
		case strings.HasSuffix(r.URL.Path, "/a.json"):
			_, _ = w.Write(bad)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := t.TempDir()
	spec := Spec{Repo: "x/y", Revision: "main", AllowPatterns: []string{"a.json"}}
	err := hfDownloadOnce(context.Background(), srv.URL, spec, dest, nil, "main", true, true)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "a.json")); !os.IsNotExist(statErr) {
		t.Fatalf("corrupt file was kept: %v", statErr)
	}
}

func TestHFDownloadFallsBackToDownloadQuery(t *testing.T) {
	data := []byte(`{"ok":true}`)
	var plain, alt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tree/main"):
			_, _ = fmt.Fprintf(w, `[{"type":"file","path":"a.json","size":%d}]`, len(data))
		case strings.HasSuffix(r.URL.Path, "/a.json"):
			if r.URL.Query().Get("download") == "true" {
				alt.Add(1)
				_, _ = w.Write(data)
				return
			}
			plain.Add(1)
			http.Error(w, "mirror busy", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := t.TempDir()
	spec := Spec{Repo: "x/y", Revision: "main", AllowPatterns: []string{"a.json"}}
	if err := hfDownloadOnce(context.Background(), srv.URL, spec, dest, nil, "main", true, true); err != nil {
		t.Fatal(err)
	}
	if plain.Load() == 0 || alt.Load() == 0 {
		t.Fatalf("plain=%d alt=%d; expected a failed plain attempt then the download=true fallback", plain.Load(), alt.Load())
	}
	got, err := os.ReadFile(filepath.Join(dest, "a.json"))
	if err != nil || string(got) != string(data) {
		t.Fatalf("file = %q, %v", got, err)
	}
}
