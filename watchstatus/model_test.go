package watchstatus

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/config"
)

func TestStateValid(t *testing.T) {
	for _, state := range []State{StateScanning, StateIndexing, StateSaving, StateSteady} {
		if !state.Valid() {
			t.Errorf("state %q should be valid", state)
		}
	}
	if State("stopped").Valid() {
		t.Fatal("unexpected valid state")
	}
}

func TestSnapshotJSONIncludesUnavailableFields(t *testing.T) {
	snapshot := NewSnapshot(Project{
		Root:         "/project",
		IndexPath:    "/project/.grepai/index.gob",
		StoreBackend: "gob",
	}, ConfigIdentity{})
	snapshot.UpdatedAt = time.Date(2026, time.July, 14, 12, 0, 0, 0, time.UTC)

	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	text := string(data)
	for _, field := range []string{
		`"schema_version":1`,
		`"last_event_at":null`,
		`"last_failure":null`,
		`"saved_at":null`,
		`"newest_indexed_source_mtime":null`,
	} {
		if !strings.Contains(text, field) {
			t.Errorf("JSON missing %s: %s", field, text)
		}
	}
}

func TestIdentityIsDeterministicAndIndexSpecific(t *testing.T) {
	cfg := config.DefaultConfig()
	first, err := Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	second, err := Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	if first != second {
		t.Fatalf("identity is not deterministic: first=%+v second=%+v", first, second)
	}
	if len(first.Hash) != sha256HexLength {
		t.Fatalf("hash length = %d, want %d", len(first.Hash), sha256HexLength)
	}

	cfg.Watch.LastIndexTime = time.Now()
	cfg.Embedder.APIKey = "secret"
	unchanged, err := Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	if unchanged.Hash != first.Hash {
		t.Fatal("runtime timestamp or credential changed config identity")
	}

	cfg.Chunking.Size++
	changed, err := Identity(cfg)
	if err != nil {
		t.Fatalf("Identity failed: %v", err)
	}
	if changed.Hash == first.Hash {
		t.Fatal("chunk size did not change config identity")
	}
}

const sha256HexLength = 64
