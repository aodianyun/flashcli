// Package runtimecontrol implements the local control plane for a shared
// flashserver runtime. The agent process exposes a small JSON/SSE API and
// delegates service lifecycle to an OS-specific adapter.
package runtimecontrol

import (
	"context"
	"time"
)

// State is the lifecycle state reported by the control plane.
type State string

const (
	StateAbsent         State = "absent"
	StateInstalling     State = "installing"
	StateStarting       State = "starting"
	StateReady          State = "ready"
	StateStopping       State = "stopping"
	StateStopped        State = "stopped"
	StateFailed         State = "failed"
	StateRebootRequired State = "reboot_required"
	StateIncompatible   State = "incompatible"
)

// Progress phases are the stable names reported while an install runs.
const (
	PhasePreparing  = "preparing"
	PhaseDownload   = "downloading"
	PhaseVerify     = "verifying"
	PhaseInstall    = "installing"
	PhaseStart      = "starting"
	PhaseHealth     = "checking_health"
	PhaseDone       = "done"
	PhaseFailed     = "failed"
	PhaseRepair     = "repairing"
	PhaseNegotiate  = "negotiating"
	PhaseCompatible = "compatible"
)

// Status is the snapshot returned by GET /v1/runtime/status and sent over SSE.
type Status struct {
	Schema           int    `json:"schema"`
	State            State  `json:"state"`
	Version          string `json:"version,omitempty"`
	RuntimeVersion   string `json:"runtime_version,omitempty"`
	MinCompatible    string `json:"min_compatible,omitempty"`
	Compatible       bool   `json:"compatible"`
	APIURL           string `json:"api_url,omitempty"`
	Service          string `json:"service"`
	ServiceInstalled bool   `json:"service_installed"`
	ServiceActive    bool   `json:"service_active"`
	Health           bool   `json:"health"`
	// Autostart is nil when the adapter cannot report it (unsupported or the
	// query failed); true/false otherwise.
	Autostart      *bool     `json:"autostart,omitempty"`
	RebootRequired bool      `json:"reboot_required"`
	Error          string    `json:"error,omitempty"`
	Progress       *Progress `json:"progress,omitempty"`
	Seq            uint64    `json:"seq"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Progress is one install progress tick. Percent is 0-100 and Phase is
// one of the Phase* constants. Message is optional human-readable detail.
type Progress struct {
	Schema    int       `json:"schema"`
	Phase     string    `json:"phase"`
	Percent   int       `json:"percent"`
	Message   string    `json:"message,omitempty"`
	Version   string    `json:"version,omitempty"`
	Seq       uint64    `json:"seq"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Event is one SSE event. Type is "status" for lifecycle changes, "progress"
// for install ticks, and "heartbeat" for keepalives.
type Event struct {
	Type     string    `json:"type"`
	Status   *Status   `json:"status,omitempty"`
	Progress *Progress `json:"progress,omitempty"`
}

// Reporter receives progress ticks from an install implementation.
type Reporter func(Progress)

// Operator installs the runtime on behalf of the Agent. The flashserver-setup
// process owns the actual mutation; the Agent only orchestrates it so hosts
// never invoke setup directly.
type Operator interface {
	// Install installs an absent runtime. It is a no-op when already installed.
	Install(ctx context.Context, report Reporter) error
}

// DeviceIDRefresher is implemented by operators that can delegate the explicit
// persistent device identity refresh to the platform setup binary.
type DeviceIDRefresher interface {
	PreviewRefreshDeviceID(ctx context.Context) (bool, error)
	RefreshDeviceID(ctx context.Context, report Reporter) (bool, error)
}

// ErrorResponse is the stable error envelope returned by the control API.
type ErrorResponse struct {
	Error APIError `json:"error"`
}

// APIError carries a machine-readable code plus a user-facing message.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
