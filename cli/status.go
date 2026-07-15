package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"github.com/yoanbernabeu/grepai/config"
	"github.com/yoanbernabeu/grepai/daemon"
	"github.com/yoanbernabeu/grepai/git"
	"github.com/yoanbernabeu/grepai/stats"
	"github.com/yoanbernabeu/grepai/store"
	"github.com/yoanbernabeu/grepai/watchstatus"
)

var statusNoUI bool
var statusJSON bool
var statusWait bool
var statusWaitSteady bool
var statusWaitIndexed string
var statusWaitAfter string
var statusWaitTimeout time.Duration
var statusWaitInterval time.Duration

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Display index status and browse indexed files",
	Long: `Display statistics about the index and interactively browse indexed files.

Navigation:
  Enter    - Browse files / View chunks
  Esc      - Go back
  Up/Down  - Navigate
  q        - Quit

Wait mode (scripting / benchmarks):
  grepai status --wait --steady
  grepai status --wait --indexed path/to/file.go --after 2026-07-14T12:00:00Z

--wait polls until the requested conditions hold, then prints the same
summary or JSON report as a normal status run. It fails on timeout,
indexing errors observed during the wait, or when the watcher is not
running while conditions remain unmet.

--after accepts RFC3339 (or RFC3339Nano) timestamps or Unix seconds.
File paths are resolved relative to the project root.`,
	RunE: runStatus,
}

type viewState int

const (
	viewStats viewState = iota
	viewFiles
	viewChunks
	viewTokenSavings
)

type model struct {
	st              store.VectorStore
	cfg             *config.Config
	state           viewState
	stats           *store.IndexStats
	report          *watchstatus.Report
	files           []store.FileStats
	chunks          []store.Chunk
	selectedFile    int
	selectedChunk   int
	width           int
	height          int
	watchRunning    bool
	watchPID        int
	watchLogDir     string
	watchLogFile    string
	worktreeID      string
	err             error
	savingsSummary  *stats.Summary
	savingsDays     []stats.DaySummary
	savingsSelected int
}

func init() {
	statusCmd.Flags().BoolVar(&statusNoUI, "no-ui", false, "Print plain text summary instead of interactive UI")
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "Print stable machine-readable JSON")
	statusCmd.Flags().BoolVar(&statusWait, "wait", false, "Poll until wait conditions hold (implies non-interactive output)")
	statusCmd.Flags().BoolVar(&statusWaitSteady, "steady", false, "With --wait: wait until watcher state is steady and work is idle")
	statusCmd.Flags().StringVar(&statusWaitIndexed, "indexed", "", "With --wait: wait until this project-relative file is indexed")
	statusCmd.Flags().StringVar(&statusWaitAfter, "after", "", "With --indexed: require stored source mtime >= this time (RFC3339 or Unix seconds)")
	statusCmd.Flags().DurationVar(&statusWaitTimeout, "timeout", defaultStatusWaitTimeout, "With --wait: maximum time to wait")
	statusCmd.Flags().DurationVar(&statusWaitInterval, "interval", defaultStatusWaitInterval, "With --wait: poll interval")
}

// Styles
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("205"))

	selectedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("229")).
			Background(lipgloss.Color("57"))

	normalStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("252"))

	dimStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("240"))

	helpStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241"))

	boxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("62")).
			Padding(1, 2)
)

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit

		case "esc":
			switch m.state {
			case viewFiles:
				m.state = viewStats
			case viewChunks:
				m.state = viewFiles
			case viewTokenSavings:
				m.state = viewStats
			}

		case "s":
			if m.state == viewStats {
				m.state = viewTokenSavings
				m.savingsSelected = 0
			}

		case "enter":
			switch m.state {
			case viewStats:
				m.state = viewFiles
			case viewFiles:
				if len(m.files) > 0 {
					ctx := context.Background()
					chunks, err := m.st.GetChunksForFile(ctx, m.files[m.selectedFile].Path)
					if err != nil {
						m.err = err
					} else {
						m.chunks = chunks
						m.selectedChunk = 0
						m.state = viewChunks
					}
				}
			}

		case "up", "k":
			switch m.state {
			case viewFiles:
				if m.selectedFile > 0 {
					m.selectedFile--
				}
			case viewChunks:
				if m.selectedChunk > 0 {
					m.selectedChunk--
				}
			case viewTokenSavings:
				if m.savingsSelected > 0 {
					m.savingsSelected--
				}
			}

		case "down", "j":
			switch m.state {
			case viewFiles:
				if m.selectedFile < len(m.files)-1 {
					m.selectedFile++
				}
			case viewChunks:
				if m.selectedChunk < len(m.chunks)-1 {
					m.selectedChunk++
				}
			case viewTokenSavings:
				if m.savingsSelected < len(m.savingsDays)-1 {
					m.savingsSelected++
				}
			}
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	}

	return m, nil
}

func (m model) View() string {
	if m.err != nil {
		return fmt.Sprintf("Error: %v\n\nPress q to quit.", m.err)
	}

	switch m.state {
	case viewStats:
		return m.viewStats()
	case viewFiles:
		return m.viewFiles()
	case viewChunks:
		return m.viewChunks()
	case viewTokenSavings:
		return m.viewTokenSavingsView()
	}

	return ""
}

func (m model) viewStats() string {
	var sb strings.Builder

	sb.WriteString(titleStyle.Render("grepai index status"))
	sb.WriteString("\n\n")

	sb.WriteString(normalStyle.Render("Project root:     "))
	sb.WriteString(fmt.Sprintf("%s\n", m.report.Project.Root))

	sb.WriteString(normalStyle.Render("Index path:       "))
	sb.WriteString(fmt.Sprintf("%s\n", m.report.Project.IndexPath))

	sb.WriteString(normalStyle.Render("Files indexed:    "))
	sb.WriteString(fmt.Sprintf("%d\n", m.stats.TotalFiles))

	sb.WriteString(normalStyle.Render("Total chunks:     "))
	sb.WriteString(fmt.Sprintf("%d\n", m.stats.TotalChunks))

	sb.WriteString(normalStyle.Render("Index size:       "))
	sb.WriteString(fmt.Sprintf("%s\n", formatBytes(m.stats.IndexSize)))

	sb.WriteString(normalStyle.Render("Newest source:    "))
	sb.WriteString(formatStatusTime(m.report.Index.NewestIndexedSourceAt) + "\n")

	sb.WriteString(normalStyle.Render("Index saved at:   "))
	sb.WriteString(formatStatusTime(m.report.Index.SavedAt) + "\n")

	sb.WriteString(normalStyle.Render("Index generation: "))
	sb.WriteString(fmt.Sprintf("%d\n", m.report.Index.Generation))

	sb.WriteString(normalStyle.Render("Provider:         "))
	sb.WriteString(fmt.Sprintf("%s (%s)\n", m.cfg.Embedder.Provider, m.cfg.Embedder.Model))
	sb.WriteString(normalStyle.Render("Chunking:         "))
	sb.WriteString(fmt.Sprintf("%d (overlap %d)\n", m.cfg.Chunking.Size, m.cfg.Chunking.Overlap))
	sb.WriteString(normalStyle.Render("Hybrid search:    "))
	sb.WriteString(fmt.Sprintf("%t\n", m.cfg.Search.Hybrid.Enabled))
	sb.WriteString(normalStyle.Render("Config hash:      "))
	sb.WriteString(fmt.Sprintf("%s\n", m.report.Configuration.Current.Hash))

	sb.WriteString(normalStyle.Render("Watcher status:   "))
	if m.watchRunning {
		sb.WriteString(fmt.Sprintf("running (PID %d)\n", m.watchPID))
	} else {
		sb.WriteString("not running\n")
	}
	sb.WriteString(normalStyle.Render("Watcher state:    "))
	if m.report.Watcher.State == nil {
		sb.WriteString("Unavailable\n")
	} else {
		sb.WriteString(string(*m.report.Watcher.State) + "\n")
	}
	sb.WriteString(normalStyle.Render("Pending work:     "))
	sb.WriteString(formatWork(m.report.Work) + "\n")
	sb.WriteString(normalStyle.Render("Last event:       "))
	sb.WriteString(formatStatusTime(m.report.LastEventAt) + "\n")
	sb.WriteString(normalStyle.Render("Last failure:     "))
	sb.WriteString(formatFailure(m.report.LastFailure) + "\n")
	sb.WriteString(normalStyle.Render("Watcher logs:     "))
	if m.watchLogFile == "" {
		sb.WriteString("N/A\n")
	} else {
		sb.WriteString(fmt.Sprintf("%s\n", m.watchLogFile))
	}

	sb.WriteString("\n")
	sb.WriteString(helpStyle.Render("[Enter] Browse files  [s] Token savings  [q] Quit"))

	return boxStyle.Render(sb.String())
}

func (m model) viewFiles() string {
	var sb strings.Builder

	sb.WriteString(titleStyle.Render(fmt.Sprintf("Indexed Files (%d)", len(m.files))))
	sb.WriteString("\n\n")

	// Calculate visible range
	maxVisible := 15
	if m.height > 0 {
		maxVisible = m.height - 10
	}
	if maxVisible < 5 {
		maxVisible = 5
	}

	start := 0
	if m.selectedFile >= maxVisible {
		start = m.selectedFile - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.files) {
		end = len(m.files)
	}

	for i := start; i < end; i++ {
		f := m.files[i]
		line := fmt.Sprintf("%-50s %3d chunks", truncatePath(f.Path, 50), f.ChunkCount)

		if i == m.selectedFile {
			sb.WriteString(selectedStyle.Render("> " + line))
		} else {
			sb.WriteString(normalStyle.Render("  " + line))
		}
		sb.WriteString("\n")
	}

	if len(m.files) > maxVisible {
		sb.WriteString(dimStyle.Render(fmt.Sprintf("\n... showing %d-%d of %d files", start+1, end, len(m.files))))
		sb.WriteString("\n")
	}

	sb.WriteString("\n")
	sb.WriteString(helpStyle.Render("[Up/Down] Navigate  [Enter] View chunks  [Esc] Back  [q] Quit"))

	return boxStyle.Render(sb.String())
}

func (m model) viewChunks() string {
	var sb strings.Builder

	if len(m.chunks) == 0 {
		sb.WriteString(titleStyle.Render("No chunks"))
		sb.WriteString("\n\n")
		sb.WriteString(helpStyle.Render("[Esc] Back  [q] Quit"))
		return boxStyle.Render(sb.String())
	}

	filePath := m.files[m.selectedFile].Path
	sb.WriteString(titleStyle.Render(fmt.Sprintf("%s (%d chunks)", filePath, len(m.chunks))))
	sb.WriteString("\n\n")

	chunk := m.chunks[m.selectedChunk]
	sb.WriteString(normalStyle.Render(fmt.Sprintf("Chunk %d/%d  [Lines %d-%d]",
		m.selectedChunk+1, len(m.chunks), chunk.StartLine, chunk.EndLine)))
	sb.WriteString("\n")
	sb.WriteString(dimStyle.Render(strings.Repeat("-", 50)))
	sb.WriteString("\n\n")

	// Show chunk content (truncated)
	content := chunk.Content
	// Remove "File: xxx" prefix if present
	if strings.HasPrefix(content, "File: ") {
		if idx := strings.Index(content, "\n\n"); idx != -1 {
			content = content[idx+2:]
		}
	}

	lines := strings.Split(content, "\n")
	maxLines := 12
	if m.height > 0 {
		maxLines = m.height - 15
	}
	if maxLines < 5 {
		maxLines = 5
	}

	for i, line := range lines {
		if i >= maxLines {
			sb.WriteString(dimStyle.Render("..."))
			sb.WriteString("\n")
			break
		}
		// Truncate long lines
		if len(line) > 70 {
			line = line[:67] + "..."
		}
		sb.WriteString(dimStyle.Render(line))
		sb.WriteString("\n")
	}

	sb.WriteString("\n")
	sb.WriteString(helpStyle.Render("[Up/Down] Navigate chunks  [Esc] Back to files  [q] Quit"))

	return boxStyle.Render(sb.String())
}

func (m model) viewTokenSavingsView() string {
	var sb strings.Builder

	sb.WriteString(titleStyle.Render("Token Savings"))
	sb.WriteString("\n\n")

	if m.savingsSummary == nil {
		sb.WriteString(dimStyle.Render("No stats recorded yet."))
		sb.WriteString("\n\n")
		sb.WriteString(helpStyle.Render("[Esc] Back  [q] Quit"))
		return boxStyle.Render(sb.String())
	}

	s := m.savingsSummary
	label := normalStyle.Width(20)

	sb.WriteString(label.Render("Queries"))
	sb.WriteString(fmt.Sprintf("%d\n", s.TotalQueries))
	sb.WriteString(label.Render("Tokens saved"))
	sb.WriteString(fmt.Sprintf("%s\n", formatInt(s.TokensSaved)))
	sb.WriteString(label.Render("Savings"))
	sb.WriteString(fmt.Sprintf("%.1f%%\n", s.SavingsPct))
	if s.CostSavedUSD != nil {
		sb.WriteString(label.Render("Cost saved"))
		sb.WriteString(fmt.Sprintf("~$%.4f", *s.CostSavedUSD))
		sb.WriteString(dimStyle.Render("  (cloud provider)"))
		sb.WriteString("\n")
	}

	if len(m.savingsDays) > 0 {
		sb.WriteString("\n")
		colDate := 16
		colQ := 10
		colSaved := 16
		colPct := 10
		sb.WriteString(dimStyle.Render(fmt.Sprintf("%-*s %-*s %-*s %-*s",
			colDate, "Date", colQ, "Queries", colSaved, "Tokens saved", colPct, "Savings")))
		sb.WriteString("\n")
		sb.WriteString(dimStyle.Render(fmt.Sprintf("%-*s %-*s %-*s %-*s",
			colDate, "────────────────", colQ, "─────────", colSaved, "───────────────", colPct, "────────")))
		sb.WriteString("\n")

		maxVisible := 10
		if m.height > 0 {
			maxVisible = m.height - 20
		}
		if maxVisible < 3 {
			maxVisible = 3
		}
		start := 0
		if m.savingsSelected >= maxVisible {
			start = m.savingsSelected - maxVisible + 1
		}
		end := start + maxVisible
		if end > len(m.savingsDays) {
			end = len(m.savingsDays)
		}

		for i := start; i < end; i++ {
			d := m.savingsDays[i]
			pct := 0.0
			if d.GrepTokens > 0 {
				pct = float64(d.TokensSaved) / float64(d.GrepTokens) * 100
			}
			row := fmt.Sprintf("%-*s %-*d %-*s %-*.1f%%",
				colDate, d.Date,
				colQ, d.QueryCount,
				colSaved, formatInt(d.TokensSaved),
				colPct-1, pct,
			)
			if i == m.savingsSelected {
				sb.WriteString(selectedStyle.Render("> " + row))
			} else {
				sb.WriteString(normalStyle.Render("  " + row))
			}
			sb.WriteString("\n")
		}
	}

	sb.WriteString("\n")
	sb.WriteString(helpStyle.Render("[↑/↓] Navigate  [Esc] Back  [q] Quit"))

	return boxStyle.Render(sb.String())
}

func runStatus(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	waitReq, err := validateStatusWaitFlags(
		statusWait,
		statusWaitSteady,
		statusWaitIndexed,
		statusWaitAfter,
		statusWaitTimeout,
		statusWaitInterval,
	)
	if err != nil {
		return err
	}

	// Find project root
	projectRoot, err := config.FindProjectRoot()
	if err != nil {
		return err
	}

	// Load configuration
	cfg, err := config.Load(projectRoot)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	if waitReq.Timeout > 0 && (waitReq.Steady || waitReq.Indexed != "") {
		if waitReq.Indexed != "" {
			normalized, normErr := normalizeIndexedPath(projectRoot, waitReq.Indexed)
			if normErr != nil {
				return normErr
			}
			waitReq.Indexed = normalized
		}
		return runStatusWithWait(ctx, projectRoot, cfg, waitReq)
	}

	// Initialize store
	st, err := openStatusStore(ctx, projectRoot, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	// Get index stats
	indexStats, err := st.GetStats(ctx)
	if err != nil {
		return fmt.Errorf("failed to get stats: %w", err)
	}

	// Load token savings stats (non-fatal)
	var savingsSummary *stats.Summary
	var savingsDays []stats.DaySummary
	statsPath := stats.StatsPath(projectRoot)
	if entries, serr := stats.ReadAll(statsPath); serr == nil && len(entries) > 0 {
		s := stats.Summarize(entries, cfg.Embedder.Provider)
		savingsSummary = &s
		savingsDays = stats.HistoryByDay(entries)
	}

	watchStatus := resolveWatcherRuntimeStatus(projectRoot)
	report, err := buildStatusReport(ctx, projectRoot, cfg, st, indexStats, watchStatus)
	if err != nil {
		return err
	}
	useUI := shouldUseStatusUI(isInteractiveTerminal(), statusNoUI || statusJSON)

	if !useUI {
		return printStatusReport(report)
	}

	files, err := loadStatusFiles(ctx, useUI, st.ListFilesWithStats)
	if err != nil {
		return fmt.Errorf("failed to list files: %w", err)
	}

	// Create model
	m := model{
		st:             st,
		cfg:            cfg,
		state:          viewStats,
		stats:          indexStats,
		report:         &report,
		files:          files,
		watchRunning:   watchStatus.running,
		watchPID:       watchStatus.pid,
		watchLogDir:    watchStatus.logDir,
		watchLogFile:   watchStatus.logFile,
		worktreeID:     watchStatus.worktreeID,
		savingsSummary: savingsSummary,
		savingsDays:    savingsDays,
	}

	// Run TUI
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err = p.Run()
	return err
}

func openStatusStore(ctx context.Context, projectRoot string, cfg *config.Config) (store.VectorStore, error) {
	switch cfg.Store.Backend {
	case "gob":
		indexPath := config.GetIndexPath(projectRoot)
		gobStore := store.NewGOBStore(indexPath)
		if err := gobStore.Load(ctx); err != nil {
			return nil, fmt.Errorf("failed to load index: %w", err)
		}
		return gobStore, nil
	case "postgres":
		st, err := store.NewPostgresStore(ctx, cfg.Store.Postgres.DSN, projectRoot, cfg.Embedder.GetDimensions())
		if err != nil {
			return nil, fmt.Errorf("failed to connect to postgres: %w", err)
		}
		return st, nil
	case "qdrant":
		collectionName := cfg.Store.Qdrant.Collection
		if collectionName == "" {
			collectionName = store.SanitizeCollectionName(projectRoot)
		}
		st, err := store.NewQdrantStore(ctx, cfg.Store.Qdrant.Endpoint, cfg.Store.Qdrant.Port, cfg.Store.Qdrant.UseTLS, collectionName, cfg.Store.Qdrant.APIKey, cfg.Embedder.GetDimensions())
		if err != nil {
			return nil, fmt.Errorf("failed to connect to qdrant: %w", err)
		}
		return st, nil
	default:
		return nil, fmt.Errorf("unknown storage backend: %s", cfg.Store.Backend)
	}
}

func printStatusReport(report watchstatus.Report) error {
	if statusJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	fmt.Print(renderStatusSummary(report))
	return nil
}

// runStatusWithWait polls until wait conditions hold, then prints the final report.
// The store is opened once and refreshed each poll, so server-backed backends
// (postgres, qdrant) are not reconnected on every interval.
func runStatusWithWait(ctx context.Context, projectRoot string, cfg *config.Config, req statusWaitRequest) error {
	st, err := openStatusStore(ctx, projectRoot, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	return runStatusWaitLoop(ctx, req, func(ctx context.Context) (watchstatus.Report, store.VectorStore, error) {
		if err := refreshStatusStore(ctx, st); err != nil {
			return watchstatus.Report{}, nil, fmt.Errorf("failed to refresh index: %w", err)
		}
		indexStats, err := st.GetStats(ctx)
		if err != nil {
			return watchstatus.Report{}, nil, fmt.Errorf("failed to get stats: %w", err)
		}
		watchStatus := resolveWatcherRuntimeStatus(projectRoot)
		report, err := buildStatusReport(ctx, projectRoot, cfg, st, indexStats, watchStatus)
		if err != nil {
			return watchstatus.Report{}, nil, err
		}
		return report, st, nil
	}, realWaitClock(), printStatusReport)
}

// refreshStatusStore re-reads the store so the watcher's durable writes become
// visible each poll. For GOB this reloads the index file; postgres and qdrant
// query live and implement Load as a no-op, so reusing one connection across
// polls avoids reconnecting on every interval.
func refreshStatusStore(ctx context.Context, st store.VectorStore) error {
	return st.Load(ctx)
}

func formatBytes(b int64) string {
	if b == 0 {
		return "N/A"
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func truncatePath(path string, maxLen int) string {
	if len(path) <= maxLen {
		return path
	}
	return "..." + path[len(path)-maxLen+3:]
}

type watcherRuntimeStatus struct {
	running     bool
	pid         int
	mode        daemon.WatchMode
	projectRoot string
	instanceID  string
	startedAt   time.Time
	err         error
	logDir      string
	logFile     string
	worktreeID  string
}

func resolveWatcherRuntimeStatus(projectRoot string) watcherRuntimeStatus {
	status := watcherRuntimeStatus{}

	logDirs, err := resolveWatcherCandidateLogDirs(projectRoot)
	if err != nil {
		return status
	}
	if len(logDirs) == 0 {
		return status
	}

	cwd, err := os.Getwd()
	var worktreeID string
	if err == nil {
		gitInfo, gitErr := git.Detect(cwd)
		if gitErr == nil && gitInfo.WorktreeID != "" {
			worktreeID = gitInfo.WorktreeID
		}
	}

	for idx, logDir := range logDirs {
		status.logDir = logDir
		status.worktreeID = worktreeID
		if worktreeID != "" {
			watchStatus, watchErr := daemon.GetWorktreeWatcherStatus(logDir, worktreeID)
			logFile := daemon.GetWorktreeLogFile(logDir, worktreeID)
			if watchErr == nil && !watchStatus.Running {
				legacyStatus, legacyErr := daemon.GetWatcherStatus(logDir)
				if legacyErr != nil {
					watchErr = legacyErr
				}
				if legacyStatus.Running {
					watchStatus = legacyStatus
					logFile = filepath.Join(logDir, "grepai-watch.log")
				}
			}
			status.err = watchErr
			status.pid = watchStatus.PID
			status.mode = watchStatus.Mode
			status.projectRoot = watchStatus.ProjectRoot
			status.instanceID = watchStatus.InstanceID
			status.startedAt = watchStatus.StartedAt
			status.running = watchStatus.Running
			status.logFile = logFile
		} else {
			watchStatus, watchErr := daemon.GetWatcherStatus(logDir)
			status.err = watchErr
			status.pid = watchStatus.PID
			status.mode = watchStatus.Mode
			status.projectRoot = watchStatus.ProjectRoot
			status.instanceID = watchStatus.InstanceID
			status.startedAt = watchStatus.StartedAt
			status.running = watchStatus.Running
			status.logFile = filepath.Join(logDir, "grepai-watch.log")
		}
		if status.running || (status.err == nil && idx == len(logDirs)-1) {
			return status
		}
	}

	return status
}

func resolveWatcherCandidateLogDirs(projectRoot string) ([]string, error) {
	defaultLogDir, err := daemon.GetDefaultLogDir()
	if err != nil {
		return nil, err
	}

	logDirs := make([]string, 0, 2)
	if projectRoot != "" {
		hintedLogDir, readErr := readWatchLogDirHint(projectRoot)
		if readErr == nil && hintedLogDir != "" {
			hintedLogDir = filepath.Clean(hintedLogDir)
			if hintedLogDir != filepath.Clean(defaultLogDir) {
				logDirs = append(logDirs, hintedLogDir)
			}
		}
	}

	logDirs = append(logDirs, defaultLogDir)
	return logDirs, nil
}

func buildStatusReport(ctx context.Context, projectRoot string, cfg *config.Config, st store.VectorStore, stats *store.IndexStats, watch watcherRuntimeStatus) (watchstatus.Report, error) {
	identity, err := watchstatus.Identity(cfg)
	if err != nil {
		return watchstatus.Report{}, fmt.Errorf("failed to identify current configuration: %w", err)
	}
	project := watchstatus.Project{
		Root:         canonicalPath(projectRoot),
		IndexPath:    config.GetIndexPath(projectRoot),
		StoreBackend: cfg.Store.Backend,
	}
	if cfg.Store.Backend != "gob" {
		project.IndexPath = cfg.Store.Backend + ":" + project.Root
	}

	report := watchstatus.Report{
		SchemaVersion: watchstatus.SchemaVersion,
		Project:       project,
		Statistics: watchstatus.Statistics{
			TotalFiles:  stats.TotalFiles,
			TotalChunks: stats.TotalChunks,
			IndexSize:   stats.IndexSize,
		},
		Watcher: watchstatus.RuntimeWatcher{
			Running:         watch.running,
			StatusAvailable: watch.err == nil,
			PID:             watch.pid,
			Mode:            string(watch.mode),
			InstanceID:      watch.instanceID,
			ProjectRoot:     watch.projectRoot,
			LogFile:         watch.logFile,
		},
		Configuration: watchstatus.ConfigurationReport{
			Current: identity,
		},
	}
	if !watch.startedAt.IsZero() {
		startedAt := watch.startedAt.UTC()
		report.Watcher.StartedAt = &startedAt
	}
	if watch.err != nil {
		errText := watch.err.Error()
		report.Watcher.Error = &errText
	}

	snapshot, snapshotErr := watchstatus.Load(watchstatus.Path(projectRoot))
	hasSnapshot := snapshotErr == nil
	if snapshotErr != nil && !os.IsNotExist(snapshotErr) {
		report.Watcher.StatusAvailable = false
		errText := snapshotErr.Error()
		report.Watcher.Error = &errText
	}
	if hasSnapshot {
		report.Work = snapshot.Work
		report.Index = snapshot.Index
		report.LastEventAt = snapshot.LastEventAt
		report.LastFailure = snapshot.LastFailure
		updatedAt := snapshot.UpdatedAt.UTC()
		report.StatusUpdatedAt = &updatedAt
		watcherIdentity := snapshot.Configuration
		report.Configuration.Watcher = &watcherIdentity
		matchesWatcher := identity.Hash == snapshot.Configuration.Hash
		report.Configuration.CurrentMatchesWatcher = &matchesWatcher
		state := snapshot.Watcher.State
		if state.Valid() {
			report.Watcher.State = &state
		}
		if report.Watcher.PID == 0 {
			report.Watcher.PID = snapshot.Watcher.PID
		}
		if report.Watcher.Mode == "" {
			report.Watcher.Mode = snapshot.Watcher.Mode
		}
		if report.Watcher.InstanceID == "" {
			report.Watcher.InstanceID = snapshot.Watcher.InstanceID
		}
		if report.Watcher.StartedAt == nil {
			report.Watcher.StartedAt = snapshot.Watcher.StartedAt
		}
		if report.Watcher.ProjectRoot == "" {
			report.Watcher.ProjectRoot = snapshot.Project.Root
		}
		report.Watcher.IndexPath = snapshot.Project.IndexPath
	}

	if metadataStore, ok := st.(store.IndexMetadataStore); ok {
		metadata, metadataErr := metadataStore.GetIndexMetadata(ctx)
		if metadataErr != nil {
			return watchstatus.Report{}, fmt.Errorf("failed to read index metadata: %w", metadataErr)
		}
		report.Index.Generation = metadata.Generation
		report.Index.SavedAt = statusTimePointer(metadata.SavedAt)
		report.Index.NewestIndexedSourceAt = statusTimePointer(metadata.NewestIndexedSourceAt)
		report.Index.ConfigHash = metadata.ConfigHash
	}
	if report.Index.NewestIndexedSourceAt == nil {
		report.Index.NewestIndexedSourceAt = statusTimePointer(newestIndexedSourceTime(ctx, st))
	}
	report.Configuration.IndexHash = report.Index.ConfigHash
	if report.Index.ConfigHash != "" {
		matchesIndex := identity.Hash == report.Index.ConfigHash
		report.Configuration.CurrentMatchesIndex = &matchesIndex
	}
	if report.Watcher.ProjectRoot != "" {
		matches := canonicalPath(report.Watcher.ProjectRoot) == project.Root
		report.Watcher.RootMatches = &matches
	}
	if report.Watcher.IndexPath != "" {
		matches := filepath.Clean(report.Watcher.IndexPath) == filepath.Clean(project.IndexPath)
		report.Watcher.IndexMatches = &matches
	}
	return report, nil
}

func renderStatusSummary(report watchstatus.Report) string {
	var sb strings.Builder
	sb.WriteString("grepai index status\n")
	sb.WriteString(fmt.Sprintf("Project root: %s\n", report.Project.Root))
	sb.WriteString(fmt.Sprintf("Index path: %s\n", report.Project.IndexPath))
	sb.WriteString(fmt.Sprintf("Files indexed: %d\n", report.Statistics.TotalFiles))
	sb.WriteString(fmt.Sprintf("Total chunks: %d\n", report.Statistics.TotalChunks))
	sb.WriteString(fmt.Sprintf("Index size: %s\n", formatBytes(report.Statistics.IndexSize)))
	sb.WriteString(fmt.Sprintf("Newest indexed source mtime: %s\n", formatStatusTime(report.Index.NewestIndexedSourceAt)))
	sb.WriteString(fmt.Sprintf("Index saved at: %s\n", formatStatusTime(report.Index.SavedAt)))
	sb.WriteString(fmt.Sprintf("Index generation: %d\n", report.Index.Generation))
	sb.WriteString(fmt.Sprintf("Provider: %s (%s)\n", report.Configuration.Current.Provider, report.Configuration.Current.Model))
	sb.WriteString(fmt.Sprintf("Chunking: %d (overlap %d)\n", report.Configuration.Current.ChunkSize, report.Configuration.Current.ChunkOverlap))
	sb.WriteString(fmt.Sprintf("Hybrid search: %t\n", report.Configuration.Current.HybridEnabled))
	sb.WriteString(fmt.Sprintf("Config hash: %s\n", report.Configuration.Current.Hash))
	sb.WriteString(fmt.Sprintf("Configuration matches index: %s\n", formatOptionalBool(report.Configuration.CurrentMatchesIndex)))
	if report.Watcher.Error != nil {
		sb.WriteString(fmt.Sprintf("Watcher: status unavailable (%s)\n", *report.Watcher.Error))
	} else if report.Watcher.Running {
		details := ""
		if report.Watcher.Mode != "" {
			details = report.Watcher.Mode
		}
		if report.Watcher.PID > 0 {
			if details != "" {
				details += fmt.Sprintf(", PID %d", report.Watcher.PID)
			} else {
				details = fmt.Sprintf("PID %d", report.Watcher.PID)
			}
		}
		if details != "" {
			details = " (" + details + ")"
		}
		sb.WriteString("Watcher: running" + details + "\n")
	} else {
		sb.WriteString("Watcher: not running\n")
	}
	if report.Watcher.State == nil {
		sb.WriteString("Watcher state: Unavailable\n")
	} else {
		sb.WriteString(fmt.Sprintf("Watcher state: %s\n", *report.Watcher.State))
	}
	sb.WriteString(fmt.Sprintf("Pending work: %s\n", formatWork(report.Work)))
	sb.WriteString(fmt.Sprintf("Last event: %s\n", formatStatusTime(report.LastEventAt)))
	sb.WriteString(fmt.Sprintf("Last failure: %s\n", formatFailure(report.LastFailure)))
	if report.Watcher.ProjectRoot != "" {
		sb.WriteString(fmt.Sprintf("Watcher project root: %s (match: %s)\n", report.Watcher.ProjectRoot, formatOptionalBool(report.Watcher.RootMatches)))
	}
	if report.Watcher.IndexPath != "" {
		sb.WriteString(fmt.Sprintf("Watcher index path: %s (match: %s)\n", report.Watcher.IndexPath, formatOptionalBool(report.Watcher.IndexMatches)))
	}
	if report.Watcher.LogFile != "" {
		sb.WriteString(fmt.Sprintf("Watcher log: %s\n", report.Watcher.LogFile))
	}
	return sb.String()
}

func formatStatusTime(value *time.Time) string {
	if value == nil || value.IsZero() {
		return "Never"
	}
	return value.UTC().Format(time.RFC3339)
}

func statusTimePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	value = value.UTC()
	return &value
}

func formatOptionalBool(value *bool) string {
	if value == nil {
		return "unknown"
	}
	if *value {
		return "yes"
	}
	return "no"
}

func formatWork(work watchstatus.Work) string {
	return fmt.Sprintf("queued=%d active=%d failed=%d dropped=%d retries=%d", work.Queued, work.Active, work.Failed, work.Dropped, work.Retries)
}

func formatFailure(failure *watchstatus.Failure) string {
	if failure == nil {
		return "None"
	}
	file := ""
	if failure.File != nil {
		file = " file=" + *failure.File
	}
	return fmt.Sprintf("%s stage=%s%s error=%s", failure.Time.UTC().Format(time.RFC3339), failure.Stage, file, failure.Error)
}

func loadStatusFiles(
	ctx context.Context,
	useUI bool,
	listFn func(context.Context) ([]store.FileStats, error),
) ([]store.FileStats, error) {
	if !useUI {
		return nil, nil
	}

	files, err := listFn(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})
	return files, nil
}
