package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWatchRegistrationUsesLockForLiveness(t *testing.T) {
	logDir := t.TempDir()
	registration, err := RegisterWatcher(logDir, WatchModeForeground, "/project")
	if err != nil {
		t.Fatalf("RegisterWatcher() failed: %v", err)
	}

	pidPath := filepath.Join(logDir, pidFileName)
	if err := os.WriteFile(pidPath, []byte("9999999\n"), 0600); err != nil {
		t.Fatalf("failed to replace PID with namespace-invisible value: %v", err)
	}

	status, err := GetWatcherStatus(logDir)
	if err != nil {
		t.Fatalf("GetWatcherStatus() failed: %v", err)
	}
	if !status.Running {
		t.Fatal("held watcher lock should report running")
	}
	if status.PID != 9999999 {
		t.Fatalf("PID = %d, want reported PID 9999999", status.PID)
	}
	if status.Mode != WatchModeForeground {
		t.Fatalf("mode = %q, want %q", status.Mode, WatchModeForeground)
	}
	if status.ProjectRoot != "/project" {
		t.Fatalf("project root = %q, want /project", status.ProjectRoot)
	}
	if status.InstanceID == "" || status.StartedAt.IsZero() {
		t.Fatalf("runtime identity is incomplete: %+v", status)
	}
	metadata, err := readMetadata(metadataPath(pidPath))
	if err != nil {
		t.Fatalf("readMetadata() failed: %v", err)
	}
	if metadata.InstanceID == "" {
		t.Fatal("watcher metadata is missing instance ID")
	}

	if _, err := RegisterWatcher(logDir, WatchModeBackground, "/project"); err == nil {
		t.Fatal("second registration should fail while lock is held")
	}

	if err := registration.Close(); err != nil {
		t.Fatalf("registration.Close() failed: %v", err)
	}
	status, err = GetWatcherStatus(logDir)
	if err != nil {
		t.Fatalf("GetWatcherStatus() after close failed: %v", err)
	}
	if status.Running {
		t.Fatalf("closed registration still reports running: %+v", status)
	}
	if _, err := os.Stat(pidPath + ".lock"); err != nil {
		t.Fatalf("stable lock file should remain after close: %v", err)
	}
}

func TestRemovePIDFileCannotBypassActiveRegistration(t *testing.T) {
	logDir := t.TempDir()
	registration, err := RegisterWatcher(logDir, WatchModeBackground, "/project")
	if err != nil {
		t.Fatalf("RegisterWatcher() failed: %v", err)
	}
	defer registration.Close()

	if err := RemovePIDFile(logDir); err == nil {
		t.Fatal("RemovePIDFile() should refuse to remove records protected by another lock owner")
	}
	status, err := GetWatcherStatus(logDir)
	if err != nil {
		t.Fatalf("GetWatcherStatus() failed: %v", err)
	}
	if !status.Running {
		t.Fatal("failed removal must not hide the active watcher")
	}
}

func TestScopedWatcherRegistrations(t *testing.T) {
	logDir := t.TempDir()
	tests := []struct {
		name     string
		register func() (*WatchRegistration, error)
		status   func() (WatchStatus, error)
	}{
		{
			name: "worktree",
			register: func() (*WatchRegistration, error) {
				return RegisterWorktreeWatcher(logDir, "wt", WatchModeBackground, "/project")
			},
			status: func() (WatchStatus, error) {
				return GetWorktreeWatcherStatus(logDir, "wt")
			},
		},
		{
			name: "workspace",
			register: func() (*WatchRegistration, error) {
				return RegisterWorkspaceWatcher(logDir, "ws", WatchModeBackground)
			},
			status: func() (WatchStatus, error) {
				return GetWorkspaceWatcherStatus(logDir, "ws")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registration, err := tt.register()
			if err != nil {
				t.Fatalf("register failed: %v", err)
			}
			defer registration.Close()
			status, err := tt.status()
			if err != nil {
				t.Fatalf("status failed: %v", err)
			}
			if !status.Running || status.Mode != WatchModeBackground {
				t.Fatalf("unexpected status: %+v", status)
			}
		})
	}
}
