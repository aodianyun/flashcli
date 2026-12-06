package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one job progress event.
type Event struct {
	Time    string `json:"time"`
	Phase   string `json:"phase"`
	Message string `json:"message,omitempty"`
}

// Job is a local pull or app lifecycle job. Model jobs expose the external
// model id; app jobs expose the app key. The internal bundle ref stays in Ref so
// serve-log naming and diagnostics keep working.
type Job struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Model     string    `json:"model,omitempty"`
	App       string    `json:"app,omitempty"`
	Ref       string    `json:"-"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	Events    []Event   `json:"events"`

	mu         sync.Mutex
	done       chan struct{}
	subs       map[chan Event]struct{}
	closed     bool
	cancel     context.CancelFunc
	onEvent    func(state string, ev Event)
	lastPhase  string
	lastLogPct int
	lastLogAt  time.Time
}

// state returns the current job state under the job lock. Handlers must use
// this instead of reading State directly: the job goroutine can finish while
// the install request is still writing its 202 response.
func (j *Job) state() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State
}

func (j *Job) emit(phase, message string) {
	j.mu.Lock()
	ev := Event{Time: time.Now().UTC().Format(time.RFC3339Nano), Phase: phase, Message: message}
	j.Events = append(j.Events, ev)
	for ch := range j.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	state := j.State
	logPhase := phase != j.lastPhase
	j.lastPhase = phase
	// Keep one line per phase, plus a throttled progress milestone (every 10%
	// or 60s) so the server log records the observed transfer rate.
	pct, hasPct := progressPercent(message)
	logProgress := false
	switch {
	case logPhase && hasPct:
		// The phase opens with a progress line; keep it whole.
		logProgress = true
	case !logPhase && hasPct:
		if j.lastLogPct < 0 || pct >= j.lastLogPct+10 || time.Since(j.lastLogAt) >= time.Minute {
			logProgress = true
		}
	}
	if logProgress {
		j.lastLogPct = pct
		j.lastLogAt = time.Now()
	}
	j.mu.Unlock()
	// Persist one line per phase, not every download/install progress event.
	// The full event stream stays available to jobs/SSE/WebSocket clients.
	switch {
	case logProgress:
		fmt.Fprintf(LogSink(), "%s %s [%s] %s\n", j.Type, j.Ref, phase, message)
	case logPhase:
		detail := message
		if looksLikeProgress(detail) {
			detail = ""
		}
		if detail == "" {
			fmt.Fprintf(LogSink(), "%s %s [%s]\n", j.Type, j.Ref, phase)
		} else {
			fmt.Fprintf(LogSink(), "%s %s [%s] %s\n", j.Type, j.Ref, phase, detail)
		}
	}
	if j.onEvent != nil {
		j.onEvent(state, ev)
	}
}

func looksLikeProgress(message string) bool {
	message = strings.TrimSpace(message)
	if message == "" {
		return false
	}
	return strings.Contains(message, "%") ||
		strings.Contains(message, "MiB") ||
		strings.Contains(message, "GiB") ||
		strings.Contains(message, "files") ||
		strings.Contains(message, "Preparing packages") ||
		strings.HasPrefix(message, "+ ")
}

// oneLine flattens multi-line error text into one log line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// progressPercent extracts the trailing "NN%" token of a progress line.
func progressPercent(message string) (int, bool) {
	for _, token := range strings.Fields(message) {
		value, ok := strings.CutSuffix(token, "%")
		if !ok {
			continue
		}
		pct, err := strconv.Atoi(value)
		if err != nil {
			continue
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		return pct, true
	}
	return 0, false
}

func (j *Job) finish(err error) {
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return
	}
	j.closed = true
	ev := Event{Time: time.Now().UTC().Format(time.RFC3339Nano), Phase: "done"}
	switch {
	case err == nil:
		j.State = "done"
	case errors.Is(err, context.Canceled):
		// A user/API cancellation is a terminal state, not a failure. The
		// desktop shows it as "已取消" and the app state records StateCanceled.
		j.State = "canceled"
		ev.Phase = "canceled"
		ev.Message = "canceled"
	default:
		j.State = "failed"
		j.Error = err.Error()
		ev.Phase = "failed"
		ev.Message = err.Error()
	}
	state := j.State
	j.Events = append(j.Events, ev)
	close(j.done)
	for ch := range j.subs {
		close(ch)
	}
	j.subs = nil
	j.mu.Unlock()
	fmt.Fprintf(LogSink(), "%s %s [%s] %s\n", j.Type, j.Ref, ev.Phase, oneLine(ev.Message))
	if j.onEvent != nil {
		j.onEvent(state, ev)
	}
}

func (j *Job) subscribe() ([]Event, <-chan Event, <-chan struct{}) {
	ch := make(chan Event, 32)
	j.mu.Lock()
	history := append([]Event(nil), j.Events...)
	if j.closed {
		close(ch)
	} else {
		j.subs[ch] = struct{}{}
	}
	j.mu.Unlock()
	return history, ch, j.done
}

// JobUpdate is broadcast for WebSocket clients.
type JobUpdate struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Model string `json:"model,omitempty"`
	App   string `json:"app,omitempty"`
	State string `json:"state"`
	Event Event  `json:"event"`
}

// JobManager owns local asynchronous jobs.
type JobManager struct {
	mu   sync.Mutex
	seq  int
	jobs map[string]*Job
	subs map[chan JobUpdate]struct{}
}

func NewJobManager() *JobManager {
	return &JobManager{jobs: map[string]*Job{}, subs: map[chan JobUpdate]struct{}{}}
}

// Subscribe returns a channel of all job updates plus an unsubscribe func.
func (m *JobManager) Subscribe() (<-chan JobUpdate, func()) {
	ch := make(chan JobUpdate, 128)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			close(ch)
		}
		m.mu.Unlock()
	}
}

func (m *JobManager) publish(u JobUpdate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subs {
		select {
		case ch <- u:
		default:
		}
	}
}

// jobTarget classifies the public target of a job. App jobs are keyed by the
// application ref; every other job targets a model id.
func jobTarget(typ, target string) (model, app string) {
	if strings.HasPrefix(typ, "app-") {
		return "", target
	}
	return target, ""
}

func (m *JobManager) Start(ctx context.Context, typ, target string, run func(context.Context, func(string, string)) error) *Job {
	m.mu.Lock()
	m.seq++
	modelID, appKey := jobTarget(typ, target)
	j := &Job{
		ID:         fmt.Sprintf("%s-%d", typ, m.seq),
		Type:       typ,
		Model:      modelID,
		App:        appKey,
		Ref:        target,
		State:      "running",
		StartedAt:  time.Now().UTC(),
		done:       make(chan struct{}),
		subs:       map[chan Event]struct{}{},
		lastLogPct: -1,
	}
	j.onEvent = func(state string, ev Event) {
		m.publish(JobUpdate{ID: j.ID, Type: j.Type, Model: j.Model, App: j.App, State: state, Event: ev})
	}
	m.jobs[j.ID] = j
	m.mu.Unlock()
	fmt.Fprintf(LogSink(), "%s %s [start]\n", typ, target)

	go func() {
		runCtx, cancel := context.WithCancel(ctx)
		j.mu.Lock()
		j.cancel = cancel
		j.mu.Unlock()
		defer func() {
			if recovered := recover(); recovered != nil {
				cancel()
				j.finish(fmt.Errorf("panic: %v\n%s", recovered, debug.Stack()))
			}
		}()
		err := run(runCtx, j.emit)
		cancel()
		j.finish(err)
	}()
	return j
}

// Cancel stops a running job. The run function must honor its context.
func (j *Job) Cancel() bool {
	j.mu.Lock()
	cancel := j.cancel
	closed := j.closed
	j.mu.Unlock()
	if closed || cancel == nil {
		return false
	}
	cancel()
	return true
}

func (m *JobManager) Get(id string) (*Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	return j, ok
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	if s.Jobs == nil {
		writeError(w, http.StatusNotImplemented, context.Canceled)
		return
	}
	j, ok := s.Jobs.Get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "job not found"})
		return
	}
	if !j.Cancel() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "job is not running"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": j.ID, "state": "canceling"})
}
