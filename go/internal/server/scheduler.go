package server

import (
	"context"
	"errors"
	"fmt"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"sort"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// Resident lifecycle states (independent of disk preload state).
const (
	residentStopped  = "stopped"
	residentStarting = "starting"
	residentReady    = "ready"
	residentBusy     = "busy"
	residentDraining = "draining"
	residentStopping = "stopping"
)

var errNeedEviction = errors.New("eviction needed")

const (
	drainReasonIdle    = "idle"
	drainReasonPreempt = "preempt"
	// preemptCheckInterval is how often a queued placement waiter re-checks the
	// starvation clock while it waits for a busy resident to become preemptable.
	preemptCheckInterval = time.Second
)

// Drain deadlines are variables so tests can exercise every branch quickly.
// Production values are fixed by the scheduler policy.
var (
	drainLeaseWait        = 5 * time.Second
	drainPreemptLeaseWait = 30 * time.Second
	drainIdleWait         = 5 * time.Second
	evictRetryBudget      = 2 * time.Second
	// drainAfterLeaseWait is a test seam for the narrow race between the lease
	// wait returning and the pre-drain cancellation check. It is nil in
	// production.
	drainAfterLeaseWait func()
)

// PlacementError is an OpenAI-shaped scheduling failure for the gateway.
type PlacementError struct {
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
	Ref    string `json:"model,omitempty"`
}

func (e *PlacementError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Reason)
	}
	return e.Code
}

// SchedulerOptions configures demand-driven resident lifecycle management.
type SchedulerOptions struct {
	MaxLoaded            int
	VRAMHeadroomMiB      int64
	IdleStopSeconds      int
	QueueTimeoutSeconds  int
	InferenceWaitSeconds int
	QueueMax             int
	InferenceQueueMax    int
	MinResidencySeconds  int
	// StarvationSeconds is how long a model may wait for placement before a
	// busy resident can be preempted. SwitchCooldownSeconds prevents two models
	// from preempting each other immediately in a loop.
	StarvationSeconds     int
	SwitchCooldownSeconds int
	CPUDisabled           bool
	// StartTimeout is the budget a model start gets before the scheduler
	// force-cancels it. Zero uses the 120 s default; the manager applies the
	// same budget to its own readiness loop.
	StartTimeout time.Duration
	Inventory    func(context.Context) DeviceInventory
	Inspect      func(string) (BundleInfo, error)
	Notify       func(event string, data map[string]any)
	// Protected reports models whose policy pins them resident: idle release,
	// eviction, and busy preemption must leave them alone.
	Protected func(string) bool
}

// ResidentInfo is the scheduler's public view of one model. Ref is the
// internal bundle ref and is never serialized.
type ResidentInfo struct {
	Model                 string    `json:"model"`
	Ref                   string    `json:"-"`
	State                 string    `json:"state"`
	Devices               []string  `json:"devices,omitempty"`
	ActiveRequests        int       `json:"active_requests"`
	StartedAt             time.Time `json:"started_at,omitempty"`
	LastUsed              time.Time `json:"last_used,omitempty"`
	VRAMBytes             int64     `json:"vram_bytes"`
	OutputTokensPerSecond float64   `json:"output_tokens_per_second"`
}

// SchedulerSnapshot is used by /api/v1/scheduler.
type SchedulerSnapshot struct {
	Reservations []ResidentInfo `json:"reservations"`
	Queue        []string       `json:"queue"`
	ActiveLeases int            `json:"active_leases"`
	Waiters      int            `json:"waiters"`
}

type resident struct {
	ref       string
	state     string
	devices   []string
	vramMiB   int64
	startedAt time.Time
	readyAt   time.Time
	lastUsed  time.Time
	leases    int
	// startDeadline bounds residentStarting. Zero once the start finished or
	// the scheduler already cancelled it; a start past this point is treated as
	// wedged and cancelled so the model cannot stay "starting" forever.
	startDeadline time.Time
}

// startDeadlineGrace is added to the start budget before the scheduler cancels
// a start on its own. The manager's readiness loop normally returns first; this
// backstop exists for a loader stuck inside native code, and covers the child
// stop escalation (15 s) getting the process out. It is a variable so tests can
// exercise the deadline without waiting a minute.
var startDeadlineGrace = 30 * time.Second

// stopResidentWait bounds waiting for a cancelled start to unload its process.
var stopResidentWait = 20 * time.Second

// errStartTimeout is reported to waiters when the scheduler's deadline backstop
// ends a start that never returned.
var errStartTimeout = errors.New("model start exceeded its deadline")

type startCall struct {
	done      chan struct{}
	err       error
	cancel    context.CancelFunc
	requestID string
	once      sync.Once
}

// finish records the start result and releases waiters exactly once. The start
// goroutine and the scheduler's deadline backstop can both race to finish a
// call; closing the channel twice would panic.
func (c *startCall) finish(err error) {
	c.once.Do(func() {
		c.err = err
		close(c.done)
	})
}

type placementPlan struct {
	Devices []string
	// VRAMMiB is the per-GPU reservation used while the process is starting.
	// Once ready, the live device inventory reflects the actual usage.
	VRAMMiB int64
	Env     []string
}

// Scheduler owns demand-driven resident start/stop, leases, idle stop, eviction
// and the bounded queue. It wraps Manager for the actual serve process.
type Scheduler struct {
	mu            sync.Mutex
	manager       *Manager
	opts          SchedulerOptions
	residents     map[string]*resident
	starting      map[string]*startCall
	stopping      map[string]*startCall
	waiting       map[string]int
	waitSince     map[string]time.Time
	waitIDs       map[string]string
	drainWaiters  map[string]int
	preemptLogged map[string]string
	evictLogged   map[string]string
	lastSwitch    time.Time
	// lastStart is the duration of each model's most recent successful start
	// in this daemon. It predicts when a start in progress becomes ready, so
	// model_starting can suggest a retry near readiness instead of at the end
	// of the start budget.
	lastStart map[string]time.Duration
	waiters   int
	notify    chan struct{}
}

func NewScheduler(manager *Manager, opts SchedulerOptions) *Scheduler {
	if opts.Inventory == nil {
		opts.Inventory = func(context.Context) DeviceInventory { return inventoryFrom(nil, "") }
	}
	if opts.Inspect == nil {
		opts.Inspect = inspectBundle
	}
	if opts.IdleStopSeconds < 0 {
		opts.IdleStopSeconds = 0
	}
	if opts.IdleStopSeconds == 0 {
		opts.IdleStopSeconds = 600
	}
	if opts.VRAMHeadroomMiB < 0 {
		opts.VRAMHeadroomMiB = 0
	}
	if opts.StartTimeout <= 0 {
		opts.StartTimeout = defaultStartTimeout
	}
	if opts.StarvationSeconds <= 0 {
		opts.StarvationSeconds = 60
	}
	if opts.SwitchCooldownSeconds <= 0 {
		opts.SwitchCooldownSeconds = 60
	}
	if opts.MinResidencySeconds <= 0 {
		opts.MinResidencySeconds = 60
	}
	return &Scheduler{
		manager:       manager,
		opts:          opts,
		residents:     map[string]*resident{},
		starting:      map[string]*startCall{},
		stopping:      map[string]*startCall{},
		waiting:       map[string]int{},
		waitSince:     map[string]time.Time{},
		waitIDs:       map[string]string{},
		drainWaiters:  map[string]int{},
		preemptLogged: map[string]string{},
		evictLogged:   map[string]string{},
		lastStart:     map[string]time.Duration{},
		notify:        make(chan struct{}),
	}
}

// IdleStopSeconds returns the effective idle timeout (0 = disabled).
func (s *Scheduler) IdleStopSeconds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts.IdleStopSeconds
}

// SetIdleStopSeconds changes the idle timeout at runtime. Zero or negative
// disables idle stop; the settings API uses 0 for that.
func (s *Scheduler) SetIdleStopSeconds(seconds int) {
	if seconds < 0 {
		seconds = 0
	}
	s.mu.Lock()
	s.opts.IdleStopSeconds = seconds
	s.mu.Unlock()
}

// SetStartTimeout changes the start budget applied to new starts. A shorter
// budget only affects models started after the change.
func (s *Scheduler) SetStartTimeout(d time.Duration) {
	if d <= 0 {
		d = defaultStartTimeout
	}
	s.mu.Lock()
	s.opts.StartTimeout = d
	s.mu.Unlock()
}

// SetProtected installs the resident-policy protection predicate.
func (s *Scheduler) SetProtected(fn func(string) bool) {
	s.mu.Lock()
	s.opts.Protected = fn
	s.mu.Unlock()
}

func (s *Scheduler) protectedLocked(refStr string) bool {
	return s.opts.Protected != nil && s.opts.Protected(refStr)
}

// MaxLoaded returns the current resident slot limit (0 = no limit).
func (s *Scheduler) MaxLoaded() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts.MaxLoaded
}

// SetMaxLoaded changes the resident slot limit at runtime. Zero or negative
// means no limit; a smaller limit applies to new starts and never stops a
// running model.
func (s *Scheduler) SetMaxLoaded(limit int) {
	if limit < 0 {
		limit = 0
	}
	s.mu.Lock()
	s.opts.MaxLoaded = limit
	s.mu.Unlock()
}

// Start runs the idle reaper until ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.reap()
			}
		}
	}()
}

// Shutdown cancels in-flight starts and waits for them to stop. The daemon calls
// it before Manager.Close so a start cannot insert a new instance after shutdown.
// It reports how many starts it had to cancel.
func (s *Scheduler) Shutdown(ctx context.Context) int {
	s.mu.Lock()
	calls := make([]*startCall, 0, len(s.starting))
	for _, call := range s.starting {
		calls = append(calls, call)
		if call.cancel != nil {
			call.cancel()
		}
	}
	s.mu.Unlock()
	serverLogf("sched shutdown id=shutdown outcome=stopping starts=%d", len(calls))
	for _, call := range calls {
		select {
		case <-call.done:
		case <-ctx.Done():
			return len(calls)
		}
	}
	return len(calls)
}

// Lease is one active inference request holding a resident model.
type Lease struct {
	Ref   string
	sched *Scheduler
	// res identifies the resident generation this lease was taken on. A crash
	// and restart replaces the resident, so a stale lease must not decrement the
	// new generation's count.
	res  *resident
	once sync.Once
}

// Release drops the lease. It is idempotent.
func (l *Lease) Release() {
	if l == nil || l.sched == nil {
		return
	}
	l.once.Do(func() { l.sched.release(l.Ref, l.res) })
}

// ReadyResident reports whether ref currently has a resident that can take a
// lease without starting or waiting.
func (s *Scheduler) ReadyResident(refStr string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.residents[refStr]
	return r != nil && (r.state == residentReady || r.state == residentBusy)
}

// AcquireTrace reports how a request reached its resident: placement queue
// wait, cold-start/load wait, whether the model had to be started and whether
// another resident was evicted or preempted to make room, plus the devices the
// resident runs on.
type AcquireTrace struct {
	QueueMs       float64
	LoadMs        float64
	ColdStart     bool
	ModelSwitched bool
	Devices       []string
}

// Acquire ensures a resident and takes one lease. It waits for an in-flight
// start, evicts idle residents when needed, and queues while placement is busy.
func (s *Scheduler) Acquire(ctx context.Context, refStr string) (*Lease, error) {
	lease, _, err := s.AcquireContext(ctx, refStr)
	return lease, err
}

// AcquireContext is Acquire plus the phase timing trace used by analytics.
func (s *Scheduler) AcquireContext(ctx context.Context, refStr string) (lease *Lease, trace AcquireTrace, err error) {
	id := schedulerRequestID(ctx)
	started := time.Now()
	var queueAccum, loadAccum time.Duration
	defer func() {
		trace.QueueMs = float64(queueAccum.Microseconds()) / 1000.0
		trace.LoadMs = float64(loadAccum.Microseconds()) / 1000.0
		s.logAcquire(id, refStr, lease, err, started)
	}()
	defer s.clearPlacementWait(refStr, started)
	if s.manager == nil {
		return nil, trace, errors.New("scheduler has no model manager")
	}
	deadline := time.Now().Add(time.Duration(s.opts.QueueTimeoutSeconds) * time.Second)
	var evictRetryUntil time.Time
	evictBackoff := 20 * time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return nil, trace, err
		}
		// Ready residents take the hot path without manifest inspection or GPU
		// inventory probes. Those are only needed when placement/start work is
		// actually required.
		s.mu.Lock()
		s.reconcileLocked()
		if r := s.residents[refStr]; r != nil && (r.state == residentReady || r.state == residentBusy) {
			r.leases++
			r.state = residentBusy
			r.lastUsed = time.Now().UTC()
			trace.Devices = append([]string(nil), r.devices...)
			s.mu.Unlock()
			return &Lease{Ref: refStr, sched: s, res: r}, trace, nil
		}
		s.mu.Unlock()

		// Inspect and probe outside the scheduler lock: both can touch the
		// network or block on device telemetry.
		info, err := s.opts.Inspect(refStr)
		if err != nil {
			return nil, trace, err
		}
		inv := s.opts.Inventory(ctx)

		s.mu.Lock()
		s.reconcileLocked()
		if r := s.residents[refStr]; r != nil {
			switch r.state {
			case residentReady, residentBusy:
				r.leases++
				r.state = residentBusy
				r.lastUsed = time.Now().UTC()
				trace.Devices = append([]string(nil), r.devices...)
				s.mu.Unlock()
				return &Lease{Ref: refStr, sched: s, res: r}, trace, nil
			case residentStarting, residentStopping, residentDraining:
				calls := s.starting
				if r.state == residentStopping || r.state == residentDraining {
					calls = s.stopping
				}
				draining := r.state == residentDraining
				if draining {
					s.drainWaiters[refStr]++
					s.broadcastLocked()
				}
				call := calls[refStr]
				s.mu.Unlock()
				if call == nil {
					if draining {
						s.mu.Lock()
						s.drainWaiters[refStr]--
						s.mu.Unlock()
					}
					waitStart := time.Now()
					time.Sleep(10 * time.Millisecond)
					queueAccum += time.Since(waitStart)
					continue
				}
				if r.state == residentStarting {
					trace.ColdStart = true
				}
				waitStart := time.Now()
				select {
				case <-call.done:
					if r.state == residentStarting {
						loadAccum += time.Since(waitStart)
					} else {
						queueAccum += time.Since(waitStart)
					}
					if draining {
						s.mu.Lock()
						s.drainWaiters[refStr]--
						s.mu.Unlock()
					}
					if call.err != nil {
						return nil, trace, call.err
					}
					continue
				case <-ctx.Done():
					if r.state == residentStarting {
						loadAccum += time.Since(waitStart)
					} else {
						queueAccum += time.Since(waitStart)
					}
					if draining {
						s.mu.Lock()
						s.drainWaiters[refStr]--
						s.mu.Unlock()
					}
					return nil, trace, ctx.Err()
				}
			}
		}

		plan, err := s.planLocked(refStr, info, inv)
		if errors.Is(err, errNeedEviction) {
			s.mu.Unlock()
			if s.opts.QueueTimeoutSeconds > 0 && time.Now().After(deadline) {
				return nil, trace, &PlacementError{Code: "no_placement", Reason: reasonResourceExhausted, Ref: refStr}
			}
			s.notePlacementWait(id, refStr)
			waitStart := time.Now()
			if !s.evictIdle(refStr) {
				if s.maybePreemptBusy(refStr) {
					trace.ModelSwitched = true
				}
				time.Sleep(50 * time.Millisecond)
			} else {
				trace.ModelSwitched = true
				// Do not sleep for a fixed driver grace period: re-probe the
				// fresh inventory immediately and admit as soon as the freed
				// VRAM is visible. If the driver still reports the old value,
				// retry with a short bounded backoff before entering the normal
				// placement queue.
				evictRetryUntil = time.Now().Add(evictRetryBudget)
				evictBackoff = 20 * time.Millisecond
			}
			queueAccum += time.Since(waitStart)
			continue
		}
		if err != nil {
			var pe *PlacementError
			if errors.As(err, &pe) && pe.Reason == reasonResourceExhausted && time.Now().Before(evictRetryUntil) {
				s.mu.Unlock()
				wait := evictBackoff
				if remaining := time.Until(evictRetryUntil); wait > remaining {
					wait = remaining
				}
				waitStart := time.Now()
				timer := time.NewTimer(wait)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					queueAccum += time.Since(waitStart)
					return nil, trace, ctx.Err()
				}
				queueAccum += time.Since(waitStart)
				if evictBackoff < 100*time.Millisecond {
					evictBackoff *= 2
				}
				continue
			}
			// Only a temporary resource shortage can be resolved by waiting.
			// No runtime compatibility is permanent, so fail immediately.
			canQueue := errors.As(err, &pe) && pe.Reason == reasonResourceExhausted &&
				s.hasActiveLocked() && s.opts.QueueTimeoutSeconds > 0
			if !canQueue {
				s.mu.Unlock()
				return nil, trace, err
			}
			first := s.waiting[refStr] == 0
			notify, qerr := s.enqueueLocked(refStr)
			waitersAfter := s.waiters
			s.mu.Unlock()
			if qerr != nil {
				return nil, trace, qerr
			}
			if first {
				serverLogf("sched queue id=%s model=%s waiters=%d queue_max=%d reason=resource_exhausted",
					logID(id), modelIDForRef(refStr), waitersAfter, s.opts.QueueMax)
			}
			// Start the starvation clock and let a long placement wait preempt a
			// busy resident; the ticker retries while this request is queued.
			s.notePlacementWait(id, refStr)
			s.maybePreemptBusy(refStr)
			wait := time.Until(deadline)
			if wait <= 0 {
				s.leaveQueue(refStr)
				return nil, trace, pe
			}
			waitStart := time.Now()
			timer := time.NewTimer(wait)
			ticker := time.NewTicker(preemptCheckInterval)
			select {
			case <-notify:
				timer.Stop()
				ticker.Stop()
			case <-ticker.C:
				if s.maybePreemptBusy(refStr) {
					trace.ModelSwitched = true
				}
			case <-timer.C:
				ticker.Stop()
				queueAccum += time.Since(waitStart)
				s.leaveQueue(refStr)
				return nil, trace, pe
			case <-ctx.Done():
				timer.Stop()
				ticker.Stop()
				queueAccum += time.Since(waitStart)
				s.leaveQueue(refStr)
				return nil, trace, ctx.Err()
			}
			ticker.Stop()
			queueAccum += time.Since(waitStart)
			s.leaveQueue(refStr)
			continue
		}

		// The start context is bounded like the readiness loop: a loader blocked
		// outside WaitHealthy (for example on the manager's per-ref loading
		// latch) must not keep a goroutine and the latch forever.
		startCtx, cancel := context.WithTimeout(context.Background(), s.opts.StartTimeout+startDeadlineGrace)
		call := &startCall{done: make(chan struct{}), cancel: cancel, requestID: id}
		s.starting[refStr] = call
		now := time.Now().UTC()
		s.residents[refStr] = &resident{
			ref: refStr, state: residentStarting, devices: plan.Devices, vramMiB: plan.VRAMMiB,
			startedAt: now, lastUsed: now,
			startDeadline: now.Add(s.opts.StartTimeout + startDeadlineGrace),
		}
		s.mu.Unlock()

		// Start in the background so the caller's deadline returns
		// model_starting while the resident continues to load.
		trace.ColdStart = true
		go s.startResident(startCtx, refStr, plan, call)
		waitStart := time.Now()
		select {
		case <-call.done:
			loadAccum += time.Since(waitStart)
			if call.err != nil {
				return nil, trace, call.err
			}
			continue
		case <-ctx.Done():
			loadAccum += time.Since(waitStart)
			return nil, trace, ctx.Err()
		}
	}
}

// notePlacementWait records the first time a model had to wait for placement.
func (s *Scheduler) notePlacementWait(id, refStr string) {
	s.mu.Lock()
	if _, ok := s.waitSince[refStr]; !ok {
		s.waitSince[refStr] = time.Now()
		s.waitIDs[refStr] = id
		waiting := s.waiting[refStr]
		waiters := s.waiters
		s.mu.Unlock()
		serverLogf("sched wait begin id=%s model=%s reason=resource_exhausted waiting=%d waiters=%d",
			logID(id), modelIDForRef(refStr), waiting, waiters)
		return
	}
	s.mu.Unlock()
}

func (s *Scheduler) clearPlacementWait(refStr string, started time.Time) {
	s.mu.Lock()
	id := s.waitIDs[refStr]
	_, waited := s.waitSince[refStr]
	delete(s.waitSince, refStr)
	delete(s.waitIDs, refStr)
	delete(s.preemptLogged, refStr)
	delete(s.evictLogged, refStr)
	s.mu.Unlock()
	if waited {
		serverLogf("sched wait end id=%s model=%s waited_ms=%.1f",
			logID(id), modelIDForRef(refStr), millisecondsSince(started))
	}
}

// maybePreemptBusy lets a waiting model evict a busy resident after the
// starvation threshold. The in-flight request is not interrupted: the victim is
// marked draining (new requests wait), its leases finish, then it is stopped.
func (s *Scheduler) maybePreemptBusy(exclude string) bool {
	now := time.Now()
	s.mu.Lock()
	id := s.waitIDs[exclude]
	since, waiting := s.waitSince[exclude]
	if !waiting || now.Sub(since) < time.Duration(s.opts.StarvationSeconds)*time.Second {
		s.mu.Unlock()
		return false
	}
	blocked := ""
	if !s.lastSwitch.IsZero() && now.Sub(s.lastSwitch) < time.Duration(s.opts.SwitchCooldownSeconds)*time.Second {
		blocked = "cooldown"
	} else {
		victim := ""
		var victimLast time.Time
		sawYoung := false
		for refStr, r := range s.residents {
			if refStr == exclude || s.protectedLocked(refStr) || (r.state != residentReady && r.state != residentBusy) {
				continue
			}
			readyAt := r.readyAt
			if readyAt.IsZero() {
				readyAt = r.startedAt
			}
			if !readyAt.IsZero() && now.Sub(readyAt) < time.Duration(s.opts.MinResidencySeconds)*time.Second {
				sawYoung = true
				continue
			}
			if victim == "" || r.lastUsed.Before(victimLast) {
				victim = refStr
				victimLast = r.lastUsed
			}
		}
		if victim == "" {
			if sawYoung {
				blocked = "min_residency"
			} else {
				blocked = "no_victim"
			}
		} else {
			readyAt := s.residents[victim].readyAt
			if readyAt.IsZero() {
				readyAt = s.residents[victim].startedAt
			}
			residentFor := now.Sub(readyAt)
			s.lastSwitch = now
			delete(s.preemptLogged, exclude)
			s.mu.Unlock()
			serverLogf("sched preempt id=%s model=%s victim=%s waited_s=%.1f resident_s=%.1f",
				logID(id), modelIDForRef(exclude), modelIDForRef(victim), now.Sub(since).Seconds(), residentFor.Seconds())
			go s.drainAndStop(victim, drainReasonPreempt)
			return true
		}
	}
	if s.preemptLogged[exclude] != blocked {
		s.preemptLogged[exclude] = blocked
		s.mu.Unlock()
		serverLogf("sched preempt defer id=%s model=%s reason=%s waited_s=%.1f",
			logID(id), modelIDForRef(exclude), blocked, now.Sub(since).Seconds())
		return false
	}
	s.mu.Unlock()
	return false
}

// beginStop marks a resident draining before its child is asked to drain.
// Acquire for that ref then waits for the stop call instead of taking a lease,
// so a new request is queued/restarted rather than hitting a 503.
func (s *Scheduler) beginStop(refStr, reason string) (*startCall, bool) {
	s.mu.Lock()
	id := s.waitIDs[refStr]
	r := s.residents[refStr]
	if r == nil {
		s.mu.Unlock()
		return nil, false
	}
	if r.state == residentStopping || r.state == residentDraining {
		call := s.stopping[refStr]
		s.mu.Unlock()
		return call, call != nil
	}
	if r.state != residentReady && r.state != residentBusy {
		s.mu.Unlock()
		return nil, false
	}
	call := &startCall{done: make(chan struct{})}
	s.stopping[refStr] = call
	r.state = residentDraining
	leases := r.leases
	s.broadcastLocked()
	s.mu.Unlock()
	serverLogf("sched drain id=%s model=%s reason=%s state=%s leases=%d",
		logID(id), modelIDForRef(refStr), reason, residentDraining, leases)
	return call, true
}

// resumeStop abandons a drain decision and wakes waiters so they can retry.
func (s *Scheduler) resumeStop(refStr string, call *startCall) {
	s.mu.Lock()
	if r := s.residents[refStr]; r != nil && r.state == residentDraining {
		if r.leases > 0 {
			r.state = residentBusy
		} else {
			r.state = residentReady
		}
	}
	if s.stopping[refStr] == call {
		delete(s.stopping, refStr)
	}
	s.broadcastLocked()
	s.mu.Unlock()
	if call != nil {
		call.finish(nil)
	}
}

// startResident performs the actual serve start and publishes the result. It
// runs with a background context so a client deadline does not cancel it.
func (s *Scheduler) startResident(ctx context.Context, refStr string, plan placementPlan, call *startCall) {
	if call.cancel != nil {
		defer call.cancel()
	}
	id := call.requestID
	started := time.Now()
	serverLogf("sched start id=%s model=%s outcome=starting devices=%v elapsed_ms=0.0",
		logID(id), modelIDForRef(refStr), plan.Devices)
	env := append([]string(nil), plan.Env...)
	// Admission lives in the serve host. Hand it the gateway's wait policy and
	// the serve-host queue bound; placement queueing keeps using QueueMax.
	// Zero is meaningful (0 wait = reject immediately, 0 max = unlimited), so
	// both are always injected.
	env = append(env,
		fmt.Sprintf("FLASHCLI_SERVE_BUSY_TIMEOUT_SEC=%d", s.opts.InferenceWaitSeconds),
		fmt.Sprintf("FLASHCLI_SERVE_QUEUE_MAX=%d", s.opts.InferenceQueueMax),
	)
	_, startErr := s.manager.LoadScheduled(ctx, refStr, env)

	s.mu.Lock()
	delete(s.starting, refStr)
	stopCall := s.stopping[refStr]
	if startErr != nil {
		delete(s.residents, refStr)
		if stopCall != nil {
			delete(s.stopping, refStr)
		}
		s.broadcastLocked()
		s.mu.Unlock()
		call.finish(startErr)
		if stopCall != nil {
			stopCall.finish(nil)
		}
		s.emit("resident_start_failed", map[string]any{"model": modelIDForRef(refStr), "error": startErr.Error()})
		serverLogf("sched start id=%s model=%s outcome=error elapsed_ms=%.1f devices=%v",
			logID(id), modelIDForRef(refStr), millisecondsSince(started), plan.Devices)
		return
	}
	if stopCall != nil {
		// A force stop raced the start. Stop the freshly started process and
		// wake both the start waiter and the stop waiter instead of leaving an
		// orphan resident behind.
		delete(s.stopping, refStr)
		delete(s.residents, refStr)
		s.broadcastLocked()
		s.mu.Unlock()
		s.releaseManager(refStr)
		call.finish(errors.New("model was stopped during start"))
		stopCall.finish(nil)
		s.emit("resident_stopped", map[string]any{"model": modelIDForRef(refStr)})
		serverLogf("sched start id=%s model=%s outcome=stopped elapsed_ms=%.1f devices=%v",
			logID(id), modelIDForRef(refStr), millisecondsSince(started), plan.Devices)
		return
	}
	r := s.residents[refStr]
	if r == nil {
		r = &resident{ref: refStr}
		s.residents[refStr] = r
	}
	r.state = residentReady
	r.readyAt = time.Now().UTC()
	r.devices = plan.Devices
	r.vramMiB = plan.VRAMMiB
	r.startDeadline = time.Time{}
	r.lastUsed = time.Now().UTC()
	elapsedMs := int64(0)
	if !r.startedAt.IsZero() {
		took := time.Since(r.startedAt)
		elapsedMs = took.Milliseconds()
		s.lastStart[refStr] = took
	}
	s.broadcastLocked()
	s.mu.Unlock()
	call.finish(nil)
	s.emit("resident_started", map[string]any{
		"model": modelIDForRef(refStr), "devices": plan.Devices, "elapsed_ms": elapsedMs,
	})
	serverLogf("sched start id=%s model=%s outcome=ready elapsed_ms=%d devices=%v",
		logID(id), modelIDForRef(refStr), elapsedMs, plan.Devices)
}

// reservedInventoryLocked subtracts VRAM reservations for residents that are
// still starting. Ready residents are already visible in the live inventory, so
// subtracting them again would double count. Unified-memory devices and the
// CPU row are views of the same shared host pool, so a starting resident on a
// unified device reserves the pool once and is subtracted from every view of
// that pool. The caller holds s.mu.
func (s *Scheduler) reservedInventoryLocked(inv DeviceInventory) DeviceInventory {
	reserved := map[string]int64{}
	unified := map[string]bool{}
	for _, d := range inv.Devices {
		if d.UnifiedMemory {
			unified[d.ID] = true
		}
	}
	var sharedReserved int64
	for _, r := range s.residents {
		if r.state != residentStarting || r.vramMiB <= 0 {
			continue
		}
		for _, id := range r.devices {
			if unified[id] {
				sharedReserved += r.vramMiB * 1024 * 1024
			} else {
				reserved[id] += r.vramMiB
			}
		}
	}
	if len(reserved) == 0 && sharedReserved == 0 {
		return inv
	}
	devices := make([]DeviceInfo, len(inv.Devices))
	copy(devices, inv.Devices)
	for i := range devices {
		var add int64
		switch {
		case devices[i].UnifiedMemory || devices[i].Kind == "cpu":
			add = sharedReserved
		default:
			add = reserved[devices[i].ID] * 1024 * 1024
		}
		if add > 0 {
			devices[i].MemoryFreeBytes -= add
			if devices[i].MemoryFreeBytes < 0 {
				devices[i].MemoryFreeBytes = 0
			}
		}
	}
	inv.Devices = devices
	return inv
}

// planLocked answers whether ref can start now. The caller holds s.mu.
func (s *Scheduler) planLocked(refStr string, info BundleInfo, inv DeviceInventory) (placementPlan, error) {
	active := s.activeCountLocked()
	if s.manager != nil {
		if used, _ := s.manager.Slots(); used > active {
			active = used
		}
	}
	if s.opts.MaxLoaded > 0 && active >= s.opts.MaxLoaded {
		if s.hasIdleLocked() {
			return placementPlan{}, errNeedEviction
		}
		return placementPlan{}, &PlacementError{Code: "no_placement", Reason: reasonResourceExhausted, Ref: refStr}
	}
	if info.Manifest == nil {
		// No manifest metadata (test doubles / legacy): let the process start
		// without a device constraint rather than inventing placement.
		return placementPlan{}, nil
	}
	effInv := s.reservedInventoryLocked(inv)
	req := placementFor(refStr, info.Manifest, effInv, effInv.CUDATag, s.opts.VRAMHeadroomMiB)
	applyCPUPolicy(&req, s.opts.CPUDisabled)
	if len(req.GPUs) == 0 && !req.CPUAdmitted {
		if s.hasIdleLocked() {
			return placementPlan{}, errNeedEviction
		}
		return placementPlan{}, &PlacementError{Code: "no_placement", Reason: req.Reason, Ref: refStr}
	}
	plan := placementPlan{Devices: req.GPUs}
	if len(req.GPUs) > 0 {
		vendor := "nvidia"
		runtimeTag := ""
		for _, cell := range req.GPUCells {
			if parsed, err := preflight.ParseEnvKey(cell); err == nil && parsed.Vendor != "" {
				vendor = parsed.Vendor
				runtimeTag = parsed.RuntimeTag
				break
			}
		}
		if vendor == "intel" {
			plan.Env = append(plan.Env, gpu.VisibilityEnvForRuntime(runtimeTag, req.GPUs)...)
		} else {
			plan.Env = append(plan.Env, gpu.VisibilityEnv(vendor, req.GPUs)...)
		}
		plan.VRAMMiB = vramNeedMiB(info.Manifest.Resources().MinVRAMMiB, s.opts.VRAMHeadroomMiB)
	}
	return plan, nil
}

func (s *Scheduler) activeCountLocked() int {
	n := 0
	for _, r := range s.residents {
		// A draining resident still holds its process and VRAM, so it counts
		// against max_loaded/placement until the stop completes.
		if r.state == residentStarting || r.state == residentReady || r.state == residentBusy || r.state == residentDraining {
			n++
		}
	}
	return n
}

func (s *Scheduler) hasActiveLocked() bool {
	for _, r := range s.residents {
		if r.state == residentStarting || r.state == residentBusy || r.state == residentDraining {
			return true
		}
	}
	return false
}

func (s *Scheduler) hasIdleLocked() bool {
	for ref, r := range s.residents {
		if r.leases == 0 && r.state == residentReady && !s.protectedLocked(ref) {
			return true
		}
	}
	return false
}

// HasEvictable reports whether any idle, unprotected resident can be evicted
// to make room for another model.
func (s *Scheduler) HasEvictable(exclude string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.lruIdleLocked(exclude)
	return ok
}

// lruIdleLocked returns the least-recently-used idle resident, excluding ref.
func (s *Scheduler) lruIdleLocked(exclude string) (string, bool) {
	best := ""
	var bestTime time.Time
	for ref, r := range s.residents {
		if ref == exclude || r.leases != 0 || r.state != residentReady || s.protectedLocked(ref) {
			continue
		}
		if best == "" || r.lastUsed.Before(bestTime) {
			best, bestTime = ref, r.lastUsed
		}
	}
	return best, best != ""
}

// evictIdle stops one idle resident (LRU) and reports whether it did.
func (s *Scheduler) evictIdle(exclude string) bool {
	id := logID(s.waitRequestID(exclude))
	s.mu.Lock()
	ref, ok := s.lruIdleLocked(exclude)
	s.mu.Unlock()
	if !ok {
		s.evictLog(exclude, "none", "sched evict id=%s model=%s outcome=none", id, modelIDForRef(exclude))
		return false
	}
	if s.manager != nil && s.manager.InferenceBusy(ref) {
		// A background job still holds the serve host slot; keep the model.
		s.evictLog(exclude, "background_busy", "sched evict id=%s model=%s victim=%s outcome=skip reason=background_busy",
			id, modelIDForRef(exclude), modelIDForRef(ref))
		s.touch(ref)
		return false
	}
	s.mu.Lock()
	delete(s.evictLogged, exclude)
	s.mu.Unlock()
	serverLogf("sched evict id=%s model=%s victim=%s outcome=stop", id, modelIDForRef(exclude), modelIDForRef(ref))
	return s.drainAndStop(ref, drainReasonIdle)
}

// evictLog records an eviction outcome once per waiting episode. Acquire retries
// eviction every 50 ms, so logging each attempt would flood the service log.
func (s *Scheduler) evictLog(exclude, outcome, format string, args ...any) {
	s.mu.Lock()
	same := s.evictLogged[exclude] == outcome
	s.evictLogged[exclude] = outcome
	s.mu.Unlock()
	if !same {
		serverLogf(format, args...)
	}
}

// stopResident stops one scheduler-owned resident. It is a no-op when the
// resident has active leases.
func (s *Scheduler) stopResident(refStr string) {
	s.stopResidentFor("", refStr)
}

func (s *Scheduler) stopResidentFor(id, refStr string) {
	started := time.Now()
	s.mu.Lock()
	r := s.residents[refStr]
	if r == nil || r.leases > 0 || r.state == residentStopping {
		s.mu.Unlock()
		return
	}
	wasStarting := r.state == residentStarting
	startingCall := s.starting[refStr]
	call := s.stopping[refStr]
	if call == nil {
		call = &startCall{done: make(chan struct{})}
	}
	// beginStop may have stored this call already when the resident is draining.
	s.stopping[refStr] = call
	r.state = residentStopping
	s.broadcastLocked()
	s.mu.Unlock()

	if wasStarting {
		// Cancel the in-flight load, then wait for startResident to unload the
		// freshly created process. Waiting here keeps unload from deleting assets
		// while the child is still loading them, but it is bounded: a loader
		// stuck outside the context must not block eviction (or shutdown) forever.
		if startingCall != nil && startingCall.cancel != nil {
			startingCall.cancel()
		}
		select {
		case <-call.done:
		case <-time.After(stopResidentWait):
			s.emit("resident_stop_timeout", map[string]any{"model": modelIDForRef(refStr)})
			s.mu.Lock()
			if s.stopping[refStr] == call {
				delete(s.stopping, refStr)
			}
			if r := s.residents[refStr]; r != nil && r.state == residentStopping {
				delete(s.residents, refStr)
			}
			s.broadcastLocked()
			s.mu.Unlock()
			call.finish(nil)
		}
		return
	}

	if s.manager != nil {
		s.releaseManager(refStr)
	}

	s.mu.Lock()
	delete(s.residents, refStr)
	delete(s.stopping, refStr)
	s.broadcastLocked()
	s.mu.Unlock()
	call.finish(nil)
	s.emit("resident_stopped", map[string]any{"model": modelIDForRef(refStr)})
	if id == "" {
		id = s.waitRequestID(refStr)
	}
	// The stop is on the critical path of an eviction: the waiting model
	// cannot start until this process has released its memory.
	serverLogf("sched stopped id=%s model=%s outcome=stopped elapsed_ms=%.1f",
		logID(id), modelIDForRef(refStr), millisecondsSince(started))
}

// releaseManager drops the scheduler's claim on a resident. Production
// residents have no other owner (apps only prepare disk assets; the model page
// does not start processes), so the process stops. The legacy Manager owner API
// is still honored for in-process tests and must not be killed by idle stop.
func (s *Scheduler) releaseManager(refStr string) {
	if s.manager == nil {
		return
	}
	_, _ = s.manager.ReleaseFor(context.Background(), refStr, ownerScheduler)
}

// release ends one lease. A lease from a resident generation that was
// reconciled away (crash/OOM) or stopped must not affect its replacement.
func (s *Scheduler) release(refStr string, res *resident) {
	s.mu.Lock()
	if r := s.residents[refStr]; r != nil && r == res {
		if r.leases > 0 {
			r.leases--
		}
		if r.leases == 0 && r.state == residentBusy {
			r.state = residentReady
		}
		r.lastUsed = time.Now().UTC()
	}
	s.broadcastLocked()
	s.mu.Unlock()
}

// ErrActiveRequests is returned by ReleaseResident when a resident still has
// in-flight inference leases.
var ErrActiveRequests = errors.New("model has active requests")

// ErrBackgroundBusy is returned when the serve host still has background work.
var ErrBackgroundBusy = errors.New("model has background work in progress")

// Warm ensures a resident is started and ready without holding a lease. It is
// used by the explicit warm action; the model remains resident until idle
// release (unless its policy is resident).
func (s *Scheduler) Warm(ctx context.Context, refStr string) error {
	lease, err := s.Acquire(ctx, refStr)
	if err != nil {
		return err
	}
	lease.Release()
	return nil
}

// ReleaseResident safely stops a resident process, leaving cached files intact.
// It refuses while any request lease or serve-host background work remains.
func (s *Scheduler) ReleaseResident(refStr string) error {
	s.mu.Lock()
	r := s.residents[refStr]
	if r == nil {
		s.mu.Unlock()
		return nil
	}
	if r.leases > 0 {
		s.mu.Unlock()
		return ErrActiveRequests
	}
	s.mu.Unlock()
	if s.manager != nil && s.manager.InferenceBusy(refStr) {
		return ErrBackgroundBusy
	}
	s.stopResidentFor("release", refStr)
	return nil
}

// Stop stops a resident (used by force unload). Active requests lose their
// lease; the gateway must treat them as cancelled.
func (s *Scheduler) Stop(ctx context.Context, refStr string) error {
	serverLogf("sched unload id=unload model=%s outcome=stopping", modelIDForRef(refStr))
	s.mu.Lock()
	if r := s.residents[refStr]; r != nil {
		r.leases = 0
	}
	s.mu.Unlock()
	s.stopResidentFor("unload", refStr)
	if s.manager != nil {
		return s.manager.Unload(ctx, refStr)
	}
	return nil
}

// Busy reports whether ref is resident or starting/stopping. A ready resident
// with no leases is still "resident" for unload purposes.
func (s *Scheduler) Busy(refStr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileLocked()
	r := s.residents[refStr]
	return r != nil
}

// ActiveRequests reports the current lease count.
func (s *Scheduler) ActiveRequests(refStr string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.residents[refStr]; r != nil {
		return r.leases
	}
	return 0
}

// Resident reports whether the scheduler owns a resident for ref.
func (s *Scheduler) Resident(refStr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileLocked()
	_, ok := s.residents[refStr]
	return ok
}

// Drained reports whether ref has no active leases and is not starting/stopping.
func (s *Scheduler) Drained(refStr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.residents[refStr]
	if r == nil {
		return true
	}
	return r.leases == 0 && r.state != residentStarting && r.state != residentStopping
}

// States returns the current resident view.
func (s *Scheduler) States() map[string]ResidentInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileLocked()
	out := make(map[string]ResidentInfo, len(s.residents))
	for ref, r := range s.residents {
		out[ref] = ResidentInfo{
			Model: modelview.PublicModelID(modelview.Model{Ref: ref}), Ref: ref,
			State: r.state, Devices: append([]string(nil), r.devices...),
			ActiveRequests: r.leases, StartedAt: r.startedAt, LastUsed: r.lastUsed,
		}
	}
	return out
}

// Snapshot returns reservations and queued refs for /api/v1/scheduler.
func (s *Scheduler) Snapshot() SchedulerSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileLocked()
	out := SchedulerSnapshot{
		Reservations: make([]ResidentInfo, 0, len(s.residents)),
		Queue:        []string{},
	}
	for ref, r := range s.residents {
		out.Reservations = append(out.Reservations, ResidentInfo{
			Model: modelview.PublicModelID(modelview.Model{Ref: ref}), Ref: ref,
			State: r.state, Devices: append([]string(nil), r.devices...),
			ActiveRequests: r.leases, StartedAt: r.startedAt, LastUsed: r.lastUsed,
		})
		out.ActiveLeases += r.leases
	}
	out.Waiters = s.waiters
	sort.Slice(out.Reservations, func(i, j int) bool { return out.Reservations[i].Model < out.Reservations[j].Model })
	for ref, n := range s.waiting {
		if n > 0 {
			out.Queue = append(out.Queue, ref)
		}
	}
	sort.Strings(out.Queue)
	return out
}

// reconcileLocked drops state for processes that died outside the scheduler
// (crash, OOM kill), so the next request starts once instead of reusing a dead
// endpoint.
func (s *Scheduler) reconcileLocked() {
	if s.manager == nil {
		return
	}
	for ref, r := range s.residents {
		if r.state != residentReady && r.state != residentBusy {
			continue
		}
		if s.manager.IsRunning(ref) {
			continue
		}
		delete(s.residents, ref)
		s.broadcastLocked()
	}
}

func (s *Scheduler) enqueueLocked(refStr string) (<-chan struct{}, error) {
	if s.opts.QueueMax > 0 && s.waiters >= s.opts.QueueMax {
		return nil, &PlacementError{Code: "queue_full", Reason: "queue_full", Ref: refStr}
	}
	s.waiters++
	s.waiting[refStr]++
	return s.notify, nil
}

func (s *Scheduler) leaveQueue(refStr string) {
	s.mu.Lock()
	if s.waiters > 0 {
		s.waiters--
	}
	if n := s.waiting[refStr]; n > 1 {
		s.waiting[refStr] = n - 1
	} else {
		delete(s.waiting, refStr)
	}
	s.mu.Unlock()
}

func (s *Scheduler) broadcastLocked() {
	close(s.notify)
	s.notify = make(chan struct{})
}

func (s *Scheduler) emit(event string, data map[string]any) {
	if s.opts.Notify != nil {
		s.opts.Notify(event, data)
	}
}

// reap stops idle residents after idle_stop_seconds and force-cancels starts
// that blew past their deadline.
func (s *Scheduler) reap() {
	s.cancelOverdueStarts()

	s.mu.Lock()
	idle := s.opts.IdleStopSeconds
	if idle <= 0 {
		s.mu.Unlock()
		return
	}
	cutoff := time.Now().Add(-time.Duration(idle) * time.Second)
	s.reconcileLocked()
	var refs []string
	for ref, r := range s.residents {
		if s.protectedLocked(ref) {
			continue
		}
		if r.leases == 0 && r.state == residentReady && !r.lastUsed.IsZero() && r.lastUsed.Before(cutoff) {
			refs = append(refs, ref)
		}
	}
	s.mu.Unlock()
	for _, ref := range refs {
		if s.manager != nil && s.manager.InferenceBusy(ref) {
			// Background work (for example a responses background run) outlives
			// the HTTP request, so leases alone cannot keep the model alive.
			serverLogf("sched idle id=reaper model=%s outcome=keep reason=background_busy", modelIDForRef(ref))
			s.touch(ref)
			continue
		}
		serverLogf("sched idle id=reaper model=%s outcome=stop reason=idle_stop", modelIDForRef(ref))
		s.drainAndStop(ref, drainReasonIdle)
	}
}

// drainAndStop asks the serve host to stop accepting new work, waits for
// in-flight and background work to finish, then stops the process. If the host
// does not support draining (older bundle package) it falls back to the normal
// lease-guarded stop. If a lease appears during the drain, the stop is
// abandoned and the host resumes.
func (s *Scheduler) drainAndStop(refStr, reason string) bool {
	id := s.waitRequestID(refStr)
	call, ok := s.beginStop(refStr, reason)
	if !ok {
		return false
	}
	// Let requests that already hold a lease finish before asking the child to
	// drain. New requests now wait on the stop call instead of taking a lease.
	leaseWait := drainLeaseWait
	if reason == drainReasonPreempt {
		// A busy victim is only preemptable at a request boundary; give it time
		// to reach one without holding the waiting model past its placement
		// budget.
		leaseWait = drainPreemptLeaseWait
	}
	if !s.waitLeasesZeroCancelable(refStr, reason, leaseWait) {
		s.resumeStop(refStr, call)
		serverLogf("sched resume id=%s model=%s reason=lease_wait outcome=abandoned", logID(id), modelIDForRef(refStr))
		return false
	}
	if drainAfterLeaseWait != nil {
		drainAfterLeaseWait()
	}
	if s.drainCanceled(refStr, reason) {
		s.resumeStop(refStr, call)
		serverLogf("sched resume id=%s model=%s reason=canceled outcome=abandoned", logID(id), modelIDForRef(refStr))
		return false
	}
	if s.manager != nil {
		health, supported, drainErr := s.drainChildWait(refStr, reason, drainIdleWait)
		var lastHealth modelrun.ServeHealth
		drained := false
		switch {
		case drainErr != nil:
			// Drain control failed: fall back to the normal lease-guarded stop.
		case supported:
			lastHealth = health
			drained = health.Idle
		default:
			// Older serve host: drain was accepted but there is no blocking
			// wait. Poll /health with exponential backoff instead of fixed 50ms.
			deadline := time.Now().Add(drainIdleWait)
			backoff := 25 * time.Millisecond
			for time.Now().Before(deadline) {
				if s.drainCanceled(refStr, reason) {
					break
				}
				probed, ok := s.manager.ProbeHealth(context.Background(), refStr)
				if ok {
					lastHealth = probed
				}
				if ok && probed.Idle {
					drained = true
					break
				}
				time.Sleep(backoff)
				if backoff < 200*time.Millisecond {
					backoff *= 2
				}
			}
		}
		if drainErr == nil && !drained {
			_ = s.manager.Resume(context.Background(), refStr)
			s.resumeStop(refStr, call)
			if s.drainCanceled(refStr, reason) {
				serverLogf("sched resume id=%s model=%s reason=canceled outcome=abandoned", logID(id), modelIDForRef(refStr))
			} else {
				serverLogf("sched resume id=%s model=%s reason=not_idle outcome=abandoned active_tasks=%d queue_depth=%d in_flight=%d state=%s",
					logID(id), modelIDForRef(refStr), lastHealth.ActiveTasks, lastHealth.QueueDepth, lastHealth.InFlight, logValue(lastHealth.State))
			}
			return false
		}
	}
	if s.drainCanceled(refStr, reason) {
		if s.manager != nil {
			_ = s.manager.Resume(context.Background(), refStr)
		}
		s.resumeStop(refStr, call)
		serverLogf("sched resume id=%s model=%s reason=canceled outcome=abandoned", logID(id), modelIDForRef(refStr))
		return false
	}
	serverLogf("sched stop id=%s model=%s reason=%s outcome=stopping", logID(id), modelIDForRef(refStr), reason)
	s.stopResidentFor(id, refStr)
	if s.residentStoppingOrGone(refStr) {
		return true
	}
	if s.manager != nil {
		_ = s.manager.Resume(context.Background(), refStr)
	}
	s.resumeStop(refStr, call)
	serverLogf("sched resume id=%s model=%s reason=stop_aborted outcome=abandoned", logID(id), modelIDForRef(refStr))
	return false
}

// drainCanceledLocked is drainCanceled for callers already holding s.mu.
func (s *Scheduler) drainCanceledLocked(refStr, reason string) bool {
	if reason == drainReasonIdle {
		return s.drainWaiters[refStr] > 0
	}
	for other := range s.waitSince {
		if other != refStr {
			return false
		}
	}
	return true
}

// drainCanceled reports whether the reason for a drain disappeared: an idle
// drain is canceled by a new request for the model, and a preemption drain is
// canceled when no other model is waiting for placement.
func (s *Scheduler) drainCanceled(refStr, reason string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.drainCanceledLocked(refStr, reason)
}

// notifyChan returns the current broadcast channel; callers re-check state
// after waking because the channel is closed and replaced on every change.
func (s *Scheduler) notifyChan() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notify
}

// drainChildWait sends the blocking drain request while watching for a
// scheduler-side cancel (new request or no waiting model).
func (s *Scheduler) drainChildWait(refStr, reason string, timeout time.Duration) (modelrun.ServeHealth, bool, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			s.mu.Lock()
			if s.drainCanceledLocked(refStr, reason) {
				s.mu.Unlock()
				cancel()
				return
			}
			ch := s.notify
			s.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return
			}
		}
	}()
	health, supported, err := s.manager.DrainWait(ctx, refStr, timeout)
	cancel()
	<-done
	return health, supported, err
}

func (s *Scheduler) waitLeasesZeroCancelable(refStr, reason string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		if s.drainCanceledLocked(refStr, reason) {
			s.mu.Unlock()
			return false
		}
		r := s.residents[refStr]
		zero := r == nil || (r.leases == 0 && r.state != residentStarting)
		ch := s.notify
		s.mu.Unlock()
		if zero {
			return true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
			return false
		}
	}
}

func (s *Scheduler) residentStoppingOrGone(refStr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.residents[refStr]
	return r == nil || r.state == residentStopping
}

// touch refreshes a resident's last-used time so a busy background job is not
// immediately considered idle again on the next tick.
func (s *Scheduler) touch(refStr string) {
	s.mu.Lock()
	if r := s.residents[refStr]; r != nil {
		r.lastUsed = time.Now().UTC()
	}
	s.mu.Unlock()
}

// cancelOverdueStarts cancels model starts that exceeded their deadline. The
// manager reports its own readiness timeout first; this is the backstop for a
// loader that never returns (a native runtime stuck in an uninterruptible call),
// which would otherwise keep the resident "starting" until the next restart.
func (s *Scheduler) cancelOverdueStarts() {
	now := time.Now()
	s.mu.Lock()
	type overdueStart struct {
		ref       string
		id        string
		startedAt time.Time
	}
	var overdue []overdueStart
	for ref, r := range s.residents {
		if r.state != residentStarting || r.startDeadline.IsZero() || now.Before(r.startDeadline) {
			continue
		}
		// Detach the resident so the scheduler is usable again: a loader that
		// never returns would otherwise keep this ref "starting" forever, and
		// every request for it would burn the full wait budget. The start
		// goroutine still owns the process; if it ever becomes ready it
		// re-registers itself in startResident.
		delete(s.residents, ref)
		id := ""
		if call := s.starting[ref]; call != nil {
			id = call.requestID
			delete(s.starting, ref)
			if call.cancel != nil {
				call.cancel()
			}
			call.finish(errStartTimeout)
		}
		overdue = append(overdue, overdueStart{ref: ref, id: id, startedAt: r.startedAt})
	}
	if len(overdue) > 0 {
		s.broadcastLocked()
	}
	s.mu.Unlock()
	for _, item := range overdue {
		s.emit("resident_start_timeout", map[string]any{"model": modelIDForRef(item.ref)})
		serverLogf("sched start id=%s model=%s outcome=error code=deadline_exceeded elapsed_ms=%.1f",
			logID(item.id), modelIDForRef(item.ref), millisecondsSince(item.startedAt))
	}
}

// StartRetrySeconds reports how long a caller should wait before retrying a
// model that is still starting. When this daemon has started the model before,
// the hint is the expected time until ready (based on that last start); a start
// that is already past its expected time gets a short retry. Without history
// the hint is the remaining start budget. The result is always bounded by the
// remaining budget and clamped to 1..300; 0 means the model is not starting.
func (s *Scheduler) StartRetrySeconds(refStr string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.residents[refStr]
	if r == nil || r.startDeadline.IsZero() {
		return 0
	}
	// Prefer the manager's own budget: the scheduler's deadline is the later
	// backstop, and the caller should retry when the readiness loop gives up.
	deadline := r.startDeadline
	if !r.startedAt.IsZero() {
		if budget := r.startedAt.Add(s.opts.StartTimeout); budget.Before(deadline) {
			deadline = budget
		}
	}
	left := time.Until(deadline)
	if left <= 0 {
		return 1
	}
	if last, ok := s.lastStart[refStr]; ok && !r.startedAt.IsZero() {
		expected := time.Until(r.startedAt.Add(last))
		if expected < startRetryOverdue {
			expected = startRetryOverdue
		}
		if expected < left {
			left = expected
		}
	}
	secs := int((left + time.Second - 1) / time.Second)
	if secs > 300 {
		secs = 300
	}
	return secs
}

// startRetryOverdue is the retry hint for a start that has already taken
// longer than the model's previous start.
const startRetryOverdue = 2 * time.Second
