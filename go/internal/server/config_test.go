package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigValidation(t *testing.T) {
	valid := Config{MaxLoaded: 2, VRAMHeadroomMiB: 512, IdleStopSeconds: 600, QueueTimeoutSeconds: 30, QueueMax: 64, CPUFallback: "no-gpu-runtime"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"max loaded", Config{MaxLoaded: -1}, "max_loaded"},
		{"headroom", Config{VRAMHeadroomMiB: -1}, "vram_headroom_mib"},
		{"idle", Config{IdleStopSeconds: -1}, "idle_stop_seconds"},
		{"start wait", Config{ResidentStartWaitSeconds: -1}, "resident_start_wait_seconds"},
		{"placement wait", Config{QueueTimeoutSeconds: -1}, "queue_timeout_seconds"},
		{"placement wait", Config{PlacementWaitSeconds: -1}, "placement_wait_seconds"},
		{"inference wait", Config{InferenceWaitSeconds: -1}, "inference_wait_seconds"},
		{"queue max", Config{QueueMax: -1}, "queue_max"},
		{"inference queue max", Config{InferenceQueueMax: -1}, "inference_queue_max"},
		{"non gated timeout", Config{NonGatedTimeoutSeconds: -1}, "non_gated_timeout_seconds"},
		{"min residency", Config{MinResidencySeconds: -1}, "min_residency_seconds"},
		{"starvation", Config{StarvationSeconds: -1}, "starvation_seconds"},
		{"switch cooldown", Config{SwitchCooldownSeconds: -1}, "switch_cooldown_seconds"},
		{"cpu fallback", Config{CPUFallback: "always"}, "cpu_fallback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBuildSchedulerUsesConfigDefaults(t *testing.T) {
	s := New("127.0.0.1:8790")
	if s.Scheduler == nil {
		t.Fatal("scheduler not built")
	}
	if s.CPUFallback != "no-gpu-runtime" || !s.AutoPull {
		t.Fatalf("defaults = cpu=%q auto_pull=%t", s.CPUFallback, s.AutoPull)
	}
}

func TestConfigDefaultMaxLoadedIsUnlimited(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	cfg := Config{Addr: "127.0.0.1:8790"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config rejected: %v", err)
	}
	s := NewFromConfig(cfg)
	if s.Manager == nil || s.Scheduler == nil {
		t.Fatal("manager/scheduler not built")
	}
	if s.Manager.opts.MaxLoaded != 0 {
		t.Fatalf("manager max_loaded = %d, want 0 (unlimited)", s.Manager.opts.MaxLoaded)
	}
	if s.Scheduler.opts.MaxLoaded != 0 {
		t.Fatalf("scheduler max_loaded = %d, want 0 (unlimited)", s.Scheduler.opts.MaxLoaded)
	}
	if used, max := s.Manager.Slots(); used != 0 || max != 0 {
		t.Fatalf("slots = %d/%d, want 0/0", used, max)
	}
	if m := NewManager(nil); m.opts.MaxLoaded != 0 {
		t.Fatalf("NewManager default max_loaded = %d, want 0", m.opts.MaxLoaded)
	}

	// An explicit positive limit is still honored.
	limited := NewFromConfig(Config{Addr: "127.0.0.1:8790", MaxLoaded: 2})
	if limited.Manager.opts.MaxLoaded != 2 || limited.Scheduler.opts.MaxLoaded != 2 {
		t.Fatalf("configured limit = manager %d scheduler %d, want 2",
			limited.Manager.opts.MaxLoaded, limited.Scheduler.opts.MaxLoaded)
	}
}

func TestLoadConfigHonorsExplicitZeroAdmissionSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flashserver.json")
	body := `{"addr":"127.0.0.1:8790","inference_wait_seconds":0,"inference_queue_max":0}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewFromConfig(cfg)
	if s.InferenceWaitSeconds != 0 || s.InferenceQueueMax != 0 {
		t.Fatalf("explicit zero lost: wait=%d queue_max=%d", s.InferenceWaitSeconds, s.InferenceQueueMax)
	}
	if s.Scheduler.opts.InferenceWaitSeconds != 0 || s.Scheduler.opts.InferenceQueueMax != 0 {
		t.Fatalf("scheduler zero lost: %+v", s.Scheduler.opts)
	}
}

func TestLoadConfigKeepsAdmissionDefaultsWhenAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flashserver.json")
	if err := os.WriteFile(path, []byte(`{"addr":"127.0.0.1:8790"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewFromConfig(cfg)
	if s.InferenceWaitSeconds != 30 || s.InferenceQueueMax != 16 {
		t.Fatalf("defaults lost: wait=%d queue_max=%d", s.InferenceWaitSeconds, s.InferenceQueueMax)
	}
}

func TestLoadConfigCarriesLicenseCode(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "flashserver.json")
	if err := os.WriteFile(path, []byte(`{"addr":"127.0.0.1:8790","license_code":"FH-CONFIG-0001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewFromConfig(cfg)
	if s.LicenseCode != "FH-CONFIG-0001" {
		t.Fatalf("LicenseCode = %q", s.LicenseCode)
	}
}

func TestApplyRuntimeConfigSplitsAdmissionSettings(t *testing.T) {
	s := &Server{}
	applyRuntimeConfig(s, Config{
		QueueTimeoutSeconds:    30,
		PlacementWaitSeconds:   120,
		InferenceWaitSeconds:   25,
		InferenceQueueMax:      12,
		NonGatedTimeoutSeconds: 20,
		MinResidencySeconds:    70,
		StarvationSeconds:      80,
		SwitchCooldownSeconds:  90,
	})
	if s.QueueTimeoutSeconds != 120 || s.InferenceWaitSeconds != 25 {
		t.Fatalf("waits = placement %d inference %d", s.QueueTimeoutSeconds, s.InferenceWaitSeconds)
	}
	if s.InferenceQueueMax != 12 || s.NonGatedTimeoutSeconds != 20 {
		t.Fatalf("bounds = queue %d non-gated %d", s.InferenceQueueMax, s.NonGatedTimeoutSeconds)
	}
	if s.MinResidencySeconds != 70 || s.StarvationSeconds != 80 || s.SwitchCooldownSeconds != 90 {
		t.Fatalf("preemption = %d/%d/%d", s.MinResidencySeconds, s.StarvationSeconds, s.SwitchCooldownSeconds)
	}

	legacy := &Server{}
	applyRuntimeConfig(legacy, Config{QueueTimeoutSeconds: 33})
	if legacy.QueueTimeoutSeconds != 33 {
		t.Fatalf("legacy placement wait = %d", legacy.QueueTimeoutSeconds)
	}
}
