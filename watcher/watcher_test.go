package watcher

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/indexer"
)

func newTestWatcher(t *testing.T, root string, debounceMs int) *Watcher {
	t.Helper()
	ignore, err := indexer.NewIgnoreMatcher(root, nil, "")
	if err != nil {
		t.Fatalf("NewIgnoreMatcher: %v", err)
	}
	w, err := NewWatcher(root, ignore, debounceMs)
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

// flushNow stops the debounce timer and flushes pending events synchronously.
func (w *Watcher) flushNow() {
	w.pendingMu.Lock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.pendingMu.Unlock()
	w.flush()
}

func drainEvents(t *testing.T, w *Watcher, n int) []FileEvent {
	t.Helper()
	out := make([]FileEvent, 0, n)
	deadline := time.After(2 * time.Second)
	for len(out) < n {
		select {
		case ev := <-w.Events():
			out = append(out, ev)
		case <-deadline:
			t.Fatalf("timed out waiting for %d events, got %d: %v", n, len(out), out)
		}
	}
	return out
}

func TestDebounceDeleteThenCreateKeepsCreate(t *testing.T) {
	root := t.TempDir()
	// File must exist so resolveEvent does not force a delete either.
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	w := newTestWatcher(t, root, 5000)
	w.debounceEvent(FileEvent{Type: EventDelete, Path: "main.go"})
	w.debounceEvent(FileEvent{Type: EventCreate, Path: "main.go"})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventCreate {
		t.Fatalf("expected CREATE after delete+create merge, got %s", events[0].Type)
	}
	if events[0].Path != "main.go" {
		t.Fatalf("unexpected path %q", events[0].Path)
	}
}

func TestDebounceCreateThenDeleteKeepsDelete(t *testing.T) {
	root := t.TempDir()
	// Path must not exist so resolveEvent leaves delete as delete.
	w := newTestWatcher(t, root, 5000)
	w.debounceEvent(FileEvent{Type: EventCreate, Path: "gone.go"})
	w.debounceEvent(FileEvent{Type: EventDelete, Path: "gone.go"})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventDelete {
		t.Fatalf("expected DELETE after create+delete merge, got %s", events[0].Type)
	}
}

func TestFlushResolvesFalseDeleteWhenFileExists(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "agents.md")
	if err := os.WriteFile(path, []byte("# agents\n"), 0644); err != nil {
		t.Fatal(err)
	}

	w := newTestWatcher(t, root, 5000)
	// Only a delete arrives (create may have been dropped or delayed).
	w.debounceEvent(FileEvent{Type: EventDelete, Path: "agents.md"})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventModify {
		t.Fatalf("expected MODIFY when deleted path still exists, got %s", events[0].Type)
	}
}

func TestFlushKeepsDeleteWhenFileGone(t *testing.T) {
	root := t.TempDir()
	w := newTestWatcher(t, root, 5000)
	w.debounceEvent(FileEvent{Type: EventDelete, Path: "missing.go"})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventDelete {
		t.Fatalf("expected DELETE when path is gone, got %s", events[0].Type)
	}
}

func TestFlushResolvesFalseRenameWhenFileExists(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "editor.cxx")
	if err := os.WriteFile(path, []byte("// editor\n"), 0644); err != nil {
		t.Fatal(err)
	}

	w := newTestWatcher(t, root, 5000)
	w.debounceEvent(FileEvent{Type: EventRename, Path: "editor.cxx"})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventModify {
		t.Fatalf("expected MODIFY when renamed path still exists, got %s", events[0].Type)
	}
}

func TestGitDiscardStyleUnlinkCreate(t *testing.T) {
	// Mirrors git checkout/discard: unlink then recreate the same path.
	root := t.TempDir()
	rel := "AGENTS.md"
	path := filepath.Join(root, rel)
	if err := os.WriteFile(path, []byte("original\n"), 0644); err != nil {
		t.Fatal(err)
	}

	w := newTestWatcher(t, root, 5000)

	// Simulate inotify sequence from: unlink + open(O_CREAT)
	w.debounceEvent(FileEvent{Type: EventDelete, Path: rel})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("original\n"), 0644); err != nil {
		t.Fatal(err)
	}
	w.debounceEvent(FileEvent{Type: EventCreate, Path: rel})
	w.flushNow()

	events := drainEvents(t, w, 1)
	if events[0].Type != EventCreate && events[0].Type != EventModify {
		t.Fatalf("expected CREATE or MODIFY after git-style restore, got %s", events[0].Type)
	}
	if events[0].Path != rel {
		t.Fatalf("unexpected path %q", events[0].Path)
	}
}

func TestWatcherReportsAcceptedEventAndQueueDepth(t *testing.T) {
	root := t.TempDir()
	w := newTestWatcher(t, root, 5000)

	var observed QueueStats
	w.SetObserver(func(stats QueueStats) {
		observed = stats
	})
	w.debounceEvent(FileEvent{Type: EventModify, Path: "file.go"})

	if observed.LastEventAt.IsZero() {
		t.Fatal("accepted event time was not reported")
	}
	if observed.Queued != 1 {
		t.Fatalf("queued = %d, want 1", observed.Queued)
	}

	w.flushNow()
	if observed.Queued != 1 {
		t.Fatalf("queued after flush = %d, want buffered event", observed.Queued)
	}
	<-w.Events()
	stats := w.QueueStats()
	if stats.Queued != 0 {
		t.Fatalf("queued after delivery = %d, want 0", stats.Queued)
	}
}

func TestWatcherCountsDroppedEvents(t *testing.T) {
	root := t.TempDir()
	w := newTestWatcher(t, root, 5000)
	for i := 0; i < cap(w.events); i++ {
		w.events <- FileEvent{Type: EventModify, Path: "full.go"}
	}

	w.debounceEvent(FileEvent{Type: EventModify, Path: "dropped.go"})
	w.flushNow()
	stats := w.QueueStats()
	if stats.Dropped != 1 {
		t.Fatalf("dropped = %d, want 1", stats.Dropped)
	}
}
