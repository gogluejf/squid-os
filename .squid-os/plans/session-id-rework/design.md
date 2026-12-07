# Session Rework: ID Identity, Label Naming, `.inuse` Liveness, Always-Save

Status: design — not started
Date: 2026-12-04
Sessions: 2026-11-30_23-46-35-session-id (initial discussion), 2026-12-04_18-07-12 (refinement)
Supersedes: everything in `session_lock.go`, `session_rename.go`, the persist flag,
the `docCommitted` guard, and the smart-rename wip commit (`25647f5`) as far as the
session layer is concerned.

---

## 10. Event-based architecture (cleanup)

The current codebase has spaghetti: naming logic scattered across TUI, CLI, coordinator;
session state mutations called from multiple places; dependencies threaded through
layers that don't need them.

**Proposed pattern:** A simple event bus where the session fires events and registered
callbacks handle them. Events carry payloads. Each app (TUI, CLI) registers what it cares about.

### Events

```go
type SessionEvents struct {
    OnNewSession    func(session *Session)
    OnUserMessage   func(session *Session, msg Message)
    OnSave          func(session *Session)
    OnLabelChange   func(session *Session, oldLabel, newLabel string)
    OnQuit          func(session *Session)
}
```

### Registration

```go
// TUI registers handlers
session.Events.OnUserMessage = func(s *Session, msg Message) {
    namingCoordinator.OnUserMessage(msg)  // TUI-specific: async, posts to Bubble Tea
}

// CLI registers handlers (or doesn't)
session.Events.OnUserMessage = func(s *Session, msg Message) {
    // synchronous naming if eligible, or nothing
}

// Nobody else needs to know
```

### Benefits

- **Decoupled:** Session doesn't know about TUI/CLI/naming
- **Each app owns its behavior:** TUI can do async naming, CLI can do sync or nothing
- **No coordinator layer:** Delete `NamingCoordinator`, delete `AppendUser` wrapper
- **No spaghetti:** Events flow one direction, handlers are registered per-app
- **Testable:** Fire events in tests, verify handler behavior

### What gets deleted

- `NamingCoordinator` (262 lines)
- `AppendUser` wrapper (naming hook moves into `Session.Append` via event)
- `AutoNameEligible` flag (each app decides based on its own logic)
- TUI-specific naming logic scattered across `update.go`, `stream.go`, `smart_rename.go`

### What stays

- `Session.Append` fires `OnUserMessage` event
- `Session.Save` fires `OnSave` event
- `Session` construction fires `OnNewSession` event
- Label changes fire `OnLabelChange` event

This makes the session layer pure (just fires events) and lets each app own its
naming/save/quit behavior without threading callbacks through multiple layers.

---

## 1. Context: why we are doing this

The current session layer answers one question — *"is this tree alive and whose is
it?"* — with three lock files (`.squid-os.lock`, `.squid-os.gate`, `.squid-os.use`),
two flock families, a rebind API, an identity-comparing `Save()`, a persist flag
threaded through 9 files, and a rename machinery that moves whole directory trees.

That complexity exists because of three premises. All three are being reversed:

| Old premise | Consequence it forced | New premise |
|---|---|---|
| Session dir is named by a human name / timestamp | Two sessions can target the same dir → collision guards, "already exists" errors, NOREPLACE renames, staged-doc rollback | Dir is named by the session **ID** (UUID). Collision is structurally impossible. |
| A name is identity, so renaming = moving the folder | `SaveAs`, tree moves, lock rebinding, stale-result guard mazes in the app layer | The name is a **display label** stored inside `chat.json`. Renaming never touches the filesystem. |
| Multiple independent processes may hold one session | Kernel flocks to coordinate liveness and exclusivity across processes | One `.inuse` marker file dropped on start, unlinked on quit. Cleanup decides by reading files, not probing kernel state. (A single daemon comes later and makes even this optional.) |

### Bugs that motivated the rework (all observed, 2026-12-04)

1. **`tool checkpoint: session ... already exists`** — a fresh process built a new
   in-memory session (fresh UUID) pointing at a dir whose `chat.json` survived a
   previous run; the first-save existence guard in `Save()` then refused every
   subsequent save forever.
2. **Silent autoload failure** — `tui.go` falls through to "create brand-new
   session" when `LoadSessionDoc` errors, with no notification. Combined with #1,
   the failure mode was undebuggable.
3. **5-second stall at turn end** — auto-rename forced a full exclusive tree move
   (`SaveAs`) even when the suggested name equaled the current one.
4. **Runtime junk in source trees** — tests building `Paths` without `Sessions`
   resolved session dirs against the process CWD, creating
   `internal/app/sessions/2026-*` folders with gate/lock/use files; one such batch
   got committed to git (`25647f5`).
5. **Permanent dead files** — `.squid-os.{lock,gate,use}` are left on disk after
   every quit by design (the lock is the open fd, the file is a reusable
   placeholder). Every session dir carries three mystery files forever.

After this rework, all five bug classes are *impossible*, not fixed.

---

## 2. Decisions (final)

1. **Identity is the ID.** The session UUID (`Identity.ID`) is the single source
   of truth for what a session is. The directory is named by it. Nothing else
   identifies a session.
2. **`.name` is a display label only.** It lives as a field inside `chat.json`
   (e.g. `"label"`). It is shown in the UI and history search. Changing it writes
   `chat.json` and nothing else. No filesystem move, ever. The word "rename" in
   code becomes "set label".
3. **No persist flag.** Sessions are always saved — writing `chat.json` is just
   what saving means. There is no `Persist` field, no `--no-save`, no
   `promotePersist`, no non-persistent classification. Ephemeral vs kept is a
   **cleanup-time** decision, not a write-time policy.
4. **Liveness = one marker file.** On session start: `touch <dir>/.inuse`.
   On quit: `unlink <dir>/.inuse`. That is the entire locking story. No flocks,
   no gate/use split, no rebinding, no leases, no `retainWorker`.
5. **Cleanup rule:** for each dir under `sessions/`:
   - has `chat.json` → keep (persisted, period)
   - has `.inuse` → keep (live)
   - otherwise → `rm -rf` (media included — media lives inside the session dir)
6. **No overwrite protection between sessions.** Explicitly out of scope. With
   ID-named dirs it cannot happen in practice; we do not build machinery to prove
   it. If two things ever did write one dir, last writer wins and we deal with it
   then.
7. **Lean code only.** No preservation of dead paths, no fallbacks to incognito /
   persistence-flag / rename behavior. Anything existing solely to serve those
   three concepts is deleted, including its tests. The result must be readable as
   if it were written today.
8. **Daemon later.** A single squid server owning all sessions in memory is the
   end-state architecture but is NOT part of this work. The `.inuse` marker works
   fine under today's multi-process reality and becomes optional once the daemon
   lands (cleanup can ask the daemon instead of reading markers).

---

## 3. Target lifecycle

```
create:   id := uuid()
          mkdir sessions/<id>/
          touch sessions/<id>/.inuse
          (label starts empty or gets set by smart-label later)

save:     write sessions/<id>/chat.json        ← unconditional, every checkpoint
                                                ← no flags, no checks, no loads

set label: doc.Label = "my cool session"
           write chat.json                      ← same as save, nothing else

quit:     unlink sessions/<id>/.inuse          ← graceful path

crash:    .inuse remains                        ← accepted leak for now;
                                                stale-PID/timestamp reaper is a
                                                possible later addition, not scope

cleanup:  for dir in sessions/*:
              if exists(dir/chat.json) → skip
              if exists(dir/.inuse)    → skip
              rm -rf(dir)
```

`Save()` in code terms becomes:

```go
func (s *Session) Save() error {
    s.RefreshTokenTally()
    return config.SaveSessionDoc(s.SessionDir, s.Doc, s.Doc.TokenTally)
}
```

No `Start()` requirement, no `docCommitted`, no `Lstat`, no identity compare.
(Atomic write via temp-file + rename stays — that's durability, not policy.)

---

## 4. What gets deleted (by file)

| File / block | Fate |
|---|---|
| `internal/config/session_lock.go` (+test, ~490 lines) | **deleted entirely** |
| `internal/config/session_rename.go` (+test, ~410 lines) | **deleted entirely** |
| `config.SessionConfig.Persist`, `--no-save`, `NoSave` plumbing (cli/run.go, cli/tui.go, runtime/runtime.go, chat/loop.go, app/*) — ~42 sites | **deleted** |
| `RemoveNonPersistentSessions` / `isNonPersistentSession` (config/session.go) | **replaced** by the 6-line cleanup rule |
| `Session.SaveAs`, `commitStagedDoc`, `RenameSessionTree`, staged rename + rollback (chat/session.go, config/session.go) | **deleted** |
| `Session.Start` / `acquireLock` / `retainWorker` / `Close` lease dance, `rootDir()` climbing (chat/session.go) | **deleted**; replaced by `MarkInUse()` / `UnmarkInUse()` (~20 lines total) |
| `docCommitted` + first-save existence/identity guard (chat/session.go `Save`) | **deleted** |
| `AutoNameEligible`, `GeneratedName`, `LastSessionName`-as-identity usages | **deleted** (last-session tracking survives but keys on ID) |
| Auto-rename deferral maze: `pendingAutoRename`, `applyPendingAutoRename`, `smartRenameResultMsg` handling, generation/originalName stale guards (app/stream.go, app/update.go) | **deleted**; smart naming becomes "suggest a label", applied by writing chat.json — no busy-tree concept exists anymore |
| Manual naming prompt's rename semantics (app/update.go `manualNamingResultMsg`) | **kept as label-setting**, rename-specific branches deleted |
| `RootSessionDir` empty-`Sessions` fallback (config/session.go) | **deleted** — `Paths.Sessions` is required; helpers return an error or constructors validate. Tests must set `Sessions` explicitly. |
| Stray committed runtime files `internal/app/2026-12-01_*/.squid-os.*` | already removed; must never reappear (they cannot — the files themselves cease to exist) |
| `naming/` coordinator (188 lines + test) | **shrunk** to a label-suggestion helper (or inlined); admission-hook complexity deleted |

Rough totals: **~4,000–4,500 lines of code and ~1,500 lines of tests deleted;
~150 lines added.**

---

## 5. What changes shape (not deleted)

### 5.1 `chat.json` document

```jsonc
{
  "identity": { "id": "<uuid>", "root_id": "<uuid>", "depth": 0, "parent_id": "" },
  "label": "my cool session",          // NEW: display-only, was Config.Name's job
  "config": { /* …everything except Name-as-identity and Persist… */ },
  "messages": [ /* … */ ]
}
```

- `config.name` stops being identity. Either it is removed from config and only
  `label` exists, or `name` is kept as the label field itself — pick one during
  implementation, prefer **one field: `label`**.
- Children: still live under `<parent>/agents/<child-id>/`. Their identity is
  their own ID; parent linkage is `parent_id`. No names in any path.

### 5.2 Session construction & loading

```go
// create
func NewRootSession(cfg, paths, catalog) *Session {
    id := uuid.New()
    dir := filepath.Join(paths.Sessions, id)      // ID IS the dir name
    // mkdir + .inuse happen in MarkInUse(), called by the owner (TUI/CLI)
}

// load
func LoadRootSession(id string, paths, catalog) (*Session, error) {
    dir := filepath.Join(paths.Sessions, id)
    doc, err := config.LoadSessionDoc(dir)        // error SURFACED, never silent
    ...
}
```

- Autoload-last resolves `LastSessionID` (settings stores the ID, not a name).
  Load failure shows a notification and starts a fresh session — loudly.
- History/search and the session picker list dirs, read `label` for display,
  fall back to a truncated ID when the label is empty.

### 5.3 Last-session tracking

`settings.LastSessionName` → `settings.LastSessionID`. Written on save (cheap,
already happens). Used only by autoload.

### 5.4 Smart naming (survivor)

First real user message → background model call → proposed **label** → written
into `chat.json` on next save (or immediately; no tree is busy, nothing is
moved). Stale-result guards collapse to: same session ID + label not yet manually
set. The 5-second stall class disappears because there is no exclusive phase.

### 5.5 Cleanup (startup pruner)

**NOTE (2026-12-04): cleanup is currently DISABLED in both entry points**
(`internal/cli/tui.go` and `internal/cli/run` — commented out with an
explanatory marker) because the flock-probing pruner made startup
unacceptably slow at ~1,948 accumulated session dirs (4.3G). **This rework
MUST land the replacement pruner below before cleanup is considered done** —
shipping the rest of the plan without it leaves sessions accumulating
forever. The stat-only rule is what makes cleanup cheap enough to run on
every startup at any directory count.

```go
func PruneSessions(paths config.Paths, activeID string) []string {
    var removed []string
    for _, e := range os.ReadDir(paths.Sessions) {
        dir := filepath.Join(paths.Sessions, e.Name())
        if e.Name() == activeID { continue }                 // belt: the one we're opening
        if fileExists(filepath.Join(dir, "chat.json")) { continue }
        if fileExists(filepath.Join(dir, ".inuse")) { continue }
        os.RemoveAll(dir)
        removed = append(removed, e.Name())
    }
    return removed
}
```

No locks, no re-check-after-lock, no JSON parsing for classification.

### 5.6 Media

Unchanged in location (`<session-dir>/media`), which is exactly why the cleanup
rule can nuke the whole dir: anything worth keeping is either in `chat.json`'s
tree or is garbage together with the session.

---

## 6. Migration tool

One-shot CLI (e.g. `squid migrate-sessions`, or a startup self-migration gated by
a version stamp in settings — decide at implementation; prefer explicit CLI):

For every existing session dir (named by old name/timestamp):

1. Read `chat.json`. Parse `identity.id`. Unreadable/missing doc:
   - dir has content worth keeping? → move to `sessions/orphaned-<oldname>/` and report.
   - empty/junk → delete.
2. `git mv`-style plain rename: `sessions/<oldname>` → `sessions/<id>`.
   Target exists → keep old dir as `sessions/<id>.conflict-<oldname>`, report, continue.
3. Rewrite the doc in place:
   - drop `persist` (and any incognito-era fields),
   - move `config.name` → top-level `label`,
   - fix child `parent_id` chains if they embedded names (verify; expected: IDs already).
4. Update `settings.LastSessionName` → `LastSessionID` (match by old name).
5. Remove any stray `.squid-os.{lock,gate,use}` files everywhere.
6. Print a summary table: migrated / orphaned / conflicts / removed.

Idempotent: running twice changes nothing (dirs already ID-named, docs already
migrated). Dry-run flag required.

---

## 7. Out of scope (explicit)

- The daemon / single-server process model. (Follow-up project. The `.inuse`
  marker is designed to be dropped or replaced by an in-memory registry then.)
- Crashed-process marker reaping (stale PID/timestamp). Accepted leak for now;
  manual deletion works, and persisted sessions are never touched by cleanup.
- Cross-session overwrite protection. Deliberately not built (decision 6).
- Voice/narration test failures currently in `internal/app` (24 failing,
  pre-existing, unrelated thread).
- Any behavior preservation for `--no-save`, incognito, or rename-to-move.
  They die. Scripts/docs referencing them get updated in the same pass.

---

## 8. Execution order (each step builds green + tests pass)

1. **Marker in, locks out (additive).** Add `.inuse` create/unlink on TUI/CLI
   start/quit alongside the old lock machinery. Both coexist one release.
2. **Cleanup switch.** Pruner uses the chat.json/.inuse rule; old flock-probing
   pruner deleted. **Replaces the currently-disabled cleanup** (commented out
   in cli/tui.go + cli/run.go on 2026-12-04 for startup performance) — this
   step is what re-enables pruning, now cheap enough to always run. Delete
   `session_lock.go`, `TreeUse`, gate/use creation,
   `Start/acquireLock/retainWorker/Close` lease logic, `rootDir()` climbing.
3. **Always-save.** Delete `Persist`, `--no-save`, `NoSave`, `promotePersist`,
   `RemoveNonPersistentSessions`, `isNonPersistentSession`, and all 42 branch
   sites. `Save()` becomes the 3-liner.
4. **ID-dirs + label.** New sessions get UUID dirs; `label` field introduced;
   `SaveAs`/rename/staged-move/rollback deleted; `RootSessionDir` fallback
   deleted; tests fixed to set `Paths.Sessions` explicitly; last-session switches
   to ID. Smart naming re-pointed at label-setting; deferral maze deleted.
5. **Migration tool** (section 6) + docs/README updates.
6. **Sweep.** Grep-gates in CI or a test asserting zero references to:
   `Persist`, `noSave`, `SaveAs`, `RenameSessionTree`, `docCommitted`,
   `.squid-os.lock`, `.squid-os.gate`, `.squid-os.use`, `AutoNameEligible`,
   `GeneratedName`, `LastSessionName`. Dead code stays dead.

Steps 1–2 are an afternoon; 3–4 are the day-or-two; 5–6 wrap it.

---

## 9. Verification

- Unit: marker create/unlink; prune rule (persisted kept, live kept, dead nuked
  incl. media subdir); Save atomicity; label round-trip; autoload-by-ID with
  corrupted doc → loud error + fresh session.
- Integration: start TUI → kill -9 → restart → session dir with `.inuse` and no
  `chat.json` survives cleanup; normal quit → `.inuse` gone; next startup leaves
  disk state matching reality (zero dotfile residue).
- Migration: run against a copy of the real `~/.config/squid-os/sessions`
  (backup exists: `sessions.20261204T152700Z.bck`), verify counts, re-run for
  idempotence.
- Regression: the five bugs of section 1 each get a named test proving the class
  is gone.
