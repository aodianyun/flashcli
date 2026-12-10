package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// stuckServe never reports healthy, even after its context is cancelled. It
// models a loader wedged inside a native runtime: the manager's readiness loop
// can only return once Healthy does, so nothing unwinds on cancel.
type stuckServe struct {
	fakeServe
	release chan struct{}
}

func (s *stuckServe) Healthy(context.Context) error {
	<-s.release
	return nil
}

type stuckLauncher struct {
	mu      sync.Mutex
	procs   []*stuckServe
	release chan struct{}
}

func (l *stuckLauncher) Start(_ context.Context, ref string, port int) (ServeProcess, error) {
	return l.StartWithOptions(context.Background(), ref, LoadOptions{Port: port})
}

func (l *stuckLauncher) StartWithOptions(context.Context, string, LoadOptions) (ServeProcess, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := &stuckServe{
		fakeServe: fakeServe{ref: "stuck", endpoint: "http://127.0.0.1:1"},
		release:   l.release,
	}
	l.procs = append(l.procs, p)
	return p, nil
}

// A start past its deadline must stop holding the ref: the incident left a 15 GB
// model "starting" for 27 minutes because nothing reaped that state.
func TestSchedulerCancelsOverdueStart(t *testing.T) {
	oldGrace := startDeadlineGrace
	startDeadlineGrace = 20 * time.Millisecond
	t.Cleanup(func() { startDeadlineGrace = oldGrace })

	ref := "xym/stuck:1.0.0"
	var mu sync.Mutex
	var events []string
	launcher := &stuckLauncher{release: make(chan struct{})}
	s := newSchedulerWith(t, launcher,
		map[string]*manifest.Manifest{ref: vramManifest(t, 1024)},
		func(context.Context) DeviceInventory { return singleGPUInventory(8 << 30) },
		SchedulerOptions{
			StartTimeout:        50 * time.Millisecond,
			QueueTimeoutSeconds: 1,
			Notify: func(event string, _ map[string]any) {
				mu.Lock()
				events = append(events, event)
				mu.Unlock()
			},
		})

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := s.Acquire(ctx, ref); err == nil {
		t.Fatal("acquire on a wedged start must time out")
	}
	if _, ok := s.States()[ref]; !ok {
		t.Fatal("resident should still be starting before the deadline")
	}

	waitUntil(t, 3*time.Second, "overdue start reaped", func() bool {
		s.reap()
		_, ok := s.States()[ref]
		return !ok
	})
	mu.Lock()
	sawTimeout := false
	for _, e := range events {
		if e == "resident_start_timeout" {
			sawTimeout = true
		}
	}
	mu.Unlock()
	if !sawTimeout {
		t.Fatalf("events = %v, want resident_start_timeout", events)
	}

	// The detached ref must be usable again instead of blocking on the dead call.
	started := time.Now()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	if _, err := s.Acquire(ctx2, ref); err == nil {
		t.Fatal("acquire should not succeed while the loader is wedged")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("acquire hung for %s on the detached start", elapsed)
	}
}

// Close must stop every resident and report what happened; the shutdown path
// relies on it before the process exits.
func TestManagerCloseWithCountStopsResidents(t *testing.T) {
	l := &fakeLauncher{}
	m := NewManagerWithOptions(l, ManagerOptions{Inspect: fakeInspect})
	for _, ref := range []string{"xym/a:1", "xym/b:1"} {
		if _, err := m.Load(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
	}
	stopped, failed := m.CloseWithCount(context.Background())
	if stopped != 2 || failed != 0 {
		t.Fatalf("stopped=%d failed=%d, want 2/0", stopped, failed)
	}
	for _, p := range l.procs {
		if !p.stopped {
			t.Fatal("resident process was not stopped")
		}
	}
	if got := len(m.List()); got != 0 {
		t.Fatalf("residents left after Close = %d", got)
	}
}

// Run must stop the model children itself and record the shutdown instead of
// returning while they are still alive (they used to be SIGKILLed by systemd).
func TestRunStopsResidentsBeforeReturning(t *testing.T) {
	l := &fakeLauncher{}
	s := newFlowServer(t, l)
	s.Addr = "127.0.0.1:0"
	if _, err := s.Manager.Load(context.Background(), "xym/demo:1.0.0"); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(paths.Home(), "logs", "flashserver.log")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	waitUntil(t, 5*time.Second, "listener", func() bool {
		blob, _ := os.ReadFile(logPath)
		return strings.Contains(string(blob), "listening on http://")
	})
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v, want a clean stop", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if !l.procs[0].stopped {
		t.Fatal("resident survived the shutdown; the daemon exited before stopping it")
	}
	blob, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(blob)
	for _, want := range []string{"shutdown: stopping", "shutdown: complete"} {
		if !strings.Contains(text, want) {
			t.Fatalf("log is missing %q:\n%s", want, text)
		}
	}
}
