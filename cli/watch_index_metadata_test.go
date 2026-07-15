package cli

import (
	"context"
	"testing"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

func TestInitializeStoreSetsGOBConfigHash(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	projectRoot := t.TempDir()

	vectorStore, err := initializeStore(ctx, cfg, projectRoot)
	if err != nil {
		t.Fatalf("initializeStore failed: %v", err)
	}
	metadataStore, ok := vectorStore.(store.IndexMetadataStore)
	if !ok {
		t.Fatalf("store type %T does not expose index metadata", vectorStore)
	}
	if err := vectorStore.SaveDocument(ctx, store.Document{Path: "file.go"}); err != nil {
		t.Fatalf("SaveDocument failed: %v", err)
	}
	if err := vectorStore.Persist(ctx); err != nil {
		t.Fatalf("Persist failed: %v", err)
	}

	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	metadata, err := metadataStore.GetIndexMetadata(ctx)
	if err != nil {
		t.Fatalf("GetIndexMetadata failed: %v", err)
	}
	if metadata.ConfigHash != identity.Hash {
		t.Fatalf("config hash = %q, want %q", metadata.ConfigHash, identity.Hash)
	}
}
