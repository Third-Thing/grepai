package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

const (
	defaultStatusWaitTimeout  = 5 * time.Minute
	defaultStatusWaitInterval = 250 * time.Millisecond
)

// errStatusWaitTimeout is returned when --wait conditions are not met in time.
type errStatusWaitTimeout struct {
	Timeout  time.Duration
	Waiting  string
	Running  bool
	State    string
	Work     watchstatus.Work
	LastFail *watchstatus.Failure
}

func (e *errStatusWaitTimeout) Error() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("status wait timed out after %s waiting for %s", e.Timeout, e.Waiting))
	if e.State != "" {
		b.WriteString(fmt.Sprintf(" (state=%s queued=%d active=%d dropped=%d watcher_running=%t)", e.State, e.Work.Queued, e.Work.Active, e.Work.Dropped, e.Running))
	}
	if e.LastFail != nil {
		b.WriteString("; last failure: ")
		b.WriteString(formatFailure(e.LastFail))
	}
	return b.String()
}

// errStatusWaitIndexing is returned when indexing fails while waiting.
type errStatusWaitIndexing struct {
	Failure watchstatus.Failure
}

func (e *errStatusWaitIndexing) Error() string {
	return "status wait failed due to indexing error: " + formatFailure(&e.Failure)
}

// errStatusWaitWatcher is returned when the watcher is not running and conditions are unmet.
type errStatusWaitWatcher struct {
	Reason string
}

func (e *errStatusWaitWatcher) Error() string {
	return e.Reason
}

// waitBaseline captures failure counters at the start of a wait so sticky
// historical failures do not abort a new wait.
type waitBaseline struct {
	failedCount int
	lastFailure *watchstatus.Failure
}

func captureWaitBaseline(report watchstatus.Report) waitBaseline {
	b := waitBaseline{failedCount: report.Work.Failed}
	if report.LastFailure != nil {
		copy := *report.LastFailure
		b.lastFailure = &copy
	}
	return b
}

// newFailureSince reports whether report shows a failure after baseline.
func newFailureSince(report watchstatus.Report, baseline waitBaseline) *watchstatus.Failure {
	if report.LastFailure == nil {
		return nil
	}
	if report.Work.Failed > baseline.failedCount {
		return report.LastFailure
	}
	if baseline.lastFailure == nil {
		return report.LastFailure
	}
	// Same failure pointer content: ignore sticky last_failure from before wait.
	if failureEqual(baseline.lastFailure, report.LastFailure) {
		return nil
	}
	// Newer failure time counts even if failed counter was not advanced (edge).
	if report.LastFailure.Time.After(baseline.lastFailure.Time) {
		return report.LastFailure
	}
	return nil
}

func failureEqual(a, b *watchstatus.Failure) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Stage != b.Stage || a.Error != b.Error || !a.Time.Equal(b.Time) {
		return false
	}
	if a.File == nil && b.File == nil {
		return true
	}
	if a.File == nil || b.File == nil {
		return false
	}
	return *a.File == *b.File
}

// steadySatisfied reports whether the watcher is idle.
func steadySatisfied(report watchstatus.Report) bool {
	if report.Watcher.State == nil || !report.Watcher.State.Valid() {
		return false
	}
	if *report.Watcher.State != watchstatus.StateSteady {
		return false
	}
	return report.Work.Queued == 0 && report.Work.Active == 0
}

// indexedSatisfied reports whether path is in the store with ModTime >= after.
func indexedSatisfied(ctx context.Context, st store.VectorStore, path string, after time.Time) (bool, error) {
	if st == nil {
		return false, errors.New("store is required to wait for an indexed file")
	}
	doc, err := st.GetDocument(ctx, path)
	if err != nil {
		return false, fmt.Errorf("lookup indexed file %s: %w", path, err)
	}
	if doc == nil {
		return false, nil
	}
	if doc.ModTime.IsZero() {
		return false, nil
	}
	// Truncate to second because scanner stores Unix-second mtimes.
	docTime := doc.ModTime.UTC().Truncate(time.Second)
	afterTime := after.UTC().Truncate(time.Second)
	return !docTime.Before(afterTime), nil
}

// normalizeIndexedPath returns the project-relative path used in the index.
func normalizeIndexedPath(projectRoot, path string) (string, error) {
	if path == "" {
		return "", errors.New("indexed path must not be empty")
	}
	root := filepath.Clean(projectRoot)
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	candidate = filepath.Clean(candidate)
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return "", fmt.Errorf("resolve indexed path: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("indexed path %q is outside project root", path)
	}
	if rel == "." {
		return "", errors.New("indexed path must be a file, not the project root")
	}
	return rel, nil
}

// parseStatusAfter parses --after as RFC3339, RFC3339Nano, or Unix seconds.
func parseStatusAfter(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("--after requires a time value (RFC3339 or Unix seconds)")
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.UTC(), nil
	}
	// Unix seconds (optional fractional via float is not supported; digits only).
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Unix(seconds, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --after time %q (use RFC3339 or Unix seconds)", value)
}

// statusWaitRequest is the validated wait configuration for one status run.
type statusWaitRequest struct {
	Steady   bool
	Indexed  string // project-relative path; empty if not waiting on a file
	After    time.Time
	Timeout  time.Duration
	Interval time.Duration
}

func (r statusWaitRequest) description() string {
	var parts []string
	if r.Steady {
		parts = append(parts, "steady")
	}
	if r.Indexed != "" {
		parts = append(parts, fmt.Sprintf("indexed %s after %s", r.Indexed, r.After.UTC().Format(time.RFC3339)))
	}
	if len(parts) == 0 {
		return "status"
	}
	return strings.Join(parts, " and ")
}

// validateStatusWaitFlags checks flag combinations before opening the store.
func validateStatusWaitFlags(wait, steady bool, indexed, after string, timeout, interval time.Duration) (statusWaitRequest, error) {
	var req statusWaitRequest
	if !wait {
		if steady || indexed != "" || after != "" {
			return req, errors.New("--steady, --indexed, and --after require --wait")
		}
		return req, nil
	}
	if !steady && indexed == "" {
		return req, errors.New("--wait requires --steady and/or --indexed")
	}
	if indexed != "" && after == "" {
		return req, errors.New("--indexed requires --after")
	}
	if indexed == "" && after != "" {
		return req, errors.New("--after requires --indexed")
	}
	if timeout <= 0 {
		return req, errors.New("--timeout must be greater than zero")
	}
	if interval <= 0 {
		return req, errors.New("--interval must be greater than zero")
	}
	req = statusWaitRequest{
		Steady:   steady,
		Timeout:  timeout,
		Interval: interval,
	}
	if indexed != "" {
		t, err := parseStatusAfter(after)
		if err != nil {
			return req, err
		}
		req.After = t
		// Path is normalized later once project root is known; keep raw for now.
		req.Indexed = indexed
	}
	return req, nil
}

// evaluateWaitConditions returns whether all requested conditions hold.
func evaluateWaitConditions(ctx context.Context, req statusWaitRequest, report watchstatus.Report, st store.VectorStore) (bool, error) {
	if req.Steady && !steadySatisfied(report) {
		return false, nil
	}
	if req.Indexed != "" {
		ok, err := indexedSatisfied(ctx, st, req.Indexed, req.After)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// watcherBlocksWait reports a hard failure when the watcher cannot make progress.
// If conditions are already satisfied, this is not consulted.
func watcherBlocksWait(report watchstatus.Report) error {
	if report.Watcher.Running {
		return nil
	}
	// Idle snapshot without a live process: only treat as blocking when not already steady.
	// Callers check satisfaction first; if we get here, conditions are unmet.
	if report.Watcher.Error != nil {
		return &errStatusWaitWatcher{
			Reason: fmt.Sprintf("status wait cannot proceed: watcher status unavailable (%s)", *report.Watcher.Error),
		}
	}
	return &errStatusWaitWatcher{
		Reason: "status wait cannot proceed: watcher is not running and conditions are not met",
	}
}

// waitPollClock allows tests to control time without sleeping.
type waitPollClock struct {
	now   func() time.Time
	sleep func(time.Duration)
}

func realWaitClock() waitPollClock {
	return waitPollClock{
		now:   time.Now,
		sleep: time.Sleep,
	}
}

// runStatusWaitLoop polls buildReport until conditions hold, a failure appears, or timeout.
// buildReport must open a fresh store view each call so GOB durability is visible.
func runStatusWaitLoop(
	ctx context.Context,
	req statusWaitRequest,
	buildReport func(context.Context) (watchstatus.Report, store.VectorStore, func(), error),
	clock waitPollClock,
	onReport func(watchstatus.Report) error,
) error {
	if clock.now == nil {
		clock.now = time.Now
	}
	if clock.sleep == nil {
		clock.sleep = time.Sleep
	}

	deadline := clock.now().Add(req.Timeout)
	var baseline waitBaseline
	baselineSet := false

	for {
		report, st, cleanup, err := buildReport(ctx)
		if err != nil {
			if cleanup != nil {
				cleanup()
			}
			return err
		}

		if !baselineSet {
			baseline = captureWaitBaseline(report)
			baselineSet = true
		}

		if failure := newFailureSince(report, baseline); failure != nil {
			if onReport != nil {
				_ = onReport(report)
			}
			if cleanup != nil {
				cleanup()
			}
			return &errStatusWaitIndexing{Failure: *failure}
		}

		ok, err := evaluateWaitConditions(ctx, req, report, st)
		if cleanup != nil {
			cleanup()
		}
		if err != nil {
			return err
		}
		if ok {
			if onReport != nil {
				if err := onReport(report); err != nil {
					return err
				}
			}
			return nil
		}

		// Conditions unmet: if the watcher is not running, further polling will not help.
		if err := watcherBlocksWait(report); err != nil {
			if onReport != nil {
				_ = onReport(report)
			}
			return err
		}

		now := clock.now()
		if !now.Before(deadline) {
			if onReport != nil {
				_ = onReport(report)
			}
			state := ""
			if report.Watcher.State != nil {
				state = string(*report.Watcher.State)
			}
			return &errStatusWaitTimeout{
				Timeout:  req.Timeout,
				Waiting:  req.description(),
				Running:  report.Watcher.Running,
				State:    state,
				Work:     report.Work,
				LastFail: report.LastFailure,
			}
		}

		remaining := deadline.Sub(now)
		sleepFor := req.Interval
		if sleepFor > remaining {
			sleepFor = remaining
		}
		clock.sleep(sleepFor)
	}
}
