package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one job progress event.
type Event struct {
	Time           string   `json:"time"`
	Phase          string   `json:"phase"`
	Message        string   `json:"message,omitempty"`
	CompletedBytes int64    `json:"completed_bytes,omitempty"`
	TotalBytes     *int64   `json:"total_bytes,omitempty"`
	Percent        *float64 `json:"percent,omitempty"`
	FilesDone      int      `json:"files_done,omitempty"`
	FilesTotal     int      `json:"files_total,omitempty"`
	SpeedBPS       float64  `json:"speed_bps,omitempty"`
	Source         string   `json:"source,omitempty"`
}

// JobProgress is a structured progress update emitted by a job. TotalBytes is
// 0 when the expected size is unknown; Percent is then reported as null rather
// than guessed.
type JobProgress struct {
	Phase          string
	Message        string
	CompletedBytes int64
	TotalBytes     int64
	FilesDone      int
	FilesTotal     int
	SpeedBPS       float64
	Source         string
}

// JobCapabilities declares the lifecycle operations the local job system
// supports. Pause is not supported; resume means reconnecting or retrying a
// job reuses already downloaded partial files. Shared cancel means one cancel
// stops the job for every subscriber/job event consumer.
type JobCapabilities struct {
	Pause        bool `json:"pause"`
	Resume       bool `json:"resume"`
	SharedCancel bool `json:"shared_cancel"`
	Retry        bool `json:"retry"`
}

func localJobCapabilities() JobCapabilities {
	return JobCapabilities{Pause: false, Resume: true, SharedCancel: true, Retry: true}
}

// defaultJobRetention keeps finished jobs discoverable for 24 hours after they
// finish. Running jobs are never pruned.
const defaultJobRetention = 24 * time.Hour

// Job is a local pull or app lifecycle job. Model jobs expose the external
// model id; app jobs expose the app key. The internal bundle ref stays in Ref so
// serve-log naming and diagnostics keep working.
type Job struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	Model      string     `json:"model,omitempty"`
	App        string     `json:"app,omitempty"`
	Ref        string     `json:"-"`
	State      string     `json:"state"`
	Phase      string     `json:"phase,omitempty"`
	Error      string     `json:"error,omitempty"`
	ErrorCode  string     `json:"error_code,omitempty"`
	Retryable  bool       `json:"retryable"`
	StartedAt  time.Time  `json:"started_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	CompletedBytes int64    `json:"completed_bytes"`
	TotalBytes     *int64   `json:"total_bytes"`
	Percent        *float64 `json:"percent"`
	FilesDone      int      `json:"files_done,omitempty"`
	FilesTotal     int      `json:"files_total,omitempty"`
	SpeedBPS       float64  `json:"speed_bps,omitempty"`
	Source         string   `json:"source,omitempty"`

	PauseSupported        bool `json:"pause_supported"`
	ResumeSupported       bool `json:"resume_supported"`
	SharedCancelSupported bool `json:"shared_cancel_supported"`

	Events []Event `json:"events,omitempty"`

	mu         sync.Mutex
	done       chan struct{}
	subs       map[chan Event]struct{}
	closed     bool
	cancel     context.CancelFunc
	retry      func() (string, error)
	onEvent    func(state string, ev Event)
	lastPhase  string
	lastLogPct int
	lastLogAt  time.Time
	seq        int
}

// state returns the current job state under the job lock. Handlers must use
// this instead of reading State directly: the job goroutine can finish while
// the install request is still writing its 202 response.
func (j *Job) state() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State
}

func jobPercent(written, total int64) *float64 {
	if total <= 0 {
		return nil
	}
	pct := float64(written) * 100 / float64(total)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return &pct
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (j *Job) emit(phase, message string) {
	j.emitProgress(JobProgress{Phase: phase, Message: message})
}

func (j *Job) emitProgress(update JobProgress) {
	now := time.Now().UTC()
	phase := update.Phase
	message := update.Message
	j.mu.Lock()
	ev := Event{Time: now.Format(time.RFC3339Nano), Phase: phase, Message: message}
	hasProgress := update.TotalBytes > 0 || update.CompletedBytes > 0 || update.FilesTotal > 0 || phase == "weights"
	if hasProgress {
		ev.CompletedBytes = update.CompletedBytes
		ev.FilesDone = update.FilesDone
		ev.FilesTotal = update.FilesTotal
		ev.SpeedBPS = update.SpeedBPS
		ev.Source = update.Source
		if update.TotalBytes > 0 {
			total := update.TotalBytes
			ev.TotalBytes = &total
			ev.Percent = jobPercent(update.CompletedBytes, update.TotalBytes)
		}
		j.CompletedBytes = update.CompletedBytes
		j.TotalBytes = cloneInt64Ptr(ev.TotalBytes)
		j.Percent = cloneFloat64Ptr(ev.Percent)
		j.FilesDone = update.FilesDone
		j.FilesTotal = update.FilesTotal
		j.SpeedBPS = update.SpeedBPS
	}
	if update.Source != "" {
		j.Source = update.Source
	}
	if phase != "" {
		j.Phase = phase
	}
	j.UpdatedAt = now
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
		serverLogf("%s %s [%s] %s", j.Type, j.Ref, phase, message)
	case logPhase:
		detail := message
		if looksLikeProgress(detail) {
			detail = ""
		}
		if detail == "" {
			serverLogf("%s %s [%s]", j.Type, j.Ref, phase)
		} else {
			serverLogf("%s %s [%s] %s", j.Type, j.Ref, phase, detail)
		}
	}
	if j.onEvent != nil {
		j.onEvent(state, ev)
	}
}

// snapshot copies the exported job state for listing/detail responses without
// racing the job goroutine. includeEvents=false is used by the list endpoint.
func (j *Job) snapshot(includeEvents bool) *Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := &Job{
		ID:                    j.ID,
		Type:                  j.Type,
		Model:                 j.Model,
		App:                   j.App,
		Ref:                   j.Ref,
		State:                 j.State,
		Phase:                 j.Phase,
		Error:                 j.Error,
		ErrorCode:             j.ErrorCode,
		Retryable:             j.Retryable,
		StartedAt:             j.StartedAt,
		UpdatedAt:             j.UpdatedAt,
		FinishedAt:            cloneTimePtr(j.FinishedAt),
		CompletedBytes:        j.CompletedBytes,
		TotalBytes:            cloneInt64Ptr(j.TotalBytes),
		Percent:               cloneFloat64Ptr(j.Percent),
		FilesDone:             j.FilesDone,
		FilesTotal:            j.FilesTotal,
		SpeedBPS:              j.SpeedBPS,
		Source:                j.Source,
		PauseSupported:        j.PauseSupported,
		ResumeSupported:       j.ResumeSupported,
		SharedCancelSupported: j.SharedCancelSupported,
	}
	if includeEvents {
		out.Events = append([]Event(nil), j.Events...)
	}
	return out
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

// jobErrorCode classifies a terminal job error for clients without exposing
// raw sensitive text in the code field.
func jobErrorCode(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "resource") || strings.Contains(msg, "vram") ||
		strings.Contains(msg, "insufficient") || strings.Contains(msg, "no placement"):
		return "resource_exhausted"
	case strings.Contains(msg, "no compatible") || strings.Contains(msg, "incompatible") ||
		strings.Contains(msg, "unsupported"):
		return "incompatible"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline"):
		return "timeout"
	case strings.Contains(msg, "network") || strings.Contains(msg, "connection") ||
		strings.Contains(msg, "unreachable") || strings.Contains(msg, "refused"):
		return "network_error"
	case strings.Contains(msg, "not found") || strings.Contains(msg, "404"):
		return "not_found"
	default:
		return "job_failed"
	}
}

func (j *Job) finish(err error) {
	now := time.Now().UTC()
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return
	}
	j.closed = true
	ev := Event{Time: now.Format(time.RFC3339Nano), Phase: "done"}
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
	j.ErrorCode = jobErrorCode(err)
	j.Retryable = (j.State == "failed" || j.State == "canceled") && j.retry != nil
	j.Phase = ev.Phase
	finished := now
	j.FinishedAt = &finished
	j.UpdatedAt = now
	state := j.State
	j.Events = append(j.Events, ev)
	close(j.done)
	for ch := range j.subs {
		close(ch)
	}
	j.subs = nil
	j.mu.Unlock()
	serverLogf("%s %s [%s] %s", j.Type, j.Ref, ev.Phase, oneLine(ev.Message))
	if j.onEvent != nil {
		j.onEvent(state, ev)
	}
}

func (m *JobManager) notifyJobFinished(j *Job) {
	m.notifyObserver(j.snapshot(false))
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
	mu        sync.Mutex
	seq       int
	jobs      map[string]*Job
	subs      map[chan JobUpdate]struct{}
	retention time.Duration
	observer  func(*Job)
}

func NewJobManager() *JobManager {
	return &JobManager{jobs: map[string]*Job{}, subs: map[chan JobUpdate]struct{}{}, retention: defaultJobRetention}
}

// SetRetention changes how long finished jobs are kept for GET /api/v1/jobs.
// A non-positive duration restores the default (24 hours).
func (m *JobManager) SetRetention(d time.Duration) {
	m.mu.Lock()
	if d <= 0 {
		d = defaultJobRetention
	}
	m.retention = d
	m.mu.Unlock()
}

// SetObserver installs a callback invoked when a job starts and finishes. It
// is used to record structured job diagnostics with the job id.
func (m *JobManager) SetObserver(fn func(*Job)) {
	m.mu.Lock()
	m.observer = fn
	m.mu.Unlock()
}

func (m *JobManager) notifyObserver(job *Job) {
	m.mu.Lock()
	fn := m.observer
	m.mu.Unlock()
	if fn != nil {
		fn(job)
	}
}

func (m *JobManager) retentionLocked() time.Duration {
	if m.retention <= 0 {
		return defaultJobRetention
	}
	return m.retention
}

// RetentionSeconds reports the configured retention window in seconds.
func (m *JobManager) RetentionSeconds() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(m.retentionLocked() / time.Second)
}

// pruneLocked drops finished jobs older than the retention window. Callers
// hold m.mu.
func (m *JobManager) pruneLocked(now time.Time) {
	ret := m.retentionLocked()
	for id, j := range m.jobs {
		j.mu.Lock()
		closed := j.closed
		finished := j.FinishedAt
		if finished == nil {
			finished = &j.StartedAt
		}
		done := closed && !finished.IsZero() && now.Sub(*finished) > ret
		j.mu.Unlock()
		if done {
			delete(m.jobs, id)
		}
	}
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
	return m.startJob(ctx, typ, target, func(runCtx context.Context, emit func(JobProgress)) error {
		return run(runCtx, func(phase, message string) {
			emit(JobProgress{Phase: phase, Message: message})
		})
	}, nil)
}

// StartProgress starts a job whose run function emits structured progress
// (bytes, files, speed, source) alongside phase/message events.
func (m *JobManager) StartProgress(ctx context.Context, typ, target string, run func(context.Context, func(JobProgress)) error) *Job {
	return m.startJob(ctx, typ, target, run, nil)
}

// StartProgressWithRetry is StartProgress plus a retry hook. The hook must be
// idempotent: when the same download is already running it returns that job's
// id rather than starting a duplicate job.
func (m *JobManager) StartProgressWithRetry(ctx context.Context, typ, target string, run func(context.Context, func(JobProgress)) error, retry func() (string, error)) *Job {
	return m.startJob(ctx, typ, target, run, retry)
}

func (m *JobManager) startJob(ctx context.Context, typ, target string, run func(context.Context, func(JobProgress)) error, retry func() (string, error)) *Job {
	now := time.Now().UTC()
	m.mu.Lock()
	m.pruneLocked(now)
	m.seq++
	modelID, appKey := jobTarget(typ, target)
	caps := localJobCapabilities()
	j := &Job{
		ID:                    fmt.Sprintf("%s-%d", typ, m.seq),
		Type:                  typ,
		Model:                 modelID,
		App:                   appKey,
		Ref:                   target,
		State:                 "running",
		Phase:                 "starting",
		StartedAt:             now,
		UpdatedAt:             now,
		PauseSupported:        caps.Pause,
		ResumeSupported:       caps.Resume,
		SharedCancelSupported: caps.SharedCancel,
		done:                  make(chan struct{}),
		subs:                  map[chan Event]struct{}{},
		lastLogPct:            -1,
		retry:                 retry,
		seq:                   m.seq,
	}
	j.onEvent = func(state string, ev Event) {
		m.publish(JobUpdate{ID: j.ID, Type: j.Type, Model: j.Model, App: j.App, State: state, Event: ev})
	}
	m.jobs[j.ID] = j
	m.mu.Unlock()
	serverLogf("%s %s [start]", typ, target)
	m.notifyObserver(j.snapshot(false))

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
		err := run(runCtx, j.emitProgress)
		cancel()
		j.finish(err)
		m.notifyJobFinished(j)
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
	m.pruneLocked(time.Now().UTC())
	j, ok := m.jobs[id]
	return j, ok
}

// FindRunning returns a running job of typ targeting model or app, if any.
func (m *JobManager) FindRunning(typ, target string) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.Type != typ {
			continue
		}
		if j.Model != target && j.App != target && j.Ref != target {
			continue
		}
		if j.state() == "running" {
			return j
		}
	}
	return nil
}

// JobFilter selects jobs for GET /api/v1/jobs.
type JobFilter struct {
	States []string
	Type   string
	Model  string
	App    string
	Limit  int
	Offset int
}

// JobListResponse is the GET /api/v1/jobs payload.
type JobListResponse struct {
	Jobs             []*Job          `json:"jobs"`
	Total            int             `json:"total"`
	Limit            int             `json:"limit"`
	Offset           int             `json:"offset"`
	RetentionSeconds int64           `json:"retention_seconds"`
	Capabilities     JobCapabilities `json:"capabilities"`
}

// List returns filtered, paginated jobs newest-first. Finished jobs older than
// the retention window are pruned first.
func (m *JobManager) List(filter JobFilter) JobListResponse {
	now := time.Now().UTC()
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	stateSet := map[string]bool{}
	for _, st := range filter.States {
		st = strings.TrimSpace(st)
		if st != "" {
			stateSet[st] = true
		}
	}
	m.mu.Lock()
	m.pruneLocked(now)
	type selected struct {
		job *Job
		seq int
		at  time.Time
	}
	matches := make([]selected, 0, len(m.jobs))
	for _, j := range m.jobs {
		if filter.Type != "" && j.Type != filter.Type {
			continue
		}
		if filter.Model != "" && j.Model != filter.Model {
			continue
		}
		if filter.App != "" && j.App != filter.App {
			continue
		}
		if len(stateSet) > 0 && !stateSet[j.state()] {
			continue
		}
		matches = append(matches, selected{job: j, seq: j.seq, at: j.StartedAt})
	}
	retention := int64(m.retentionLocked() / time.Second)
	m.mu.Unlock()
	sort.Slice(matches, func(i, j int) bool {
		if !matches[i].at.Equal(matches[j].at) {
			return matches[i].at.After(matches[j].at)
		}
		return matches[i].seq > matches[j].seq
	})
	total := len(matches)
	start := filter.Offset
	if start > total {
		start = total
	}
	end := start + filter.Limit
	if end > total {
		end = total
	}
	jobs := make([]*Job, 0, end-start)
	for _, item := range matches[start:end] {
		jobs = append(jobs, item.job.snapshot(false))
	}
	return JobListResponse{
		Jobs:             jobs,
		Total:            total,
		Limit:            filter.Limit,
		Offset:           filter.Offset,
		RetentionSeconds: retention,
		Capabilities:     localJobCapabilities(),
	}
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
