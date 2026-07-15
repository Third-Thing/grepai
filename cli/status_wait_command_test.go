package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

func TestStatusWaitDoesNotRewriteGOBIndex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	cfg := config.DefaultConfig()
	if err := cfg.Save(root); err != nil {
		t.Fatalf("Save config failed: %v", err)
	}
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}

	indexPath := config.GetIndexPath(root)
	gobStore := store.NewGOBStore(indexPath)
	modTime := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	if err := gobStore.SaveDocument(context.Background(), store.Document{
		Path:    "file.go",
		ModTime: modTime,
	}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	if err := gobStore.Persist(context.Background()); err != nil {
		t.Fatalf("Persist: %v", err)
	}

	// Already-steady status so wait returns on the first poll.
	steady := watchstatus.StateSteady
	recorder, err := watchstatus.NewRecorder(root, watchstatus.Project{
		Root:         canonicalPath(root),
		IndexPath:    indexPath,
		StoreBackend: "gob",
	}, identity)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if err := recorder.SetState(steady); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	oldTime := time.Date(2000, time.January, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(indexPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("ReadFile before: %v", err)
	}

	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalWD) })

	origWait, origSteady, origIndexed, origAfter := statusWait, statusWaitSteady, statusWaitIndexed, statusWaitAfter
	origTimeout, origInterval := statusWaitTimeout, statusWaitInterval
	origNoUI, origJSON := statusNoUI, statusJSON
	statusWait = true
	statusWaitSteady = true
	statusWaitIndexed = "file.go"
	statusWaitAfter = modTime.Format(time.RFC3339)
	statusWaitTimeout = time.Minute
	statusWaitInterval = 10 * time.Millisecond
	statusNoUI = true
	statusJSON = false
	t.Cleanup(func() {
		statusWait, statusWaitSteady = origWait, origSteady
		statusWaitIndexed, statusWaitAfter = origIndexed, origAfter
		statusWaitTimeout, statusWaitInterval = origTimeout, origInterval
		statusNoUI, statusJSON = origNoUI, origJSON
	})

	// Watcher is not running, but conditions are already satisfied (steady + indexed),
	// so wait should succeed without rewriting the index.
	// Note: status snapshot has state steady; work empty; file present with mtime.
	// watcherBlocksWait only runs when conditions are unmet.
	if err := runStatus(nil, nil); err != nil {
		// If watcher-not-running blocks before satisfaction check fails due to
		// missing live state merge, surface the error clearly.
		t.Fatalf("runStatus --wait: %v", err)
	}

	afterInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("Stat after: %v", err)
	}
	if !afterInfo.ModTime().Equal(oldTime) {
		t.Fatalf("wait changed index mtime: got %s want %s", afterInfo.ModTime(), oldTime)
	}
	after, err := os.ReadFile(filepath.Clean(indexPath))
	if err != nil {
		t.Fatalf("ReadFile after: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("wait changed index contents")
	}
}

func TestStatusWaitFailsWhenWatcherDownAndNotReady(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	cfg := config.DefaultConfig()
	if err := cfg.Save(root); err != nil {
		t.Fatalf("Save config: %v", err)
	}
	indexPath := config.GetIndexPath(root)
	gobStore := store.NewGOBStore(indexPath)
	if err := gobStore.Persist(context.Background()); err != nil {
		t.Fatalf("Persist: %v", err)
	}
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}
	indexing := watchstatus.StateIndexing
	recorder, err := watchstatus.NewRecorder(root, watchstatus.Project{
		Root:         canonicalPath(root),
		IndexPath:    indexPath,
		StoreBackend: "gob",
	}, identity)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if err := recorder.SetState(indexing); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if err := recorder.Update(func(s *watchstatus.Snapshot) {
		s.Work.Active = 1
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalWD) })

	origWait, origSteady := statusWait, statusWaitSteady
	origTimeout, origInterval := statusWaitTimeout, statusWaitInterval
	origIndexed, origAfter := statusWaitIndexed, statusWaitAfter
	statusWait = true
	statusWaitSteady = true
	statusWaitIndexed = ""
	statusWaitAfter = ""
	statusWaitTimeout = time.Minute
	statusWaitInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		statusWait, statusWaitSteady = origWait, origSteady
		statusWaitTimeout, statusWaitInterval = origTimeout, origInterval
		statusWaitIndexed, statusWaitAfter = origIndexed, origAfter
	})

	err = runStatus(nil, nil)
	if err == nil {
		t.Fatal("expected watcher-not-running error")
	}
	var werr *errStatusWaitWatcher
	if !errors.As(err, &werr) {
		t.Fatalf("want errStatusWaitWatcher, got %T: %v", err, err)
	}
}
