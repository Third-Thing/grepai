package cli

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

func TestFormatIndexedFileLog(t *testing.T) {
	mod := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC).Unix()
	got := formatIndexedFileLog("src/a.go", mod, "deadbeef", 3)
	wantParts := []string{
		"Indexed src/a.go",
		"mtime=2026-07-14T12:00:00Z",
		"hash=deadbeef",
		"chunks=3",
	}
	for _, part := range wantParts {
		if !strings.Contains(got, part) {
			t.Fatalf("formatIndexedFileLog missing %q in %q", part, got)
		}
	}
}

func capturePackageLog(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	var buf bytes.Buffer
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	return &buf, func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	}
}

func TestPersistIndexWithStatusLogsSavedGeneration(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	cfg := config.DefaultConfig()

	indexPath := filepath.Join(projectRoot, ".grepai", "index.gob")
	gobStore := store.NewGOBStore(indexPath)
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}
	gobStore.SetConfigHash(identity.Hash)

	recorder, err := watchstatus.NewRecorder(projectRoot, watchstatus.Project{
		Root:         projectRoot,
		IndexPath:    indexPath,
		StoreBackend: "gob",
	}, identity)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}

	// Create the on-disk index once so later clean persists are true no-ops.
	// (GOB still writes when the index file is missing, even if not dirty.)
	if err := gobStore.Persist(ctx); err != nil {
		t.Fatalf("bootstrap Persist: %v", err)
	}
	bootstrapMeta, err := gobStore.GetIndexMetadata(ctx)
	if err != nil {
		t.Fatalf("bootstrap metadata: %v", err)
	}
	if bootstrapMeta.Generation != 1 {
		t.Fatalf("bootstrap generation = %d, want 1", bootstrapMeta.Generation)
	}
	if err := recorder.SetIndexMetadata(bootstrapMeta); err != nil {
		t.Fatalf("seed recorder metadata: %v", err)
	}

	buf, restore := capturePackageLog(t)
	defer restore()

	// Clean persist with existing file: no Saved line.
	if err := persistIndexWithStatus(ctx, gobStore, recorder); err != nil {
		t.Fatalf("clean persist: %v", err)
	}
	if strings.Contains(buf.String(), "Saved index generation") {
		t.Fatalf("clean persist logged Saved: %s", buf.String())
	}

	if err := gobStore.SaveDocument(ctx, store.Document{
		Path:    "a.go",
		Hash:    "h1",
		ModTime: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}

	buf.Reset()
	if err := persistIndexWithStatus(ctx, gobStore, recorder); err != nil {
		t.Fatalf("dirty persist: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Saved index generation 2") {
		t.Fatalf("expected Saved index generation 2, got: %s", out)
	}

	meta, err := gobStore.GetIndexMetadata(ctx)
	if err != nil {
		t.Fatalf("GetIndexMetadata: %v", err)
	}
	if meta.Generation != 2 {
		t.Fatalf("generation = %d, want 2", meta.Generation)
	}
	if recorder.Snapshot().Index.Generation != 2 {
		t.Fatalf("status generation = %d, want 2", recorder.Snapshot().Index.Generation)
	}

	// Second clean persist must stay silent and keep generation.
	buf.Reset()
	if err := persistIndexWithStatus(ctx, gobStore, recorder); err != nil {
		t.Fatalf("second clean persist: %v", err)
	}
	if strings.Contains(buf.String(), "Saved index generation") {
		t.Fatalf("second clean persist logged Saved: %s", buf.String())
	}
	meta, err = gobStore.GetIndexMetadata(ctx)
	if err != nil {
		t.Fatalf("GetIndexMetadata after clean: %v", err)
	}
	if meta.Generation != 2 {
		t.Fatalf("generation after clean = %d, want 2", meta.Generation)
	}
}

func TestAdvanceIndexWithStatusLogsSavedGeneration(t *testing.T) {
	projectRoot := t.TempDir()
	cfg := config.DefaultConfig()
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}
	recorder, err := watchstatus.NewRecorder(projectRoot, watchstatus.Project{
		Root:         projectRoot,
		IndexPath:    "postgres:" + projectRoot,
		StoreBackend: "postgres",
	}, identity)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}

	buf, restore := capturePackageLog(t)
	defer restore()

	advanceIndexWithStatus(recorder, time.Now().UTC())
	if !strings.Contains(buf.String(), "Saved index generation 1") {
		t.Fatalf("expected Saved index generation 1, got: %s", buf.String())
	}
	if recorder.Snapshot().Index.Generation != 1 {
		t.Fatalf("generation = %d, want 1", recorder.Snapshot().Index.Generation)
	}
}
