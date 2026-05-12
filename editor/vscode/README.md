# Browski for VS Code & Cursor

Auto-registers your workspace with the [Browski daemon](../../README.md) so VS Code, Cursor, Windsurf, and any other VS Code–derived editor share the same persistent context.

## Install

### Pre-built

```bash
code --install-extension browski-0.1.0.vsix
# or for Cursor
cursor --install-extension browski-0.1.0.vsix
```

### From source

```bash
cd editor/vscode
npm install
npm run compile
npx vsce package
code --install-extension browski-0.1.0.vsix
```

## What it does

- On workspace open, calls `POST /project/register` for every workspace folder.
- Tracks the active editor and posts lightweight `editor_focus` events.
- On workspace close, calls `POST /session/end` (configurable).
- Exposes a status bar item (`$(database) Browski · 2`) that opens the current context packet.

## Commands

| Command                                | What it does                                      |
|----------------------------------------|---------------------------------------------------|
| `Browski: Show Context for Workspace`  | Open the prompt-formatted context packet.         |
| `Browski: Copy Context to Clipboard`   | Copy the context for direct paste into a prompt.  |
| `Browski: Save Decision`               | Record an architectural decision.                 |
| `Browski: Mark Failed Attempt`         | Record an approach that didn't work.              |
| `Browski: Note Hypothesis`             | Record a working theory.                          |
| `Browski: End Session for Workspace`   | Close the current session with a summary.         |
| `Browski: Reconnect to Daemon`         | Re-attempt connection if the daemon was offline.  |

## Settings

| Setting                            | Default                  |
|------------------------------------|--------------------------|
| `browski.daemonAddress`            | `http://127.0.0.1:7878`  |
| `browski.ide`                      | auto-detect              |
| `browski.autoEndSessionOnClose`    | `true`                   |
