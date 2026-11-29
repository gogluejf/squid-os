# Always-Save Sessions — Design Doc

## Goal

Eliminate the unsaved-session / temp-workspace / migration complexity. Every regular session is saved to disk by default. An explicit `--no-save` flag creates a session that is deleted on exit. Incognito mode is removed entirely.

## Semantics

| Session type | Persist flag | Where media lives | On exit |
|---|---|---|---|
| Default (headless/TUI) | `true` | `sessionDir/media/` | Nothing (already on disk) |
| `--no-save` (headless only) | `false` | `sessionDir/media/` | Delete session dir |
| Agent with `save.enabled: false` | `false` | `sessionDir/media/` | Delete session dir |
| Child session | inherits parent | `parentDir/agents/<name>/media/` | Deleted with parent if parent `persist=false` |
| Incognito | **removed** | — | — |

- `meta.persist` is set at session start and can only change from `false` → `true` (via manual save in TUI).
- Once `true`, it stays `true` for the lifetime of the session and after.
- `--no-save` is rejected when `--session` is passed (existing sessions).

## Variable Name Logic

### CLI flags

| Flag | Purpose | Affects |
|---|---|---|
| `--no-save` | Sets `meta.persist = false` for new sessions | `RunOptions.noSave`, `TUIOptions.noSave` → `runtime.Overrides.NoSave` → `cfg.Autosave.Enabled = false` |
| `--save-name` | Sets the session name (directory name) | `RunOptions.AutosaveName`, `TUIOptions.AutosaveName` → `runtime.Overrides.AutosaveName` → `cfg.Autosave.Name` |
| `--session` | Continue an existing session by name | `RunOptions.SessionName`, `TUIOptions.SessionName` |
| `--agent` | Run as a specific agent | `RunOptions.AgentName`, `TUIOptions.AgentName` |

### Runtime resolution (precedence)

1. **CLI `--no-save`** → `cfg.Autosave.Enabled = false` → `meta.persist = false`
2. **Agent definition** `save.enabled: false` → `cfg.Autosave.Enabled = false` → `meta.persist = false`
3. **Default** → `cfg.Autosave.Enabled = true` → `meta.persist = true`

### Session config

| Field | JSON | Meaning |
|---|---|---|
| `Autosave.Enabled` | `autosave.enabled` | Whether the session is persisted. `true` = save, `false` = `--no-save`. Stored in `config` section of `chat.json`. |
| `Autosave.Name` | `autosave.name` | Session name (directory name). Stored in `config` section of `chat.json`. |
| `Meta.Persist` | `meta.persist` | Whether the session data should persist on disk. Stored in `meta` section of `chat.json`. Defaults to `true` for old sessions (migration needed). |

### Media workspace

| Type | When used | Directory |
|---|---|---|
| `PersistentWorkspace` | Always (for regular sessions) | `sessionDir/media/` |
| `TempWorkspace` | **Removed** | — |

### On exit

- If `meta.persist == true`: session stays on disk
- If `meta.persist == false`: session dir (including media) is deleted
- Child sessions under the parent are deleted with the parent

## Status

### Done

- [x] Config: Added `Persist` to `SessionMeta`, `NewSessionDocWithIdentity` sets it from `cfg.Autosave.Enabled`
- [x] Runtime: Removed `Autosave` from overrides, added `NoSave` bool, resolves persist from `--no-save` / agent / default
- [x] CLI: Replaced `--save` with `--no-save`, rejects `--no-save` with `--session`
- [x] Session: Removed `isIncognito`, `tempWorkspaceDir`, `SetIncognito`, `CleanupWorkspace`, `sessionExists`. Simplified `InitWorkspace` and `Save()`.
- [x] Media: Removed `TempWorkspace`, `migrate.go` (all functions), `IncognitoPrefix`, `IncognitoWorkspaceDir`, `IsIncognitoDir`
- [x] App: Removed incognito from `app.go`, `tui_session.go`, `session_persistence.go`, `submission.go`, `input.go`, `keymap.go`, `render.go`, `queued_input.go`, `stream.go`
- [x] UI: Removed incognito from `header.go`, `help.go`
- [x] Style: Removed `BgIncognito`, `IncognitoStyle`, `IncognitoHeaderStyle`
- [x] InputQueue: Removed `MemStore`
- [x] Run: Simplified `checkpointSave` to always save
- [x] Tests: Updated all affected tests

### Remaining

- [ ] TUI manual save action: when user saves in TUI, set `meta.persist = true`
- [ ] On-exit cleanup: if `meta.persist == false`, delete session dir on exit
- [ ] Remove `auto_save` from `settings.json` and `config.Settings` struct
- [ ] Migration script: flip `meta.persist` from `false` to `true` for existing sessions
- [ ] Clean up empty `if o.AutosaveName != "" { }` blocks in CLI
- [ ] Update `defaultconfig/settings.json` to remove `auto_save`

## Out of Scope (separate tasks)

- Proper W×H-based image token estimation (replacing the byte/4 heuristic stub)
- Session cleanup command (delete old sessions)
- Session name management improvements (fork / save-name)
