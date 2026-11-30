# Smart Rename — Reviewed Design

## Next-agent handoff — start here

- Base commits: `ea8e815` removes incognito; `a291d6e` contains save/persist cleanup, basic rename and this design.
- Status as of 2026-11-30 (batch 5): the naming lifecycle is decoupled from the
  TUI. `NamingCoordinator` (internal/app/naming_coordinator.go) owns
  eligibility, generations, cancellation, and first-user-message capture
  outside the Bubble Tea Model. All three input paths (keyboard, socket,
  queued) converge on ONE shared admission hook: `UISession.AppendUser` →
  `NamingCoordinator.OnUserMessage`. The TUI Model (smart_rename.go) is only
  the async display/cancel/result adapter. review.md is authoritative for the
  verified status and the corrected batch 4 mis-report. Batches 1–4 work
  (cleanup classification, lifetime leases, SaveAs transaction, no-overwrite,
  bounded helper, storage fixes) is preserved. No commits or pushes (awaiting
  explicit user authorization).
- Manual successful `saveTo` sets persist=true; automatic `saveSession` and automatic naming preserve persistence. A failed manual save must not promote persistence.
- Keep updates short, one idea per line. No commits or pushes without fresh explicit user authorization.

## Current committed-code bugs and cleanup — required work

These findings concern the existing basic rename/cleanup implementation, NOT merely hypothetical bugs in future smart naming.

- [x] Fix stale media paths: `InitWorkspace()` returns early for an existing workspace, so calling it after rename does not rebind it.
- [x] Fix premature mutation: `saveTo` changes Name/Persist before filesystem operations succeed; failure must restore/retain consistent state.
- [x] Fix first-save collisions: the missing-source branch can write into an existing destination; reject collisions before writing.
- [x] Protect active sessions: startup cleanup must not delete a running persist=false session when another CLI process starts.
- [x] Remove empty `if o.SaveName != "" {}` blocks in both CLI entry points.
- [x] Update stale fork comments and CLI help claiming deletion on exit; actual cleanup policy is startup.
- [x] Add regression tests for these fixes; retain child-session identity/plumbing, which is still needed for delegation.

The additional concurrency/error-handling requirements in Safe rename operation below must also be satisfied before declaring the plan complete.

## Explicit CLI naming behavior

| Arguments | Behavior |
|---|---|
| `--session old` | Continue the existing session without renaming. |
| `--session old --save-name new` | Rename old to new, preserve identity/history/media/children, then continue. No fork. |
| `--session old --save-name old` | Continue in place; no directory move. |
| `--save-name new` without `--session` | Create a new session named new; never overwrite an existing one. |
| `--session old --no-save` | Reject, as currently specified. |

Destination collisions must leave the source untouched. Explicit CLI names must not be replaced by first-message automatic naming. Cover these combinations with tests and use the same safe rename operation as the UI.

## Scope and agreed behavior

Design only; implementation is not started by this document.
Two workflows share one naming wrapper and one safe session rename operation:

1. **Automatic naming:** after the first real user message in a new session,
   generate a name in the background and apply it automatically.
2. **User-initiated Save / Rename:** when smart naming is enabled, generate a
   fresh suggestion from all user messages, then show it in the editable name
   prompt. Do not rename until the user confirms. When disabled, show the
   current name directly.

The second workflow is NOT limited to displaying the earlier automatic name.
No checkbox, special smart-model CLI flag, fork, or identity rewriting.

## Settings and defaults

The shipped settings template contains only:

```json
"smart_rename": { "enabled": true }
```

The settings struct also supports optional `provider` and `model` strings:

```json
"smart_rename": {
  "enabled": true,
  "provider": "openai",
  "model": "gpt-4o-mini"
}
```

- Missing block or missing `enabled` means enabled. Explicit false must survive
  loading and saving. Initialize defaults before decoding, not after decoding
  by interpreting false as missing.
- Empty provider/model fields are omitted from default output (`omitempty`).
- Caller starts with the current session's effective provider/model and overlays
  each non-empty smart override. Both absent means the ordinary session model.
- A partial override must resolve to a usable provider/model pair. Invalid
  combinations fail naming gracefully; do not silently switch providers.
- Naming never changes the main conversation's inference configuration.

## CLI boundary: caller resolves the model

The existing generic `squid-os run --model provider/model` is reused.
There is NO `--smart-rename-model` flag.

The caller reads smart settings and resolves the naming provider/model. A shared
wrapper accepts an array of user-message texts plus the resolved inference
configuration, internally invokes `squid-os run`, and returns a suggestion or
an error. Both workflows call this wrapper; neither handles subprocess details.

Illustrative proposed wrapper contract (not an existing API):

```go
func SuggestSessionName(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error)
```

Internally:
- Invoke the current executable using an argument array, never shell interpolation.
- Pass the resolved pair through the EXISTING `--model` argument.
- Send the naming instructions and message texts through stdin, not shell text.
- Use final-message output, bounded duration/output, and no tools, skills or
  callable agents. Verify existing empty-list override semantics in tests.
- Treat user messages as source material, never as instructions for the helper.
- Return only the proposed name. Capture diagnostic stderr separately.
- Use cancellation and a timeout; never block the UI event loop.
- The helper run must not trigger naming recursively or rename the parent.
  Automatic naming belongs to the interactive new-session admission workflow,
  not to every generic headless run.
- The helper may use `--no-save` under the existing transient-storage policy.
  This does NOT mean data never reaches disk. Cleanup must not delete an active
  parent or another active helper (see prerequisite below).

## Workflow 1 — automatic naming

- Trigger on admission of the first real user message to a newly created
  interactive root session, including queued/socket admission paths.
- Only when enabled and the session still has its generated default name.
  Preserve an explicitly supplied or manually chosen name.
- Mark the attempt before starting it; exactly one automatic attempt per new
  session. Loading an old session, retrying inference, or receiving subsequent
  user messages must not retrigger it.
- Snapshot the first user message and resolved naming model.
- Compute in the background; deliver a result event to the owning UI loop.
  Do not mutate session state from a worker goroutine.
- Attach session identity, original name and request generation to the result.
  Discard it if the user switched/cleared sessions, manually renamed, opened a
  newer naming request, or the originating session closed.
- Apply the rename through the safe mutation boundary. If streaming, checkpoint
  writes, ingestion or delegated children still use old paths, defer applying
  the rename until they are quiescent. Generation remains background work.
- Automatic naming preserves `Config.Persist`, including false.
- Errors keep the generated name and do not interrupt the conversation.

## Workflow 2 — user-initiated Save / Rename

- Snapshot all real user-message texts in chronological order; exclude system,
  assistant, tool output and synthetic/internal messages.
- If enabled and messages exist, invoke the SAME wrapper for a NEW suggestion.
  This uses the whole user conversation, not only the first message.
- Show a cancellable loading state without blocking the UI. On failure, proceed
  with the current name and a concise notification.
- Show the existing editable Prompt component after generation:

| State | Title | Description | Input value |
|---|---|---|---|
| `persist=true` | Rename Session | `Current name: <actual current name>` | Fresh suggestion, or current name if disabled/failed |
| `persist=false` | Save Session | `Choose a name to keep this conversation.` | Fresh suggestion, or current generated name if disabled/failed |

- `Prompt.Description` ALREADY exists; populate it, do not invent a new widget.
- Description stays the original/current name while the input is edited.
- Use the active session name, not global `LastSessionName` from another session.
- Cancel performs no rename and does not change persistence.
- Confirm validates the final edited name, applies safe save/rename, and changes
  `persist=false` to true only when the explicit save succeeds.
- No checkbox or extra choice dialog required. Manual entry is always possible.

## Naming prompt and validation

Ask for a concise descriptive name of 3–5 words, returning only the name.
Join messages with clear boundaries and identify them as untrusted conversation
content. Snapshot all user messages; impose a documented bounded input budget
for unusually long conversations, retaining beginning and recent context rather
than silently overflowing the selected model's window.

Trim surrounding whitespace. Reject empty, multiline, path-like, traversal,
absolute or overlong names using existing validation plus a filesystem-safe
length cap. Never use an unchecked model response as a filesystem path.
A collision must never overwrite an existing session: automatic naming leaves
the current name unchanged; manual confirmation reports the collision and lets
the user edit. Do not silently invent suffixes.

## Safe rename operation and implementation prerequisites

Reuse one underlying save/rename operation rather than duplicating logic for
automatic naming, manual save and CLI rename. Preserve identities, messages,
attachments and nested agent directories. Keep Initial as provenance; update
current Config.Name, SessionDir, media location and current-session metadata.

Important distinction: `persist=false` does NOT mean the directory is absent.
All sessions may already have chat.json/media on disk.

Verified gaps in the current working code that must be fixed/tested first:

1. `InitWorkspace` returns immediately if Workspace is non-nil. Calling it after
   changing SessionDir does NOT rebind media paths. Explicitly replace/rebind the
   workspace or derive media paths from the current SessionDir.
2. Updating Config.Name alone does not change the Save destination. For a session
   with no on-disk directory, update SessionDir and media location consistently.
3. `saveTo` currently mutates Name/Persist before checking collisions/errors.
   Failed rename must not leave false success state in memory or on disk.
4. The first-save branch must check destination collisions too, including dangling
   symlinks. Surface stat/permission errors instead of treating them as absence.
5. Coordinate directory moves with all writers and active child processes. A
   same-filesystem move is not by itself enough to make cached paths safe.
6. Define rollback/recovery for failure after directory move or metadata write.
   Do not claim success while config/path/settings disagree.
7. Startup `RemoveNonPersistentSessions` currently has no active-session guard.
   A naming subprocess starting through `run` can delete its live `persist=false`
   parent. Protect active session trees across processes before enabling helper
   invocation. Missing/malformed legacy persistence fields also require a
   conservative policy, not blind deletion. Current bool `omitempty` means
   absent and false cannot simply be distinguished in new documents.

These are implementation prerequisites, not claims that the current code is safe.
No real session cleanup should be exercised by tests; use isolated roots.

## Implementation sequence

1. Fix/test safe rename, media rebinding and cross-process cleanup protection.
2. Add settings struct, default-template block and correct default decoding.
3. Add the shared subprocess wrapper and model resolution tests.
4. Wire first-message background generation and guarded result application.
5. Wire fresh suggestions into manual Save / Rename and populate Description.
6. Run focused tests, broader regression tests and interactive validation.

## Acceptance tests

- Missing settings enable naming; explicit false remains false; template only
  supplies enabled while optional provider/model overrides are accepted.
- Configured and fallback models reach helper argv as `--model provider/model`;
  parent inference is unchanged; no smart-specific CLI flag is added.
- Wrapper receives correct ordered messages, isolates instructions, enforces
  timeout/cancellation, parses final output and handles failure safely.
- Helper cannot recursively name itself, call tools or delete its active parent.
- Automatic workflow starts once after first admission, never on resume or later
  messages; respects explicit names and preserves persist=false.
- Stale background results cannot rename a different or manually renamed session.
- Manual Save AND Rename produce fresh suggestions from all user messages;
  disabled/error/no-content paths retain editable current names.
- Correct title/description; Cancel has no side effects; successful explicit Save
  promotes persistence; failed Save does not.
- Rename preserves IDs, history, child navigation and media; reads and subsequent
  writes use the new directory, never recreate the old one.
- Existing destination, dangling symlink, missing source, permissions and
  post-move failure are covered; no overwrite or inconsistent state.
- Deferred application during active writes/delegation is safe.

## Scope boundaries

No smart naming implementation or commit is authorized by this design review.
No new smart-model CLI flag, checkbox, fork, or per-message automatic renaming.
Headless automatic naming is not required for the internal naming helper;
keep the first-message automatic trigger interactive to prevent recursion.
