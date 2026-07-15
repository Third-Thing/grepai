package watchstatus

import "time"

const SchemaVersion = 1

type State string

const (
	StateScanning State = "scanning"
	StateIndexing State = "indexing"
	StateSaving   State = "saving"
	StateSteady   State = "steady"
)

func (s State) Valid() bool {
	switch s {
	case StateScanning, StateIndexing, StateSaving, StateSteady:
		return true
	default:
		return false
	}
}

type Snapshot struct {
	SchemaVersion int            `json:"schema_version"`
	Project       Project        `json:"project"`
	Watcher       Watcher        `json:"watcher"`
	Work          Work           `json:"work"`
	Index         Index          `json:"index"`
	Configuration ConfigIdentity `json:"configuration"`
	LastEventAt   *time.Time     `json:"last_event_at"`
	LastFailure   *Failure       `json:"last_failure"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

type Project struct {
	Root         string `json:"root"`
	IndexPath    string `json:"index_path"`
	StoreBackend string `json:"store_backend"`
}

type Watcher struct {
	InstanceID string     `json:"instance_id"`
	PID        int        `json:"pid"`
	Mode       string     `json:"mode"`
	State      State      `json:"state"`
	StartedAt  *time.Time `json:"started_at"`
}

type Work struct {
	Queued  int `json:"queued"`
	Active  int `json:"active"`
	Failed  int `json:"failed"`
	Dropped int `json:"dropped"`
	Retries int `json:"retries"`
}

type Index struct {
	Generation            uint64     `json:"generation"`
	SavedAt               *time.Time `json:"saved_at"`
	NewestIndexedSourceAt *time.Time `json:"newest_indexed_source_mtime"`
	ConfigHash            string     `json:"config_hash"`
}

type Failure struct {
	File  *string   `json:"file"`
	Stage string    `json:"stage"`
	Time  time.Time `json:"time"`
	Error string    `json:"error"`
}

type ConfigIdentity struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Dimensions    int    `json:"dimensions"`
	ChunkSize     int    `json:"chunk_size"`
	ChunkOverlap  int    `json:"chunk_overlap"`
	HybridEnabled bool   `json:"hybrid_enabled"`
	Hash          string `json:"hash"`
}

type Report struct {
	SchemaVersion   int                 `json:"schema_version"`
	Project         Project             `json:"project"`
	Statistics      Statistics          `json:"statistics"`
	Watcher         RuntimeWatcher      `json:"watcher"`
	Work            Work                `json:"work"`
	Index           Index               `json:"index"`
	Configuration   ConfigurationReport `json:"configuration"`
	LastEventAt     *time.Time          `json:"last_event_at"`
	LastFailure     *Failure            `json:"last_failure"`
	StatusUpdatedAt *time.Time          `json:"status_updated_at"`
}

type Statistics struct {
	TotalFiles  int   `json:"total_files"`
	TotalChunks int   `json:"total_chunks"`
	IndexSize   int64 `json:"index_size"`
}

type RuntimeWatcher struct {
	Running         bool       `json:"running"`
	StatusAvailable bool       `json:"status_available"`
	PID             int        `json:"pid"`
	Mode            string     `json:"mode"`
	State           *State     `json:"state"`
	InstanceID      string     `json:"instance_id"`
	StartedAt       *time.Time `json:"started_at"`
	ProjectRoot     string     `json:"project_root"`
	IndexPath       string     `json:"index_path"`
	RootMatches     *bool      `json:"root_matches"`
	IndexMatches    *bool      `json:"index_matches"`
	LogFile         string     `json:"log_file"`
	Error           *string    `json:"error"`
}

type ConfigurationReport struct {
	Current               ConfigIdentity  `json:"current"`
	Watcher               *ConfigIdentity `json:"watcher"`
	IndexHash             string          `json:"index_hash"`
	CurrentMatchesWatcher *bool           `json:"current_matches_watcher"`
	CurrentMatchesIndex   *bool           `json:"current_matches_index"`
}

func NewSnapshot(project Project, identity ConfigIdentity) Snapshot {
	return Snapshot{
		SchemaVersion: SchemaVersion,
		Project:       project,
		Watcher: Watcher{
			State: StateSteady,
		},
		Configuration: identity,
	}
}
