package modelrun

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProcessHealthReadsAdmissionSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"status":"ok","active_tasks":2,"queue_depth":1,"queue_max":64,`+
			`"gated_routes":[{"method":"POST","path":"/v1/chat/completions"}]}`)
	}))
	defer srv.Close()

	p := &process{
		endpoint: srv.URL,
		client:   &http.Client{Timeout: 2 * time.Second},
	}
	health, err := p.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if health.ActiveTasks != 2 || health.QueueDepth != 1 || health.QueueMax != 64 {
		t.Fatalf("health = %+v", health)
	}
	if len(health.GatedRoutes) != 1 || health.GatedRoutes[0].Method != "POST" {
		t.Fatalf("routes = %+v", health.GatedRoutes)
	}
}

func TestProcessHealthRejectsNonOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	p := &process{endpoint: srv.URL, client: &http.Client{Timeout: time.Second}}
	if _, err := p.Health(context.Background()); err == nil {
		t.Fatal("Health accepted a non-200 response")
	}
}
