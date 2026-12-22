package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// Config is the on-disk flashserver configuration written by flashserver-setup.
type Config struct {
	Addr            string `json:"addr"`
	Token           string `json:"token,omitempty"`
	LicenseCode     string `json:"license_code,omitempty"`
	FlashcliBin     string `json:"flashcli_bin,omitempty"`
	PublicHost      string `json:"public_host,omitempty"`
	ServeHost       string `json:"serve_host,omitempty"`
	LogDir          string `json:"log_dir,omitempty"`
	MaxLoaded       int    `json:"max_loaded,omitempty"`
	VRAMHeadroomMiB int    `json:"vram_headroom_mib,omitempty"`

	IdleStopSeconds             int    `json:"idle_stop_seconds,omitempty"`
	ResidentStartWaitSeconds    int    `json:"resident_start_wait_seconds,omitempty"`
	ResidentStartTimeoutSeconds int    `json:"resident_start_timeout_seconds,omitempty"`
	QueueTimeoutSeconds         int    `json:"queue_timeout_seconds,omitempty"`
	PlacementWaitSeconds        int    `json:"placement_wait_seconds,omitempty"`
	InferenceWaitSeconds        int    `json:"inference_wait_seconds,omitempty"`
	QueueMax                    int    `json:"queue_max,omitempty"`
	InferenceQueueMax           int    `json:"inference_queue_max,omitempty"`
	NonGatedTimeoutSeconds      int    `json:"non_gated_timeout_seconds,omitempty"`
	MinResidencySeconds         int    `json:"min_residency_seconds,omitempty"`
	StarvationSeconds           int    `json:"starvation_seconds,omitempty"`
	SwitchCooldownSeconds       int    `json:"switch_cooldown_seconds,omitempty"`
	AutoPull                    *bool  `json:"auto_pull,omitempty"`
	CPUFallback                 string `json:"cpu_fallback,omitempty"`

	// present records the JSON keys that were explicitly set. Zero is a
	// meaningful value for the admission knobs (inference_wait_seconds=0
	// rejects immediately, inference_queue_max=0 is an unlimited queue), so
	// applying the config must distinguish "absent" from "explicit zero".
	present map[string]struct{}
}

// UnmarshalJSON records explicit keys so applyRuntimeConfig can honor zero.
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*c = Config(decoded)
	c.present = make(map[string]struct{}, len(keys))
	for key := range keys {
		c.present[key] = struct{}{}
	}
	return nil
}

func (c Config) has(key string) bool {
	_, ok := c.present[key]
	return ok
}

// Validate fails fast on invalid configuration.
func (c Config) Validate() error {
	if c.MaxLoaded < 0 {
		return fmt.Errorf("max_loaded must be >= 0")
	}
	if c.VRAMHeadroomMiB < 0 {
		return fmt.Errorf("vram_headroom_mib must be >= 0")
	}
	if c.IdleStopSeconds < 0 {
		return fmt.Errorf("idle_stop_seconds must be >= 0")
	}
	if c.ResidentStartWaitSeconds < 0 {
		return fmt.Errorf("resident_start_wait_seconds must be >= 0")
	}
	if c.ResidentStartTimeoutSeconds < 0 {
		return fmt.Errorf("resident_start_timeout_seconds must be >= 0")
	}
	if c.QueueTimeoutSeconds < 0 {
		return fmt.Errorf("queue_timeout_seconds must be >= 0")
	}
	if c.PlacementWaitSeconds < 0 {
		return fmt.Errorf("placement_wait_seconds must be >= 0")
	}
	if c.InferenceWaitSeconds < 0 {
		return fmt.Errorf("inference_wait_seconds must be >= 0")
	}
	if c.QueueMax < 0 {
		return fmt.Errorf("queue_max must be >= 0")
	}
	if c.InferenceQueueMax < 0 {
		return fmt.Errorf("inference_queue_max must be >= 0")
	}
	if c.NonGatedTimeoutSeconds < 0 {
		return fmt.Errorf("non_gated_timeout_seconds must be >= 0")
	}
	if c.MinResidencySeconds < 0 {
		return fmt.Errorf("min_residency_seconds must be >= 0")
	}
	if c.StarvationSeconds < 0 {
		return fmt.Errorf("starvation_seconds must be >= 0")
	}
	if c.SwitchCooldownSeconds < 0 {
		return fmt.Errorf("switch_cooldown_seconds must be >= 0")
	}
	switch c.CPUFallback {
	case "", "no-gpu-runtime", "disabled":
	default:
		return fmt.Errorf(`cpu_fallback must be "no-gpu-runtime" or "disabled"`)
	}
	return nil
}

// LoadConfig reads a JSON config file.
func LoadConfig(path string) (Config, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(blob, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// NewFromConfig builds a server from config.
func NewFromConfig(cfg Config) *Server {
	s := New(cfg.Addr)
	s.Token = cfg.Token
	s.LicenseCode = cfg.LicenseCode
	if cfg.LogDir != "" {
		s.LogDir = cfg.LogDir
	}
	s.FlashcliBin = cfg.FlashcliBin
	s.ServeHost = cfg.ServeHost
	s.PublicHost = cfg.PublicHost
	// Apply the runtime knobs before building the manager: the manager owns the
	// readiness budget, which the scheduler mirrors as a backstop.
	applyRuntimeConfig(s, cfg)
	if s.Manager != nil {
		s.Manager = NewManagerWithOptions(modelrun.FlashcliLauncher{
			// Child serve endpoints are internal to the gateway: always bind
			// loopback, never the configured LAN host.
			Bin: cfg.FlashcliBin, Host: "127.0.0.1", PublicHost: cfg.PublicHost, LogDir: s.LogDir,
		}, ManagerOptions{
			MaxLoaded:     cfg.MaxLoaded,
			GPU:           s.GPU,
			Inspect:       s.inspectBundleCached,
			ServeSettings: s.ServeSettings,
			StatePath:     filepath.Join(paths.Home(), "flashserver", "models.json"),
			StartTimeout:  s.startTimeout(),
		})
	}
	s.buildScheduler()
	return s
}

// applyRuntimeConfig copies scheduler/gateway configuration onto the server.
func applyRuntimeConfig(s *Server, cfg Config) {
	s.VRAMHeadroomMiB = cfg.VRAMHeadroomMiB
	if cfg.IdleStopSeconds > 0 {
		s.IdleStopSeconds = cfg.IdleStopSeconds
	}

	if cfg.ResidentStartWaitSeconds > 0 {
		s.ResidentStartWaitSeconds = cfg.ResidentStartWaitSeconds
	}
	if cfg.ResidentStartTimeoutSeconds > 0 {
		s.ResidentStartTimeoutSeconds = cfg.ResidentStartTimeoutSeconds
	}
	if cfg.QueueTimeoutSeconds > 0 {
		s.QueueTimeoutSeconds = cfg.QueueTimeoutSeconds
	}
	if cfg.PlacementWaitSeconds > 0 {
		s.QueueTimeoutSeconds = cfg.PlacementWaitSeconds
	}
	if cfg.InferenceWaitSeconds > 0 || cfg.has("inference_wait_seconds") {
		s.InferenceWaitSeconds = cfg.InferenceWaitSeconds
	}
	if cfg.QueueMax > 0 {
		s.QueueMax = cfg.QueueMax
	}
	if cfg.InferenceQueueMax > 0 || cfg.has("inference_queue_max") {
		s.InferenceQueueMax = cfg.InferenceQueueMax
	}
	if cfg.NonGatedTimeoutSeconds > 0 {
		s.NonGatedTimeoutSeconds = cfg.NonGatedTimeoutSeconds
	}
	if cfg.MinResidencySeconds > 0 {
		s.MinResidencySeconds = cfg.MinResidencySeconds
	}
	if cfg.StarvationSeconds > 0 {
		s.StarvationSeconds = cfg.StarvationSeconds
	}
	if cfg.SwitchCooldownSeconds > 0 {
		s.SwitchCooldownSeconds = cfg.SwitchCooldownSeconds
	}
	if cfg.AutoPull != nil {
		s.AutoPull = *cfg.AutoPull
	}
	if cfg.CPUFallback != "" {
		s.CPUFallback = cfg.CPUFallback
	}
}
