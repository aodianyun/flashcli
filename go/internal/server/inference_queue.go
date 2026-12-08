package server

import (
	"context"
	"net/http"
	"sync"
)

// inferenceQueues bounds the number of requests that may wait for a model whose
// serve.concurrency is exactly 1. Requests for concurrency > 1 bypass this
// queue and are admitted by the bundle's own serve gate.
type inferenceQueues struct {
	mu      sync.Mutex
	gates   map[string]*inferenceGate
	waiters int
	max     int
}

type inferenceGate struct {
	sem     chan struct{}
	limit   int
	pending int
}

func newInferenceQueues(max int) *inferenceQueues {
	if max <= 0 {
		max = defaultInferenceQueueMax
	}
	return &inferenceQueues{gates: map[string]*inferenceGate{}, max: max}
}

const defaultInferenceQueueMax = 64

// acquireInferenceSlot waits until the model's single inference slot is free.
// It is used only when serve.concurrency == 1. It returns a release function,
// or a 429 when the wait queue is full.
func (s *Server) acquireInferenceSlot(ctx context.Context, refStr string, limit int, modelID string) (func(), *gatewayFailure) {
	if limit <= 0 {
		return func() {}, nil
	}
	s.inferenceMu.Lock()
	if s.inference == nil {
		s.inference = newInferenceQueues(s.QueueMax)
	}
	queues := s.inference
	s.inferenceMu.Unlock()
	return queues.acquire(ctx, refStr, limit, modelID)
}

func (q *inferenceQueues) acquire(ctx context.Context, refStr string, limit int, modelID string) (func(), *gatewayFailure) {
	q.mu.Lock()
	gate := q.gates[refStr]
	if gate == nil || (gate.limit != limit && len(gate.sem) == 0 && gate.pending == 0) {
		gate = &inferenceGate{sem: make(chan struct{}, limit), limit: limit}
		q.gates[refStr] = gate
	}
	// Take a free slot immediately when possible.
	select {
	case gate.sem <- struct{}{}:
		q.mu.Unlock()
		return func() { <-gate.sem }, nil
	default:
	}
	if q.max > 0 && q.waiters >= q.max {
		q.mu.Unlock()
		return nil, &gatewayFailure{
			Status: http.StatusTooManyRequests, Code: "queue_full", Type: "server_busy",
			Message: "the model inference queue is full", Ref: modelID, Retry: 5,
		}
	}
	q.waiters++
	gate.pending++
	q.mu.Unlock()

	select {
	case gate.sem <- struct{}{}:
		q.mu.Lock()
		q.waiters--
		gate.pending--
		q.mu.Unlock()
		return func() { <-gate.sem }, nil
	case <-ctx.Done():
		q.mu.Lock()
		q.waiters--
		gate.pending--
		q.mu.Unlock()
		return nil, &gatewayFailure{
			Status: 499, Code: "client_closed", Type: "invalid_request_error",
			Message: "client closed the request", Ref: modelID,
		}
	}
}
