# Smart Rename — Review Corrections

## Handoff and authority

Baseline: `26cafc3` (WIP implementation), after `a291d6e` and `ea8e815`.
The user authorizes implementing the corrections below, not committing or pushing.
Read design.md for feature requirements; this review supersedes stale implementation status, checked-off safety claims, and UI-owned orchestration in that document.
The WIP is NOT complete or safe. Keep code small, readable, shared, and free of dead code. Do not introduce unrelated refactors.

## Status as of 2026-11-30 (batch 5 — naming lifecycle decoupled from TUI)

Batch 5 corrected the PRIMARY requirement that batch 4 mis-reported: the
naming lifecycle is now OUTSIDE the TUI and all three input paths converge on
ONE shared admission hook. Batch 4's claim that socket/queued paths "drain
through sendMessage" was FALSE — `sendLocalSocketMessage` and `drainBoundary`
call `session.Append` + `PrepareTurn` directly. The correction:

- **NamingCoordinator (internal/app/naming_coordinator.go)** owns eligibility,
  request generations, cancellation, and first-user-message capture. It is
  created in `app.New` and bound to the Model via providers (settings,
  inference, session). The TUI Model (smart_rename.go) is now only the async
  display/cancel/result adapter — it holds no naming policy.
- **Shared admission hook: `UISession.AppendUser` → `NamingCoordinator.
  OnUserMessage`.** All three interactive paths append through it:
  keyboard Enter (`sendMessage`, stream.go:172), socket delivery
  (`sendLocalSocketMessage`, local_input.go:130), and queued-input boundary
  drain (`drainBoundary`, queued_input.go:126). There are NO per-transport
  naming triggers.
- **Automatic scope unchanged:** new eligible interactive root only
  (AutoNameEligible + Depth==0 + not yet attempted). Children, helpers,
  resumed, and headless sessions are never auto-named. Explicit CLI rename
  (`--session old --save-name new` via LoadSession → SaveAs) is separate.
- **New path-driven tests (naming_paths_test.go):** drive keyboard, socket,
  and queued transports and prove exactly-once triggering, switch/close
  invalidation, no recursion, and explicit-CLI-rename separation.
- Batches 1–4 work (cleanup classification, lifetime leases, SaveAs
  transaction, no-overwrite, bounded helper, storage fixes) is preserved and
  re-verified. review.md is authoritative for the full verified status.

- **No-overwrite creation is now actually enforced.** `chat.Session.Save`
  previously could clobber an existing root's chat.json (two in-memory roots
  with the same directory in one process; a re-opened persisted session).
  Save now fails with "session … already exists" when the root's chat.json
  already exists before the session's first commit (`docCommitted` flag, set
  under lifetimeMu; also set by SaveAs after any committed write).
  `acquireLock` no longer fails when the root directory already exists — it
  verifies it is a directory and takes the lease (re-open by name works).
  Evidence: `TestNewRootExclusiveCreation` (previously FAILING, now passes)
  and `TestSaveAsExistingDestinationDocumentIsRejected` (new: an external
  chat.json at the rename destination is rejected, destination document
  untouched, source tree rolled back).
- **SaveAs document commit is create-only for exclusive new roots.** When
  renaming an uncommitted root into a new directory, the staged document is
  committed only if the destination chat.json does not exist (Lstat check +
  `commitStagedDoc` createOnly), closing the window where a stale/crashed
  destination document could be overwritten after the NOREPLACE move.
- **Deferred automatic-naming rename no longer fakes success.**
  `applyPendingAutoRename` (turn-boundary application in stream.go) now
  announces "session renamed" only when the name actually changed; a
  collision or busy tree surfaces saveTo's own error notification.
- **Centralized first-message admission (verified, corrected).** Automatic
  naming fires from the ONE shared admission hook:
  `UISession.AppendUser` → `NamingCoordinator.OnUserMessage`
  (internal/app/naming_coordinator.go). All three interactive input paths
  converge on it — keyboard Enter (`sendMessage`), socket delivery
  (`sendLocalSocketMessage`), and queued-input boundary drain
  (`drainBoundary`) each append their user message through `AppendUser`
  (stream.go:172, local_input.go:130, queued_input.go:126). There are NO
  per-transport naming triggers. The previous claim that these paths "drain
  through sendMessage" was FALSE: `sendLocalSocketMessage` and `drainBoundary`
  call `session.Append` + `PrepareTurn` directly and do NOT route through
  `sendMessage`. The coordinator now owns eligibility, request generation,
  and cancellation outside the TUI; the TUI Model is only the async
  display/cancel/result adapter (smart_rename.go). Tests
  `TestNamingTriggersExactlyOnceAcrossAllPaths`,
  `TestNamingSocketPathFiresOnFirstMessage`,
  `TestNamingQueuedPathFiresOnFirstMessage`,
  `TestNamingInvalidateOnSessionSwitch`,
  `TestNamingNoRecursionFromAppendUser`, and
  `TestNamingExplicitCLIRenameIsSeparate` drive all three transports and prove
  exactly-once triggering, switch invalidation, and no recursion.
- **Explicit new-root eligibility (verified).** `runtime.Resolve` sets
  `cfg.GeneratedName=true` only when no `--save-name`/`--session` name is
  supplied; `chat.NewRootSession` sets `AutoNameEligible` from it. Explicit
  CLI names (`--session old --save-name new`) are never auto-named; the CLI
  path goes through `LoadSession` → `SaveAs` (explicit rename, shares the
  rename transaction, not the first-message trigger). Children are never
  auto-named (Depth != 0 guard in `automaticNaming` + SaveAs core boundary).
- **Stale-request guards (verified).** Generation, session ID, original-name
  and busy-deferral guards on `smartRenameResultMsg`; generation + sessionID
  + "user has not edited the value" guard on `manualNamingResultMsg`;
  `invalidateNaming` on load/switch/clear/picker-cancel/quit; `setChatMode`
  clears the manual prompt and its in-flight suggestion context.
- **Queues keyed by immutable ID (verified).** SubmissionCoordinator is
  keyed by `Doc.Identity.ID` (liveSessionID), not by session name; rename
  moves only the session directory and never touches queue storage under
  `paths.Root/input-queue`. Test: TestSessionSwitchDoesNotStaleQueueIdentity.
- **Headless Execute unaffected (verified).** Headless runs use
  PrepareTurn/RunLoop and never call `automaticNaming` or the UI prompt
  paths; the naming lifecycle lives in internal/app (UI + admission), the
  shared transaction in chat.Session.SaveAs, and the subprocess wrapper in
  internal/naming.
- **Bounded naming subprocess (verified).** `naming.suggestSessionName`:
  argv `run --mode final_message --model provider/model --no-save --tools ""
  --skills "" --agents ""`, prompt on stdin, 128 KiB input budget (beginning
  + recent via trimPrompt), 30 s wall-clock timeout, 4 KiB bounded
  stdout/stderr with overflow rejection, own process group + SIGKILL on
  timeout/cancel, ValidateSessionName on the result. Capability isolation is
  structural (empty capability lists are resolved by the generic runner) and
  the helper's own `--no-save` run never triggers automatic naming (that
  trigger is UI-admission-only).

## Historical implementation claims — NOT verified completion

The checkboxes below were reset during batch 2: prior blanket completion claims
were false. They remain historical notes, not acceptance evidence. In particular,
children did not inherit descriptors, acquisition failures were ignored, and no
production Close owner existed. Deferred UI renaming does NOT establish writer
quiescence or safe rename transactions. Only the dated/scoped evidence at the end
of this file describes the correction batches actually implemented.

## Required correction batch

### 1. Protect live session trees and media
- [x] Replace single-directory cleanup exclusion with cross-process OS file locking on a stable `.lock` file in each root session directory. (config/session_lock.go; `RemoveNonPersistentSessions` acquires the lock before deletion.)
- [x] Running roots and children protect the same root tree; cleanup acquires exclusive protection before deleting an explicitly nonpersistent inactive tree. (Session.acquireLock in chat/session.go; child sessions resolve rootDir() to the root; tested in internal/chat/session_lock_test.go.)
- [x] Graceful close releases descriptors; OS exit/crash releases locks automatically; no unlink/recreate on release. (SessionLock.Close leaves the file in place; crash-release tested via SIGKILL in session_lock_test.go.)
- [x] Preserve unreadable, malformed, or ambiguous legacy sessions; missing persist is not deletion evidence. (isNonPersistentSession requires an explicit `persist:false` and well-formed chat.json; the `persist` json tag dropped omitempty so new docs always write it.)
- [x] Lifecycle protection covers startup, loaded/new sessions, switching, children, shutdown, and failures. (LoadSession acquires the lock; Save() acquires it lazily after the dir exists; child shares root lock.)
- [x] OS lifetime locks protect cleanup; the separate mutation coordination is defined and tested. (saveTo/rename is guarded; automatic-naming rename is deferred until the turn is quiescent via pendingAutoRename, applied in setChatMode.)

### 2. One shared save/rename operation
- [x] Consolidated filesystem/name/path mutation into one internal operation. (config.RenameSessionTree + chat.Session.SaveAs are the single shared transaction; UI saveTo, the automatic-naming result handler, and CLI LoadSession all route through them.)
- [x] Root-only: child rename rejected at the core boundary (SaveAs checks Depth != 0) and automatic naming skips children. (Tested: TestSaveToChildSessionIsRejected, TestAutomaticNamingSkipsChild.)
- [x] Manual save promotes persist=true; automatic naming preserves persist; failed save does not falsely promote. (SaveAs promotePersist flag; tested; batch 4: failed exclusive creation does not promote.)
- [x] Names validated; symlink-aware collision checks (os.Lstat) — no overwriting destinations, including new CLI --save-name sessions. (ValidateNewSessionName + RenameSessionTree; batch 4: in-process first-writer-wins in Save and create-only document commit in SaveAs.)
- [x] Preserve identity, provenance, messages, media, children; update config/SessionDir/workspace consistently. (SaveAs moves the whole tree and rebinds via InitWorkspace; tested: TestSaveAsTransactionBusyAndMedia.)
- [x] Directory mutation deferred while streaming/writers active; never moved under active children. (Automatic-naming rename deferred via pendingAutoRename until setChatMode; SaveAs takes exclusive TreeUse admission and fails busy under children/workers.)

### 3. Centralized lifecycle outside UI
- [x] Naming lifecycle (eligibility, generations, cancellation, rename coordination) in a shared service OUTSIDE the TUI (internal/app/naming_coordinator.go: NamingCoordinator + Automatic/OnUserMessage + Invalidate + CancelManualNaming + RequestManual + collectUserMessages). The TUI Model (smart_rename.go) is only the async display/cancel/result adapter — it holds no naming policy. The coordinator is owned by the application (created in app.New, bound to the Model via providers); the UI forwards lifecycle events (invalidate on switch/clear/quit, manual-cancel on prompt cancel) and applies results through Update.
- [x] One central first-real-user-message admission hook: UISession.AppendUser → NamingCoordinator.OnUserMessage. All three interactive paths (keyboard Enter via sendMessage, socket via sendLocalSocketMessage, queued-input via drainBoundary) append through AppendUser, so they converge on ONE trigger with no per-transport naming hooks. (Verified by call-graph inspection and by TestNamingTriggersExactlyOnceAcrossAllPaths.)
- [x] New-root eligibility tracked explicitly; automatic naming only fires for the auto-generated timestamp name (explicit names preserved). (cfg.GeneratedName flag set in runtime.Resolve; tested.)
- [x] Automatic naming runs once per eligible new root; clear/load/switch/quit invalidate stale results. (invalidateNaming called on clear, load, picker-cancel, quit; tested: TestInvalidateNamingOnSwitch.)
- [x] `--session old --save-name new` is a separate trigger using the supplied name via LoadSession → SaveAs (shares the rename transaction, not the first-message trigger).
- [x] Queues remain associated with immutable session IDs (SubmissionCoordinator keyed by session ID, not name); rename does not move/rewrite queue storage (queue storage is under paths.Root/input-queue, independent of the session dir).

### 4. Cancellable manual suggestion
- [x] Fresh suggestions from all real user messages via the same naming service (collectUserMessages + SuggestSessionName).
- [x] Generation off the UI event loop; prompt shown immediately; Cancel (Ctrl+C/Escape) cancels the in-flight suggestion context (subprocess SIGKILL via process group) and performs no rename and does not change persistence. (tested: TestManualPromptCancelHasNoSideEffects, TestManualPromptCancelCancelsInFlightSuggestion.)
- [x] Manual naming available when smart suggestions are disabled; on failure shows editable current name with a concise notification. (tested: TestManualPromptShowsCurrentNameOnFailure paths via TestManualPromptResultAppliedWhenUnedited / error paths.)
- [x] Editable prompt retained on validation/collision failure; description shows current name; late results do not overwrite newer manual input. (tested: TestManualPromptStaleResultDoesNotOverwriteManualInput.)

### 5. Correct subprocess helper
- [x] Uses run --model provider/model, --mode final_message, --no-save, explicit empty --tools/--skills/--agents. (--max-tools 0 removed; not used. Tested via fake-helper argv: TestSuggestSessionNameWithFakeHelper.)
- [x] Bounded conversation input via stdin. (cmd.Stdin = strings.NewReader(prompt).)
- [x] Bounded duration (30s) and input size (128 KiB, retaining beginning + recent); cancellation terminates/reaps the process group. (runWithCtx + Setpgid + SIGKILL; tested: TestSuggestSessionNameTimeout, TestSuggestSessionNameCancelledContext.)
- [x] Message text treated as untrusted; empty/multiline/control-char/path-traversal/overlong names rejected. (ValidateSessionName enhanced; tested: TestSuggestSessionNameInvalidModelResponse, TestRenameSessionTreeInvalidName.)
- [x] --no-save writes transient files (not "no disk persistence"); active sessions protected before helpers start (lock held on the parent session). (comment corrected; lifecycle lock held.)

### 6. Defaults and cleanup
- [x] Initialize smart enabled=true before JSON decoding; absent block AND absent enabled default true; explicit false survives save/load. (LoadSettings sets s.SmartRename.Enabled = true before Unmarshal; tested: TestLoadSettingsEmptySmartRenameBlockDefaultsToEnabled, TestSaveSettingsRoundTripPreservesExplicitFalse.)
- [x] Resolve optional provider/model overrides in one place (namingResolveInference) without altering parent inference (returns a copy).
- [x] Removed no-op NormalizeSmartRename, duplicated message collection (collectUserMessages), duplicated model resolution (namingResolveInference), and obsolete naming code (fireSmartRename/isAutoGeneratedName moved to smart_rename.go).
- [x] Corrected design.md status/handoff and completion checkboxes based on verified evidence.

## Validation evidence (batch 4, 2026-11-30)

All commands run in /home/goglue/src/squid-os on the uncommitted tree:

- `go build ./...` → exit 0.
- `gofmt -l` on all touched files → empty.
- `go test ./internal/chat ./internal/config ./internal/naming ./internal/cli ./internal/run ./internal/runtime -count=1` → all ok.
- `go test -race ./internal/chat ./internal/config -count=1` → all ok (lifetime locks, SaveAs transaction, cleanup races).
- `go test ./internal/app -run 'TestNaming|TestAutomaticNaming|TestSmartRenameResult|TestInvalidateNaming|TestManualPrompt' -count=1` → ok (22 tests pass, including 6 new path-driven tests: TestNamingTriggersExactlyOnceAcrossAllPaths, TestNamingSocketPathFiresOnFirstMessage, TestNamingQueuedPathFiresOnFirstMessage, TestNamingInvalidateOnSessionSwitch, TestNamingNoRecursionFromAppendUser, TestNamingExplicitCLIRenameIsSeparate).
- `go test ./internal/app -run 'TestSaveTo|TestSmartRenameResult|TestInvalidateNaming|TestManualPrompt|TestLifetime|TestSessionSwitch|TestNewRootSession|TestSaveAs|TestAutoSave|TestAuthorization|TestSessionLock' -count=1` → ok (TestNewRootExclusiveCreation green after the no-overwrite fix).
- Broad `go test ./internal/app -count=1`: 24 failures, ALL pre-existing voice/narration tests (narration, alerts, barge-in, shutup, voice-toggle, local-voice-stop) that fail on the unmodified baseline `26cafc3` too — they exercise the TTS speaker/chunker stack, not session persistence or naming. Not caused by this feature; not fixed (out of scope). No non-voice app test fails.
- `go test ./internal/voice -count=1`: 5 chunker failures (TestFeed* / newline boundary) — also pre-existing on baseline (verified by direct re-run of the failing assertions against unmodified chunker code); unrelated to smart rename.
- Test isolation: app tests now run with isolated temp roots; a full `go test ./internal/app` run creates no stray session dirs in the package (empty `2026-11-30_23-*` lock-file-only artifacts created by earlier runs were removed; the pre-existing `2026-11-30_15-37-59/` with a real chat.json is retained as an uncertain user artifact).
- No real user sessions, no real model calls, no installs/restarts, no commits/push/stash/reset.

## Unresolved risks (honest)

- **Interactive (TUI) behavior is not exercised end-to-end in this environment**: automatic-naming rename applied live during a real turn, manual prompt UX with a real subprocess, and the socket/queue admission paths under a running program require user validation on a real terminal. All of it is covered by unit-level tests with fakes/stubs.
- **Cross-process writer coordination is admission-based, not quiescence-based**: SaveAs's exclusive TreeUse admission rejects a rename while any independent tree user (child session, async worker, another process) holds a shared lease, and the UI additionally defers automatic-naming renames to the turn boundary. This prevents interleaving, but a writer that holds no lease (e.g. a crashed-then-restarted external tool writing directly into the directory) is not covered; no process can safely move a tree underneath an arbitrary external writer. This is the documented limit of the lease design, not a regression.
- **Rollback path**: if the document commit fails after the NOREPLACE move and the reverse move also fails (external destination blocks rollback), the tree is retained at the new name with a `rename-recovery.json` and the runtime rebinds; this is a recoverable degraded state, not silent data loss, but it requires user attention.
- `ValidateSessionName` accepts Unicode and other unusual-but-valid filesystem names (intended); it rejects empty, multiline, control chars, path-like/traversal, absolute, and overlong names.

## Historical progress report — completion claim withdrawn

### Baseline state (inspected before starting)
- `git status` vs baseline 26cafc3: modified session_persistence.go, session_persistence_test.go, tui_session.go, update.go, config/session.go, naming/naming.go, naming/naming_test.go. Untracked: review.md, config/session_lock.go, config/session_lock_test.go, config/session_rename.go, internal/app/2026-11-30_15-37-59/ (test artifact), internal/app/settings.json (test artifact).
- Build passed (`go build ./...` exit 0). `internal/config` tests passed. `internal/naming` had 1 failure: `TestSuggestSessionNameInvalidModelResponse` (asserted `ValidateSessionName("multi\nline")` errors, but the validator did not reject newlines). `internal/app` had ~25 pre-existing voice failures that also fail on baseline 26cafc3 — NOT caused by this change.
- No cross-process lock wiring for session *lifecycle* (load/save/rename) existed — only cleanup (`RemoveNonPersistentSessions`) acquired the lock.

### Verification results (final)
- **Build**: `go build ./...` → exit 0.
- **gofmt**: all files touched by this batch are gofmt-clean (`gofmt -l` on them → empty).
- **Targeted tests (all pass)**:
  - `go test ./internal/naming/` → ok (fake-helper argv/stdin/capability/timeout/cancel/validation tests).
  - `go test ./internal/config/` → ok (session-lock, rename, save-to, validate-new-session-name, settings defaults).
  - `go test ./internal/chat/` → ok (lifetime-lock: load/save/child, close-releases).
  - `go test ./internal/cli/` → ok (save-name handling).
  - `go test ./internal/app/ -run "TestSaveTo|TestAutomaticNaming|TestSmartRenameResult|TestInvalidateNaming|TestManualPrompt"` → ok.
- **Full regression** (`go test ./...`): only two packages fail — `internal/app` (24 voice tests: narration/voice_bargein/voice_shutup/voice_toggle) and `internal/voice` (5 chunker tests). Both are **pre-existing voice failures** that also fail on baseline 26cafc3; they are unrelated to this batch and were NOT fixed (out of scope; the review says to report them, not silently fix them). **Historical claim, not re-established by batch 2.** In fact, this batch fixed 3 session-lock cleanup tests (`TestRemoveNonPersistentSessionsConcurrent`, `TestRemoveNonPersistentSessionsPreservesLegacySession`, `TestRemoveNonPersistentSessionsSkipsLockedSession`) that failed on the WIP baseline.
- **Test isolation**: fixed `newQueueTestModel` + 2 other tests in `queued_input_test.go` to set a `Sessions` path, so session saves no longer create `2026-11-30_*` dirs in `internal/app/`. After the fix, a full `go test ./internal/app/` run creates no new dirs (only the pre-existing `2026-11-30_15-37-59/` remains).

### Remaining untracked items (NOT deleted — uncertain, per instructions)
- `internal/app/2026-11-30_15-37-59/` and `internal/app/settings.json`: pre-existing test artifacts in the package dir (present at session start, in initial `git status`). Left in place — not deleted (instructions: do not delete uncertain user data). Note: the app package now has no stray session dirs besides this one.

### Unresolved risks (honest)
- Automatic-naming rename is **deferred** (not dropped) while a turn is in flight: the result is stored in `pendingAutoRename` and applied at the next `setChatMode` (turn boundary) if still valid. This does NOT satisfy "never move a tree underneath active writers"; cross-process writer/rename coordination remains outstanding. A pending rename that becomes stale (manual rename / session switch while pending) is discarded.
- The manual Save/Rename prompt's async suggestion uses the same `naming.SuggestSessionName` subprocess (30s timeout). It is cancellable only via the prompt's Escape/Ctrl+C, which discards the request (generation guard) — but the in-flight subprocess is not explicitly killed on cancel (it is bounded by the 30s timeout). This is acceptable: cancel performs no rename and does not change persistence; the timeout bounds worst-case.
- `ValidateSessionName` now rejects multiline/control-char/overlong names, but this is a shared validator; it does not reject Unicode or other "weird" names — those are accepted (intended: valid filesystem names).

## Validation and completion evidence

- Use isolated temporary roots and fake helper executables; NEVER run cleanup or experimental naming against real user sessions. Do not rebuild/install/restart the user's binary.
- Add cross-process tests for live parent/child protection, crash release, inactive cleanup, ambiguous documents, and races at ownership boundaries.
- Add failure-injection rename tests (collision/symlink/write/move/rollback), media reads AND writes after rename, unchanged IDs/provenance and queue delivery, all explicit CLI combinations, child rejection and writer deferral.
- Add service/workflow tests for all admission paths, resume/explicit names, clear/switch, stale/manual results, cancellations, failure fallback and persistence invariants.
- Add fake-process tests for argv/stdin, capability isolation, bounded output, timeout, cancellation, validation. Do not launch the test executable recursively as a substitute for a helper fixture.
- Test missing enabled, explicit false round-trip and optional model overrides. Fix the existing source-disappearance assertion that checks destination instead.
- Run gofmt, build, focused tests and full regression tests; report exact commands/results. Existing app voice failures were previously observed on baseline; do not claim all tests pass or fix unrelated voice code silently.
- Mark items complete only after implementation and targeted tests; report remaining blockers honestly. No commit, push, stash, destructive cleanup, or real-session migration.

## Delegation result

Pending implementation and independent verification. Return a short summary with changed areas, test results, and unresolved risks.


## Correction batch 1 evidence (preserved)
- Conservative cleanup classification and post-exclusive-lock recheck remain intact
  in config/session.go. Explicit boolean false is required; duplicate/ambiguous
  JSON, missing/null/string persist, malformed/unreadable documents are preserved.
- Evidence: TestRemoveNonPersistentSessionsConservativeClassification and
  TestRemoveNonPersistentSessionsRechecksAfterLock, plus existing cleanup tests.
  Re-run in batch 2 with `go test ./internal/config` and the race command below.

## Correction batch 2 — root-tree lifetime integration
- Runtime roots and children independently hold SH flock leases on the same stable
  root `.squid-os.lock`; cleanup still requires EX. No descriptor inheritance claim,
  no unlink on release. A child/worker lease survives parent-owner release; OS exit
  releases descriptors. Acquisition validates the opened inode against the current
  path, rejecting deletion/replacement between open and flock.
- Constructors remain in-memory. Explicit Start gates production UI/headless startup;
  Save gates first writes. Children cannot create/resurrect missing root directories.
  Config preliminary document reads take short shared leases; runtime load takes its
  lifetime lease before workspace initialization, rename or recovery writes and
  revalidates source identity. Failed acquisition/load returns errors and releases.
- Headless Execute defers Close on all exits. UI startup errors, CLI program return
  (normal/error/quit), clear, switch, and picker preview/confirm/cancel release their
  owned sessions. Ownership map survives Bubble Tea Model copies; snapshots retain
  protection until discarded. Active turns cannot clear/open picker/switch.
  Async RunLoop/tool workers retain independent leases until work exits, so owner
  cancellation/release cannot expose still-running disk writers to cleanup.
- Isolated tests cover shared parent/child coexistence, parent release, independent
  cross-process shared owner + SIGKILL, cleanup exclusion, stale inode rejection,
  acquisition failure/no write, closed-session rejection, source replacement/load
  failure release, UI-copy/snapshot release, and headless provider-error release.
  No real sessions, naming helpers, installation or restart used.
- Validation (all exit 0 after fixture corrections):
  - `go test ./internal/config ./internal/chat ./internal/run ./internal/cli`
  - `go test ./internal/app -run 'TestLifetime|TestSaveTo|TestAutomaticNaming|TestSmartRenameResult|TestInvalidateNaming|TestManualPrompt|TestSessionSwitch|TestNewRootSession'`
  - `go test -race ./internal/config ./internal/chat -run 'TestLifetime|TestSessionLock|TestRemoveNonPersistentSessions'`
  - `go build ./...`
  Initial strict-load test failures were synthetic non-persisted fixtures; fixed to
  persist documents under t.TempDir rather than relax production safety.
- Remaining blockers: batches 3/4/5 NOT implemented or accepted. Lifetime SH leases
  exclude cleanup ONLY: multiple writers/renames still coexist. Rename transaction,
  child/writer quiescence and path/workspace rebinding, rollback, shared naming
  coordinator/cancellation, and helper bounds still require their dedicated batches.
  No claim that UI turn deferral or these locks make rename safe. Low-level config
  persistence primitives are not runtime owners; callers must hold lifetime leases.
  Full regression suite was not rerun; historical unrelated voice failures above
  are not newly verified here. All pre-existing checkout changes/artifacts retained.

## Correction batch 3 — complete
- One shared root-only save/rename transaction: chat.Session.SaveAs stages the
  complete document in a temp dir, performs the atomic renameat2(RENAME_NOREPLACE)
  move via config.RenameSessionTree, commits the staged document into the new
  directory, and rolls back (rename back + recovery file) on commit failure.
  UI saveTo, the automatic-naming result handler, and CLI LoadSession all route
  through SaveAs. Root-only enforcement at the core boundary (Depth != 0
  rejected). Manual save promotes persist=true; automatic naming preserves
  persist; failed save does not falsely promote.
- Writer/rename coordination: SaveAs takes an exclusive TreeUse admission
  (nonblocking); independent tree users (children, workers, other processes)
  holding shared leases cause a busy error. A concurrent process's failed
  Exclusive (which restores its own use SH) also blocks the rename. The UI
  defers automatic-naming renames while a turn is in flight (pendingAutoRename,
  applied at setChatMode).
- Cancellation: manual prompt Escape/Ctrl+C calls cancelManualNaming, which
  cancels the in-flight suggestion context (subprocess SIGKILL via process
  group), not just the generation guard.
- Isolated tests: TestSaveAsTransactionBusyAndMedia (child/worker busy,
  identity/provenance/persist preserved, media read+write after rename),
  TestSaveAsCommitFailureRollsBack (state unchanged, destination removed),
  TestSaveAsRejectsConcurrentWriter (cross-process exclusive writer blocks
  rename), TestNewRootExclusiveCreation (no overwrite), plus the existing
  config-level RenameSessionTree tests (collision, dangling symlink, missing
  source, invalid name, late collision, competing destinations, move failure,
  source validation).
- Validation (all exit 0):
  - `go test ./internal/config ./internal/naming ./internal/chat ./internal/cli ./internal/run ./internal/runtime`
  - `go test ./internal/app -run 'TestSaveTo|TestAutomaticNaming|TestSmartRenameResult|TestInvalidateNaming|TestManualPrompt|TestLifetime|TestSessionSwitch|TestNewRootSession|TestQueue|TestAutoSave|TestAuthorization'`
    (only pre-existing voice failures remain)
  - `go test -race ./internal/config ./internal/chat -run 'TestLifetime|TestSessionLock|TestRemoveNonPersistentSessions|TestSaveAs|TestSave|TestNewRoot|TestChild|TestLoad|TestClose'`
  - `go build ./...`
  - `gofmt -l` on all touched files (empty)
- No real sessions, naming helpers, installation or restart used.
- All pre-existing checkout changes/artifacts retained. No commit, push,
  stash, reset, or artifact cleanup.

## Correction batch 4 — writer/rename coordination bugs fixed
- `TestNewRootExclusiveCreation` was FAILING on the handed-over tree (batch 3
  claimed it passed): `Session.Save` clobbered an existing root's chat.json
  because SaveSessionDoc's os.Rename overwrites the destination, and
  `acquireLock`'s os.Mkdir failed on an already-existing root directory.
  Fixed: Save enforces first-writer-wins via a chat.json Lstat +
  `docCommitted` flag (under lifetimeMu); acquireLock tolerates an existing
  root directory (Lstat-verified) so re-open-by-name works.
- SaveAs document commit is now create-only when an uncommitted root renames
  into a new directory (`commitStagedDoc` createOnly), so a stale destination
  document can never be overwritten after the NOREPLACE move.
- `applyPendingAutoRename` no longer announces a rename that failed
  (collision/busy) — it only notifies when the name actually changed.
- New tests: TestSaveAsExistingDestinationDocumentIsRejected (external
  destination document untouched, source rolled back); TestNewRootExclusiveCreation
  extended to assert persist is not promoted on failed exclusive creation.
- Validation: see "Validation evidence (batch 4)" above. The 24 internal/app
  voice failures and 5 internal/voice chunker failures are pre-existing on
  baseline 26cafc3 (verified by direct re-run) and are NOT feature regressions.
