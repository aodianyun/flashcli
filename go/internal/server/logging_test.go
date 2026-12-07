package server

import (
	"context"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/host"
)

func TestJobLogsPhasesAndThrottledProgress(t *testing.T) {
	InitLogFile("")
	defer InitLogFile("")
	job := &Job{
		Type:       "preload",
		Ref:        "x/y:1.0.0",
		done:       make(chan struct{}),
		lastLogPct: -1,
	}
	job.emit("weights", "3/7 files  1.5 MiB/s  10%")
	job.emit("weights", "4/7 files  1.6 MiB/s  11%")
	job.emit("weights", "5/7 files  1.7 MiB/s  20%")
	job.emit("runtime", "preparing venv")
	job.finish(nil)

	text := strings.Join(serverLogLines(50), "\n")
	if got := strings.Count(text, "preload x/y:1.0.0 [weights]"); got != 2 {
		t.Fatalf("weights progress logged %d times (want 10%% and 20%% milestones):\n%s", got, text)
	}
	if !strings.Contains(text, "1.5 MiB/s") {
		t.Fatalf("progress milestone lost the transfer rate:\n%s", text)
	}
	if strings.Contains(text, "[weights] 4/7") {
		t.Fatalf("11%% milestone should be throttled:\n%s", text)
	}
	if got := strings.Count(text, "preload x/y:1.0.0 [runtime]"); got != 1 {
		t.Fatalf("runtime phase logged %d times:\n%s", got, text)
	}
	if got := strings.Count(text, "preload x/y:1.0.0 [done]"); got != 1 {
		t.Fatalf("done logged %d times:\n%s", got, text)
	}
}

func TestProgressPercent(t *testing.T) {
	cases := map[string]struct {
		want int
		ok   bool
	}{
		"3/7 files  1.5 MiB/s  10%": {10, true},
		"files  42%":                {42, true},
		"no progress here":          {0, false},
	}
	for msg, c := range cases {
		got, ok := progressPercent(msg)
		if got != c.want || ok != c.ok {
			t.Errorf("progressPercent(%q) = %d,%v want %d,%v", msg, got, ok, c.want, c.ok)
		}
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

func (c *countingSource) Models(context.Context) ([]modelview.Model, error) {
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
