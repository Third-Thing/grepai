package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
)

func TestStatusCommandDoesNotRewriteGOBIndex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	cfg := config.DefaultConfig()
	if err := cfg.Save(root); err != nil {
		t.Fatalf("Save config failed: %v", err)
	}
	indexPath := config.GetIndexPath(root)
	gobStore := store.NewGOBStore(indexPath)
	if err := gobStore.SaveDocument(context.Background(), store.Document{Path: "file.go"}); err != nil {
		t.Fatalf("SaveDocument failed: %v", err)
	}
	if err := gobStore.Persist(context.Background()); err != nil {
		t.Fatalf("Persist failed: %v", err)
	}

	oldTime := time.Date(2000, time.January, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(indexPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}
	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("ReadFile before status failed: %v", err)
	}

	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalWD) })
	originalNoUI, originalJSON := statusNoUI, statusJSON
	statusNoUI, statusJSON = true, false
	t.Cleanup(func() {
		statusNoUI, statusJSON = originalNoUI, originalJSON
	})

	if err := runStatus(nil, nil); err != nil {
		t.Fatalf("runStatus failed: %v", err)
	}
	afterInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("Stat after status failed: %v", err)
	}
	if !afterInfo.ModTime().Equal(oldTime) {
		t.Fatalf("status changed index mtime: got %s want %s", afterInfo.ModTime(), oldTime)
	}
	after, err := os.ReadFile(filepath.Clean(indexPath))
	if err != nil {
		t.Fatalf("ReadFile after status failed: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("status changed index contents")
	}
}
