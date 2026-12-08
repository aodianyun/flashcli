package server

import (
	"context"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
)

func TestInferenceQueueWaitsForSlot(t *testing.T) {
	q := newInferenceQueues(4)
	ctx := context.Background()
	release, fail := q.acquire(ctx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0")
	if fail != nil {
		t.Fatal(fail)
	}

	acquired := make(chan func(), 1)
	failed := make(chan *gatewayFailure, 1)
	go func() {
		release2, fail := q.acquire(ctx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0")
		if fail != nil {
			failed <- fail
			return
		}
		acquired <- release2
	}()

	select {
	case <-acquired:
		t.Fatal("second request acquired while the only slot was held")
	case fail := <-failed:
		t.Fatalf("second request failed instead of waiting: %v", fail)
	case <-time.After(100 * time.Millisecond):
	}

	release()
	select {
	case release2 := <-acquired:
		release2()
	case fail := <-failed:
		t.Fatalf("queued request failed: %v", fail)
	case <-time.After(time.Second):
		t.Fatal("queued request did not acquire the released slot")
	}
}

func TestInferenceQueueFull(t *testing.T) {
	q := newInferenceQueues(2)
	ctx := context.Background()
	release, fail := q.acquire(ctx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0")
	if fail != nil {
		t.Fatal(fail)
	}
	defer release()

	// Two waiters fill the queue; the third request is rejected immediately.
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	for i := 0; i < 2; i++ {
		go func() { _, _ = q.acquire(waitCtx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0") }()
	}
	deadline := time.Now().Add(time.Second)
	for {
		q.mu.Lock()
		waiters := q.waiters
		q.mu.Unlock()
		if waiters >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	waiters := q.waiters
	q.mu.Unlock()
	if waiters != 2 {
		t.Fatalf("waiters = %d", waiters)
	}
	if _, fail := q.acquire(ctx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0"); fail == nil || fail.Code != "queue_full" {
		t.Fatalf("queue full = %+v", fail)
	}
}

func TestInferenceQueueCancelReleasesWaiter(t *testing.T) {
	q := newInferenceQueues(4)
	release, fail := q.acquire(context.Background(), "xym/demo:1.0.0", 1, "xym/demo:1.0.0")
	if fail != nil {
		t.Fatal(fail)
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan *gatewayFailure, 1)
	go func() {
		_, fail := q.acquire(ctx, "xym/demo:1.0.0", 1, "xym/demo:1.0.0")
		result <- fail
	}()
	deadline := time.Now().Add(time.Second)
	for {
		q.mu.Lock()
		waiters := q.waiters
		q.mu.Unlock()
		if waiters >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case fail := <-result:
		if fail == nil || fail.Status != 499 {
			t.Fatalf("cancel = %+v", fail)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled waiter did not return")
	}
	q.mu.Lock()
	waiters := q.waiters
	q.mu.Unlock()
	if waiters != 0 {
		t.Fatalf("waiters = %d", waiters)
	}
}

func TestInferenceConcurrencyOnlyGatesPythonEngine(t *testing.T) {
	engine := placementManifest(t, []string{"sm89-cu124-linux-x86_64-py312"}, nil)
	if got := inferenceConcurrency(engine, ""); got != 1 {
		t.Fatalf("engine concurrency = %d", got)
	}

	script := &manifest.Manifest{EntryServe: &manifest.EntrySpec{Kind: "python", Mode: "script"}}
	if got := inferenceConcurrency(script, ""); got != 0 {
		t.Fatalf("script concurrency = %d", got)
	}
	native := &manifest.Manifest{EntryServe: &manifest.EntrySpec{Kind: "native-exec"}}
	if got := inferenceConcurrency(native, ""); got != 0 {
		t.Fatalf("native concurrency = %d", got)
	}
}
