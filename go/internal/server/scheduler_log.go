package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// schedulerRequestIDKey carries the gateway request id into the scheduler so
// every admission decision can be correlated with the access log and the serve
// child's request log.
type schedulerRequestIDKey struct{}

func withSchedulerRequestID(ctx context.Context, id string) context.Context {
	id = strings.TrimSpace(id)
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, schedulerRequestIDKey{}, id)
}

func schedulerRequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(schedulerRequestIDKey{}).(string)
	return strings.TrimSpace(id)
}

var gatewayRequestSeq atomic.Uint64

// newGatewayRequestID returns a process-unique id used when the caller did not
// supply X-Request-Id. It is only for log correlation, not a public token.
func newGatewayRequestID() string {
	return fmt.Sprintf("gw-%x-%x", time.Now().UnixNano(), gatewayRequestSeq.Add(1))
}

func logID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "-"
	}
	return id
}

func logValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	return value
}

func millisecondsSince(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000
}

// placementFields maps a scheduler failure to stable, low-cardinality fields.
// The raw error text is never logged because it can contain paths or payloads.
func placementFields(err error) (code, reason string) {
	var pe *PlacementError
	switch {
	case errors.As(err, &pe):
		return logValue(pe.Code), logValue(pe.Reason)
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded", "-"
	case errors.Is(err, context.Canceled):
		return "canceled", "-"
	default:
		return "error", "-"
	}
}

// logAcquire writes exactly one line per Acquire call: its outcome, elapsed
// time, the request's position in the placement queue, and the resident state
// at return. Wait begin/end lines add the duration of a placement wait.
func (s *Scheduler) logAcquire(id, refStr string, lease *Lease, err error, started time.Time) {
	outcome := "lease"
	code, reason := "-", "-"
	if err != nil {
		outcome = "error"
		code, reason = placementFields(err)
	}
	s.mu.Lock()
	state, leases := "-", 0
	if r := s.residents[refStr]; r != nil {
		state = r.state
		leases = r.leases
	}
	waiting := s.waiting[refStr]
	waiters := s.waiters
	queueDepth := len(s.waiting)
	s.mu.Unlock()
	serverLogf(
		"sched acquire id=%s model=%s outcome=%s code=%s reason=%s elapsed_ms=%.1f state=%s leases=%d waiting=%d waiters=%d queue_depth=%d",
		logID(id), modelIDForRef(refStr), outcome, code, reason,
		millisecondsSince(started), state, leases, waiting, waiters, queueDepth,
	)
}

// waitRequestID returns the request id that started a placement wait for ref.
func (s *Scheduler) waitRequestID(refStr string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitIDs[refStr]
}
