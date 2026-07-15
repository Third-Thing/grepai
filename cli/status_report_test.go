package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

func TestBuildStatusReportUsesDurableMetadata(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfg := config.DefaultConfig()
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	indexPath := config.GetIndexPath(root)
	gobStore := store.NewGOBStore(indexPath)
	gobStore.SetConfigHash(identity.Hash)
	modTime := time.Date(2026, time.July, 14, 12, 30, 0, 0, time.UTC)
	if err := gobStore.SaveDocument(ctx, store.Document{Path: "file.go", ModTime: modTime}); err != nil {
		t.Fatalf("SaveDocument failed: %v", err)
	}
	if err := gobStore.Persist(ctx); err != nil {
		t.Fatalf("Persist failed: %v", err)
	}
	if _, err := watchstatus.NewRecorder(root, watchstatus.Project{
		Root:         canonicalPath(root),
		IndexPath:    indexPath,
		StoreBackend: "gob",
	}, identity); err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	report, err := buildStatusReport(ctx, root, cfg, gobStore, &store.IndexStats{
		TotalFiles:  1,
		TotalChunks: 2,
		IndexSize:   100,
	}, watcherRuntimeStatus{
		running:     true,
		pid:         42,
		projectRoot: root,
	})
	if err != nil {
		t.Fatalf("buildStatusReport failed: %v", err)
	}
	if report.Index.Generation != 1 || report.Index.SavedAt == nil {
		t.Fatalf("index metadata = %+v", report.Index)
	}
	if report.Index.NewestIndexedSourceAt == nil || !report.Index.NewestIndexedSourceAt.Equal(modTime) {
		t.Fatalf("newest source mtime = %v, want %s", report.Index.NewestIndexedSourceAt, modTime)
	}
	if report.Configuration.CurrentMatchesIndex == nil || !*report.Configuration.CurrentMatchesIndex {
		t.Fatalf("configuration match = %v, want true", report.Configuration.CurrentMatchesIndex)
	}
	if report.Watcher.RootMatches == nil || !*report.Watcher.RootMatches {
		t.Fatalf("root match = %v, want true", report.Watcher.RootMatches)
	}

	text := renderStatusSummary(report)
	for _, expected := range []string{
		"Newest indexed source mtime:",
		"Index saved at:",
		"Index generation: 1",
		"Pending work: queued=0 active=0 failed=0 dropped=0 retries=0",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("summary missing %q: %s", expected, text)
		}
	}
	if strings.Contains(text, "Last updated:") {
		t.Fatalf("summary retained ambiguous timestamp: %s", text)
	}
}

func TestStatusReportJSONContractAndConfigMismatch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfg := config.DefaultConfig()
	originalIdentity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	indexPath := filepath.Join(root, ".grepai", "index.gob")
	gobStore := store.NewGOBStore(indexPath)
	gobStore.SetConfigHash(originalIdentity.Hash)
	if err := gobStore.SaveDocument(ctx, store.Document{Path: "file.go"}); err != nil {
		t.Fatalf("SaveDocument failed: %v", err)
	}
	if err := gobStore.Persist(ctx); err != nil {
		t.Fatalf("Persist failed: %v", err)
	}
	if _, err := watchstatus.NewRecorder(root, watchstatus.Project{
		Root:         canonicalPath(root),
		IndexPath:    indexPath,
		StoreBackend: "gob",
	}, originalIdentity); err != nil {
		t.Fatalf("NewRecorder failed: %v", err)
	}

	cfg.Chunking.Size++
	report, err := buildStatusReport(ctx, root, cfg, gobStore, &store.IndexStats{}, watcherRuntimeStatus{})
	if err != nil {
		t.Fatalf("buildStatusReport failed: %v", err)
	}
	if report.Configuration.CurrentMatchesIndex == nil || *report.Configuration.CurrentMatchesIndex {
		t.Fatalf("index configuration match = %v, want false", report.Configuration.CurrentMatchesIndex)
	}
	if report.Configuration.CurrentMatchesWatcher == nil || *report.Configuration.CurrentMatchesWatcher {
		t.Fatalf("watcher configuration match = %v, want false", report.Configuration.CurrentMatchesWatcher)
	}

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	jsonText := string(data)
	for _, field := range []string{
		`"schema_version":1`,
		`"newest_indexed_source_mtime"`,
		`"current_matches_index":false`,
		`"last_event_at":null`,
		`"last_failure":null`,
	} {
		if !strings.Contains(jsonText, field) {
			t.Errorf("JSON missing %s: %s", field, jsonText)
		}
	}
	if strings.Contains(jsonText, "last_updated") {
		t.Fatalf("JSON retained ambiguous field: %s", jsonText)
	}
}
