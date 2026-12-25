package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Connection is what an installed application needs to reach its model service.
// Models holds the app-facing model ids (namespace/model:version); bundle refs
// are internal and must never be written into application configuration.
type Connection struct {
	BaseURL string   `json:"base_url"`
	APIKey  string   `json:"api_key"`
	Models  []string `json:"models"`
}

// InstallRecord captures what happened with the manifest install command.
type InstallRecord struct {
	Command  string `json:"command,omitempty"`
	Executed bool   `json:"executed"`
	Skipped  bool   `json:"skipped,omitempty"`
}

// ModelState is one prepared/running model of an application.
type ModelState struct {
	// Model is the app-facing model id from the manifest (for example
	// google/gemma-4-E2B-it:1.0.1). Ref is the internal bundle ref it resolves
	// to; application configuration must use Model, never Ref.
	Model string `json:"model,omitempty"`
	// Ref is the internal bundle ref. It remains serialized in the registry so
	// the host can prepare/remove exactly the cached bundle; HTTP responses use
	// AppState.Public to omit it.
	Ref      string `json:"ref,omitempty"`
	ID       string `json:"id"`
	Port     int    `json:"port,omitempty"`
	PID      int    `json:"pid,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Prepared bool   `json:"prepared"`
}

// AppState is the persisted record for one installed application.
type AppState struct {
	Key         string        `json:"app"`
	Version     string        `json:"version"`
	State       string        `json:"state"`
	InstalledAt string        `json:"installed_at,omitempty"`
	UpdatedAt   string        `json:"updated_at,omitempty"`
	Install     InstallRecord `json:"install"`
	Models      []ModelState  `json:"models"`
	Connection  Connection    `json:"connection"`
	// SetupScripts/SetupPlan/SetupClientHome record the confirmed setup
	// selection (keys, the pinned definitions, and the client home) from the
	// last install/configure. A daemon restart replays the plan automatically
	// after the restored models are ready, so the scripts receive the current
	// connection without fetching the manifest again.
	SetupScripts    []string      `json:"setup_scripts,omitempty"`
	SetupPlan       []SetupScript `json:"setup_plan,omitempty"`
	SetupClientHome string        `json:"setup_client_home,omitempty"`
	// SetupError keeps the last setup failure (the app itself stays ready).
	SetupError string `json:"setup_error,omitempty"`
	// LastLog keeps the tail of the last install/prepare/configure output. A
	// daemon restore has no desktop job, so the detail pane reads this to keep
	// showing the log and a full-log entry.
	LastLog []string `json:"last_log,omitempty"`

	// Error keeps the last failure reason for the app status API.
	Error string `json:"error,omitempty"`
}

// Public returns a copy safe for an external API response: model ids stay,
// internal bundle refs are removed. The registry keeps its copy with refs.
func (st AppState) Public() AppState {
	out := st
	out.Models = append([]ModelState(nil), st.Models...)
	out.Connection = st.Connection
	out.Connection.Models = nil
	for i := range out.Models {
		out.Models[i].Ref = ""
		if id := strings.TrimSpace(out.Models[i].Model); id != "" {
			out.Connection.Models = append(out.Connection.Models, id)
		}
	}
	return out
}

// PublicInstalled returns installed apps with internal refs removed.
func PublicInstalled(installed map[string]AppState) map[string]AppState {
	out := make(map[string]AppState, len(installed))
	for key, st := range installed {
		out[key] = st.Public()
	}
	return out
}

// Application states.
const (
	StatePlanned     = "planned"
	StateInstalling  = "installing"
	StatePreparing   = "preparing"
	StatePrepared    = "prepared"
	StateConfiguring = "configuring" // running the manifest setup scripts
	StateStarting    = "starting"    // legacy: apps no longer start models
	StateReady       = "ready"       // configured (setup completed)
	StateStopping    = "stopping"    // legacy: apps no longer stop models
	StateFailed      = "failed"
	// StateCanceled is a terminal user cancellation. It must not be reported as
	// a failure and must not block a later install.
	StateCanceled = "canceled"
)

// Registry persists application state in $FLASHCLI_HOME/flashserver/apps.json.
// The CLI and the daemon may both write it, so every update takes a
// cross-process lock file and writes atomically.
type Registry struct {
	Path string
}

// Serialize updates from goroutines in this process before taking the
// cross-process lock file. This removes scheduler/AV latency from concurrent
// daemon and CLI calls while preserving protection against another process.
var registryProcessLocks sync.Map

func (r *Registry) processLock() *sync.Mutex {
	value, _ := registryProcessLocks.LoadOrStore(filepath.Clean(r.Path), &sync.Mutex{})
	return value.(*sync.Mutex)
}

// NewRegistry returns the shared app registry under home.
func NewRegistry(home string) *Registry {
	return &Registry{Path: filepath.Join(home, "flashserver", "apps.json")}
}

type registryFile struct {
	Apps map[string]AppState `json:"apps"`
}

// Load reads the registry (missing file = empty).
func (r *Registry) Load() (map[string]AppState, error) {
	blob, err := os.ReadFile(r.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]AppState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var file registryFile
	if err := json.Unmarshal(blob, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", r.Path, err)
	}
	if file.Apps == nil {
		file.Apps = map[string]AppState{}
	}
	migrateLegacyAppKeys(file.Apps)
	return file.Apps, nil
}

// migrateLegacyAppKeys rewrites registry keys written before FlashHub removed
// application namespaces. Those keys were `namespace/name:version`; the current
// identity is `name:version`. The migration is idempotent and keeps the newest
// record when both spellings exist. Load applies it in memory; the next Update
// persists the normalized map.
func migrateLegacyAppKeys(apps map[string]AppState) {
	var legacy []string
	for key, st := range apps {
		// The stored Key must always match the map key: save writes m[Key].
		st.Key = key
		apps[key] = st
		if strings.Contains(key, "/") {
			legacy = append(legacy, key)
		}
	}
	// Sort so a merge of two legacy spellings is deterministic.
	sort.Strings(legacy)
	for _, key := range legacy {
		newKey := strings.TrimSpace(key[strings.LastIndex(key, "/")+1:])
		if newKey == "" || newKey == key {
			continue
		}
		st := apps[key]
		st.Key = newKey
		if existing, ok := apps[newKey]; ok {
			// RFC3339 timestamps sort lexicographically; keep the newer one so
			// a later canonical record is not replaced by a stale legacy key.
			existing.Key = newKey
			if st.UpdatedAt > existing.UpdatedAt {
				apps[newKey] = st
			} else {
				apps[newKey] = existing
			}
		} else {
			apps[newKey] = st
		}
		delete(apps, key)
	}
}

// Update runs fn against the current state under a lock and persists the result.
func (r *Registry) Update(fn func(map[string]AppState) error) error {
	unlock, err := r.lock()
	if err != nil {
		return err
	}
	defer unlock()

	apps, err := r.Load()
	if err != nil {
		return err
	}
	if err := fn(apps); err != nil {
		return err
	}
	return r.save(apps)
}

func (r *Registry) lock() (func(), error) {
	process := r.processLock()
	process.Lock()
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
		process.Unlock()
		return nil, err
	}
	lockPath := r.Path + ".lock"
	deadline := time.Now().Add(10 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_ = f.Close()
			return func() {
				_ = os.Remove(lockPath)
				process.Unlock()
			}, nil
		}
		if time.Now().After(deadline) {
			process.Unlock()
			if !errors.Is(err, os.ErrExist) {
				return nil, fmt.Errorf("application registry lock failed (%s): %w", lockPath, err)
			}
			return nil, fmt.Errorf("application registry is locked (%s); remove it if no other flashcli is running", lockPath)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *Registry) save(apps map[string]AppState) error {
	blob, err := json.MarshalIndent(registryFile{Apps: apps}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
		return err
	}
	tmp := r.Path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, r.Path)
}

// Get returns one application state.
func (r *Registry) Get(key string) (AppState, bool, error) {
	apps, err := r.Load()
	if err != nil {
		return AppState{}, false, err
	}
	st, ok := apps[key]
	return st, ok, nil
}
