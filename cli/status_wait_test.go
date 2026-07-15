package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

func TestSteadySatisfied(t *testing.T) {
	steady := watchstatus.StateSteady
	indexing := watchstatus.StateIndexing
	tests := []struct {
		name   string
		report watchstatus.Report
		want   bool
	}{
		{
			name: "steady empty work",
			report: watchstatus.Report{
				Watcher: watchstatus.RuntimeWatcher{State: &steady},
			},
			want: true,
		},
		{
			name: "steady with queue",
			report: watchstatus.Report{
				Watcher: watchstatus.RuntimeWatcher{State: &steady},
				Work:    watchstatus.Work{Queued: 1},
			},
			want: false,
		},
		{
			name: "indexing",
			report: watchstatus.Report{
				Watcher: watchstatus.RuntimeWatcher{State: &indexing},
			},
			want: false,
		},
		{
			name:   "missing state",
			report: watchstatus.Report{},
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := steadySatisfied(tt.report); got != tt.want {
				t.Fatalf("steadySatisfied = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIndexedSatisfied(t *testing.T) {
	ctx := context.Background()
	after := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	st := store.NewGOBStore(t.TempDir() + "/index.gob")

	ok, err := indexedSatisfied(ctx, st, "file.go", after)
	if err != nil {
		t.Fatalf("indexedSatisfied empty: %v", err)
	}
	if ok {
		t.Fatal("expected missing document to be unsatisfied")
	}

	if err := st.SaveDocument(ctx, store.Document{
		Path:    "file.go",
		ModTime: after.Add(-time.Second),
	}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	ok, err = indexedSatisfied(ctx, st, "file.go", after)
	if err != nil {
		t.Fatalf("indexedSatisfied old: %v", err)
	}
	if ok {
		t.Fatal("expected older mtime to be unsatisfied")
	}

	if err := st.SaveDocument(ctx, store.Document{
		Path:    "file.go",
		ModTime: after,
	}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	ok, err = indexedSatisfied(ctx, st, "file.go", after)
	if err != nil {
		t.Fatalf("indexedSatisfied equal: %v", err)
	}
	if !ok {
		t.Fatal("expected equal mtime to satisfy")
	}

	if err := st.SaveDocument(ctx, store.Document{
		Path:    "file.go",
		ModTime: after.Add(2 * time.Second),
	}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	ok, err = indexedSatisfied(ctx, st, "file.go", after)
	if err != nil {
		t.Fatalf("indexedSatisfied newer: %v", err)
	}
	if !ok {
		t.Fatal("expected newer mtime to satisfy")
	}
}

func TestNormalizeIndexedPath(t *testing.T) {
	root := t.TempDir()
	rel, err := normalizeIndexedPath(root, "src/a.go")
	if err != nil {
		t.Fatalf("relative: %v", err)
	}
	if rel != "src/a.go" {
		t.Fatalf("rel = %q", rel)
	}

	abs := root + "/src/a.go"
	rel, err = normalizeIndexedPath(root, abs)
	if err != nil {
		t.Fatalf("absolute: %v", err)
	}
	if rel != "src/a.go" {
		t.Fatalf("abs rel = %q", rel)
	}

	if _, err := normalizeIndexedPath(root, "../outside.go"); err == nil {
		t.Fatal("expected outside path error")
	}
}

func TestParseStatusAfter(t *testing.T) {
	t1, err := parseStatusAfter("2026-07-14T12:00:00Z")
	if err != nil {
		t.Fatalf("RFC3339: %v", err)
	}
	if !t1.Equal(time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %s", t1)
	}

	const sec int64 = 1720965600
	t2, err := parseStatusAfter("1720965600")
	if err != nil {
		t.Fatalf("unix: %v", err)
	}
	if t2.Unix() != sec {
		t.Fatalf("unix got %d want %d", t2.Unix(), sec)
	}

	if _, err := parseStatusAfter("not-a-time"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestValidateStatusWaitFlags(t *testing.T) {
	_, err := validateStatusWaitFlags(false, true, "", "", time.Minute, time.Second)
	if err == nil {
		t.Fatal("expected --steady without --wait error")
	}

	_, err = validateStatusWaitFlags(true, false, "", "", time.Minute, time.Second)
	if err == nil {
		t.Fatal("expected --wait without condition error")
	}

	_, err = validateStatusWaitFlags(true, false, "a.go", "", time.Minute, time.Second)
	if err == nil {
		t.Fatal("expected --indexed without --after error")
	}

	req, err := validateStatusWaitFlags(true, true, "a.go", "2026-07-14T12:00:00Z", time.Minute, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if !req.Steady || req.Indexed != "a.go" || req.Timeout != time.Minute {
		t.Fatalf("req = %+v", req)
	}
}

func TestNewFailureSinceBaseline(t *testing.T) {
	old := &watchstatus.Failure{
		Stage: "index",
		Time:  time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC),
		Error: "old",
	}
	baseline := captureWaitBaseline(watchstatus.Report{
		Work:        watchstatus.Work{Failed: 1},
		LastFailure: old,
	})

	// Sticky same failure
	if f := newFailureSince(watchstatus.Report{
		Work:        watchstatus.Work{Failed: 1},
		LastFailure: old,
	}, baseline); f != nil {
		t.Fatalf("sticky failure should be ignored: %+v", f)
	}

	// New failure
	newer := &watchstatus.Failure{
		Stage: "index",
		Time:  time.Date(2026, 7, 14, 11, 0, 0, 0, time.UTC),
		Error: "new",
	}
	if f := newFailureSince(watchstatus.Report{
		Work:        watchstatus.Work{Failed: 2},
		LastFailure: newer,
	}, baseline); f == nil || f.Error != "new" {
		t.Fatalf("expected new failure, got %+v", f)
	}
}

func TestNewFailureSinceIgnoresDroppedEvents(t *testing.T) {
	// A sticky failure from before the wait, plus a dropped event during it.
	old := &watchstatus.Failure{
		Stage: "index",
		Time:  time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC),
		Error: "old",
	}
	baseline := captureWaitBaseline(watchstatus.Report{
		Work:        watchstatus.Work{Failed: 1},
		LastFailure: old,
	})

	// Dropped rises but Failed does not, and LastFailure is unchanged.
	// This must not be treated as a new indexing failure.
	if f := newFailureSince(watchstatus.Report{
		Work:        watchstatus.Work{Failed: 1, Dropped: 3},
		LastFailure: old,
	}, baseline); f != nil {
		t.Fatalf("dropped events must not count as an indexing failure: %+v", f)
	}
}

func TestRunStatusWaitLoopIgnoresDroppedEvents(t *testing.T) {
	// The watcher drops an event during the wait while still converging to
	// steady. The wait must succeed, not abort with an indexing error.
	steady := watchstatus.StateSteady
	indexing := watchstatus.StateIndexing
	sticky := &watchstatus.Failure{
		Stage: "index",
		Time:  time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC),
		Error: "old",
	}
	reports := []watchstatus.Report{
		{
			Watcher:     watchstatus.RuntimeWatcher{Running: true, State: &indexing},
			Work:        watchstatus.Work{Active: 1, Failed: 1},
			LastFailure: sticky,
		},
		{
			Watcher:     watchstatus.RuntimeWatcher{Running: true, State: &indexing},
			Work:        watchstatus.Work{Active: 1, Failed: 1, Dropped: 2},
			LastFailure: sticky,
		},
		{
			Watcher:     watchstatus.RuntimeWatcher{Running: true, State: &steady},
			Work:        watchstatus.Work{Failed: 1, Dropped: 2},
			LastFailure: sticky,
		},
	}
	calls := 0
	clock := waitPollClock{now: time.Now, sleep: func(time.Duration) {}}
	err := runStatusWaitLoop(
		context.Background(),
		statusWaitRequest{Steady: true, Timeout: time.Minute, Interval: time.Millisecond},
		func(context.Context) (watchstatus.Report, store.VectorStore, error) {
			r := reports[calls]
			if calls < len(reports)-1 {
				calls++
			}
			return r, nil, nil
		},
		clock,
		nil,
	)
	if err != nil {
		t.Fatalf("wait should succeed despite dropped events: %v", err)
	}
}

func TestRunStatusWaitLoopSteady(t *testing.T) {
	steady := watchstatus.StateSteady
	indexing := watchstatus.StateIndexing
	calls := 0
	reports := []watchstatus.Report{
		{
			Watcher: watchstatus.RuntimeWatcher{Running: true, State: &indexing},
			Work:    watchstatus.Work{Active: 1},
		},
		{
			Watcher: watchstatus.RuntimeWatcher{Running: true, State: &steady},
		},
	}
	var sleeps []time.Duration
	clock := waitPollClock{
		now: time.Now,
		sleep: func(d time.Duration) {
			sleeps = append(sleeps, d)
		},
	}
	req := statusWaitRequest{
		Steady:   true,
		Timeout:  time.Minute,
		Interval: 10 * time.Millisecond,
	}
	err := runStatusWaitLoop(context.Background(), req, func(context.Context) (watchstatus.Report, store.VectorStore, error) {
		r := reports[calls]
		if calls < len(reports)-1 {
			calls++
		}
		return r, nil, nil
	}, clock, nil)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleeps = %d, want 1", len(sleeps))
	}
}

func TestRunStatusWaitLoopTimeout(t *testing.T) {
	indexing := watchstatus.StateIndexing
	start := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	now := start
	clock := waitPollClock{
		now: func() time.Time { return now },
		sleep: func(d time.Duration) {
			now = now.Add(d)
		},
	}
	req := statusWaitRequest{
		Steady:   true,
		Timeout:  50 * time.Millisecond,
		Interval: 20 * time.Millisecond,
	}
	err := runStatusWaitLoop(context.Background(), req, func(context.Context) (watchstatus.Report, store.VectorStore, error) {
		return watchstatus.Report{
			Watcher: watchstatus.RuntimeWatcher{Running: true, State: &indexing},
		}, nil, nil
	}, clock, nil)
	var timeout *errStatusWaitTimeout
	if !errors.As(err, &timeout) {
		t.Fatalf("want timeout error, got %v", err)
	}
	if !strings.Contains(timeout.Error(), "timed out") {
		t.Fatalf("message: %s", timeout.Error())
	}
}

func TestRunStatusWaitLoopIndexingError(t *testing.T) {
	steady := watchstatus.StateSteady
	calls := 0
	failTime := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	err := runStatusWaitLoop(context.Background(), statusWaitRequest{
		Steady:   true,
		Timeout:  time.Minute,
		Interval: time.Millisecond,
	}, func(context.Context) (watchstatus.Report, store.VectorStore, error) {
		calls++
		if calls == 1 {
			return watchstatus.Report{
				Watcher: watchstatus.RuntimeWatcher{Running: true, State: &steady},
				Work:    watchstatus.Work{Active: 1},
			}, nil, nil
		}
		file := "a.go"
		return watchstatus.Report{
			Watcher: watchstatus.RuntimeWatcher{Running: true, State: &steady},
			Work:    watchstatus.Work{Failed: 1},
			LastFailure: &watchstatus.Failure{
				File:  &file,
				Stage: "index",
				Time:  failTime,
				Error: "embed failed",
			},
		}, nil, nil
	}, waitPollClock{
		now:   time.Now,
		sleep: func(time.Duration) {},
	}, nil)
	var idxErr *errStatusWaitIndexing
	if !errors.As(err, &idxErr) {
		t.Fatalf("want indexing error, got %v", err)
	}
	if !strings.Contains(idxErr.Error(), "embed failed") {
		t.Fatalf("message: %s", idxErr.Error())
	}
}

func TestRunStatusWaitLoopWatcherNotRunning(t *testing.T) {
	indexing := watchstatus.StateIndexing
	err := runStatusWaitLoop(context.Background(), statusWaitRequest{
		Steady:   true,
		Timeout:  time.Minute,
		Interval: time.Millisecond,
	}, func(context.Context) (watchstatus.Report, store.VectorStore, error) {
		return watchstatus.Report{
			Watcher: watchstatus.RuntimeWatcher{Running: false, State: &indexing},
		}, nil, nil
	}, realWaitClock(), nil)
	var werr *errStatusWaitWatcher
	if !errors.As(err, &werr) {
		t.Fatalf("want watcher error, got %v", err)
	}
}

func TestRunStatusWaitLoopIndexed(t *testing.T) {
	ctx := context.Background()
	st := store.NewGOBStore(t.TempDir() + "/index.gob")
	after := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	calls := 0
	err := runStatusWaitLoop(ctx, statusWaitRequest{
		Indexed:  "file.go",
		After:    after,
		Timeout:  time.Minute,
		Interval: time.Millisecond,
	}, func(context.Context) (watchstatus.Report, store.VectorStore, error) {
		calls++
		if calls == 2 {
			_ = st.SaveDocument(ctx, store.Document{Path: "file.go", ModTime: after})
		}
		return watchstatus.Report{
			Watcher: watchstatus.RuntimeWatcher{Running: true},
		}, st, nil
	}, waitPollClock{now: time.Now, sleep: func(time.Duration) {}}, nil)
	if err != nil {
		t.Fatalf("wait indexed: %v", err)
	}
	if calls < 2 {
		t.Fatalf("calls = %d", calls)
	}
}

// refreshStatusStore must surface another process's durable write on the same
// store instance, so wait can reuse one connection instead of reopening the
// store every poll.
func TestRefreshStatusStoreSeesDurableWrites(t *testing.T) {
	ctx := context.Background()
	indexPath := t.TempDir() + "/index.gob"

	reader := store.NewGOBStore(indexPath)
	if err := reader.Load(ctx); err != nil {
		t.Fatalf("initial load: %v", err)
	}
	if doc, err := reader.GetDocument(ctx, "file.go"); err != nil || doc != nil {
		t.Fatalf("expected no document before write, got doc=%+v err=%v", doc, err)
	}

	// A separate writer persists a document to the same path.
	writer := store.NewGOBStore(indexPath)
	modTime := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	if err := writer.SaveDocument(ctx, store.Document{Path: "file.go", ModTime: modTime}); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	if err := writer.Persist(ctx); err != nil {
		t.Fatalf("Persist: %v", err)
	}

	// Refreshing the existing reader (no new instance) must pick up the write.
	if err := refreshStatusStore(ctx, reader); err != nil {
		t.Fatalf("refreshStatusStore: %v", err)
	}
	doc, err := reader.GetDocument(ctx, "file.go")
	if err != nil {
		t.Fatalf("GetDocument after refresh: %v", err)
	}
	if doc == nil || !doc.ModTime.Equal(modTime) {
		t.Fatalf("refresh did not surface durable write: doc=%+v", doc)
	}
}
