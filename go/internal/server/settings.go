package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/mirror"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/version"
)

// mirrorState is the flat mirror block used by the settings payload and the
// management WebSocket ("mirror" events).
func mirrorState() map[string]any {
	mirror.Apply()
	return map[string]any{
		"enabled":       mirror.Enabled(),
		"pip_index_url": os.Getenv("PIP_INDEX_URL"),
		"hf_endpoint":   os.Getenv("HF_ENDPOINT"),
		"git_proxy":     os.Getenv("FLASHCLI_GIT_PROXY"),
		"install_repo":  os.Getenv("FLASHCLI_INSTALL_REPO"),
	}
}

// effectiveIdleStopSeconds is the value the scheduler actually uses (600 by
// default, 0 when disabled from the settings page).
func (s *Server) effectiveIdleStopSeconds() int {
	if s.Scheduler != nil {
		return s.Scheduler.IdleStopSeconds()
	}
	if s.idleStopOverride {
		return s.IdleStopSeconds
	}
	if s.IdleStopSeconds > 0 {
		return s.IdleStopSeconds
	}
	return 600
}

func maskLicenseCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	runes := []rune(code)
	if len(runes) <= 4 {
		return "****"
	}
	return "****" + string(runes[len(runes)-4:])
}

// flashhubSettingsState exposes only whether a License is active and its
// masked tail. The full code remains in the loopback-only device-info payload.
func (s *Server) flashhubSettingsState() map[string]any {
	code := s.licenseCode()
	return map[string]any{
		"license_code_set":    code != "",
		"license_code_masked": maskLicenseCode(code),
	}
}

// settingsPayload is the read model for GET /api/v1/settings. Only fields
// listed in `writable` may be changed through PATCH; the rest are effective
// values from the daemon config and process environment.
func (s *Server) settingsPayload() map[string]any {
	maxLoaded := 0
	if s.Scheduler != nil {
		maxLoaded = s.Scheduler.MaxLoaded()
	} else if s.Manager != nil {
		_, maxLoaded = s.Manager.Slots()
	}
	return map[string]any{
		"mirror":   mirrorState(),
		"flashhub": s.flashhubSettingsState(),
		"scheduler": map[string]any{
			"vram_headroom_mib":              s.vramHeadroomMiB(),
			"max_loaded":                     maxLoaded,
			"idle_stop_seconds":              s.effectiveIdleStopSeconds(),
			"resident_start_wait_seconds":    s.ResidentStartWaitSeconds,
			"resident_start_timeout_seconds": int(s.startTimeout() / time.Second),
			"queue_timeout_seconds":          s.QueueTimeoutSeconds,
			"placement_wait_seconds":         s.QueueTimeoutSeconds,
			"inference_wait_seconds":         s.InferenceWaitSeconds,
			"queue_max":                      s.QueueMax,
			"inference_queue_max":            s.InferenceQueueMax,
			"non_gated_timeout_seconds":      s.NonGatedTimeoutSeconds,
			"min_residency_seconds":          s.MinResidencySeconds,
			"starvation_seconds":             s.StarvationSeconds,
			"switch_cooldown_seconds":        s.SwitchCooldownSeconds,
			"auto_pull":                      s.AutoPull,
			"cpu_fallback":                   s.CPUFallback,
		},
		"server": map[string]any{
			"addr":         s.Addr,
			"auth_enabled": s.authEnabled(),
			"version":      version.Version,
		},
		"paths": map[string]any{
			"home":    paths.Home(),
			"bundles": paths.Bundles(),
			"models":  paths.Models(),
		},
		"writable": []string{"mirror.enabled", "flashhub.license_code", "scheduler.idle_stop_seconds", "scheduler.max_loaded"},
	}
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsPayload())
}

// patchSettings serves PATCH /api/v1/settings. The body is a partial typed
// object; unknown or read-only sections are rejected instead of silently
// ignored. Hot-writable fields: mirror.enabled, flashhub.license_code,
// scheduler.idle_stop_seconds (0 disables idle stop) and scheduler.max_loaded
// (0 = no slot limit).
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mirror *struct {
			Enabled *bool `json:"enabled"`
		} `json:"mirror"`
		Scheduler json.RawMessage `json:"scheduler"`
		Flashhub  json.RawMessage `json:"flashhub"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	changed := false
	idle := 0
	maxLoaded := 0
	hasIdle := false
	hasMaxLoaded := false
	hasLicense := false
	licenseCode := ""
	if len(req.Scheduler) > 0 {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(req.Scheduler, &raw); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		for key := range raw {
			if key != "idle_stop_seconds" && key != "max_loaded" {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "only scheduler.idle_stop_seconds and scheduler.max_loaded are writable; other scheduler settings need a daemon restart",
				})
				return
			}
		}
		if value, ok := raw["idle_stop_seconds"]; ok {
			if err := json.Unmarshal(value, &idle); err != nil || idle < 0 {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "idle_stop_seconds must be an integer >= 0 (0 disables idle stop)",
				})
				return
			}
			hasIdle = true
		}
		if value, ok := raw["max_loaded"]; ok {
			if err := json.Unmarshal(value, &maxLoaded); err != nil || maxLoaded < 0 {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "max_loaded must be an integer >= 0 (0 means no slot limit)",
				})
				return
			}
			hasMaxLoaded = true
		}
		if !hasIdle && !hasMaxLoaded {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "send scheduler.idle_stop_seconds and/or scheduler.max_loaded",
			})
			return
		}
		changed = true
	}

	if len(req.Flashhub) > 0 {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(req.Flashhub, &raw); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		for key := range raw {
			if key != "license_code" {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "only flashhub.license_code is writable",
				})
				return
			}
		}
		value, ok := raw["license_code"]
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "send flashhub.license_code",
			})
			return
		}
		if strings.TrimSpace(string(value)) == "null" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "license_code must be a string",
			})
			return
		}
		if err := json.Unmarshal(value, &licenseCode); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "license_code must be a string",
			})
			return
		}
		licenseCode = strings.TrimSpace(licenseCode)
		hasLicense = true
		changed = true
	}

	if req.Mirror != nil && req.Mirror.Enabled != nil {
		if err := mirror.SetEnabled(*req.Mirror.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		changed = true
	}

	if !changed {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "no writable setting: send mirror.enabled, flashhub.license_code and/or scheduler.idle_stop_seconds/scheduler.max_loaded",
		})
		return
	}

	if hasIdle {
		s.IdleStopSeconds = idle
		s.idleStopOverride = true
		if s.Scheduler != nil {
			s.Scheduler.SetIdleStopSeconds(idle)
		}
	}
	if hasMaxLoaded {
		// Set the scheduler and then the manager. The setters never hold both
		// locks at once, which keeps the s.mu -> m.mu order used by planLocked.
		if s.Scheduler != nil {
			s.Scheduler.SetMaxLoaded(maxLoaded)
		}
		if s.Manager != nil {
			s.Manager.SetMaxLoaded(maxLoaded)
		}
	}
	if hasIdle || hasMaxLoaded || hasLicense {
		override, _ := loadSettingsOverride()
		if hasIdle {
			override.IdleStopSeconds = &idle
		}
		if hasMaxLoaded {
			override.MaxLoaded = &maxLoaded
		}
		if hasLicense {
			override.LicenseCode = &licenseCode
		}
		if err := saveSettingsOverride(override); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	if hasLicense {
		s.setRuntimeLicenseCode(licenseCode)
		// Push the new binding immediately through the same asynchronous,
		// non-blocking, retrying path used at startup. The setting is already
		// persisted.
		go s.reportDevice(context.Background())
	}

	writeJSON(w, http.StatusOK, s.settingsPayload())
}
