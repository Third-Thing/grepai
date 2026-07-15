package watchstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/yoanbernabeu/grepai/config"
)

type hashConfig struct {
	Provider          string                       `json:"provider"`
	Model             string                       `json:"model"`
	Dimensions        int                          `json:"dimensions"`
	ChunkSize         int                          `json:"chunk_size"`
	ChunkOverlap      int                          `json:"chunk_overlap"`
	HybridEnabled     bool                         `json:"hybrid_enabled"`
	FrameworkEnabled  bool                         `json:"framework_enabled"`
	FrameworkMode     string                       `json:"framework_mode"`
	FrameworkNodePath string                       `json:"framework_node_path"`
	Frameworks        config.FrameworkFeatureFlags `json:"frameworks"`
	Ignore            []string                     `json:"ignore"`
	ExternalGitignore string                       `json:"external_gitignore"`
}

func Identity(cfg *config.Config) (ConfigIdentity, error) {
	hashInput := hashConfig{
		Provider:          cfg.Embedder.Provider,
		Model:             cfg.Embedder.Model,
		Dimensions:        cfg.Embedder.GetDimensions(),
		ChunkSize:         cfg.Chunking.Size,
		ChunkOverlap:      cfg.Chunking.Overlap,
		HybridEnabled:     cfg.Search.Hybrid.Enabled,
		FrameworkEnabled:  cfg.Framework.Enabled,
		FrameworkMode:     cfg.Framework.Mode,
		FrameworkNodePath: cfg.Framework.NodePath,
		Frameworks:        cfg.Framework.Frameworks,
		Ignore:            append([]string(nil), cfg.Ignore...),
		ExternalGitignore: cfg.ExternalGitignore,
	}

	data, err := json.Marshal(hashInput)
	if err != nil {
		return ConfigIdentity{}, err
	}
	sum := sha256.Sum256(data)

	return ConfigIdentity{
		Provider:      hashInput.Provider,
		Model:         hashInput.Model,
		Dimensions:    hashInput.Dimensions,
		ChunkSize:     hashInput.ChunkSize,
		ChunkOverlap:  hashInput.ChunkOverlap,
		HybridEnabled: hashInput.HybridEnabled,
		Hash:          hex.EncodeToString(sum[:]),
	}, nil
}
