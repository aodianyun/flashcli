package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPreloadRetryAfterMatrix(t *testing.T) {
	if got := (&Server{}).preloadRetryAfter("x"); got != 5 {
		t.Fatalf("nil jobs = %d", got)
	}
	m := NewJobManager()
	s := &Server{Jobs: m}
	if got := s.preloadRetryAfter(""); got != 5 {
		t.Fatalf("empty id = %d", got)
	}
	if got := s.preloadRetryAfter("missing"); got != 5 {
		t.Fatalf("missing job = %d", got)
	}

	add := func(id string, started time.Time, state string, messages ...string) {
		j := &Job{ID: id, State: state, StartedAt: started}
		for _, msg := range messages {
			j.Events = append(j.Events, Event{Message: msg})
		}
		m.mu.Lock()
		m.jobs[id] = j
		m.mu.Unlock()
	}
	now := time.Now()
	add("failed", now, "failed", "100%")
	add("recent", now, "running")
	add("two-min", now.Add(-2*time.Minute), "running")
	add("ten-min", now.Add(-10*time.Minute), "running")
	add("twenty-min", now.Add(-20*time.Minute), "running")
	add("progress-50", now.Add(-10*time.Second), "running", "upload 50%")
	add("progress-10", now.Add(-10*time.Second), "running", "upload 10%")
	add("progress-100", now.Add(-10*time.Second), "running", "upload 100%")
	add("progress-zero", now.Add(-10*time.Second), "running", "upload 0%")
	add("progress-bad", now.Add(-10*time.Second), "running", "upload nope%")
	add("future", now.Add(time.Hour), "running")

	for id, want := range map[string]int{
		"failed": 0, "recent": 5, "two-min": 15, "ten-min": 30, "twenty-min": 60,
		"progress-10": 60, "progress-100": 5,
		"progress-zero": 5, "progress-bad": 5, "future": 5,
	} {
		if got := s.preloadRetryAfter(id); got != want {
			t.Errorf("%s = %d, want %d", id, got, want)
		}
	}
	if got := s.preloadRetryAfter("progress-50"); got < 10 || got > 12 {
		t.Errorf("progress-50 = %d, want 10..12", got)
	}
}

func TestLastProgressPercent(t *testing.T) {
	cases := []struct {
		events []Event
		want   float64
		ok     bool
	}{
		{[]Event{{Message: "no percent"}}, 0, false},
		{[]Event{{Message: "0%"}}, 0, true},
		{[]Event{{Message: "12.5%"}}, 12.5, true},
		{[]Event{{Message: "bad%"}, {Message: "done 42%"}}, 42, true},
		{[]Event{{Message: "%"}}, 0, false},
	}
	for _, tc := range cases {
		got, ok := lastProgressPercent(tc.events)
		if got != tc.want || ok != tc.ok {
			t.Errorf("lastProgressPercent(%v) = %v,%v want %v,%v", tc.events, got, ok, tc.want, tc.ok)
		}
	}
	if clampInt(1, 5, 60) != 5 || clampInt(99, 5, 60) != 60 || clampInt(10, 5, 60) != 10 {
		t.Fatal("clampInt bounds failed")
	}
}

func TestAddOOMHintBranches(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"message", `{"error":{"message":"CUDA out of memory"}}`, "min_vram_mib"},
		{"empty message", `{"error":{}}`, "hint"},
		{"string error", `{"error":"CUDA out of memory"}`, "min_vram_mib"},
		{"no error", `{"usage":{}}`, "hint"},
		{"invalid json", `{`, ""},
	}
	for _, tc := range cases {
		got := string(addOOMHint([]byte(tc.in)))
		if tc.want == "" {
			if got != tc.in {
				t.Errorf("%s: invalid JSON changed to %s", tc.name, got)
			}
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s missing %q", tc.name, got, tc.want)
		}
	}
	if !looksLikeOOM("CUDA_ERROR_OUT_OF_MEMORY") || !looksLikeOOM("std::bad_alloc") || looksLikeOOM("healthy") {
		t.Fatal("OOM marker detection failed")
	}
}

func TestAnthropicModelPaginationBranches(t *testing.T) {
	entries := []OpenAIModel{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	call := func(query string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models?"+query, nil)
		writeAnthropicModelList(rec, req, entries)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %q: %v", rec.Body.String(), err)
		}
		return rec.Code, body
	}

	for _, q := range []string{"limit=bad", "limit=0", "limit=1001"} {
		if code, _ := call(q); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", q, code)
		}
	}
	code, body := call("limit=2&after_id=a")
	if code != 200 || !body["has_more"].(bool) || body["first_id"] != "b" || body["last_id"] != "c" {
		t.Fatalf("after_id page = %d %v", code, body)
	}
	code, body = call("after_id=missing")
	if code != 200 || len(body["data"].([]any)) != 0 {
		t.Fatalf("unknown after_id = %d %v", code, body)
	}
	code, body = call("limit=2&before_id=d")
	if code != 200 || body["first_id"] != "b" || body["last_id"] != "c" {
		t.Fatalf("before_id page = %d %v", code, body)
	}
	code, body = call("before_id=missing")
	if code != 200 || len(body["data"].([]any)) != 0 {
		t.Fatalf("unknown before_id = %d %v", code, body)
	}
	code, body = call("limit=10&after_id=a")
	if code != 200 || len(body["data"].([]any)) != 3 || body["has_more"].(bool) {
		t.Fatalf("untruncated after = %d %v", code, body)
	}
	code, body = call("")
	if code != 200 || len(body["data"].([]any)) != 4 {
		t.Fatalf("default page = %d %v", code, body)
	}

	rec := httptest.NewRecorder()
	writeAnthropicModelList(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil), nil)
	if !strings.Contains(rec.Body.String(), `"first_id":""`) {
		t.Fatalf("empty page = %s", rec.Body.String())
	}
}

func TestReadMultipartModelOversizeAndInvalid(t *testing.T) {
	s := &Server{MaxUploadBytes: 64}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", "a/b:1")
	fw, _ := mw.CreateFormFile("file", "x.bin")
	_, _ = fw.Write(bytes.Repeat([]byte("x"), 256))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	if _, _, fail := s.readMultipartModel(rec, req); fail == nil || fail.Code != "request_too_large" {
		t.Fatalf("oversize = %+v", fail)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader("x"))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	if _, _, fail := s.readMultipartModel(rec, req); fail == nil || fail.Code != "invalid_multipart" {
		t.Fatalf("invalid content type = %+v", fail)
	}
}

func TestRewriteJSONModelReadAndDecodeBranches(t *testing.T) {
	var out bytes.Buffer
	rewriteJSONModel(&errorReader{}, &out, "flashcli-bundle/a:1", false, -1)
	if out.String() != "partial" {
		t.Fatalf("read error output = %q", out.String())
	}
	out.Reset()
	rewriteJSONModel(strings.NewReader("{"), &out, "flashcli-bundle/a:1", false, -1)
	if out.String() != "{" {
		t.Fatalf("invalid JSON output = %q", out.String())
	}
}

type errorReader struct{ sent bool }

func (r *errorReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, errors.New("read failed")
	}
	r.sent = true
	return copy(p, "partial"), nil
}

var _ io.Reader = (*errorReader)(nil)
