package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/host"
)

func TestJobLogsOnlyPhaseChanges(t *testing.T) {
	InitLogFile("")
	defer InitLogFile("")
	job := &Job{
		Type: "preload",
		Ref:  "x/y:1.0.0",
		done: make(chan struct{}),
	}
	job.emit("weights", "10%")
	job.emit("weights", "20%")
	job.emit("runtime", "preparing venv")
	job.finish(nil)

	text := strings.Join(serverLogLines(50), "\n")
	if got := strings.Count(text, "preload x/y:1.0.0 [weights]"); got != 1 {
		t.Fatalf("weights phase logged %d times:\n%s", got, text)
	}
	if got := strings.Count(text, "preload x/y:1.0.0 [runtime]"); got != 1 {
		t.Fatalf("runtime phase logged %d times:\n%s", got, text)
	}
	if got := strings.Count(text, "preload x/y:1.0.0 [done]"); got != 1 {
		t.Fatalf("done logged %d times:\n%s", got, text)
	}
	if strings.Contains(text, "10%") || strings.Contains(text, "20%") {
		t.Fatalf("progress detail leaked into the service log:\n%s", text)
	}
}

func TestRequestPanicIsLogged(t *testing.T) {
	InitLogFile("")
	defer InitLogFile("")
	s := &Server{}
	handler := s.logRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic response = %d", rec.Code)
	}
	text := strings.Join(serverLogLines(50), "\n")
	if !strings.Contains(text, "panic GET /api/v1/boom: boom") {
		t.Fatalf("panic was not persisted:\n%s", text)
	}
	if !strings.Contains(text, "logging_test.go") {
		t.Fatalf("panic stack was not persisted:\n%s", text)
	}
}

type countingSource struct {
	models  int
	storage int
}

func (c *countingSource) Models(context.Context) ([]host.Model, error) {
	c.models++
	return nil, nil
}

func (c *countingSource) Storage(context.Context) ([]host.Area, error) {
	c.storage++
	return []host.Area{{Name: "models"}}, nil
}

func TestWSSnapshotsAreCachedUntilInvalidated(t *testing.T) {
	source := &countingSource{}
	s := &Server{Source: source}
	first, firstAt := s.cachedStorageSnapshot(context.Background())
	second, secondAt := s.cachedStorageSnapshot(context.Background())
	if source.storage != 1 || !firstAt.Equal(secondAt) || len(first) != len(second) {
		t.Fatalf("cache miss: calls=%d first=%v second=%v", source.storage, firstAt, secondAt)
	}
	s.invalidateWSSnapshots()
	if _, _ = s.cachedStorageSnapshot(context.Background()); source.storage != 2 {
		t.Fatalf("invalidation did not refresh storage: calls=%d", source.storage)
	}
}
