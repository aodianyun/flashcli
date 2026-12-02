//go:build windows

package setup

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const wslInstallRecordVersion = 1

type wslInstallRecord struct {
	Version        int       `json:"version"`
	RunID          string    `json:"run_id"`
	TargetSID      string    `json:"target_sid"`
	Stage          string    `json:"stage"`
	StartedAt      time.Time `json:"started_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Command        []string  `json:"command,omitempty"`
	PID            int       `json:"pid,omitempty"`
	ProcessCreated int64     `json:"process_created_filetime,omitempty"`
	ExitCode       *int      `json:"exit_code,omitempty"`
	Canceled       bool      `json:"canceled,omitempty"`
	TimedOut       bool      `json:"timed_out,omitempty"`
	RuntimeRecheck string    `json:"runtime_recheck,omitempty"`
	PackageRecheck string    `json:"package_recheck,omitempty"`
	LogPath        string    `json:"log_path,omitempty"`
	Detail         string    `json:"detail,omitempty"`
}

func newWSLInstallRecord(targetSID, stage string) (wslInstallRecord, error) {
	runID, err := newWSLRunID()
	if err != nil {
		return wslInstallRecord{}, err
	}
	now := time.Now().UTC()
	return wslInstallRecord{Version: wslInstallRecordVersion, RunID: runID, TargetSID: targetSID, Stage: stage, StartedAt: now, UpdatedAt: now}, nil
}

func newWSLRunID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("create WSL install run ID: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}

func wslInstallRecordPath() string {
	return WindowsStatePath("wsl-install-state.json")
}

func readWSLInstallRecord() (wslInstallRecord, bool, error) {
	path := wslInstallRecordPath()
	if path == "" {
		return wslInstallRecord{}, false, errors.New("LOCALAPPDATA is not set; cannot inspect WSL install recovery state")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return wslInstallRecord{}, false, nil
	}
	if err != nil {
		return wslInstallRecord{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return wslInstallRecord{}, true, errors.New("WSL install recovery record is not a bounded regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return wslInstallRecord{}, true, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return wslInstallRecord{}, true, err
	}
	var record wslInstallRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return wslInstallRecord{}, true, fmt.Errorf("WSL install recovery record is corrupt: %w", err)
	}
	if record.Version != wslInstallRecordVersion || record.RunID == "" || record.TargetSID == "" || record.Stage == "" {
		return wslInstallRecord{}, true, errors.New("WSL install recovery record has unsupported or incomplete fields")
	}
	return record, true, nil
}

func writeWSLInstallRecord(record wslInstallRecord) error {
	path := wslInstallRecordPath()
	if path == "" {
		return errors.New("LOCALAPPDATA is not set; cannot persist WSL install recovery state")
	}
	if record.Version != wslInstallRecordVersion || record.RunID == "" || record.TargetSID == "" || record.Stage == "" {
		return errors.New("refusing to persist an incomplete WSL install recovery record")
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create WSL install state directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".wsl-install-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create WSL install state replacement: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("restrict WSL install state replacement: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write WSL install state replacement: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush WSL install state replacement: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close WSL install state replacement: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("commit WSL install state replacement: %w", err)
	}
	return nil
}
