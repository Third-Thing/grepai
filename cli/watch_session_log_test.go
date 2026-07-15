package cli

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yoanbernabeu/grepai/config"
)

func TestWatchLogFilePath(t *testing.T) {
	logDir := "/tmp/grepai-logs"
	if got := watchLogFilePath(logDir, ""); got != filepath.Join(logDir, "grepai-watch.log") {
		t.Fatalf("empty worktree path = %q", got)
	}
	if got := watchLogFilePath(logDir, "abc123"); !strings.HasSuffix(got, "grepai-worktree-abc123.log") {
		t.Fatalf("worktree path = %q", got)
	}
}

func TestFormatWatchSessionStartNote(t *testing.T) {
	note := formatWatchSessionStartNote(watchSessionInfo{
		PID:        42,
		Mode:       "foreground",
		Root:       "/proj",
		Version:    "1.2.3",
		ConfigHash: "abc",
		IndexPath:  "/proj/.grepai/index.gob",
	})
	for _, want := range []string{
		"pid=42",
		"mode=foreground",
		"root=/proj",
		"version=1.2.3",
		"config_hash=abc",
		"index=/proj/.grepai/index.gob",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("note missing %q: %s", want, note)
		}
	}
}

func TestWatchIndexPathForConfig(t *testing.T) {
	root := "/tmp/proj"
	gobPath := watchIndexPathForConfig(root, &config.Config{Store: config.StoreConfig{Backend: "gob"}})
	if gobPath != config.GetIndexPath(root) {
		t.Fatalf("gob index path = %q, want %q", gobPath, config.GetIndexPath(root))
	}
	pgPath := watchIndexPathForConfig(root, &config.Config{Store: config.StoreConfig{Backend: "postgres"}})
	if pgPath != "postgres:"+root {
		t.Fatalf("postgres index path = %q", pgPath)
	}
}

func TestInstallWatchSessionLogFile_TeesIndexedLines(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "session.log")

	// Seed an older stopped process marker so we can prove new lines append.
	if err := os.WriteFile(logPath, []byte("[grepai-watch] old [STOPPED] previous process\n"), 0644); err != nil {
		t.Fatalf("seed log: %v", err)
	}

	var primary bytes.Buffer
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()
	log.SetOutput(&primary)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})

	startNote := formatWatchSessionStartNote(watchSessionInfo{
		PID:        1,
		Mode:       "foreground",
		Root:       "/proj",
		Version:    "dev",
		ConfigHash: "hash1",
		IndexPath:  "/proj/.grepai/index.gob",
	})
	restore, err := installWatchSessionLogFile(logPath, true, startNote)
	if err != nil {
		t.Fatalf("installWatchSessionLogFile: %v", err)
	}
	defer restore()

	log.Printf("Indexed %s (%d chunks)", "src/auth/handler.go", 4)
	log.Printf("Extracted %d symbols from %s", 12, "src/auth/handler.go")
	restore()

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, "[STOPPED] previous process") {
		t.Fatalf("expected previous log content preserved, got:\n%s", content)
	}
	if !strings.Contains(content, "Watcher session started:") {
		t.Fatalf("expected session start marker, got:\n%s", content)
	}
	for _, want := range []string{
		"pid=1",
		"root=/proj",
		"version=dev",
		"config_hash=hash1",
		"index=/proj/.grepai/index.gob",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("session banner missing %q, got:\n%s", want, content)
		}
	}
	if !strings.Contains(content, "Indexed src/auth/handler.go (4 chunks)") {
		t.Fatalf("expected Indexed line in log file, got:\n%s", content)
	}
	if !strings.Contains(content, "Extracted 12 symbols from src/auth/handler.go") {
		t.Fatalf("expected Extracted line in log file, got:\n%s", content)
	}
	if !strings.Contains(content, "Watcher session ended") {
		t.Fatalf("expected session end marker, got:\n%s", content)
	}

	// Primary destination should also receive the log lines (without file stamp).
	primaryOut := primary.String()
	if !strings.Contains(primaryOut, "Indexed src/auth/handler.go (4 chunks)") {
		t.Fatalf("expected Indexed line on primary writer, got:\n%s", primaryOut)
	}
	if strings.Contains(primaryOut, "[grepai-watch]") {
		t.Fatalf("file stamp should not appear on primary writer, got:\n%s", primaryOut)
	}
}

func TestInstallWatchSessionLogFile_StampOptional(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nostamp.log")

	var primary bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&primary)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
	})

	restore, err := installWatchSessionLogFile(logPath, false, "pid=2")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	log.Print("hello-no-stamp")
	restore()

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	// Body line is written raw; session banner still has a prefix.
	if !strings.Contains(string(data), "hello-no-stamp") {
		t.Fatalf("missing body: %s", data)
	}
	// The body write itself should not get an extra stamp prefix on the same line pattern.
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var body string
	for _, line := range lines {
		if strings.Contains(line, "hello-no-stamp") {
			body = line
		}
	}
	if body != "hello-no-stamp" {
		t.Fatalf("expected raw body line, got %q", body)
	}
}
