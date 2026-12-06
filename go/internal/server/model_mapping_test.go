package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

func TestGatewayCustomRouteResolvesUpstreamModel(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	refStr := "xym/qwen3:1.0.0"
	var mu sync.Mutex
	var upstreamModel string
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blob, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(blob, &body)
		mu.Lock()
		upstreamModel, _ = body["model"].(string)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"child","ok":true}`)
	}))
	defer child.Close()

	source := &flipSource{ref: refStr}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: child.URL}, gatewayInspect(nil, gpuManifest(t)))
	s.DeviceID = "flc_test"
	s.Catalog = &resolverCatalog{detail: flashhub.Repository{
		Name: "qwen3", Version: "1.0.0",
		Organization: struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}{Name: "xym"},
	}}

	rec, body := call(t, s.Handler(), http.MethodPost, "/v1/custom/echo",
		`{"model":"Qwen/Qwen3-8B","hello":"body"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("custom = %d: %s", rec.Code, rec.Body.String())
	}
	if body["model"] != "Qwen/Qwen3-8B" {
		t.Fatalf("response model = %v", body["model"])
	}
	if got := rec.Header().Get("X-Flashcli-Bundle-Ref"); got != "" {
		t.Fatalf("bundle ref must not leak in a response header: %q", got)
	}
	mu.Lock()
	got := upstreamModel
	mu.Unlock()
	if got != "Qwen/Qwen3-8B" {
		t.Fatalf("child model = %q, want the original upstream id", got)
	}
}

func TestGatewayForwardsRequestedModelToChild(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	refStr := "xym/qwen3:1.0.0"
	var mu sync.Mutex
	var upstreamModel string
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blob, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(blob, &body)
		mu.Lock()
		upstreamModel, _ = body["model"].(string)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"child","choices":[]}`)
	}))
	defer child.Close()

	source := &flipSource{ref: refStr, caps: []string{"openai.chat"}}
	source.ready.Store(true)
	s := gatewayTestServer(t, source, &gatewayLauncher{endpoint: child.URL}, gatewayInspect(source.caps, gpuManifest(t)))
	s.DeviceID = "flc_test"
	s.Catalog = &resolverCatalog{
		detail: flashhub.Repository{
			Name: "qwen3", Version: "1.0.0",
			Organization: struct {
				Name        string `json:"name"`
				DisplayName string `json:"display_name"`
			}{Name: "xym"},
		},
		list: []flashhub.Repository{{
			Name: "qwen3", ModelName: "Qwen/Qwen3-8B", Version: "1.0.0",
			Organization: struct {
				Name        string `json:"name"`
				DisplayName string `json:"display_name"`
			}{Name: "xym"},
		}},
	}

	rec, body := call(t, s.Handler(), http.MethodPost, "/v1/chat/completions",
		`{"model":"Qwen/Qwen3-8B","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat = %d: %s", rec.Code, rec.Body.String())
	}
	if body["model"] != "Qwen/Qwen3-8B" {
		t.Fatalf("response model = %v, want requested upstream id", body["model"])
	}
	if got := rec.Header().Get("X-Flashcli-Bundle-Ref"); got != "" {
		t.Fatalf("bundle ref must not leak in a response header: %q", got)
	}
	mu.Lock()
	got := upstreamModel
	mu.Unlock()
	if got != "Qwen/Qwen3-8B" {
		t.Fatalf("upstream model = %q, want the requested value", got)
	}

	rec, _ = call(t, s.Handler(), http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Qwen/Qwen3-8B") {
		t.Fatalf("models = %d: %s", rec.Code, rec.Body.String())
	}
}
