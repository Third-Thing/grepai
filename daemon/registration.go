package daemon

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type WatchMode string

const (
	WatchModeUnknown    WatchMode = ""
	WatchModeForeground WatchMode = "foreground"
	WatchModeBackground WatchMode = "background"
)

type WatchMetadata struct {
	PID         int       `json:"pid"`
	Mode        WatchMode `json:"mode"`
	ProjectRoot string    `json:"project_root,omitempty"`
	InstanceID  string    `json:"instance_id"`
	StartedAt   time.Time `json:"started_at"`
}

type WatchStatus struct {
	Running     bool
	PID         int
	Mode        WatchMode
	ProjectRoot string
	InstanceID  string
	StartedAt   time.Time
}

// WatchRegistration owns the lifetime lock and runtime records for a watcher.
type WatchRegistration struct {
	lockFile *os.File
	pidPath  string
	metaPath string
	once     sync.Once
	err      error
}

var legacyLocks = struct {
	sync.Mutex
	files map[string]*os.File
}{files: make(map[string]*os.File)}

func metadataPath(pidPath string) string {
	return strings.TrimSuffix(pidPath, filepath.Ext(pidPath)) + ".meta"
}

func registerWatcher(pidPath string, mode WatchMode, projectRoot string) (*WatchRegistration, error) {
	if mode != WatchModeForeground && mode != WatchModeBackground {
		return nil, fmt.Errorf("invalid watch mode %q", mode)
	}
	if err := os.MkdirAll(filepath.Dir(pidPath), 0755); err != nil {
		return nil, fmt.Errorf("failed to create runtime directory: %w", err)
	}

	lockPath := pidPath + ".lock"
	lockFh, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open lock file: %w", err)
	}
	acquired, err := tryLockFile(lockFh)
	if err != nil {
		lockFh.Close()
		return nil, err
	}
	if !acquired {
		lockFh.Close()
		return nil, fmt.Errorf("another grepai watch process is running (lock held)")
	}

	registration := &WatchRegistration{
		lockFile: lockFh,
		pidPath:  pidPath,
		metaPath: metadataPath(pidPath),
	}
	if err := writeRuntimeRecords(pidPath, registration.metaPath, mode, projectRoot); err != nil {
		_ = registration.Close()
		return nil, err
	}
	return registration, nil
}

func writeRuntimeRecords(pidPath, metaPath string, mode WatchMode, projectRoot string) error {
	pid := os.Getpid()
	if err := writeFileAtomically(pidPath, []byte(fmt.Sprintf("%d\n", pid)), 0600); err != nil {
		return fmt.Errorf("failed to write PID file: %w", err)
	}
	instanceBytes := make([]byte, 16)
	if _, err := rand.Read(instanceBytes); err != nil {
		return fmt.Errorf("failed to create watcher instance ID: %w", err)
	}
	metadata := WatchMetadata{
		PID:         pid,
		Mode:        mode,
		ProjectRoot: projectRoot,
		InstanceID:  fmt.Sprintf("%x", instanceBytes),
		StartedAt:   time.Now().UTC(),
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("failed to encode watcher metadata: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomically(metaPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write watcher metadata: %w", err)
	}
	return nil
}

func writeFileAtomically(path string, data []byte, perm os.FileMode) error {
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func retainLegacyLock(lockPath string, lockFh *os.File) {
	legacyLocks.Lock()
	legacyLocks.files[lockPath] = lockFh
	legacyLocks.Unlock()
}

func removeRuntimeRecords(pidPath string) error {
	lockPath := pidPath + ".lock"
	legacyLocks.Lock()
	ownedLock := legacyLocks.files[lockPath]
	delete(legacyLocks.files, lockPath)
	legacyLocks.Unlock()

	if ownedLock != nil {
		defer ownedLock.Close()
	} else {
		lockFh, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return fmt.Errorf("failed to open lock file: %w", err)
		}
		acquired, err := tryLockFile(lockFh)
		if err != nil {
			lockFh.Close()
			return err
		}
		if !acquired {
			lockFh.Close()
			return fmt.Errorf("cannot remove runtime records while watcher lock is held")
		}
		defer lockFh.Close()
	}

	if err := os.Remove(metadataPath(pidPath)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(pidPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (r *WatchRegistration) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		if err := os.Remove(r.metaPath); err != nil && !os.IsNotExist(err) {
			r.err = err
		}
		if err := os.Remove(r.pidPath); err != nil && !os.IsNotExist(err) && r.err == nil {
			r.err = err
		}
		if err := r.lockFile.Close(); err != nil && r.err == nil {
			r.err = err
		}
	})
	return r.err
}

func readMetadata(path string) (WatchMetadata, error) {
	var metadata WatchMetadata
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return metadata, nil
		}
		return metadata, err
	}
	if err := json.Unmarshal(data, &metadata); err != nil {
		return metadata, fmt.Errorf("invalid watcher metadata: %w", err)
	}
	return metadata, nil
}

func getWatcherStatus(pidPath string) (WatchStatus, error) {
	var status WatchStatus
	lockPath := pidPath + ".lock"
	if _, err := os.Stat(filepath.Dir(lockPath)); err != nil {
		if os.IsNotExist(err) {
			return status, nil
		}
		return status, fmt.Errorf("failed to inspect runtime directory: %w", err)
	}
	lockFh, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return status, fmt.Errorf("failed to open lock file: %w", err)
	}
	acquired, err := tryLockFile(lockFh)
	if err != nil {
		lockFh.Close()
		return status, err
	}
	if !acquired {
		lockFh.Close()
		status.Running = true
		// The held lock is authoritative. Runtime records are descriptive and
		// may briefly be absent during startup or shutdown.
		if pid, readErr := readPIDPath(pidPath); readErr == nil {
			status.PID = pid
		}
		if metadata, metaErr := readMetadata(metadataPath(pidPath)); metaErr == nil {
			status.Mode = metadata.Mode
			status.ProjectRoot = metadata.ProjectRoot
			status.InstanceID = metadata.InstanceID
			status.StartedAt = metadata.StartedAt
		}
		return status, nil
	}
	defer lockFh.Close()

	metadata, metaErr := readMetadata(metadataPath(pidPath))
	if metaErr != nil {
		return status, metaErr
	}
	pid, readErr := readPIDPath(pidPath)
	if readErr != nil {
		return status, readErr
	}

	// PID-only records come from older grepai versions. Retain their old
	// process-based check for compatibility, but new records require the lock.
	if metadata.Mode == WatchModeUnknown && pid > 0 && IsProcessRunning(pid) {
		status.Running = true
		status.PID = pid
		return status, nil
	}
	_ = os.Remove(pidPath)
	_ = os.Remove(metadataPath(pidPath))
	return status, nil
}

func readPIDPath(pidPath string) (int, error) {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("failed to read PID file: %w", err)
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); err != nil {
		return 0, fmt.Errorf("invalid PID in file: %w", err)
	}
	return pid, nil
}

func RegisterWatcher(logDir string, mode WatchMode, projectRoot string) (*WatchRegistration, error) {
	return registerWatcher(filepath.Join(logDir, pidFileName), mode, projectRoot)
}

func RegisterWorktreeWatcher(logDir, worktreeID string, mode WatchMode, projectRoot string) (*WatchRegistration, error) {
	return registerWatcher(GetWorktreePIDFile(logDir, worktreeID), mode, projectRoot)
}

func RegisterWorkspaceWatcher(logDir, workspaceName string, mode WatchMode) (*WatchRegistration, error) {
	return registerWatcher(GetWorkspacePIDFile(logDir, workspaceName), mode, "")
}

func GetWatcherStatus(logDir string) (WatchStatus, error) {
	return getWatcherStatus(filepath.Join(logDir, pidFileName))
}

func GetWorktreeWatcherStatus(logDir, worktreeID string) (WatchStatus, error) {
	return getWatcherStatus(GetWorktreePIDFile(logDir, worktreeID))
}

func GetWorkspaceWatcherStatus(logDir, workspaceName string) (WatchStatus, error) {
	return getWatcherStatus(GetWorkspacePIDFile(logDir, workspaceName))
}
