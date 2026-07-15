---
title: File Watching
description: Real-time index updates with grepai watch
---

## File Watching

`grepai watch` is the core daemon that maintains your codebase index. It performs an initial full scan and then monitors for file changes in real-time.

### Features

- **Initial indexing**: Full codebase scan on startup
- **Real-time updates**: Monitors filesystem for changes
- **Incremental sync**: Only re-indexes modified files
- **Symbol extraction**: Builds call graph data for `grepai trace`
- **Debounced processing**: Batches rapid changes efficiently

### Quick Start

```bash
# Initialize grepai in your project
grepai init

# Start the watcher daemon
grepai watch
```

In interactive terminals, `grepai watch` now opens a Bubble Tea monitoring UI by default (foreground mode).
Use `--no-ui` to force plain text output:

```bash
grepai watch --no-ui
```

Output:

```text
Starting grepai watch in /path/to/project
Provider: ollama (nomic-embed-text)
Backend: gob
RPG: disabled

Performing initial scan...
Scanning [================] 100% (300/300) src/auth/handler.go
Selected  45/45 src/auth/handler.go
Embedding [================] 100% (1842/1842)
Initial scan complete: 45 selected, 45 indexed, 0 failed, 1842 chunks created, 0 files removed, 255 skipped (took 45.2s)
Building symbol index...
Symbol index built: 3421 symbols extracted

Watching for changes... (Press Ctrl+C to stop)
```

### How It Works

```text
+------------------+     +------------------+     +------------------+
|   Initial Scan   | --> |   File Watcher   | --> |  Index Update    |
|   (full index)   |     |   (fsnotify)     |     |  (incremental)   |
+------------------+     +------------------+     +------------------+
                                |
                                v
                        +------------------+
                        |   Debouncing     |
                        |   (500ms)        |
                        +------------------+
```

1. **Initial scan**: Compares disk state with existing index, removes obsolete entries, indexes new files
2. **RPG bootstrap (optional)**: When `rpg.enabled: true`, builds the RPG graph after symbol extraction
3. **File watching**: Monitors filesystem events (create, modify, delete, rename)
4. **Debouncing**: Batches rapid changes to avoid redundant indexing
5. **Safe replacement**: Existing chunks stay searchable until new embeddings and metadata are saved

### Indexing Progress Phases

Full-index runs report four distinct phases (also shown in the watch TUI):

| Phase | Meaning |
|-------|---------|
| **Scanning** | Walks the tree and filters files (gitignore, binary, unchanged hash/mod-time). Unchanged files are not "selected". |
| **Selection** | Files that require indexing. Every selected file later gets completed or failed. |
| **Embedding** | Aggregate embedding progress. Batches may mix chunks from several files, so this is not per-file. |
| **Completion** | A file is completed only after its chunks **and** document metadata are stored. Cached embeddings follow the same selected/completed path. |

Pre-selection filter skips (scanner ignores, unreadable files, up-to-date content) do not emit file outcome events. Post-selection failures appear in the summary as `failed` and in the TUI event ledger.

### What Gets Indexed

The watcher indexes files with these extensions:

| Language | Extensions |
|----------|------------|
| Go | `.go` |
| JavaScript/TypeScript | `.js`, `.jsx`, `.ts`, `.tsx` |
| Python | `.py` |
| PHP | `.php` |
| Lua | `.lua` |
| Rust | `.rs` |
| C/C++ | `.c`, `.cpp`, `.h`, `.hpp`, `.cc`, `.cxx`, `.hxx` |
| Zig | `.zig` |
| Java | `.java` |
| Ruby | `.rb` |
| C# | `.cs` |
| F# | `.fs`, `.fsx`, `.fsi` |
| Pascal/Delphi | `.pas`, `.dpr` |
| Scintilla interface definition | `.iface` |

### What Gets Skipped

Files are skipped based on:

1. **`.gitignore` patterns**: Automatically respected
2. **Config ignore patterns**: From `.grepai/config.yaml`
3. **Binary files**: Non-text files are excluded
4. **Large files**: Files exceeding size limits

Default ignore patterns:

```yaml
scanner:
  ignore:
    - "*.min.js"
    - "*.min.css"
    - "vendor/"
    - "node_modules/"
    - ".git/"
    - "target/"
    - ".zig-cache/"
    - "zig-out/"
```

### Real-Time Updates

When files change, the watcher logs updates:

```text
[MODIFY] src/auth/handler.go
Indexed src/auth/handler.go (4 chunks)
Extracted 12 symbols from src/auth/handler.go

[CREATE] src/api/routes.go
Indexed src/api/routes.go (3 chunks)
Extracted 8 symbols from src/api/routes.go

[DELETE] src/old/deprecated.go
Removed src/old/deprecated.go from index
```

### Symbol Indexing

The watcher also builds a symbol index for call graph analysis:

- **Symbols extracted**: Functions, methods, classes, types
- **References tracked**: Function calls and references
- **Used by**: `grepai trace` for call graph analysis

See [Call Graph Analysis](/grepai/trace/) for more details.

### Configuration

Configure watcher behavior in `.grepai/config.yaml`:

```yaml
# Event debounce
watch:
  debounce_ms: 500
  rpg_derived_debounce_ms: 300
  rpg_persist_interval_ms: 1000
  rpg_full_reconcile_interval_sec: 300
  rpg_max_dirty_files_per_batch: 128
```

### Persistence

The watcher periodically saves the index:

- **Auto-save**: Automatic persistence during operation
- **Shutdown save**: Clean save on Ctrl+C or SIGTERM
- **Location**: `.grepai/index.gob` (or PostgreSQL)

### Background Daemon Mode

Run the watcher as a background daemon with built-in lifecycle management:

```bash
# Start the watcher in background
grepai watch --background

# Check for a foreground or background watcher
grepai watch --status

# Stop the background watcher gracefully
grepai watch --stop
```

#### Starting the Daemon

```bash
$ grepai watch --background
Background watcher started (PID 12345)
Logs: /Users/you/Library/Logs/grepai/grepai-watch.log

Use 'grepai watch --status' to check status
Use 'grepai watch --stop' to stop the watcher
```

The daemon waits for full initialization (embedder connection, initial scan) before returning success.

#### Checking Status

```bash
$ grepai watch --status
Status: running
PID: 12345
Mode: background
Log directory: /Users/you/Library/Logs/grepai
Log file: /Users/you/Library/Logs/grepai/grepai-watch.log
```

#### Stopping the Daemon

```bash
$ grepai watch --stop
Stopping background watcher (PID 12345)...
Background watcher stopped
```

The daemon performs a graceful shutdown, persisting the index before exiting.

#### Log Locations

Logs are stored in OS-specific directories:

| Platform | Log Directory |
|----------|---------------|
| Linux | `~/.local/state/grepai/logs/` (or `$XDG_STATE_HOME`) |
| macOS | `~/Library/Logs/grepai/` |
| Windows | `%LOCALAPPDATA%\grepai\logs\` |

Use `--log-dir` to override:

```bash
grepai watch --background --log-dir /custom/path
grepai watch --status --log-dir /custom/path
grepai watch --stop --log-dir /custom/path
```

### Foreground UI Controls

When running foreground watch UI:

| Key | Action |
|-----|--------|
| `q` | Graceful shutdown (persists index before exit) |
| `p` | Pause/resume event ledger auto-scroll |
| `?` | Toggle help |

#### Log Management

Logs are not rotated automatically. To prevent disk usage growth:

```bash
# Truncate log file (macOS example)
echo "" > ~/Library/Logs/grepai/grepai-watch.log

# Or set up logrotate (Linux) / newsyslog (macOS)
```

#### PID File Management

Foreground and background watchers use runtime records with a lifetime file lock to:

- Prevent multiple watchers from starting simultaneously
- Detect a watcher even when its PID is outside the caller's PID namespace
- Automatically clean up stale runtime records from crashed processes

The PID is retained for display and background shutdown, but the file lock is
the source used to determine whether the watcher is running.

#### Alternative: Terminal Multiplexers

You can also use traditional tools if preferred:

```bash
# Using tmux
tmux new-session -d -s grepai 'grepai watch'

# Using screen
screen -dmS grepai grepai watch
```

### Troubleshooting

| Problem | Solution |
|---------|----------|
| High CPU usage | Check for too many file changes, review ignore patterns |
| Missing files | Check ignore patterns and file extensions |
| Index not updating | Check file permissions and watcher limits |
| Ollama connection failed | Ensure Ollama is running with the model loaded |

### System Limits (Linux)

On Linux, you may need to increase inotify watchers for large projects:

```bash
# Check current limit
cat /proc/sys/fs/inotify/max_user_watches

# Increase temporarily
sudo sysctl fs.inotify.max_user_watches=524288

# Increase permanently
echo "fs.inotify.max_user_watches=524288" | sudo tee -a /etc/sysctl.conf
```

### Use Cases

#### Development Workflow

Keep the watcher running in a terminal while you code:

```bash
# Terminal 1: Watch for changes
grepai watch

# Terminal 2: Search as you need
grepai search "current feature implementation"
```

#### CI/CD Integration

For CI environments, start the watcher and wait until the index is idle:

```bash
grepai watch --background
grepai status --wait --steady --timeout 10m
grepai search "security vulnerabilities" --json --compact
```

To wait until a specific file is reflected in the on-disk index after an edit:

```bash
# after = source mtime (RFC3339 or Unix seconds)
grepai status --wait --indexed path/to/file.go --after 2026-07-14T12:00:00Z --timeout 2m
```

Combine both conditions when you need the queue drained and a particular file updated:

```bash
grepai status --wait --steady --indexed path/to/file.go --after 2026-07-14T12:00:00Z
```

`--wait` fails clearly on timeout, indexing errors observed during the wait, or when
the watcher is not running while conditions remain unmet. Each poll reloads the
index, so GOB durability is visible without scraping watcher logs.

### Workspace Mode

For multi-project setups, the watcher can index all projects in a workspace using a shared vector store:

```bash
# Start workspace watcher (foreground)
grepai watch --workspace my-fullstack

# Start workspace watcher (background)
grepai watch --workspace my-fullstack --background

# Check workspace watcher status
grepai watch --workspace my-fullstack --status

# Stop workspace watcher
grepai watch --workspace my-fullstack --stop
```

#### How Workspace Watching Differs

| Aspect | Single Project | Workspace |
|--------|---------------|-----------|
| Config source | `.grepai/config.yaml` | `~/.grepai/workspace.yaml` |
| Store/embedder | Per-project settings | Shared workspace settings |
| Chunking/ignore | Per-project | Per-project (each project keeps its own) |
| File path format | `src/App.tsx` | `workspace/project/src/App.tsx` |
| Symbol storage | `.grepai/symbols.gob` | Per-project `.grepai/symbols.gob` |
| Log file | `grepai-watch.log` | `grepai-workspace-{name}.log` |

#### Coexistence

Per-project and workspace watchers can run simultaneously. The per-project watcher indexes into the local store (e.g., `.grepai/index.gob`), while the workspace watcher indexes into the shared store (e.g., Qdrant or PostgreSQL). This is useful if you want both fast local search and cross-project search.

#### Log Locations (Workspace)

Workspace watcher logs follow the same OS-specific directories as single-project logs:

| Platform | Log File |
|----------|----------|
| Linux | `~/.local/state/grepai/logs/grepai-workspace-{name}.log` |
| macOS | `~/Library/Logs/grepai/grepai-workspace-{name}.log` |

See [Workspace Management](/grepai/workspace/) for full workspace setup and configuration.

### Watcher session log lifecycle

The watcher log file (see Log Locations above, or `Watcher logs` in
`grepai status`) records a full lifecycle so you can tell in-memory updates
apart from durable index saves:

```text
Watcher session started: pid=… mode=… root=… version=… config_hash=… index=…
Queued path/to/file.go
Indexed path/to/file.go (mtime=… hash=… chunks=N)
Removed path/to/other.go
Saved index generation 184
Watcher steady
```

- **Session started** identifies the process, project root, binary version,
  configuration hash, and index path for that session.
- **Queued** is emitted when a debounced file event is taken for processing.
- **Indexed** / **Removed** reflect in-memory index updates for the GOB
  backend. They do not by themselves mean the snapshot is on disk.
- **Saved index generation N** is emitted only when a durable snapshot is
  written (or, for remote stores, when a mutation is recorded as durable).
  Clean idle persist ticks do not advance the generation and do not log Saved.
- **Watcher steady** closes each processed event.

Use `Saved index generation` together with `grepai status` (index generation
and index saved at) when probing whether a removal or edit is durable.

### Index and Watcher Status

Use `grepai status --no-ui` for a plain report or `grepai status --json`
for a stable machine-readable report. The interactive status view uses the
same data. Scripts can also poll with `grepai status --wait` until the
watcher is steady and/or a file is indexed after a given mtime (see
[CI/CD Integration](#cicd-integration)).

The report separates timestamps that describe different events:

- **Newest indexed source mtime** is the newest modification time stored for
  an indexed source document. It can move backward when the newest document
  is removed.
- **Index saved at** is set only after a durable GOB snapshot succeeds. Remote
  stores set it after successful mutations because they persist immediately.
- **Index generation** advances with each changed durable snapshot. Clean
  status reads and idle persistence checks do not advance it.
- **Last event** records when the watcher accepted a supported, non-ignored
  filesystem event, before debounce processing.

Watcher state is one of `scanning`, `indexing`, `saving`, or `steady`.
Pending work reports queued events, active file operations, recorded failures,
and the current session retry attempt. The last failure includes its file when
available, processing stage, time, and a shortened error.

The project and watcher paths make worktree mismatches visible. Configuration
output includes the effective model, dimensions, chunk size, overlap, hybrid
setting, and a hash of index-shaping settings. The report separately checks the
current configuration against the running watcher and the saved index.

`grepai status --json` uses schema version `1`. Fields with unavailable values,
including timestamps and match results, are emitted as `null` rather than being
omitted. Consumers should select fields by name and reject unsupported schema
versions.

Indexes written before snapshot metadata was introduced report generation `0`
and an unknown save time. Their newest source mtime is derived from stored
document data. The next changed GOB save writes generation `1` and the current
configuration hash. PostgreSQL and Qdrant keep generation metadata in the local
project status file because their index mutations are already durable.

### Commands Reference

- [`grepai watch`](/grepai/commands/grepai_watch/) - Full CLI reference
- [`grepai status`](/grepai/commands/grepai_status/) - Check index status
- [`grepai init`](/grepai/commands/grepai_init/) - Initialize configuration
