package cli

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/daemon"
	"github.com/yoanbernabeu/grepai/git"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

// watchLogSink tees package log output to the status-reported log file while
// still forwarding to a primary destination (terminal, plain progress, or TUI).
//
// Background watch children already have stdout/stderr redirected to this file,
// so they must not install a sink (that would duplicate lines).
type watchLogSink struct {
	mu      sync.Mutex
	primary io.Writer
	file    *os.File
	path    string
	// stampFile adds a daemon-style prefix when writing to the file only.
	// Used when the primary path strips log flags (TUI / plain progress).
	stampFile bool
}

func (s *watchLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.file != nil {
		if s.stampFile {
			ts := time.Now().Format("2006/01/02 15:04:05.000000")
			_, _ = fmt.Fprintf(s.file, "[grepai-watch] %s %s", ts, p)
		} else {
			_, _ = s.file.Write(p)
		}
	}
	if s.primary != nil {
		return s.primary.Write(p)
	}
	return len(p), nil
}

func watchLogFilePath(logDir, worktreeID string) string {
	if worktreeID != "" {
		return daemon.GetWorktreeLogFile(logDir, worktreeID)
	}
	return filepath.Join(logDir, "grepai-watch.log")
}

// resolveWatchSessionLogTarget returns the log directory and worktree ID used by
// status reporting for the current process.
func resolveWatchSessionLogTarget() (logDir, worktreeID string, err error) {
	logDir = watchLogDir
	if logDir == "" {
		logDir, err = daemon.GetDefaultLogDir()
		if err != nil {
			return "", "", err
		}
	}

	cwd, cwdErr := os.Getwd()
	if cwdErr == nil {
		if gitInfo, gitErr := git.Detect(cwd); gitErr == nil && gitInfo.WorktreeID != "" {
			worktreeID = gitInfo.WorktreeID
		}
	}
	return logDir, worktreeID, nil
}

// watchSessionInfo identifies a watcher process for the session start banner.
type watchSessionInfo struct {
	PID        int
	Mode       string
	Root       string
	Version    string
	ConfigHash string
	IndexPath  string
	Workspace  string
}

// watchIndexPathForConfig returns the index path used by status reporting.
func watchIndexPathForConfig(projectRoot string, cfg *config.Config) string {
	if cfg != nil && cfg.Store.Backend != "" && cfg.Store.Backend != "gob" {
		return cfg.Store.Backend + ":" + projectRoot
	}
	return config.GetIndexPath(projectRoot)
}

// buildWatchSessionInfo builds session identity for the start banner.
func buildWatchSessionInfo(projectRoot string, cfg *config.Config, mode, workspace string) watchSessionInfo {
	info := watchSessionInfo{
		PID:       os.Getpid(),
		Mode:      mode,
		Root:      projectRoot,
		Version:   GetVersion(),
		IndexPath: watchIndexPathForConfig(projectRoot, cfg),
		Workspace: workspace,
	}
	if cfg != nil {
		if identity, err := watchstatus.Identity(cfg); err == nil {
			info.ConfigHash = identity.Hash
		}
	}
	return info
}

// formatWatchSessionStartNote formats key=value fields for the session banner.
func formatWatchSessionStartNote(info watchSessionInfo) string {
	parts := []string{
		fmt.Sprintf("pid=%d", info.PID),
	}
	if info.Mode != "" {
		parts = append(parts, "mode="+info.Mode)
	}
	if info.Workspace != "" {
		parts = append(parts, "workspace="+info.Workspace)
	}
	if info.Root != "" {
		parts = append(parts, "root="+info.Root)
	}
	if info.Version != "" {
		parts = append(parts, "version="+info.Version)
	}
	if info.ConfigHash != "" {
		parts = append(parts, "config_hash="+info.ConfigHash)
	}
	if info.IndexPath != "" {
		parts = append(parts, "index="+info.IndexPath)
	}
	return strings.Join(parts, " ")
}

// logWatchSessionStarted writes the session start banner via package log.
// Used by background children whose stdout is already the log file.
func logWatchSessionStarted(info watchSessionInfo) {
	log.Printf("Watcher session started: %s", formatWatchSessionStartNote(info))
}

// installWatchSessionLogFile opens logPath and tees package log output into it.
// Call after any captureWatch*Logs setup so the sink wraps the final primary
// writer (TUI forwarder, plain progress forwarder, or stdout).
func installWatchSessionLogFile(logPath string, stampFile bool, startNote string) (restore func(), err error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return nil, fmt.Errorf("failed to create log directory: %w", err)
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open log file: %w", err)
	}

	oldWriter := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()

	sink := &watchLogSink{
		primary:   oldWriter,
		file:      file,
		path:      logPath,
		stampFile: stampFile,
	}
	log.SetOutput(sink)

	ts := time.Now().Format("2006/01/02 15:04:05.000000")
	if startNote == "" {
		startNote = formatWatchSessionStartNote(watchSessionInfo{
			PID:     os.Getpid(),
			Mode:    "foreground",
			Version: GetVersion(),
		})
	}
	_, _ = fmt.Fprintf(file, "[grepai-watch] %s Watcher session started: %s\n", ts, startNote)

	var once sync.Once
	restore = func() {
		once.Do(func() {
			ts := time.Now().Format("2006/01/02 15:04:05.000000")
			_, _ = fmt.Fprintf(file, "[grepai-watch] %s Watcher session ended (pid=%d)\n", ts, os.Getpid())
			log.SetOutput(oldWriter)
			log.SetFlags(oldFlags)
			log.SetPrefix(oldPrefix)
			_ = file.Close()
		})
	}
	return restore, nil
}

// installWatchSessionLog opens the project/worktree status log and tees output.
func installWatchSessionLog(logDir, worktreeID string, stampFile bool, info watchSessionInfo) (restore func(), logPath string, err error) {
	logPath = watchLogFilePath(logDir, worktreeID)
	restore, err = installWatchSessionLogFile(logPath, stampFile, formatWatchSessionStartNote(info))
	return restore, logPath, err
}

// installForegroundWatchSessionLog resolves the status log target and installs
// a session log tee. No-op for background children (stdout is already the file).
func installForegroundWatchSessionLog(isBackgroundChild, stampFile bool, info watchSessionInfo) (restore func(), err error) {
	if isBackgroundChild {
		return func() {}, nil
	}
	logDir, worktreeID, err := resolveWatchSessionLogTarget()
	if err != nil {
		return nil, err
	}
	restore, _, err = installWatchSessionLog(logDir, worktreeID, stampFile, info)
	return restore, err
}

// installWorkspaceWatchSessionLog tees logs to the workspace-specific log file.
func installWorkspaceWatchSessionLog(logDir string, info watchSessionInfo) (restore func(), err error) {
	logPath := daemon.GetWorkspaceLogFile(logDir, info.Workspace)
	return installWatchSessionLogFile(logPath, true, formatWatchSessionStartNote(info))
}
