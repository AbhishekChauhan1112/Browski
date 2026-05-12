# Browski

**A persistent, local-first memory layer for AI-assisted development — across every IDE.**

Browski is a small Go daemon that runs silently on your dev machine. It auto-discovers the repos you open (VS Code, Cursor, Windsurf, Neovim, JetBrains via wrapper) through a tiny extension, watches the file system and git, and exposes a localhost HTTP API that AI assistants and IDE plugins call before sending a query. The result: your AI has continuous, cross-IDE context — what you changed yesterday, which branch you're on, what decisions you made, and which approaches already failed.

- **Local-only.** Nothing leaves your machine. No cloud, no telemetry, no MCP middleware.
- **Zero config.** Install once. Open any repo in any IDE. Browski takes care of the rest.
- **Cross-IDE by design.** VS Code at 9 am and Cursor at 2 pm read from the same memory.
- **Invisible.** Runs as a Windows service / launchd agent / systemd user unit.

---

## What's in the box

| Component                     | Path                                | Notes                                                                |
|-------------------------------|-------------------------------------|----------------------------------------------------------------------|
| Daemon                        | [cmd/browski/](cmd/browski/)        | Single Go binary. Subcommands: `run`, `status`, `stop`, `logs`, etc. |
| HTTP API                      | [internal/api/](internal/api/)      | Loopback-only, JSON, CORS for `localhost`.                           |
| SQLite memory store           | [internal/memory/](internal/memory/)| WAL mode, single-writer, schema auto-migrated.                       |
| File + git watchers           | [internal/watcher/](internal/watcher/)| fsnotify recursive watch, 30 s git poll.                            |
| Context assembler             | [internal/context/](internal/context/)| Builds the IDE-facing context packet, JSON or prompt-formatted text.|
| VS Code / Cursor extension    | [editor/vscode/](editor/vscode/)    | Auto-registers workspaces, status bar, slash-style commands.         |
| Service unit templates        | [dist/](dist/)                      | Reference systemd / launchd files (auto-emitted by `browski install`).|

---

## Architecture

```
+-------------------------------------------------------+
|                  IDE plugins                          |
| (VS Code / Cursor extension, Neovim plugin, JetBrains)|
+--------------------------+----------------------------+
                           | HTTP (127.0.0.1:7878)
                           v
+-------------------------------------------------------+
|                 Browski daemon                        |
|  +-----------+  +----------+  +------------------+    |
|  | HTTP API  |->| Context  |->| Memory store     |    |
|  | net/http  |  | assembler|  | (SQLite + WAL)   |    |
|  +-----------+  +----------+  +---------^--------+    |
|        ^                                |             |
|  +-----+-------+              +---------+--------+    |
|  | File watcher|   git poll   |   Git watcher    |    |
|  | (fsnotify)  |              |   (30 s tick)    |    |
|  +-------------+              +------------------+    |
+-------------------------------------------------------+
                           |
                           v
                ~/.browski/  (db, log, lockfile)
```

A panic or transient error in any subsystem is logged; the others keep running. There is no single subsystem whose failure brings the daemon down.

---

## Install

### From source (one-time)

```bash
git clone https://github.com/AbhishekChauhan1112/browski.git
cd browski
go mod tidy
go build -o browski ./cmd/browski
```

The `browski` binary is fully self-contained (after a CGO build for the SQLite driver).

### Auto-start

| Platform | Command                                                                         |
|----------|---------------------------------------------------------------------------------|
| Windows  | From an **elevated** PowerShell: `.\browski.exe install`                        |
| macOS    | `./browski install` (writes `~/Library/LaunchAgents/com.browski.daemon.plist`)  |
| Linux    | `./browski install` (writes `~/.config/systemd/user/browski.service`)           |

To remove: `browski uninstall`.

### IDE extension

```bash
cd editor/vscode
npm install
npm run compile
npx vsce package
code   --install-extension browski-0.1.0.vsix
cursor --install-extension browski-0.1.0.vsix
```

The extension activates on every workspace, registers each folder with the daemon, and keeps a `$(database) Browski` indicator in the status bar.

### Data location

| File           | Purpose                                                       |
|----------------|---------------------------------------------------------------|
| `browski.db`   | SQLite database (projects, sessions, events, decisions, files)|
| `browski.log`  | Append-only daemon log                                        |
| `browski.lock` | PID lockfile (single-instance enforcement)                    |

All under `~/.browski/`.

---

## CLI

```text
browski             run the daemon (foreground, default)
browski run         same as above
browski status      show daemon health and watched projects
browski projects    list registered projects
browski context     print the context packet for the current dir (--path to override, --json for raw)
browski logs        tail ~/.browski/browski.log (-n N, -f to follow)
browski stop        gracefully stop a running daemon (uses POST /shutdown)
browski install     install as a per-user auto-start service
browski uninstall   remove the auto-start service
browski version
```

Environment: `BROWSKI_ADDR` overrides the listen address (default `127.0.0.1:7878`).

---

## HTTP API

All requests and responses are JSON. CORS is enabled for `localhost`, `127.0.0.1`, and `::1` only.

| Method | Path                | Purpose                                                       |
|--------|---------------------|---------------------------------------------------------------|
| GET    | `/health`           | `{"status":"ok","version":"0.1.0"}`                           |
| GET    | `/projects`         | List of registered projects.                                  |
| POST   | `/project/register` | Body `{"path":"…","ide":"…"}`. Idempotent.                    |
| GET    | `/context?path=…`   | Returns a `ContextPacket` JSON; add `&format=text` for prompt-ready text. |
| POST   | `/event`            | Body `{"project_path","session_id","type","payload"}`.        |
| POST   | `/decision`         | Body `{"project_path","description","context","outcome"}`.    |
| GET    | `/decisions?path=…` | All decisions for a project, newest first.                    |
| GET    | `/sessions?path=…`  | Last 10 sessions for a project.                               |
| POST   | `/session/end`      | Body `{"session_id","summary"}`.                              |
| POST   | `/shutdown`         | Triggers graceful daemon shutdown (used by `browski stop`).   |

Reserved event types surfaced in the assembled context packet:
- `failed_attempt` → `failed_attempts`
- `hypothesis` → `hypotheses`
- `branch_switch`, `commit`, `working_tree_dirty`/`_clean` (emitted by git watcher)
- `file_create`/`_write`/`_rename`/`_delete`/`_chmod` (emitted by file watcher)
- `editor_focus` (emitted by the VS Code/Cursor extension)

---

## How an IDE plugin should integrate

1. **On workspace open** — `POST /project/register` for each workspace folder; cache `project_id` and `session_id`.
2. **Before each AI query** — `GET /context?path=…&format=text` and inject the result into the system message.
3. **After each AI response** — `POST /event` with `type:"ai_response"` plus a short summary of the prompt/answer.
4. **When the user marks a dead-end / hypothesis** — `POST /event` with `type:"failed_attempt"` or `"hypothesis"`.
5. **On workspace close** — `POST /session/end` with a one-line summary.

Plugins should never write to the SQLite database directly — the HTTP API is the only public contract. The bundled VS Code/Cursor extension at [editor/vscode/](editor/vscode/) is a complete reference implementation.

---

## Testing

```bash
go test ./...                     # full Go test suite (memory, context, api, watcher)
cd editor/vscode && npm test       # (no test runner wired by default — `tsc --noEmit` for now)
```

For a hands-on cross-IDE walkthrough see the **End-to-end test guide** below.

---

## End-to-end test: VS Code + Cursor sharing memory

1. **Build & install** the daemon and the extension, then `browski install` (or just `browski run` in a terminal for an ad-hoc test).
2. **Open the same folder** in VS Code and Cursor. Both will auto-register through the extension. The status bar shows `$(database) Browski · 1`.
3. **Verify shared state.** From any terminal:

   ```bash
   browski projects
   browski context --path /abs/path/to/repo
   ```

   You'll see the project listed once (same `project_id` from both IDEs) and a unified context packet.
4. **Edit files in both IDEs.** Saves are debounced (300 ms per file) and recorded as `file_write` events under the same project.
5. **Switch git branches** in any terminal. Within 30 s the daemon emits a `branch_switch` event.
6. **Save a decision** from either IDE: command palette → `Browski: Save Decision`. It shows up in the next `browski context` call.
7. **Close both IDEs.** Each emits `POST /session/end` with the last summary (toggle via `browski.autoEndSessionOnClose`).
8. **Re-open later.** Decisions, failed attempts, hypotheses, and the last session summary are still there. That's the headline.

---

## Contributing

Standard Go layout:

```
cmd/browski/         binary entry point
internal/api/        HTTP server + middleware
internal/cli/        subcommand dispatcher + service installer
internal/context/    context packet assembler
internal/daemon/     subsystem orchestration
internal/memory/     SQLite store
internal/watcher/    file + git watchers
editor/vscode/       VS Code / Cursor extension
dist/                service unit templates
```

Pull requests welcome. Keep the surface area small and the daemon's defaults zero-config — that is the whole point.
