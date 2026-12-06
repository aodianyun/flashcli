package server

import (
	"context"
	"testing"
	"time"
)

// A canceled job is terminal but is not a failure: the desktop shows "已取消"
// and the app state records StateCanceled instead of failed.
func TestJobCancelReportsCanceledState(t *testing.T) {
	m := NewJobManager()
	started := make(chan struct{})
	job := m.Start(context.Background(), "app-install", "xym/demo", func(ctx context.Context, _ func(string, string)) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	<-started
	if !job.Cancel() {
		t.Fatal("Cancel returned false for a running job")
	}
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not finish after cancel")
	}
	if state := job.state(); state != "canceled" {
		t.Fatalf("job state = %q, want canceled", state)
	}
	job.mu.Lock()
	errText := job.Error
	last := job.Events[len(job.Events)-1]
	job.mu.Unlock()
	if errText != "" {
		t.Fatalf("canceled job kept error %q", errText)
	}
	if last.Phase != "canceled" {
		t.Fatalf("last event phase = %q, want canceled", last.Phase)
	}
}

func TestJobFailureStillReportsFailed(t *testing.T) {
	m := NewJobManager()
	job := m.Start(context.Background(), "app-install", "xym/demo", func(context.Context, func(string, string)) error {
		return context.DeadlineExceeded
	})
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not finish")
	}
	if state := job.state(); state != "failed" {
		t.Fatalf("job state = %q, want failed", state)
	}
}
