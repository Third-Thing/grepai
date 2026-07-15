package watchstatus

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/store"
)

func TestUpdateSkipsWriteWhenUnchanged(t *testing.T) {
	root := t.TempDir()
	recorder, err := NewRecorder(root, Project{
		Root:         root,
		IndexPath:    root + "/.grepai/index.gob",
		StoreBackend: "gob",
	}, ConfigIdentity{Hash: "config"})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	// Move to a known state, then request the same state repeatedly.
	if err := recorder.SetState(StateIndexing); err != nil {
		t.Fatalf("SetState failed: %v", err)
	}
	info, err := os.Stat(Path(root))
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	before := recorder.Snapshot().UpdatedAt

	for i := 0; i < 5; i++ {
		if err := recorder.SetState(StateIndexing); err != nil {
			t.Fatalf("SetState failed: %v", err)
		}
	}

	if got := recorder.Snapshot().UpdatedAt; !got.Equal(before) {
		t.Fatalf("UpdatedAt advanced on no-op update: %v != %v", got, before)
	}
	after, err := os.Stat(Path(root))
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("status file was rewritten on no-op update")
	}

	// A real change still writes.
	if err := recorder.SetState(StateSteady); err != nil {
		t.Fatalf("SetState failed: %v", err)
	}
	if got := recorder.Snapshot().UpdatedAt; !got.After(before) {
		t.Fatalf("UpdatedAt did not advance on real change: %v", got)
	}
}

func TestRecorderPersistsUpdates(t *testing.T) {
	root := t.TempDir()
	recorder, err := NewRecorder(root, Project{
		Root:         root,
		IndexPath:    root + "/.grepai/index.gob",
		StoreBackend: "gob",
	}, ConfigIdentity{Hash: "config"})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	eventTime := time.Date(2026, time.July, 14, 12, 0, 0, 0, time.UTC)
	if err := recorder.ObserveQueue(eventTime, 2, 0); err != nil {
		t.Fatalf("ObserveQueue failed: %v", err)
	}
	if err := recorder.BeginWork(); err != nil {
		t.Fatalf("BeginWork failed: %v", err)
	}
	if err := recorder.RecordFailure("file.go", "index", errors.New("embedding failed")); err != nil {
		t.Fatalf("RecordFailure failed: %v", err)
	}
	if err := recorder.FinishWork(); err != nil {
		t.Fatalf("FinishWork failed: %v", err)
	}
	if err := recorder.SetIndexMetadata(store.IndexMetadata{
		Generation:            7,
		SavedAt:               eventTime.Add(time.Minute),
		NewestIndexedSourceAt: eventTime.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("SetIndexMetadata failed: %v", err)
	}

	got, err := Load(Path(root))
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if got.Watcher.State != StateSteady {
		t.Fatalf("state = %q, want steady", got.Watcher.State)
	}
	if got.Work.Queued != 2 || got.Work.Active != 0 || got.Work.Failed != 1 {
		t.Fatalf("work = %+v", got.Work)
	}
	if got.LastEventAt == nil || !got.LastEventAt.Equal(eventTime) {
		t.Fatalf("last event = %v, want %s", got.LastEventAt, eventTime)
	}
	if got.LastFailure == nil || got.LastFailure.Stage != "index" {
		t.Fatalf("last failure = %+v", got.LastFailure)
	}
	if got.Index.Generation != 7 {
		t.Fatalf("generation = %d, want 7", got.Index.Generation)
	}
}

func TestNewRecorderPreservesDurableAndHistoricalFields(t *testing.T) {
	root := t.TempDir()
	project := Project{Root: root, IndexPath: "postgres:" + root, StoreBackend: "postgres"}
	first, err := NewRecorder(root, project, ConfigIdentity{Hash: "old"})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}
	eventTime := time.Date(2026, time.July, 14, 12, 0, 0, 0, time.UTC)
	if err := first.ObserveQueue(eventTime, 0, 0); err != nil {
		t.Fatalf("ObserveQueue failed: %v", err)
	}
	if err := first.AdvanceIndex(eventTime); err != nil {
		t.Fatalf("AdvanceIndex failed: %v", err)
	}
	if err := first.RecordFailure("file.go", "index", errors.New("failed")); err != nil {
		t.Fatalf("RecordFailure failed: %v", err)
	}

	second, err := NewRecorder(root, project, ConfigIdentity{Hash: "new"})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}
	got := second.Snapshot()
	if got.Index.Generation != 1 {
		t.Fatalf("generation = %d, want 1", got.Index.Generation)
	}
	if got.LastEventAt == nil || !got.LastEventAt.Equal(eventTime) {
		t.Fatalf("last event = %v, want %s", got.LastEventAt, eventTime)
	}
	if got.Work.Failed != 1 || got.LastFailure == nil {
		t.Fatalf("failure history was not preserved: work=%+v failure=%+v", got.Work, got.LastFailure)
	}
	if got.Configuration.Hash != "new" {
		t.Fatalf("config hash = %q, want new", got.Configuration.Hash)
	}
}

func TestObserveQueueCountsDropsSeparatelyFromFailures(t *testing.T) {
	root := t.TempDir()
	recorder, err := NewRecorder(root, Project{
		Root:         root,
		IndexPath:    root + "/.grepai/index.gob",
		StoreBackend: "gob",
	}, ConfigIdentity{Hash: "config"})
	if err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	eventTime := time.Date(2026, time.July, 14, 12, 0, 0, 0, time.UTC)
	if err := recorder.ObserveQueue(eventTime, 3, 2); err != nil {
		t.Fatalf("ObserveQueue failed: %v", err)
	}

	got := recorder.Snapshot()
	if got.Work.Dropped != 2 {
		t.Fatalf("dropped = %d, want 2", got.Work.Dropped)
	}
	if got.Work.Failed != 0 {
		t.Fatalf("failed = %d, want 0 (drops must not count as failures)", got.Work.Failed)
	}
	if got.LastFailure != nil {
		t.Fatalf("last failure = %+v, want nil", got.LastFailure)
	}
}

func TestShortErrorFlattensAndTruncates(t *testing.T) {
	message := "first line\n" + strings.Repeat("x", 300)
	got := ShortError(errors.New(message))
	if len(got) != 240 {
		t.Fatalf("short error length = %d, want 240", len(got))
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("short error contains newline: %q", got)
	}
}
