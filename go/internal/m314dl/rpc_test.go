package m314dl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRPCClientFlow(t *testing.T) {
	const secret = "tok"
	job := Job{ID: 7, URL: "https://example/model.safetensors", State: "running", Progress: "50.0% | 1/2 segs | 5MiB | 1MiB/s"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			_, _ = w.Write([]byte(`{"status":"ok","running":0,"total":0,"max":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/add":
			var req struct {
				URL  string   `json:"url"`
				Args []string `json:"args"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.URL == "" {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"id":7}`))
		case r.Method == http.MethodGet && r.URL.Path == "/jobs":
			_ = json.NewEncoder(w).Encode([]Job{job})
		case r.Method == http.MethodGet && r.URL.Path == "/jobs/7":
			detail := job
			detail.Log = "file: x\n 50.0% | ..."
			_ = json.NewEncoder(w).Encode(detail)
		case r.Method == http.MethodPost && r.URL.Path == "/jobs/7/stop":
			_, _ = w.Write([]byte(`{"status":"stopping"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{base: srv.URL, secret: secret, http: srv.Client()}
	ctx := context.Background()
	if err := c.Health(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, job.URL, []string{"-o", "x"})
	if err != nil {
		t.Fatal(err)
	}
	if id != 7 {
		t.Fatalf("id = %d", id)
	}
	jobs, err := c.Jobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Progress != job.Progress {
		t.Fatalf("jobs = %+v", jobs)
	}
	detail, err := c.Job(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.Log, "file: x") {
		t.Fatalf("log = %q", detail.Log)
	}
	if err := c.Stop(ctx, 7); err != nil {
		t.Fatal(err)
	}
}

func TestRPCClientRejectsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusBadRequest)
	}))
	defer srv.Close()
	c := &Client{base: srv.URL, secret: "x", http: srv.Client()}
	if _, err := c.Add(context.Background(), "u", nil); err == nil {
		t.Fatal("expected error")
	}
}
