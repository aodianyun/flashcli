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
	StateUpgrading      State = "upgrading"
	StateFailed         State = "failed"
	StateRebootRequired State = "reboot_required"
	StateIncompatible   State = "incompatible"
)

// Progress phases are the stable names reported while an install/upgrade runs.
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
	PhaseAgent      = "upgrading_agent"
	PhaseNegotiate  = "negotiating"
	PhaseCompatible = "compatible"
)

// Status is the snapshot returned by GET /v1/runtime/status and sent over SSE.
type Status struct {
	Schema           int       `json:"schema"`
	State            State     `json:"state"`
	Version          string    `json:"version,omitempty"`
	RuntimeVersion   string    `json:"runtime_version,omitempty"`
	MinCompatible    string    `json:"min_compatible,omitempty"`
	Compatible       bool      `json:"compatible"`
	APIURL           string    `json:"api_url,omitempty"`
	Service          string    `json:"service"`
	ServiceInstalled bool      `json:"service_installed"`
	ServiceActive    bool      `json:"service_active"`
	Health           bool      `json:"health"`
	RebootRequired   bool      `json:"reboot_required"`
	Error            string    `json:"error,omitempty"`
	Progress         *Progress `json:"progress,omitempty"`
	Seq              uint64    `json:"seq"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Progress is one install/upgrade progress tick. Percent is 0-100 and Phase is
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
// for install/upgrade ticks, and "heartbeat" for keepalives.
type Event struct {
	Type     string    `json:"type"`
	Status   *Status   `json:"status,omitempty"`
	Progress *Progress `json:"progress,omitempty"`
}

// UpgradeRequest is the body of POST /v1/runtime/upgrade.
type UpgradeRequest struct {
	// Version is the target release. Empty means "latest".
	Version string `json:"version"`
	// AllowDowngrade permits installing an older release. Defaults to false.
	AllowDowngrade bool `json:"allow_downgrade"`
}

// Reporter receives progress ticks from an install/upgrade implementation.
type Reporter func(Progress)

// Operator installs and upgrades the runtime on behalf of the Agent. The
// flashserver-setup process owns the actual mutation; the Agent only
// orchestrates it so hosts never invoke setup directly.
type Operator interface {
	// Install installs an absent runtime. It is a no-op when already installed.
	Install(ctx context.Context, report Reporter) error
	// Upgrade installs the requested version. An empty Version means latest.
	Upgrade(ctx context.Context, req UpgradeRequest, report Reporter) error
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
