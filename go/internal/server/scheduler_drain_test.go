package server

import (
	"testing"
	"time"
)

func TestBeginStopMakesWaitersHoldAndResumeRestores(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}

	call, ok := s.beginStop(ref, drainReasonIdle)
	if !ok || call == nil {
		t.Fatal("beginStop did not start a drain")
	}
	if got := s.residents[ref].state; got != residentDraining {
		t.Fatalf("state = %s", got)
	}
	select {
	case <-call.done:
		t.Fatal("stop call finished before resume")
	default:
	}
	s.resumeStop(ref, call)
	if got := s.residents[ref].state; got != residentReady {
		t.Fatalf("state after resume = %s", got)
	}
	select {
	case <-call.done:
	default:
		t.Fatal("resume did not finish the stop call")
	}
}

func TestDrainAndStopStopsAnIdleResident(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
	if !s.drainAndStop(ref, drainReasonIdle) {
		t.Fatal("drainAndStop did not stop the resident")
	}
	if _, ok := s.residents[ref]; ok {
		t.Fatal("resident still present after drainAndStop")
	}
}

func TestStarvationPreemptsAnIdleVictim(t *testing.T) {
	victim := "xym/victim:1.0.0"
	waiter := "xym/waiter:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{StarvationSeconds: 15, SwitchCooldownSeconds: 15})
	s.residents[victim] = &resident{ref: victim, state: residentReady, lastUsed: time.Now().Add(-time.Hour)}
	s.mu.Lock()
	s.waitSince[waiter] = time.Now().Add(-20 * time.Second)
	s.mu.Unlock()
	s.maybePreemptBusy(waiter)
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		_, present := s.residents[victim]
		s.mu.Unlock()
		if !present {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("starvation did not preempt the victim")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIdleDrainResumesWhenARequestArrives(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
	s.mu.Lock()
	s.drainWaiters[ref] = 1
	s.mu.Unlock()
	if s.drainAndStop(ref, drainReasonIdle) {
		t.Fatal("idle drain completed despite a waiting request")
	}
	if got := s.residents[ref].state; got != residentReady {
		t.Fatalf("state after canceled drain = %s", got)
	}
}

func TestMinResidencyUsesReadyAt(t *testing.T) {
	victim := "xym/victim:1.0.0"
	waiter := "xym/waiter:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{StarvationSeconds: 15, SwitchCooldownSeconds: 15, MinResidencySeconds: 60})
	s.residents[victim] = &resident{
		ref: victim, state: residentReady,
		startedAt: time.Now().Add(-time.Hour),
		readyAt:   time.Now().Add(-10 * time.Second),
		lastUsed:  time.Now(),
	}
	s.mu.Lock()
	s.waitSince[waiter] = time.Now().Add(-20 * time.Second)
	s.mu.Unlock()
	s.maybePreemptBusy(waiter)
	s.mu.Lock()
	_, present := s.residents[victim]
	s.mu.Unlock()
	if !present {
		t.Fatal("victim was preempted before min residency from readyAt")
	}
	s.mu.Lock()
	s.residents[victim].readyAt = time.Now().Add(-2 * time.Minute)
	s.mu.Unlock()
	s.maybePreemptBusy(waiter)
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		_, present := s.residents[victim]
		s.mu.Unlock()
		if !present {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("victim was not preempted after min residency")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPreemptDrainResumesWhenNoModelWaits(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentReady, lastUsed: time.Now()}
	if s.drainAndStop(ref, drainReasonPreempt) {
		t.Fatal("preempt drain completed without a waiting model")
	}
	if got := s.residents[ref].state; got != residentReady {
		t.Fatalf("state after canceled preempt = %s", got)
	}
}

func TestWaitLeasesZeroCancelableWaitsForRelease(t *testing.T) {
	ref := "xym/demo:1.0.0"
	s := NewScheduler(nil, SchedulerOptions{})
	s.residents[ref] = &resident{ref: ref, state: residentBusy, leases: 1}
	done := make(chan bool, 1)
	go func() {
		done <- s.waitLeasesZeroCancelable(ref, drainReasonIdle, time.Second)
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("waitLeasesZeroCancelable returned while a lease was held")
	default:
	}
	s.mu.Lock()
	s.residents[ref].leases = 0
	s.residents[ref].state = residentReady
	s.mu.Unlock()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("waitLeasesZeroCancelable did not observe the release")
		}
	case <-time.After(time.Second):
		t.Fatal("waitLeasesZeroCancelable did not finish")
	}
}
