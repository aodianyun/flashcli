package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/host"
)

type stagedPullPuller struct {
	mu       sync.Mutex
	calls    int
	fail     bool
	started  chan struct{}
	release  chan struct{}
	progress host.PullEvent
}

func (p *stagedPullPuller) Pull(ctx context.Context, ref string, opts host.PullOptions) (host.PullResult, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	fail := p.fail
	p.mu.Unlock()
	if opts.Progress != nil {
		ev := p.progress
		ev.Ref = ref
		opts.Progress(ev)
	}
	if call == 1 && fail {
		return host.PullResult{}, errors.New("network down while downloading")
	}
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		default:
		}
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return host.PullResult{}, ctx.Err()
		}
	}
	if opts.Progress != nil {
		opts.Progress(host.PullEvent{
			Phase: "weights", Message: "2/2 files  100%  done", Ref: ref,
			CompletedBytes: 2048, TotalBytes: 2048, FilesDone: 2, FilesTotal: 2, Source: p.progress.Source,
		})
	}
	return host.PullResult{BundleRoot: "/tmp/bundle", Checkpoint: "/tmp/weights"}, nil
}

func (p *stagedPullPuller) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestJobProgressListFilterPaginationAndRetry(t *testing.T) {
	puller := &stagedPullPuller{
		fail:    true,
		started: make(chan struct{}, 4),
		release: make(chan struct{}),
		progress: host.PullEvent{
			Phase: "weights", Message: "1/2 files  5.0 MiB/s",
			CompletedBytes: 1024, TotalBytes: 0, FilesDone: 1, FilesTotal: 2, SpeedBPS: 5 << 20,
			Source: "modelscope",
		},
	}
	s := newPreloadServer(t, puller)
	s.Jobs.SetRetention(60 * time.Second)
	h := s.Handler()

	rec, body := call(t, h, http.MethodPost, "/api/v1/models/preload", `{"model":"xym/demo:1.0.0"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preload = %d: %s", rec.Code, rec.Body.String())
	}
	first := body["job_id"].(string)
	if state := waitJobState(t, s.Jobs, first); state != "failed" {
		t.Fatalf("first job state = %s", state)
	}

	// Unknown total size must stay null; completed bytes and source are real.
	rec, detail := call(t, h, http.MethodGet, "/api/v1/jobs/"+first, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("job detail = %d: %s", rec.Code, rec.Body.String())
	}
	if detail["phase"] != "failed" || detail["completed_bytes"] != float64(1024) || detail["total_bytes"] != nil {
		t.Fatalf("job progress = %s", rec.Body.String())
	}
	if detail["percent"] != nil {
		t.Fatalf("unknown total fabricated percent: %s", rec.Body.String())
	}
	if detail["source"] != "modelscope" || detail["retryable"] != true || detail["error_code"] != "network_error" {
		t.Fatalf("job retry/source metadata = %s", rec.Body.String())
	}
	if detail["pause_supported"] != false || detail["resume_supported"] != true || detail["shared_cancel_supported"] != true {
		t.Fatalf("job lifecycle flags = %s", rec.Body.String())
	}

	// List with state/type/model filters, pagination and declared capabilities.
	rec, list := call(t, h, http.MethodGet, "/api/v1/jobs?state=failed&type=preload&model=xym/demo:1.0.0&limit=1&offset=0", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("job list = %d: %s", rec.Code, rec.Body.String())
	}
	if list["total"] != float64(1) || list["limit"] != float64(1) || list["offset"] != float64(0) ||
		list["retention_seconds"] != float64(60) {
		t.Fatalf("job list page = %s", rec.Body.String())
	}
	caps, _ := list["capabilities"].(map[string]any)
	if caps == nil || caps["pause"] != false || caps["resume"] != true || caps["shared_cancel"] != true {
		t.Fatalf("job list capabilities = %s", rec.Body.String())
	}
	jobs, _ := list["jobs"].([]any)
	if len(jobs) != 1 || jobs[0].(map[string]any)["id"] != first {
		t.Fatalf("job list jobs = %s", rec.Body.String())
	}
	rec, empty := call(t, h, http.MethodGet, "/api/v1/jobs?state=done", "")
	if rec.Code != http.StatusOK || empty["total"] != float64(0) {
		t.Fatalf("state filter done = %d: %s", rec.Code, rec.Body.String())
	}
	rec, empty = call(t, h, http.MethodGet, "/api/v1/jobs?offset=5", "")
	if rec.Code != http.StatusOK || empty["total"] != float64(1) {
		t.Fatalf("pagination offset = %d: %s", rec.Code, rec.Body.String())
	}
	if rec, _ := call(t, h, http.MethodGet, "/api/v1/jobs?limit=0", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit = %d, want 400", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodGet, "/api/v1/jobs?offset=-1", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid offset = %d, want 400", rec.Code)
	}

	// Retry starts one replacement job; retrying while it is active returns the
	// same job id and never calls Pull a second time for the same download.
	rec, retry := call(t, h, http.MethodPost, "/api/v1/jobs/"+first+"/retry", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retry = %d: %s", rec.Code, rec.Body.String())
	}
	second := retry["job_id"].(string)
	if second == "" || second == first {
		t.Fatalf("retry job id = %v", retry)
	}
	select {
	case <-puller.started:
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not start pulling")
	}
	rec, again := call(t, h, http.MethodPost, "/api/v1/jobs/"+first+"/retry", "")
	if rec.Code != http.StatusAccepted || again["job_id"] != second || again["reused"] != true {
		t.Fatalf("duplicate retry = %d: %s", rec.Code, rec.Body.String())
	}
	rec, again = call(t, h, http.MethodPost, "/api/v1/jobs/"+second+"/retry", "")
	if rec.Code != http.StatusAccepted || again["job_id"] != second || again["reused"] != true {
		t.Fatalf("running retry = %d: %s", rec.Code, rec.Body.String())
	}
	if got := puller.callCount(); got != 2 {
		t.Fatalf("Pull calls = %d, want 2 (initial failure + one retry)", got)
	}

	close(puller.release)
	if state := waitJobState(t, s.Jobs, second); state != "done" {
		t.Fatalf("retry job state = %s", state)
	}
	rec, done := call(t, h, http.MethodGet, "/api/v1/jobs/"+second, "")
	if rec.Code != http.StatusOK || done["total_bytes"] != float64(2048) || done["percent"] != float64(100) ||
		done["source"] != "modelscope" || done["retryable"] != false {
		t.Fatalf("completed retry job = %d: %s", rec.Code, rec.Body.String())
	}
	// A completed job is not retryable.
	rec, _ = call(t, h, http.MethodPost, "/api/v1/jobs/"+second+"/retry", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("retry completed job = %d, want 409", rec.Code)
	}
}

func TestJobRetentionPrunesFinishedJobsOnly(t *testing.T) {
	m := NewJobManager()
	m.SetRetention(40 * time.Millisecond)
	started := make(chan struct{})
	block := m.Start(context.Background(), "preload", "xym/long:1.0.0", func(ctx context.Context, _ func(string, string)) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	<-started
	quick := m.Start(context.Background(), "preload", "xym/quick:1.0.0", func(context.Context, func(string, string)) error {
		return nil
	})
	select {
	case <-quick.done:
	case <-time.After(2 * time.Second):
		t.Fatal("quick job did not finish")
	}
	time.Sleep(80 * time.Millisecond)
	if _, ok := m.Get(quick.ID); ok {
		t.Fatal("expired finished job was not pruned")
	}
	if _, ok := m.Get(block.ID); !ok {
		t.Fatal("running job was pruned")
	}
	if list := m.List(JobFilter{}); list.Total != 1 || list.Jobs[0].ID != block.ID {
		t.Fatalf("list after prune = %+v", list)
	}
	block.Cancel()
	select {
	case <-block.done:
	case <-time.After(2 * time.Second):
		t.Fatal("running job did not cancel")
	}
}
