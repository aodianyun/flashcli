package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
)

func analyticsCall(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var decoded map[string]any
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	}
	return rec, decoded
}

func TestAnalyticsChatRecordingAndQueries(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child","choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":11,"completion_tokens":22,"total_tokens":33,"tok_per_s":50}}`)
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	launcher := &gatewayLauncher{endpoint: child.URL}
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	s.GPUProcesses = func(context.Context) ([]gpu.Process, error) {
		return []gpu.Process{{PID: 1234, Name: "python", MemoryBytes: 4 << 30}}, nil
	}
	h := s.Handler()

	rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions",
		`{"model":"`+refStr+`","messages":[{"role":"user","content":"hello"}]}`,
		map[string]string{"X-Flashcli-App": "chat-ui", "X-Request-Id": "req-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("chat = %d: %s", rec.Code, rec.Body.String())
	}

	rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/requests?limit=10", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("requests = %d: %s", rec.Code, rec.Body.String())
	}
	if got := body["total"]; got != float64(1) {
		t.Fatalf("total = %v: %s", got, rec.Body.String())
	}
	items, _ := body["requests"].([]any)
	if len(items) != 1 {
		t.Fatalf("requests len = %d: %s", len(items), rec.Body.String())
	}
	item := items[0].(map[string]any)
	if item["app"] != "chat-ui" || item["category"] != "qa" || item["model"] != refStr {
		t.Fatalf("record identity = %v", item)
	}
	if item["request_id"] != "req-1" || item["status"] != float64(200) || item["outcome"] != outcomeSuccess {
		t.Fatalf("record status = %v", item)
	}
	if item["input_tokens"] != float64(11) || item["output_tokens"] != float64(22) || item["total_tokens"] != float64(33) {
		t.Fatalf("record tokens = %v", item)
	}
	if item["ttft_ms"].(float64) <= 0 || item["duration_ms"].(float64) <= 0 || item["output_tokens_per_second"].(float64) <= 0 {
		t.Fatalf("record timing = %v", item)
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/summary", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary = %d: %s", rec.Code, rec.Body.String())
	}
	if body["total_input_tokens"] != float64(11) || body["total_output_tokens"] != float64(22) || body["total_tokens"] != float64(33) {
		t.Fatalf("summary total tokens = %s", rec.Body.String())
	}
	if body["today_requests"] != float64(1) || body["today_success_requests"] != float64(1) || body["today_error_requests"] != float64(0) {
		t.Fatalf("summary today counts = %s", rec.Body.String())
	}
	if body["today_input_tokens"] != float64(11) || body["today_output_tokens"] != float64(22) || body["today_total_tokens"] != float64(33) {
		t.Fatalf("summary today tokens = %s", rec.Body.String())
	}
	if body["today_avg_ttft_ms"].(float64) <= 0 || body["today_latest_ttft_ms"].(float64) <= 0 ||
		body["today_avg_output_tokens_per_second"].(float64) <= 0 || body["today_latest_output_tokens_per_second"].(float64) <= 0 {
		t.Fatalf("summary today performance = %s", rec.Body.String())
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/apps?range=today", "", nil)
	if rec.Code != http.StatusOK || body["today_total_tokens"] != float64(33) || body["total_tokens"] != float64(33) {
		t.Fatalf("apps = %d: %s", rec.Code, rec.Body.String())
	}
	apps, _ := body["apps"].([]any)
	if len(apps) != 1 || apps[0].(map[string]any)["app"] != "chat-ui" || apps[0].(map[string]any)["share"] != float64(1) {
		t.Fatalf("apps payload = %s", rec.Body.String())
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/categories?range=today", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("categories = %d: %s", rec.Code, rec.Body.String())
	}
	cats, _ := body["categories"].([]any)
	if len(cats) != 1 || cats[0].(map[string]any)["category"] != "qa" || cats[0].(map[string]any)["tasks"] != float64(1) {
		t.Fatalf("categories payload = %s", rec.Body.String())
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/timeseries?range=today&interval=hour", "", nil)
	if rec.Code != http.StatusOK || body["interval"] != "hour" {
		t.Fatalf("timeseries = %d: %s", rec.Code, rec.Body.String())
	}
	points, _ := body["points"].([]any)
	var trendTotal float64
	for _, raw := range points {
		trendTotal += raw.(map[string]any)["total_tokens"].(float64)
	}
	if trendTotal != 33 {
		t.Fatalf("timeseries total = %v: %s", trendTotal, rec.Body.String())
	}

	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/api/v1/requests?app=chat-ui&category=qa&status=success", http.StatusOK},
		{"/api/v1/requests?app=other", http.StatusOK},
		{"/api/v1/requests?status=error", http.StatusOK},
		{"/api/v1/requests?status=bogus", http.StatusBadRequest},
		{"/api/v1/requests?limit=0", http.StatusBadRequest},
		{"/api/v1/requests?limit=501", http.StatusBadRequest},
		{"/api/v1/requests?offset=-1", http.StatusBadRequest},
	} {
		rec, body := analyticsCall(t, h, http.MethodGet, tc.path, "", nil)
		if rec.Code != tc.status {
			t.Fatalf("%s = %d, want %d: %s", tc.path, rec.Code, tc.status, rec.Body.String())
		}
		if tc.path == "/api/v1/requests?app=other" && body["total"] != float64(0) {
			t.Fatalf("app filter total = %s", rec.Body.String())
		}
		if tc.path == "/api/v1/requests?status=error" && body["total"] != float64(0) {
			t.Fatalf("error filter total = %s", rec.Body.String())
		}
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/models", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d: %s", rec.Code, rec.Body.String())
	}
	loaded, _ := body["loaded"].([]any)
	if len(loaded) != 1 {
		t.Fatalf("loaded = %s", rec.Body.String())
	}
	inst := loaded[0].(map[string]any)
	if inst["vram_bytes"] != float64(4<<30) {
		t.Fatalf("loaded vram_bytes = %v", inst["vram_bytes"])
	}
	if inst["output_tokens_per_second"].(float64) <= 0 {
		t.Fatalf("loaded output_tokens_per_second = %v", inst["output_tokens_per_second"])
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/scheduler", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("scheduler = %d: %s", rec.Code, rec.Body.String())
	}
	reservations, _ := body["reservations"].([]any)
	if len(reservations) == 0 || reservations[0].(map[string]any)["vram_bytes"] != float64(4<<30) {
		t.Fatalf("scheduler reservations = %s", rec.Body.String())
	}
}

func TestAnalyticsStreamingTTFTAndCategories(t *testing.T) {
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		time.Sleep(15 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(15 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":10,\"total_tokens\":15}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer child.Close()

	refStr := "flashcli-bundle/demo:1.0.0"
	launcher := &gatewayLauncher{endpoint: child.URL}
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	h := s.Handler()

	codeBody := `{"model":"` + refStr + `","stream":true,"messages":[{"role":"user","content":"write code:\n` + "```go\\nfunc main() {}\\n```" + `"}]}`
	rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", codeBody,
		map[string]string{"X-Flashcli-App": "vscode"})
	if rec.Code != http.StatusOK {
		t.Fatalf("stream chat = %d: %s", rec.Code, rec.Body.String())
	}
	rec, _ = analyticsCall(t, h, http.MethodPost, "/v1/chat/completions", codeBody,
		map[string]string{"X-Flashcli-App": "vscode", "X-Flashcli-Category": "qa"})
	if rec.Code != http.StatusOK {
		t.Fatalf("override chat = %d: %s", rec.Code, rec.Body.String())
	}

	rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/requests?limit=10", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("requests = %d: %s", rec.Code, rec.Body.String())
	}
	items, _ := body["requests"].([]any)
	if len(items) != 2 {
		t.Fatalf("requests len = %d: %s", len(items), rec.Body.String())
	}
	newest := items[0].(map[string]any)
	oldest := items[1].(map[string]any)
	if newest["category"] != "qa" || oldest["category"] != "coding" {
		t.Fatalf("categories = newest %v, oldest %v", newest["category"], oldest["category"])
	}
	if oldest["stream"] != true || oldest["input_tokens"] != float64(5) || oldest["output_tokens"] != float64(10) || oldest["total_tokens"] != float64(15) {
		t.Fatalf("stream record = %v", oldest)
	}
	if oldest["ttft_ms"].(float64) <= 0 || oldest["duration_ms"].(float64) < oldest["ttft_ms"].(float64) {
		t.Fatalf("stream timing = %v", oldest)
	}
	if oldest["output_tokens_per_second"].(float64) <= 0 {
		t.Fatalf("stream speed = %v", oldest)
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/categories?range=today", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("categories = %d: %s", rec.Code, rec.Body.String())
	}
	cats, _ := body["categories"].([]any)
	if len(cats) != 2 || body["total_requests"] != float64(2) {
		t.Fatalf("categories payload = %s", rec.Body.String())
	}
	shares := map[string]float64{}
	for _, raw := range cats {
		item := raw.(map[string]any)
		shares[item["category"].(string)] = item["request_share"].(float64)
	}
	if shares["qa"] != 0.5 || shares["coding"] != 0.5 {
		t.Fatalf("category shares = %v", shares)
	}
}

func TestAnalyticsRecordsGatewayFailureAndUserAgentApp(t *testing.T) {
	refStr := "flashcli-bundle/demo:1.0.0"
	launcher := &gatewayLauncher{endpoint: "http://127.0.0.1:1"}
	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
	h := s.Handler()

	rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/embeddings",
		`{"model":"`+refStr+`","input":"hello"}`, map[string]string{"User-Agent": "curl/8.5.0"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("embeddings = %d: %s", rec.Code, rec.Body.String())
	}
	rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/requests?limit=5", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("requests = %d: %s", rec.Code, rec.Body.String())
	}
	items, _ := body["requests"].([]any)
	if len(items) != 1 {
		t.Fatalf("requests len = %d: %s", len(items), rec.Body.String())
	}
	item := items[0].(map[string]any)
	if item["status"] != float64(400) {
		t.Fatalf("failure status = %v", item)
	}
	if item["outcome"] != outcomeRejected {
		t.Fatalf("failure outcome = %v, want %s", item["outcome"], outcomeRejected)
	}
	if item["category"] != "embedding" || item["app"] != "curl" || item["model"] != refStr {
		t.Fatalf("failure identity = %v", item)
	}
	if msg, _ := item["error"].(string); !strings.Contains(msg, "does not declare") {
		t.Fatalf("failure error = %q", msg)
	}
}

func TestCategoryForPath(t *testing.T) {
	cases := map[string]string{
		"/v1/chat/completions":        "qa",
		"/v1/messages":                "qa",
		"/v1/audio/transcriptions":    "asr",
		"/v1/audio/speech":            "tts",
		"/v1/audio/translations":      "translation",
		"/v1/embeddings":              "embedding",
		"/v1/images/generations":      "image",
		"/v1/videos":                  "video",
		"/v1/videos/abc/content":      "video",
		"/v1/audios":                  "audio",
		"/v1/music":                   "music",
		"/v1/realtime":                "realtime",
		"/v1/ocr":                     "ocr",
		"/v1/audio/separations":       "audio",
		"/v1/video/erase":             "video",
		"/v1/custom/unknown-endpoint": "other",
	}
	for path, want := range cases {
		if got := categoryForPath(path); got != want {
			t.Errorf("categoryForPath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestOutcomesByTaskResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "analytics.db")
	s := &Server{AnalyticsPath: path}
	t.Cleanup(s.closeAnalytics)
	store := s.analytics()
	if store == nil {
		t.Fatal("analytics store is nil")
	}
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	withinToday := func(fraction float64) time.Time {
		return dayStart.Add(time.Duration(float64(now.Sub(dayStart)) * fraction))
	}
	records := []struct {
		at  time.Time
		rec RequestRecord
	}{
		{withinToday(0.10), RequestRecord{Status: 200, Outcome: outcomeSuccess, DurationMs: 100}},
		{withinToday(0.30), RequestRecord{Status: 200, Outcome: outcomeSuccess, DurationMs: 300}},
		{withinToday(0.45), RequestRecord{Status: 400, Outcome: outcomeRejected, DurationMs: 10}},
		{withinToday(0.65), RequestRecord{Status: 504, Outcome: outcomeNoResponse, DurationMs: 2000}},
		{withinToday(0.85), RequestRecord{Status: 500, Outcome: outcomeFailed, DurationMs: 500}},
		{now.Add(-24 * time.Hour), RequestRecord{Status: 200, Outcome: outcomeSuccess, DurationMs: 50}},
	}
	for _, item := range records {
		if err := store.Record(context.Background(), item.rec, item.at); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	h := s.Handler()
	rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/outcomes", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("outcomes = %d: %s", rec.Code, rec.Body.String())
	}
	if body["range"] != "today" || body["total_requests"] != float64(5) || body["avg_duration_ms"] != float64(582) {
		t.Fatalf("outcomes summary = %s", rec.Body.String())
	}
	items, _ := body["outcomes"].([]any)
	if len(items) != 4 {
		t.Fatalf("outcomes len = %d: %s", len(items), rec.Body.String())
	}
	type expectedOutcome struct {
		outcome string
		label   string
		tasks   float64
		share   float64
		avg     float64
	}
	want := []expectedOutcome{
		{outcomeSuccess, "成功", 2, 0.4, 200},
		{outcomeRejected, "未采用", 1, 0.2, 10},
		{outcomeNoResponse, "未回传", 1, 0.2, 2000},
		{outcomeFailed, "失败", 1, 0.2, 500},
	}
	for i, w := range want {
		item := items[i].(map[string]any)
		if item["outcome"] != w.outcome || item["label"] != w.label ||
			item["requests"] != w.tasks || item["share"] != w.share || item["avg_duration_ms"] != w.avg {
			t.Fatalf("outcome[%d] = %v, want %+v", i, item, w)
		}
	}

	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/outcomes?range=7d", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("outcomes 7d = %d: %s", rec.Code, rec.Body.String())
	}
	if body["range"] != "7d" || body["total_requests"] != float64(6) || body["avg_duration_ms"] != float64(493.333) {
		t.Fatalf("outcomes 7d summary = %s", rec.Body.String())
	}
	items, _ = body["outcomes"].([]any)
	success := items[0].(map[string]any)
	if success["requests"] != float64(3) || success["share"] != float64(0.5) || success["avg_duration_ms"] != float64(150) {
		t.Fatalf("outcomes 7d success = %v", success)
	}

	rec, _ = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/outcomes?range=nope", "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("outcomes invalid range = %d, want 400", rec.Code)
	}
}

func TestAnalyticsTaskOutcomeCapture(t *testing.T) {
	refStr := "flashcli-bundle/demo:1.0.0"
	tests := []struct {
		name       string
		endpoint   func(t *testing.T) string
		wantStatus int
		want       string
	}{
		{
			name: "downstream failure",
			endpoint: func(t *testing.T) string {
				child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
				}))
				t.Cleanup(child.Close)
				return child.URL
			},
			wantStatus: http.StatusInternalServerError,
			want:       outcomeFailed,
		},
		{
			name: "no response",
			endpoint: func(t *testing.T) string {
				return "http://127.0.0.1:1"
			},
			wantStatus: http.StatusBadGateway,
			want:       outcomeNoResponse,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			launcher := &gatewayLauncher{endpoint: tc.endpoint(t)}
			source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
			source.ready.Store(true)
			s := gatewayTestServer(t, source, launcher, gatewayInspect(source.caps, gpuManifest(t)))
			h := s.Handler()
			rec, _ := analyticsCall(t, h, http.MethodPost, "/v1/chat/completions",
				`{"model":"`+refStr+`","messages":[{"role":"user","content":"hello"}]}`, nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("chat = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			rec, body := analyticsCall(t, h, http.MethodGet, "/api/v1/requests?limit=5", "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("requests = %d: %s", rec.Code, rec.Body.String())
			}
			items, _ := body["requests"].([]any)
			if len(items) != 1 {
				t.Fatalf("requests len = %d: %s", len(items), rec.Body.String())
			}
			if got := items[0].(map[string]any)["outcome"]; got != tc.want {
				t.Fatalf("outcome = %v, want %s", got, tc.want)
			}
			rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/metrics/outcomes", "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("outcomes = %d: %s", rec.Code, rec.Body.String())
			}
			if body["total_requests"] != float64(1) {
				t.Fatalf("outcomes = %s", rec.Body.String())
			}
			matched := false
			for _, raw := range body["outcomes"].([]any) {
				item := raw.(map[string]any)
				if item["outcome"] == tc.want && item["requests"] == float64(1) && item["share"] == float64(1) {
					matched = true
				}
			}
			if !matched {
				t.Fatalf("outcomes missing %s = %s", tc.want, rec.Body.String())
			}
		})
	}
}

func TestAnalyticsStoreRangeQueriesAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "analytics.db")
	s := &Server{AnalyticsPath: path}
	store := s.analytics()
	if store == nil {
		t.Fatal("analytics store is nil")
	}
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	records := []struct {
		at  time.Time
		rec RequestRecord
	}{
		{now.Add(-2 * time.Hour), RequestRecord{
			App: "app-a", Model: "m1", Category: "qa", Status: 200, InputTokens: 10, OutputTokens: 20,
			TotalTokens: 30, TTFTMs: 100, DurationMs: 1000, OutputTokensPerSecond: 22.2,
		}},
		{now.Add(-30 * time.Minute), RequestRecord{
			App: "app-b", Model: "m2", Category: "coding", Status: 500, Error: "boom",
			InputTokens: 5, TotalTokens: 5, TTFTMs: 50, DurationMs: 200,
		}},
		{now.Add(-24 * time.Hour), RequestRecord{
			App: "app-a", Model: "m1", Category: "asr", Status: 200, DurationMs: 300,
		}},
	}
	for _, item := range records {
		if err := store.Record(context.Background(), item.rec, item.at); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	today := analyticsRange{
		From:  time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()),
		To:    now,
		Label: "today",
	}
	summary, err := store.Summary(context.Background(), now)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.TotalInputTokens != 15 || summary.TotalOutputTokens != 20 || summary.TotalTokens != 35 {
		t.Fatalf("summary total tokens = %+v", summary)
	}
	if summary.TodayRequests != 2 || summary.TodaySuccessRequests != 1 || summary.TodayErrorRequests != 1 {
		t.Fatalf("summary today counts = %+v", summary)
	}
	if summary.TodayInputTokens != 15 || summary.TodayOutputTokens != 20 || summary.TodayTotalTokens != 35 {
		t.Fatalf("summary today tokens = %+v", summary)
	}
	if summary.TodayAvgTTFTMs != 75 || summary.TodayLatestTTFTMs != 50 {
		t.Fatalf("summary today ttft = %+v", summary)
	}
	if summary.TodayAvgOutputTokensPerSecond != 22.2 || summary.TodayLatestOutputTokensPerSecond != 22.2 {
		t.Fatalf("summary today speed = %+v", summary)
	}

	apps, err := store.Apps(context.Background(), today, now)
	if err != nil {
		t.Fatalf("Apps: %v", err)
	}
	if apps.TodayTotalTokens != 35 || apps.TotalTokens != 35 || apps.TotalRequests != 2 || len(apps.Apps) != 2 {
		t.Fatalf("apps = %+v", apps)
	}
	if apps.Apps[0].App != "app-a" || apps.Apps[0].TotalTokens != 30 || apps.Apps[0].TokenShare != round3(30.0/35.0) {
		t.Fatalf("apps order/share = %+v", apps.Apps)
	}

	cats, err := store.Categories(context.Background(), today)
	if err != nil {
		t.Fatalf("Categories: %v", err)
	}
	if cats.TotalRequests != 2 || len(cats.Categories) != 2 {
		t.Fatalf("categories = %+v", cats)
	}
	for _, cat := range cats.Categories {
		if cat.Tasks != 1 || cat.RequestShare != 0.5 {
			t.Fatalf("category = %+v", cat)
		}
	}

	points, interval, err := store.Timeseries(context.Background(), analyticsRange{
		From: now.Add(-35 * time.Minute), To: now, Label: "custom",
	}, "minute", now)
	if err != nil {
		t.Fatalf("Timeseries minute: %v", err)
	}
	if interval != "minute" || len(points) < 35 {
		t.Fatalf("minute interval=%s points=%d", interval, len(points))
	}
	var minuteRequests, minuteTokens int64
	for _, pt := range points {
		minuteRequests += pt.Requests
		minuteTokens += pt.TotalTokens
	}
	if minuteRequests != 1 || minuteTokens != 5 {
		t.Fatalf("minute series requests=%d tokens=%d", minuteRequests, minuteTokens)
	}

	points, interval, err = store.Timeseries(context.Background(), analyticsRange{
		From: now.Add(-25 * time.Hour), To: now, Label: "custom",
	}, "day", now)
	if err != nil {
		t.Fatalf("Timeseries day: %v", err)
	}
	if interval != "day" || len(points) != 2 {
		t.Fatalf("day interval=%s points=%d", interval, len(points))
	}
	var dayRequests int64
	for _, pt := range points {
		dayRequests += pt.Requests
	}
	if dayRequests != 3 {
		t.Fatalf("day series requests = %d", dayRequests)
	}

	allPoints, interval, err := store.Timeseries(context.Background(), analyticsRange{
		From: time.Unix(0, 0), To: now, Label: "all",
	}, "", now)
	if err != nil {
		t.Fatalf("Timeseries all: %v", err)
	}
	if interval != "day" || len(allPoints) < 2 {
		t.Fatalf("all interval=%s points=%d", interval, len(allPoints))
	}

	list, err := store.ListRequests(context.Background(), requestFilter{Limit: 10})
	if err != nil || list.Total != 3 || len(list.Requests) != 3 {
		t.Fatalf("ListRequests all = %+v err=%v", list, err)
	}
	if list.Requests[0].Status != 500 || list.Requests[0].Error != "boom" {
		t.Fatalf("latest record = %+v", list.Requests[0])
	}
	if list.Requests[0].App != "app-b" || list.Requests[0].Category != "coding" {
		t.Fatalf("latest identity = %+v", list.Requests[0])
	}

	list, err = store.ListRequests(context.Background(), requestFilter{App: "app-a", Limit: 1, Offset: 1})
	if err != nil || list.Total != 2 || len(list.Requests) != 1 {
		t.Fatalf("ListRequests paged = %+v err=%v", list, err)
	}
	list, err = store.ListRequests(context.Background(), requestFilter{Status: "error", Limit: 10})
	if err != nil || list.Total != 1 {
		t.Fatalf("ListRequests error = %+v err=%v", list, err)
	}
	list, err = store.ListRequests(context.Background(), requestFilter{Status: "500", Limit: 10})
	if err != nil || list.Total != 1 {
		t.Fatalf("ListRequests status=500 = %+v err=%v", list, err)
	}

	if err := s.analyticsDB.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s.analyticsDB = nil
	s2 := &Server{AnalyticsPath: path}
	t.Cleanup(s2.closeAnalytics)
	reopened, err := s2.analytics().Summary(context.Background(), now)
	if err != nil {
		t.Fatalf("reopened Summary: %v", err)
	}
	if reopened.TodayRequests != 2 || reopened.TotalTokens != 35 {
		t.Fatalf("reopened summary = %+v", reopened)
	}

	h := s2.Handler()
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/v1/metrics/timeseries?range=nope", http.StatusBadRequest},
		{"/api/v1/metrics/timeseries?range=30d&interval=minute", http.StatusBadRequest},
		{"/api/v1/metrics/timeseries?interval=week", http.StatusBadRequest},
		{"/api/v1/requests?from=not-a-time", http.StatusBadRequest},
		{"/api/v1/requests?status=bogus", http.StatusBadRequest},
		{"/api/v1/requests?from=2026-12-24T12:00:00Z&to=2026-12-24T11:00:00Z", http.StatusBadRequest},
	} {
		rec, _ := analyticsCall(t, h, http.MethodGet, tc.path, "", nil)
		if rec.Code != tc.code {
			t.Fatalf("%s = %d, want %d: %s", tc.path, rec.Code, tc.code, rec.Body.String())
		}
	}
}

func TestSystemIncludesDiskUsage(t *testing.T) {
	s := newFlowServer(t, &staticLauncher{endpoint: "http://127.0.0.1:1"})
	rec, body := call(t, s.Handler(), http.MethodGet, "/api/v1/system", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("system = %d: %s", rec.Code, rec.Body.String())
	}
	disk, ok := body["disk"].(map[string]any)
	if !ok {
		t.Fatalf("system missing disk: %s", rec.Body.String())
	}
	total, _ := disk["total_bytes"].(float64)
	used, _ := disk["used_bytes"].(float64)
	free, _ := disk["free_bytes"].(float64)
	pct, _ := disk["used_pct"].(float64)
	if total <= 0 || used < 0 || free < 0 || pct < 0 || pct > 100 {
		t.Fatalf("disk payload = %v", disk)
	}
	if disk["path"] == "" {
		t.Fatalf("disk path missing: %v", disk)
	}
}

func TestOpenAPIDocumentsAnalyticsEndpoints(t *testing.T) {
	doc := string(openapiDoc)
	for _, path := range []string{
		"/api/v1/metrics/summary",
		"/api/v1/metrics/timeseries",
		"/api/v1/metrics/apps",
		"/api/v1/metrics/categories",
		"/api/v1/metrics/outcomes",
		"/api/v1/requests",
	} {
		if !strings.Contains(doc, "\n  "+path+":") {
			t.Errorf("openapi.yaml is missing path %s", path)
		}
	}
	for _, field := range []string{
		"vram_bytes",
		"output_tokens_per_second",
		"today_total_tokens",
		"output_tokens_per_second",
		"disk:",
		"avg_ttft_ms",
		"X-Flashcli-App",
		"X-Flashcli-Category",
	} {
		if !strings.Contains(doc, field) {
			t.Errorf("openapi.yaml is missing %q", field)
		}
	}
}
