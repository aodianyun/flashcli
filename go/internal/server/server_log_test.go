package server

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestLogSchedulerConfigPrintsEffectivePolicy(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	}()

	s := &Server{
		QueueTimeoutSeconds:      120,
		InferenceWaitSeconds:     30,
		QueueMax:                 64,
		InferenceQueueMax:        16,
		NonGatedTimeoutSeconds:   30,
		MinResidencySeconds:      60,
		StarvationSeconds:        60,
		SwitchCooldownSeconds:    60,
		ResidentStartWaitSeconds: 10,
		AutoPull:                 true,
		CPUFallback:              "no-gpu-runtime",
	}
	s.ResidentStartTimeoutSeconds = 120
	s.Scheduler = NewScheduler(nil, SchedulerOptions{MaxLoaded: 0})
	s.logSchedulerConfig()

	out := buf.String()
	for _, want := range []string{
		"sched config placement_wait_seconds=120",
		"sched config inference_wait_seconds=30",
		"sched config queue_max=64",
		"sched config inference_queue_max=16",
		"sched config non_gated_timeout_seconds=30",
		"sched config min_residency_seconds=60",
		"sched config starvation_seconds=60",
		"sched config switch_cooldown_seconds=60",
		"sched config resident_start_timeout_seconds=120",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}
