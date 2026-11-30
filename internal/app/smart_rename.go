package app

// smart_rename.go is the TUI display/cancel/result-application ADAPTER for the
// naming lifecycle. The lifecycle itself (eligibility, generations, request
// capture, cancellation) lives in NamingCoordinator
// (internal/app/naming_coordinator.go), which is owned by the application,
// not the UI. This file contains only Bubble Tea state that the coordinator
// does not own:
//
//   - the deferred automatic-naming rename (pendingAutoRename), applied at
//     the turn boundary so a tree is never moved underneath active writers
//   - the manual prompt's in-flight suggestion context (manualCancel), which
//     the prompt's Escape/Ctrl+C cancels
//
// The coordinator's Automatic() is reached only through the shared
// user-message admission hook (UISession.AppendUser → NamingCoordinator.
// OnUserMessage), so keyboard, socket and queued-input admission paths all
// converge on it without per-transport naming triggers.
