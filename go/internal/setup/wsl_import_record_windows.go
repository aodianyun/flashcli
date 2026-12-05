//go:build windows

package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const wslImportIntentVersion = 1

type wslImportIntent struct {
	Version    int    `json:"version"`
	RunID      string `json:"run_id"`
	TargetSID  string `json:"target_sid"`
	Distro     string `json:"distro"`
	TargetPath string `json:"target_path"`
	Stage      string `json:"stage"`
}

func newWSLImportIntent(targetSID, distro, targetPath string) (wslImportIntent, error) {
	runID, err := newWSLRunID()
	if err != nil {
		return wslImportIntent{}, err
	}
	abs, err := filepath.Abs(targetPath)
	if err != nil {
		return wslImportIntent{}, err
	}
	if strings.TrimSpace(targetSID) == "" || strings.TrimSpace(distro) == "" {
		return wslImportIntent{}, errors.New("Ubuntu import recovery record requires a target SID and distribution name")
	}
	return wslImportIntent{Version: wslImportIntentVersion, RunID: runID, TargetSID: targetSID, Distro: distro, TargetPath: filepath.Clean(abs), Stage: "prepared"}, nil
}

func validWSLImportStage(stage string) bool {
	switch stage {
	case "prepared", "import-starting", "import-finished", "import-running":
		return true
	default:
		return false
	}
}

func wslImportIntentPath() string { return WindowsStatePath("wsl-import-state.json") }

func readWSLImportIntent() (wslImportIntent, bool, error) {
	path := wslImportIntentPath()
	if path == "" {
		return wslImportIntent{}, false, errors.New("LOCALAPPDATA is not set; cannot inspect Ubuntu import recovery state")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return wslImportIntent{}, false, nil
	}
	if err != nil {
		return wslImportIntent{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return wslImportIntent{}, true, errors.New("Ubuntu import recovery record is not a bounded regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return wslImportIntent{}, true, err
	}
	var intent wslImportIntent
	if err := json.Unmarshal(data, &intent); err != nil {
		return wslImportIntent{}, true, fmt.Errorf("Ubuntu import recovery record is corrupt: %w", err)
	}
	if intent.Version != wslImportIntentVersion || intent.RunID == "" || intent.TargetSID == "" || intent.Distro == "" || intent.TargetPath == "" || !validWSLImportStage(intent.Stage) {
		return wslImportIntent{}, true, errors.New("Ubuntu import recovery record is incomplete or unsupported")
	}
	return intent, true, nil
}

func writeWSLImportIntent(intent wslImportIntent) error {
	if intent.Version != wslImportIntentVersion || intent.RunID == "" || intent.TargetSID == "" || intent.Distro == "" || intent.TargetPath == "" || !validWSLImportStage(intent.Stage) {
		return errors.New("refusing to persist an incomplete Ubuntu import recovery record")
	}
	path := wslImportIntentPath()
	if path == "" {
		return errors.New("LOCALAPPDATA is not set; cannot persist Ubuntu import recovery state")
	}
	data, err := json.MarshalIndent(intent, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create Ubuntu import state directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".wsl-import-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create Ubuntu import state replacement: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("commit Ubuntu import recovery state: %w", err)
	}
	return nil
}

func clearWSLImportIntent(runID string) error {
	intent, ok, err := readWSLImportIntent()
	if err != nil || !ok {
		return err
	}
	if intent.RunID != runID {
		return errors.New("Ubuntu import recovery record changed before completion; preserved it for inspection")
	}
	return os.Remove(wslImportIntentPath())
}

func sameImportIntent(intent wslImportIntent, targetSID, distro string) bool {
	return strings.EqualFold(intent.TargetSID, targetSID) && strings.EqualFold(intent.Distro, distro)
}

func checkPendingWSLImportRecord(ctx context.Context, opts Options, i *installer) error {
	intent, ok, err := readWSLImportIntent()
	if err != nil {
		return fmt.Errorf("%w: could not inspect a previous Ubuntu import attempt: %v; preserve the record and inspect WSL state", ErrWSLUnknown, err)
	}
	if !ok {
		return nil
	}
	if !sameImportIntent(intent, i.targetSID, opts.Distro) {
		return fmt.Errorf("%w: a pending Ubuntu import belongs to SID %s or distro %q; no installation was started", ErrWSLUnknown, intent.TargetSID, intent.Distro)
	}
	_, err = recoverInterruptedDistroImport(ctx, opts, i)
	return err
}

func recoverInterruptedDistroImport(ctx context.Context, opts Options, i *installer) (bool, error) {
	intent, ok, err := readWSLImportIntent()
	if err != nil {
		return false, fmt.Errorf("%w: Ubuntu import recovery state is unreadable: %v", ErrWSLUnknown, err)
	}
	if !ok {
		return false, nil
	}
	if !sameImportIntent(intent, i.targetSID, opts.Distro) {
		return false, fmt.Errorf("%w: a pending Ubuntu import belongs to another Windows user or distribution; no existing distro was started or changed", ErrWSLUnknown)
	}
	registered, err := registeredForImport(ctx, i, opts.Distro)
	if err != nil {
		return false, fmt.Errorf("%w: could not check registration while recovering Ubuntu import %q: %v; preserve the import record and inspect WSL state", ErrWSLUnknown, opts.Distro, err)
	}
	if !registered {
		if intent.Stage != "prepared" && intent.Stage != "import-finished" {
			return false, fmt.Errorf("%w: Ubuntu import %q is unregistered at stage %s; the import may have started. Preserve %s and inspect the target path %s before retrying", ErrWSLUnknown, opts.Distro, intent.Stage, wslImportIntentPath(), intent.TargetPath)
		}
		if err := confirmEmptyImportTarget(intent.TargetPath); err != nil {
			return false, fmt.Errorf("%w: Ubuntu import %q is unregistered, but its target cannot be proven untouched: %v. Preserve the recovery record and inspect the path manually", ErrWSLUnknown, opts.Distro, err)
		}
		if err := clearWSLImportIntent(intent.RunID); err != nil {
			return false, fmt.Errorf("%w: no distro registration or target data was found, but the import record could not be cleared: %v", ErrWSLUnknown, err)
		}
		if err := clearNoEffectUbuntuImportGuard(i, intent); err != nil {
			return false, fmt.Errorf("%w: the import had no registration or target data and its record was cleared, but the machine guard could not be completed: %v", ErrWSLUnknown, err)
		}
		return false, nil
	}
	if intent.Stage == "prepared" {
		return false, fmt.Errorf("%w: distro %q became registered while its import record still proves the import command had not started; preserve the record and verify ownership manually", ErrWSLUnknown, opts.Distro)
	}
	actual, err := distroBasePath(ctx, i, opts.Distro)
	if err != nil || !equalWSLPath(actual, intent.TargetPath) {
		return false, fmt.Errorf("%w: registered distro %q does not match its pending import target (actual=%q expected=%q, query=%v); preserve the import record and do not overwrite either path", ErrWSLUnknown, opts.Distro, actual, intent.TargetPath, err)
	}
	version, err := queryWSLDistroVersion(ctx, opts.Distro, i)
	if err != nil || version != 2 {
		return false, fmt.Errorf("%w: pending imported distro %q could not be verified as WSL2 (version=%d, query=%v); no ownership marker was written", ErrWSLUnknown, opts.Distro, version, err)
	}
	if err := wslRootWithInstaller(ctx, opts, i, "true"); err != nil {
		return false, fmt.Errorf("%w: pending imported distro %q is WSL2 but its Guest probe failed; no ownership marker was written: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if err := i.writeDistroOwnershipMarker(opts.Distro); err != nil {
		return false, fmt.Errorf("%w: imported distro %q passed recovery checks, but its ownership marker could not be written: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if err := clearWSLImportIntent(intent.RunID); err != nil {
		return false, fmt.Errorf("%w: ownership was recorded for imported distro %q but its recovery record could not be cleared: %v", ErrWSLUnknown, opts.Distro, err)
	}
	if err := finishUbuntuImportGuard(i, intent.RunID); err != nil {
		return false, fmt.Errorf("%w: imported distro %q passed recovery checks, but the machine-wide import guard could not be cleared: %v", ErrWSLUnknown, opts.Distro, err)
	}
	return true, nil
}

func confirmEmptyImportTarget(target string) error {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("target is not a regular directory")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("target contains %d entries", len(entries))
	}
	return nil
}

func recoverPendingUbuntuImportGuard(ctx context.Context, opts Options, i *installer, guard wslInstallGuard) error {
	intent, ok, err := readWSLImportIntent()
	if err != nil {
		return fmt.Errorf("%w: machine guard records a pending Ubuntu import but its per-user record cannot be read: %v; preserve both records and inspect %s", ErrWSLUnknown, err, wslImportIntentPath())
	}
	if !ok && distroMarkerOwns(opts.Distro) {
		registered, err := queryWSLDistroRegistered(ctx, i, opts.Distro)
		if err != nil || !registered {
			return fmt.Errorf("%w: machine guard records an import, the per-user intent is gone, and the marked distro could not be confirmed (registered=%v, query=%v); preserve the guard and inspect WSL", ErrWSLUnknown, registered, err)
		}
		if err := verifyOwnedWSLGuest(ctx, opts, i); err != nil {
			return err
		}
		return finishUbuntuImportGuard(i, guard.RunID)
	}
	if !ok || !strings.EqualFold(intent.RunID, guard.RunID) || !sameImportIntent(intent, i.targetSID, opts.Distro) {
		return fmt.Errorf("%w: machine guard records a pending Ubuntu import but no matching per-user record is available; preserve the machine record and inspect WSL registration and storage before retrying", ErrWSLUnknown)
	}
	if guard.Stage == "ubuntu-import-prepared" && intent.Stage == "import-starting" {
		// The code writes the starting guard before it can launch wsl --import.
		// A prepared guard therefore proves that this command was not reached.
		intent.Stage = "prepared"
		if err := writeWSLImportIntent(intent); err != nil {
			return fmt.Errorf("%w: no WSL import command was started, but its recovery record could not be reset safely: %v", ErrWSLUnknown, err)
		}
	}
	recovered, err := recoverInterruptedDistroImport(ctx, opts, i)
	if err != nil {
		return err
	}
	if !recovered {
		return nil
	}
	return nil
}
