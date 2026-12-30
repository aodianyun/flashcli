package device

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/lockfile"
)

const (
	// StoreVersion is the on-disk device identity schema version. It is not the
	// application version.
	StoreVersion = 1
	// StoreFileName is the persisted identity file name under the platform
	// state directory or FLASHCLI_HOME/flashserver.
	StoreFileName = "device-id"

	// SourcePersisted is the public device-info source for an identity loaded
	// from the persistent store.
	SourcePersisted = "persisted"

	// Store record origins.
	OriginLegacyV1          = "legacy-v1"
	OriginRandomFallback    = "random-fallback"
	OriginMigratedOldDaemon = "migrated-old-daemon"
	OriginMigratedUnitEnv   = "migrated-unit-env"
	OriginManualRefresh     = "manual-refresh"
	// OriginManualReset is the historical origin written by older builds.
	OriginManualReset = "manual-reset"
)

// StoreRecord is the persisted device identity. Version is the store schema
// version, not the flashcli release version.
type StoreRecord struct {
	Version  int    `json:"version"`
	DeviceID string `json:"device_id"`
	Source   string `json:"source"`
}

// EnsureOptions controls first-use identity initialization.
type EnsureOptions struct {
	// Path is the identity store file. Empty uses DefaultStorePath.
	Path string
	// EnvID is the explicit FLASHCLI_DEVICE_ID override. It is validated and
	// used without touching the persistent store.
	EnvID string
	// Facts are the current host facts. They are used only when the store does
	// not exist yet (or to describe the current environment for reporting).
	Facts Facts
	// PreferredID is the exact previously used id captured during an upgrade
	// (for example from the old daemon or WSL unit environment). It is used
	// only when the store does not exist yet.
	PreferredID string
	// PreferredSource records where PreferredID came from in the store.
	PreferredSource string
}

var randomReader io.Reader = rand.Reader

var storePathLocks sync.Map // path -> *sync.Mutex

func storePathLock(path string) *sync.Mutex {
	value, _ := storePathLocks.LoadOrStore(path, &sync.Mutex{})
	return value.(*sync.Mutex)
}

// StorePathInHome returns the Linux/WSL/manual identity path for a server data
// home.
func StorePathInHome(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return ""
	}
	return filepath.Join(home, "flashserver", StoreFileName)
}

func newRandomID() (string, error) {
	var raw [16]byte
	if _, err := io.ReadFull(randomReader, raw[:]); err != nil {
		return "", fmt.Errorf("generate random device id: %w", err)
	}
	return IDPrefix + hex.EncodeToString(raw[:]), nil
}

// EnsureIdentity returns the explicit env override, otherwise the persisted
// identity, creating the store once when it is missing. Environment facts only
// affect first-time initialization; an existing valid store is never replaced
// automatically. RefreshIdentity is the only path that updates it.
func EnsureIdentity(ctx context.Context, opts EnsureOptions) (Result, error) {
	if envID := strings.TrimSpace(opts.EnvID); envID != "" {
		return Resolve(envID, opts.Facts)
	}
	path := strings.TrimSpace(opts.Path)
	if path == "" {
		path = DefaultStorePath()
	}
	if path == "" {
		return Result{}, errors.New("device identity store path is unavailable")
	}
	rec, ok, err := readStore(path)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return resultFromRecord(rec, opts.Facts), nil
	}

	// Serialize same-process initialization before taking the cross-process
	// lock; goroutines share the process PID and must not race each other.
	mu := storePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	rec, ok, err = readStore(path)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return resultFromRecord(rec, opts.Facts), nil
	}

	lock, err := lockfile.Acquire(ctx, path+".lock", time.Minute)
	if err != nil {
		return Result{}, fmt.Errorf("lock device identity store: %w", err)
	}
	defer lock.Release()

	// Another process may have initialized the store while this process waited.
	rec, ok, err = readStore(path)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return resultFromRecord(rec, opts.Facts), nil
	}

	rec = StoreRecord{Version: StoreVersion}
	if preferred := strings.TrimSpace(opts.PreferredID); ValidID(preferred) {
		rec.DeviceID = preferred
		rec.Source = strings.TrimSpace(opts.PreferredSource)
		if rec.Source == "" {
			rec.Source = OriginMigratedOldDaemon
		}
	} else if derived, derr := Derive(opts.Facts); derr == nil {
		rec.DeviceID = derived.DeviceID
		rec.Source = OriginLegacyV1
	} else {
		id, rerr := newRandomID()
		if rerr != nil {
			return Result{}, rerr
		}
		rec.DeviceID = id
		rec.Source = OriginRandomFallback
	}
	if err := writeStoreAtomic(path, rec); err != nil {
		return Result{}, err
	}
	return resultFromRecord(rec, opts.Facts), nil
}

// RefreshPreview describes the candidate identity derived from the current
// environment without changing the persistent store.
type RefreshPreview struct {
	CurrentID string
	DerivedID string
	Changed   bool
	Derived   Result
}

// PreviewRefreshIdentity evaluates the legacy v1 algorithm for the current
// facts and compares it with the stored identity. It never writes state.
func PreviewRefreshIdentity(path string, facts Facts) (RefreshPreview, error) {
	derived, err := Derive(facts)
	if err != nil {
		return RefreshPreview{}, err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = DefaultStorePath()
	}
	if path == "" {
		return RefreshPreview{}, errors.New("device identity store path is unavailable")
	}
	rec, ok, err := readStore(path)
	if err != nil {
		return RefreshPreview{}, err
	}
	current := ""
	if ok {
		current = rec.DeviceID
	}
	return RefreshPreview{
		CurrentID: current,
		DerivedID: derived.DeviceID,
		Changed:   derived.DeviceID != current,
		Derived:   derived,
	}, nil
}

// RefreshIdentity recomputes the identity from the current facts and updates
// the persistent store only when the derived id differs from the stored id. It
// reports whether the store changed; an unchanged refresh is a no-op.
func RefreshIdentity(ctx context.Context, path string, facts Facts) (StoreRecord, bool, error) {
	derived, err := Derive(facts)
	if err != nil {
		return StoreRecord{}, false, err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = DefaultStorePath()
	}
	if path == "" {
		return StoreRecord{}, false, errors.New("device identity store path is unavailable")
	}
	mu := storePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	lock, err := lockfile.Acquire(ctx, path+".lock", time.Minute)
	if err != nil {
		return StoreRecord{}, false, fmt.Errorf("lock device identity store: %w", err)
	}
	defer lock.Release()

	rec, ok, err := readStore(path)
	if err != nil {
		return StoreRecord{}, false, err
	}
	if ok && rec.DeviceID == derived.DeviceID {
		return rec, false, nil
	}
	next := StoreRecord{Version: StoreVersion, DeviceID: derived.DeviceID, Source: OriginManualRefresh}
	if err := writeStoreAtomic(path, next); err != nil {
		return StoreRecord{}, false, err
	}
	return next, true, nil
}

// RestoreIdentity atomically restores a previously read store record (or
// removes the store when it did not exist). Setup uses it to roll back a
// partially applied refresh so a retry re-runs every dependent step.
func RestoreIdentity(ctx context.Context, path string, previous StoreRecord, existed bool) error {
	path = strings.TrimSpace(path)
	if path == "" {
		path = DefaultStorePath()
	}
	if path == "" {
		return errors.New("device identity store path is unavailable")
	}
	if existed {
		if !ValidID(previous.DeviceID) {
			return errors.New("previous device identity is invalid")
		}
		if strings.TrimSpace(previous.Source) == "" {
			previous.Source = "unknown"
		}
		previous.Version = StoreVersion
	}
	mu := storePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	lock, err := lockfile.Acquire(ctx, path+".lock", time.Minute)
	if err != nil {
		return fmt.Errorf("lock device identity store: %w", err)
	}
	defer lock.Release()
	if !existed {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove device identity store %s: %w", path, err)
		}
		return nil
	}
	return writeStoreAtomic(path, previous)
}

// ReadStore reads and validates a persisted identity. A missing file returns
// ok=false and no error; a corrupt or unsupported file returns an error.
func ReadStore(path string) (StoreRecord, bool, error) {
	return readStore(path)
}

func readStore(path string) (StoreRecord, bool, error) {
	if strings.TrimSpace(path) == "" {
		return StoreRecord{}, false, errors.New("device identity store path is unavailable")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return StoreRecord{}, false, nil
		}
		return StoreRecord{}, false, fmt.Errorf("inspect device identity store %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return StoreRecord{}, false, fmt.Errorf("device identity store %s is not a regular file", path)
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return StoreRecord{}, false, fmt.Errorf("read device identity store %s: %w", path, err)
	}
	var rec StoreRecord
	if err := json.Unmarshal(blob, &rec); err != nil {
		return StoreRecord{}, false, fmt.Errorf("parse device identity store %s: %w", path, err)
	}
	if rec.Version != StoreVersion {
		return StoreRecord{}, false, fmt.Errorf("device identity store %s has unsupported version %d", path, rec.Version)
	}
	if !ValidID(rec.DeviceID) {
		return StoreRecord{}, false, fmt.Errorf("device identity store %s contains an invalid device_id", path)
	}
	rec.Source = strings.TrimSpace(rec.Source)
	if rec.Source == "" {
		rec.Source = "unknown"
	}
	return rec, true, nil
}

func writeStoreAtomic(path string, rec StoreRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create device identity directory %s: %w", dir, err)
	}
	blob, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	blob = append(blob, '\n')
	tmp, err := os.CreateTemp(dir, ".device-id-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary device identity file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("restrict device identity file: %w", err)
	}
	if _, err := tmp.Write(blob); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write device identity file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush device identity file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close device identity file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("commit device identity store %s: %w", path, err)
	}
	return nil
}

func resultFromRecord(rec StoreRecord, facts Facts) Result {
	res := Result{DeviceID: rec.DeviceID, Source: SourcePersisted, Origin: rec.Source}
	if derived, err := Derive(facts); err == nil {
		res.Kind = derived.Kind
		res.Host = derived.Host
		res.GPUModel = derived.GPUModel
		res.GPUUUIDs = derived.GPUUUIDs
		res.CPUModel = derived.CPUModel
		return res
	}
	res.Kind = "persisted"
	res.Host = HostUUID{
		Value:  NormalizeUUID(facts.Host.Value),
		Source: strings.TrimSpace(strings.ToLower(facts.Host.Source)),
	}
	res.GPUModel = NormalizeGPUModel(facts.GPUModel)
	res.GPUUUIDs = normalizeUUIDs(facts.GPUUUIDs)
	res.CPUModel = NormalizeCPUModel(facts.CPUModel)
	return res
}
