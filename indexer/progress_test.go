package indexer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/embedder"
	"github.com/yoanbernabeu/grepai/store"
)

func collectEvents(t *testing.T, idx *Indexer) ([]IndexProgressEvent, *IndexStats) {
	t.Helper()
	var events []IndexProgressEvent
	stats, err := idx.IndexAllWithEvents(context.Background(), func(e IndexProgressEvent) {
		events = append(events, e)
	})
	if err != nil {
		t.Fatalf("IndexAllWithEvents failed: %v", err)
	}
	return events, stats
}

func countKinds(events []IndexProgressEvent) map[IndexProgressKind]int {
	counts := make(map[IndexProgressKind]int)
	for _, e := range events {
		counts[e.Kind]++
	}
	return counts
}

func TestIndexProgress_SelectedEqualsOutcomes_Sequential(t *testing.T) {
	tmpDir := t.TempDir()
	for i := 0; i < 3; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%d.go", i))
		if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	idx := NewIndexer(tmpDir, newMockStore(), newMockEmbedder(), NewChunker(512, 50), scanner, time.Time{})

	events, stats := collectEvents(t, idx)
	counts := countKinds(events)

	if counts[ProgressFileSelected] != 3 {
		t.Fatalf("selected=%d want 3", counts[ProgressFileSelected])
	}
	outcomes := counts[ProgressFileCompleted] + counts[ProgressFileFailed]
	if outcomes != counts[ProgressFileSelected] {
		t.Fatalf("outcomes=%d selected=%d", outcomes, counts[ProgressFileSelected])
	}
	if stats.FilesSelected != 3 || stats.FilesIndexed != 3 || stats.FilesFailed != 0 {
		t.Fatalf("stats selected=%d indexed=%d failed=%d", stats.FilesSelected, stats.FilesIndexed, stats.FilesFailed)
	}
	if counts[ProgressIndexFinished] != 1 {
		t.Fatalf("expected IndexFinished once, got %d", counts[ProgressIndexFinished])
	}

	// Ordering: all selected before any completion; finished last.
	var sawSelected, sawCompleted bool
	for _, e := range events {
		switch e.Kind {
		case ProgressFileSelected:
			if sawCompleted {
				t.Fatal("FileSelected after FileCompleted")
			}
			sawSelected = true
		case ProgressFileCompleted:
			if !sawSelected {
				t.Fatal("FileCompleted before any FileSelected")
			}
			sawCompleted = true
		case ProgressIndexFinished:
			if e != events[len(events)-1] {
				t.Fatal("IndexFinished must be last event")
			}
		}
	}
}

func TestIndexProgress_SelectedEqualsOutcomes_Batch(t *testing.T) {
	tmpDir := t.TempDir()
	for i := 0; i < 3; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%d.go", i))
		if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	idx := NewIndexer(tmpDir, newMockStore(), newMockBatchEmbedder(), NewChunker(512, 50), scanner, time.Time{})

	events, stats := collectEvents(t, idx)
	counts := countKinds(events)

	if counts[ProgressFileSelected] != 3 {
		t.Fatalf("selected=%d want 3", counts[ProgressFileSelected])
	}
	outcomes := counts[ProgressFileCompleted] + counts[ProgressFileFailed]
	if outcomes != counts[ProgressFileSelected] {
		t.Fatalf("outcomes=%d selected=%d", outcomes, counts[ProgressFileSelected])
	}
	if counts[ProgressEmbedding] == 0 {
		t.Fatal("expected ProgressEmbedding for batch path")
	}
	if stats.FilesIndexed != 3 {
		t.Fatalf("indexed=%d want 3", stats.FilesIndexed)
	}
}

func TestIndexProgress_UnchangedFilesNotSelected(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "test.go")
	content := "package main\n\nfunc main() {}"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	mockStore := newMockStore()
	chunker := NewChunker(512, 50)
	idx := NewIndexer(tmpDir, mockStore, newMockEmbedder(), chunker, scanner, time.Time{})

	// First index
	if _, err := idx.IndexAllWithEvents(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	// Second index: unchanged — no selection
	events, stats := collectEvents(t, idx)
	counts := countKinds(events)
	if counts[ProgressFileSelected] != 0 {
		t.Fatalf("expected 0 selected for unchanged files, got %d", counts[ProgressFileSelected])
	}
	if stats.FilesSelected != 0 || stats.FilesIndexed != 0 {
		t.Fatalf("expected no work, got selected=%d indexed=%d", stats.FilesSelected, stats.FilesIndexed)
	}
}

func TestIndexProgress_FailedEmbedKeepsExistingChunks(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "test.go")
	if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	mockStore := newMockStore()
	chunker := NewChunker(512, 50)

	// Successful first index
	idx := NewIndexer(tmpDir, mockStore, newMockEmbedder(), chunker, scanner, time.Time{})
	if _, err := idx.IndexAllWithEvents(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	doc, err := mockStore.GetDocument(context.Background(), "test.go")
	if err != nil || doc == nil {
		t.Fatalf("expected document after first index: %v", err)
	}
	oldChunkIDs := append([]string(nil), doc.ChunkIDs...)
	if len(oldChunkIDs) == 0 {
		t.Fatal("expected chunks after first index")
	}
	for _, id := range oldChunkIDs {
		if _, ok := mockStore.chunks[id]; !ok {
			t.Fatalf("chunk %s missing after first index", id)
		}
	}

	// Change file content so it is selected again
	if err := os.WriteFile(path, []byte("package main\n\nfunc main() { println(\"changed\") }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Fail embedding
	failing := &failingEmbedder{err: errors.New("embed boom")}
	idx = NewIndexer(tmpDir, mockStore, failing, chunker, scanner, time.Time{})

	var events []IndexProgressEvent
	stats, err := idx.IndexAllWithEvents(context.Background(), func(e IndexProgressEvent) {
		events = append(events, e)
	})
	if err != nil {
		// Sequential path continues on per-file failure; batch may return error.
		// Either way, existing chunks must remain.
		_ = err
	}
	if stats == nil {
		t.Fatal("expected stats even on failure")
	}

	counts := countKinds(events)
	if counts[ProgressFileSelected] != 1 {
		t.Fatalf("selected=%d want 1", counts[ProgressFileSelected])
	}
	if counts[ProgressFileFailed] != 1 {
		t.Fatalf("failed=%d want 1", counts[ProgressFileFailed])
	}
	if counts[ProgressFileCompleted] != 0 {
		t.Fatalf("completed=%d want 0", counts[ProgressFileCompleted])
	}

	// Previous chunks must still exist
	for _, id := range oldChunkIDs {
		if _, ok := mockStore.chunks[id]; !ok {
			t.Fatalf("chunk %s was deleted despite embed failure", id)
		}
	}
	doc, err = mockStore.GetDocument(context.Background(), "test.go")
	if err != nil || doc == nil {
		t.Fatalf("document missing after failed reindex: %v", err)
	}
	for _, id := range doc.ChunkIDs {
		if _, ok := mockStore.chunks[id]; !ok {
			t.Fatalf("document points at missing chunk %s after failed reindex", id)
		}
	}
}

func TestIndexProgress_BatchEmbedFailureFailsAllPending(t *testing.T) {
	tmpDir := t.TempDir()
	for i := 0; i < 2; i++ {
		path := filepath.Join(tmpDir, fmt.Sprintf("file%d.go", i))
		if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	failing := &failingBatchEmbedder{err: errors.New("batch boom")}
	idx := NewIndexer(tmpDir, newMockStore(), failing, NewChunker(512, 50), scanner, time.Time{})

	var events []IndexProgressEvent
	stats, err := idx.IndexAllWithEvents(context.Background(), func(e IndexProgressEvent) {
		events = append(events, e)
	})
	if err == nil {
		t.Fatal("expected batch embed error")
	}
	counts := countKinds(events)
	if counts[ProgressFileSelected] != 2 {
		t.Fatalf("selected=%d want 2", counts[ProgressFileSelected])
	}
	if counts[ProgressFileFailed] != 2 {
		t.Fatalf("failed=%d want 2", counts[ProgressFileFailed])
	}
	if counts[ProgressFileCompleted] != 0 {
		t.Fatalf("completed=%d want 0", counts[ProgressFileCompleted])
	}
	if stats.FilesFailed != 2 {
		t.Fatalf("stats.FilesFailed=%d want 2", stats.FilesFailed)
	}
}

func TestIndexProgress_DeletedFileEmitsRemoved(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "keep.go")
	if err := os.WriteFile(path, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	mockStore := newMockStore()
	mockStore.documents["gone.go"] = store.Document{
		Path:     "gone.go",
		Hash:     "old",
		ChunkIDs: []string{"c1"},
	}
	mockStore.chunks["c1"] = store.Chunk{ID: "c1", FilePath: "gone.go", Vector: []float32{0.1}}

	ignoreMatcher, err := NewIgnoreMatcher(tmpDir, []string{}, "")
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewScanner(tmpDir, ignoreMatcher)
	idx := NewIndexer(tmpDir, mockStore, newMockEmbedder(), NewChunker(512, 50), scanner, time.Time{})

	events, stats := collectEvents(t, idx)
	counts := countKinds(events)
	if counts[ProgressFileRemoved] != 1 {
		t.Fatalf("removed events=%d want 1", counts[ProgressFileRemoved])
	}
	if stats.FilesRemoved != 1 {
		t.Fatalf("stats.FilesRemoved=%d want 1", stats.FilesRemoved)
	}
	if _, ok := mockStore.documents["gone.go"]; ok {
		t.Fatal("gone.go should have been removed from store")
	}
}

func TestIndexFile_EmbedFailurePreservesChunks(t *testing.T) {
	mockStore := newMockStore()
	mockStore.documents["test.go"] = store.Document{
		Path:     "test.go",
		Hash:     "oldhash",
		ChunkIDs: []string{"old1"},
	}
	mockStore.chunks["old1"] = store.Chunk{
		ID:       "old1",
		FilePath: "test.go",
		Content:  "old content",
		Vector:   []float32{0.9, 0.8, 0.7},
	}

	failing := &failingEmbedder{err: errors.New("embed boom")}
	idx := &Indexer{
		root:     "/test",
		store:    mockStore,
		embedder: failing,
		chunker:  NewChunker(512, 50),
	}

	_, err := idx.IndexFile(context.Background(), FileInfo{
		Path:    "test.go",
		Content: "package main\n\nfunc main() { /* new */ }\n",
		Hash:    "newhash",
		ModTime: 1000,
	})
	if err == nil {
		t.Fatal("expected embed error")
	}
	if _, ok := mockStore.chunks["old1"]; !ok {
		t.Fatal("old chunk deleted on embed failure")
	}
	doc, _ := mockStore.GetDocument(context.Background(), "test.go")
	if doc == nil || doc.Hash != "oldhash" {
		t.Fatalf("document should remain at old hash, got %+v", doc)
	}
}

// failingEmbedder fails all embed calls.
type failingEmbedder struct {
	err error
}

func (f *failingEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	return nil, f.err
}

func (f *failingEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, f.err
}

func (f *failingEmbedder) Dimensions() int { return 3 }
func (f *failingEmbedder) Close() error    { return nil }

// failingBatchEmbedder implements BatchEmbedder and fails EmbedBatches.
type failingBatchEmbedder struct {
	err error
}

func (f *failingBatchEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	return nil, f.err
}

func (f *failingBatchEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, f.err
}

func (f *failingBatchEmbedder) Dimensions() int { return 3 }
func (f *failingBatchEmbedder) Close() error    { return nil }

func (f *failingBatchEmbedder) EmbedBatches(ctx context.Context, batches []embedder.Batch, progress embedder.BatchProgress) ([]embedder.BatchResult, error) {
	return nil, f.err
}
