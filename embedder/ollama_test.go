package embedder

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// captureOllamaRequest spins up a stub Ollama server that records the decoded
// embed request body and returns a valid embedding.
func captureOllamaRequest(t *testing.T, opts ...OllamaOption) map[string]any {
	t.Helper()

	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("failed to decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ollamaEmbedResponse{Embedding: []float32{0.1, 0.2, 0.3}})
	}))
	defer srv.Close()

	opts = append([]OllamaOption{WithOllamaEndpoint(srv.URL)}, opts...)
	e := NewOllamaEmbedder(opts...)
	if _, err := e.Embed(context.Background(), "hello"); err != nil {
		t.Fatalf("Embed returned error: %v", err)
	}
	return captured
}

// Normal embeds must not send keep_alive, so Ollama's global default applies.
func TestOllamaEmbed_OmitsKeepAlive(t *testing.T) {
	body := captureOllamaRequest(t)

	if _, ok := body["keep_alive"]; ok {
		t.Errorf("expected keep_alive to be omitted on a normal embed, got %v", body)
	}
}

func TestOllamaEmbed_SendsConfiguredKeepAlive(t *testing.T) {
	body := captureOllamaRequest(t, WithOllamaKeepAlive("5s"))

	if got := body["keep_alive"]; got != "5s" {
		t.Errorf("expected keep_alive %q on embed, got %#v", "5s", got)
	}
}
