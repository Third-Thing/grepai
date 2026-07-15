package cli

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yoanbernabeu/grepai/daemon"
	"github.com/yoanbernabeu/grepai/git"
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
		startNote = fmt.Sprintf("pid=%d mode=foreground", os.Getpid())
	}
	_, _ = fmt.Fprintf(file, "[grepai-watch] %s Watcher session started (%s)\n", ts, startNote)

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
func installWatchSessionLog(logDir, worktreeID string, stampFile bool) (restore func(), logPath string, err error) {
	logPath = watchLogFilePath(logDir, worktreeID)
	restore, err = installWatchSessionLogFile(logPath, stampFile, fmt.Sprintf("pid=%d mode=foreground", os.Getpid()))
	return restore, logPath, err
}

// installForegroundWatchSessionLog resolves the status log target and installs
// a session log tee. No-op for background children (stdout is already the file).
func installForegroundWatchSessionLog(isBackgroundChild, stampFile bool) (restore func(), err error) {
	if isBackgroundChild {
		return func() {}, nil
	}
	logDir, worktreeID, err := resolveWatchSessionLogTarget()
	if err != nil {
		return nil, err
	}
	restore, _, err = installWatchSessionLog(logDir, worktreeID, stampFile)
	return restore, err
}

// installWorkspaceWatchSessionLog tees logs to the workspace-specific log file.
func installWorkspaceWatchSessionLog(logDir, workspaceName string) (restore func(), err error) {
	logPath := daemon.GetWorkspaceLogFile(logDir, workspaceName)
	return installWatchSessionLogFile(
		logPath,
		true,
		fmt.Sprintf("pid=%d mode=foreground workspace=%s", os.Getpid(), workspaceName),
	)
}
