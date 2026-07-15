package watchstatus

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/store"
)

const FileName = "status.json"

type Recorder struct {
	path     string
	snapshot Snapshot
	dropped  int
	mu       sync.Mutex
}

func Path(projectRoot string) string {
	return filepath.Join(config.GetConfigDir(projectRoot), FileName)
}

func NewRecorder(projectRoot string, project Project, identity ConfigIdentity) (*Recorder, error) {
	now := time.Now().UTC()
	snapshot := NewSnapshot(project, identity)
	path := Path(projectRoot)
	if previous, err := Load(path); err == nil && previous.Project == project {
		snapshot.Index = previous.Index
		snapshot.LastEventAt = previous.LastEventAt
		snapshot.LastFailure = previous.LastFailure
		snapshot.Work.Failed = previous.Work.Failed
		snapshot.Work.Dropped = previous.Work.Dropped
		snapshot.Work.Retries = previous.Work.Retries
	}
	snapshot.Watcher.PID = os.Getpid()
	snapshot.Watcher.InstanceID = fmt.Sprintf("%d-%d", os.Getpid(), now.UnixNano())
	snapshot.Watcher.StartedAt = timePointer(now)
	snapshot.Watcher.State = StateScanning
	snapshot.UpdatedAt = now

	recorder := &Recorder{
		path:     path,
		snapshot: snapshot,
	}
	if err := recorder.write(snapshot); err != nil {
		return nil, err
	}
	return recorder, nil
}

func Load(path string) (Snapshot, error) {
	var snapshot Snapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snapshot, err
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshot, fmt.Errorf("decode watcher status: %w", err)
	}
	if snapshot.SchemaVersion != SchemaVersion {
		return snapshot, fmt.Errorf("unsupported watcher status version %d", snapshot.SchemaVersion)
	}
	return snapshot, nil
}

func Modify(path string, update func(*Snapshot)) error {
	snapshot, err := Load(path)
	if err != nil {
		return err
	}
	recorder := &Recorder{path: path, snapshot: snapshot}
	return recorder.Update(update)
}

func (r *Recorder) Update(update func(*Snapshot)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// The update closure never touches UpdatedAt, so comparing the snapshot
	// before and after it runs tells us whether anything meaningful changed.
	// Skipping unchanged writes avoids rewriting status.json on every no-op
	// SetState during a large initial scan. Fields are reassigned rather than
	// mutated in place, so a shallow copy is a safe basis for the comparison.
	before := r.snapshot
	update(&r.snapshot)
	if reflect.DeepEqual(before, r.snapshot) {
		return nil
	}
	r.snapshot.UpdatedAt = time.Now().UTC()
	return r.write(r.snapshot)
}

func (r *Recorder) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshot
}

func (r *Recorder) SetState(state State) error {
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Watcher.State = state
	})
}

func (r *Recorder) ObserveQueue(lastEvent time.Time, queued, dropped int) error {
	return r.Update(func(snapshot *Snapshot) {
		if !lastEvent.IsZero() {
			snapshot.LastEventAt = timePointer(lastEvent.UTC())
		}
		snapshot.Work.Queued = queued
		// Dropped events are not indexing failures, so they get their own
		// counter. Folding them into Work.Failed would inflate the reported
		// failure count and make status --wait abort as if indexing had failed.
		if dropped > r.dropped {
			snapshot.Work.Dropped += dropped - r.dropped
			r.dropped = dropped
		}
	})
}

func (r *Recorder) BeginWork() error {
	// Queued is owned by ObserveQueue, which sets it to the watcher's absolute
	// backlog (already excluding the event now being processed). Decrementing it
	// here too would under-report the remaining queue by one, so BeginWork only
	// tracks the active count and state.
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Work.Active++
		snapshot.Watcher.State = StateIndexing
	})
}

func (r *Recorder) FinishWork() error {
	return r.Update(func(snapshot *Snapshot) {
		if snapshot.Work.Active > 0 {
			snapshot.Work.Active--
		}
		snapshot.Watcher.State = StateSteady
	})
}

func (r *Recorder) RecordFailure(file, stage string, err error) error {
	now := time.Now().UTC()
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Work.Failed++
		failure := &Failure{
			Stage: stage,
			Time:  now,
			Error: ShortError(err),
		}
		if file != "" {
			failure.File = stringPointer(file)
		}
		snapshot.LastFailure = failure
	})
}

func ShortError(err error) string {
	if err == nil {
		return ""
	}
	text := strings.Join(strings.Fields(err.Error()), " ")
	const maxLength = 240
	if len(text) <= maxLength {
		return text
	}
	return text[:maxLength-3] + "..."
}

func (r *Recorder) SetRetries(retries int) error {
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Work.Retries = retries
	})
}

func (r *Recorder) SetIndexMetadata(metadata store.IndexMetadata) error {
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Index.Generation = metadata.Generation
		snapshot.Index.SavedAt = optionalTime(metadata.SavedAt)
		snapshot.Index.NewestIndexedSourceAt = optionalTime(metadata.NewestIndexedSourceAt)
		snapshot.Index.ConfigHash = metadata.ConfigHash
	})
}

func (r *Recorder) AdvanceIndex(newestSource time.Time) error {
	now := time.Now().UTC()
	return r.Update(func(snapshot *Snapshot) {
		snapshot.Index.Generation++
		snapshot.Index.SavedAt = timePointer(now)
		snapshot.Index.NewestIndexedSourceAt = optionalTime(newestSource)
		snapshot.Index.ConfigHash = snapshot.Configuration.Hash
	})
}

func (r *Recorder) write(snapshot Snapshot) error {
	if err := os.MkdirAll(filepath.Dir(r.path), 0755); err != nil {
		return fmt.Errorf("create watcher status directory: %w", err)
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("encode watcher status: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(r.path), ".status.json.tmp-*")
	if err != nil {
		return fmt.Errorf("create watcher status temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set watcher status permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write watcher status: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close watcher status: %w", err)
	}
	if err := os.Rename(tmpPath, r.path); err != nil {
		return fmt.Errorf("replace watcher status: %w", err)
	}
	cleanup = false
	return nil
}

func optionalTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return timePointer(value.UTC())
}

func timePointer(value time.Time) *time.Time {
	return &value
}

func stringPointer(value string) *string {
	return &value
}
