package app

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/config"
	"squid-os/internal/naming"
)

// suggestName is the default function used to generate a session name from
// user messages. It defaults to naming.SuggestSessionName. Tests install a
// deterministic fake per-test via NamingCoordinator.SetSuggest, so this
// package-level variable is only the production default (no cross-test
// global mutation).
var suggestName = naming.SuggestSessionName

// NamingCoordinator is the application-level session naming service. It owns
// the naming lifecycle OUTSIDE the Bubble Tea UI:
//
//   - eligibility (automatic naming fires once per new root session with an
//     auto-generated timestamp name, and never on resume or for explicit
//     names — chat.Session.AutoNameEligible carries the flag)
//   - request generations (so stale results and obsolete work are discarded)
//   - cancellation of in-flight generation work (session switch, clear, quit,
//     manual prompt cancel)
//   - first-real-user-message capture (OnUserMessage)
//
// The coordinator is the single owner of the shared user-message admission
// hook: every interactive admission path (keyboard Enter, socket delivery,
// queued-input boundary drain) appends its user message through
// UISession.AppendUser, which routes here. There are no per-transport naming
// triggers — the UI never calls OnUserMessage directly.
//
// The TUI Model holds no naming policy: it is the async display/cancel/result
// adapter that forwards lifecycle events (invalidate, manual-cancel) and
// applies results through Update. All coordinator state is written only on
// the UI (Bubble Tea update) goroutine; the background generation goroutine
// only calls the pure naming function and posts a result message.
type NamingCoordinator struct {
	// push posts results into the Bubble Tea loop (program.Send). Nil = no-op.
	push func(tea.Msg)

	// Automatic naming.
	cancel              context.CancelFunc
	manualCancel        context.CancelFunc
	automaticAttempted  bool
	automaticGeneration int64

	// settingsProvider is the source of the smart-rename settings, bound to
	// the owning Model at construction.
	settingsProvider func() config.SmartRenameConfig
	// inferenceProvider returns the session's effective inference config.
	inferenceProvider func() config.InferenceConfig
	// sessionProvider returns the live session for eligibility and message
	// collection.
	sessionProvider func() *UISession
	// suggest is the name-generation function. Defaults to suggestName
	// (naming.SuggestSessionName); tests may replace it with a deterministic
	// fake. Read on the UI goroutine at fire time; the worker goroutine
	// captures it into a local before running.
	suggest func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error)
}

// NewNamingCoordinator creates the coordinator bound to the owning Model.
func NewNamingCoordinator(m *Model) *NamingCoordinator {
	return &NamingCoordinator{
		settingsProvider:  func() config.SmartRenameConfig { return m.settings.SmartRename },
		inferenceProvider: m.namingResolveInference,
		sessionProvider:   func() *UISession { return m.session },
		suggest:           suggestName,
	}
}

// SetSuggest replaces the name-generation function (test seam). It is written
// only on the UI goroutine before any fire, so no lock is needed.
func (c *NamingCoordinator) SetSuggest(fn func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error)) {
	c.suggest = fn
}

// SetPush wires the program.Send channel. Called once from WireVoiceSpeaking
// after the tea program exists; nil push means results are dropped (no-op).
func (c *NamingCoordinator) SetPush(push func(tea.Msg)) {
	c.push = push
}

// Push returns the configured result-posting function (nil when unwired).
func (c *NamingCoordinator) Push() func(tea.Msg) { return c.push }

// AutomaticGeneration exposes the automatic-request generation for result
// guarding in the UI adapter.
func (c *NamingCoordinator) AutomaticGeneration() int64 { return c.automaticGeneration }

// ManualCancel returns the in-flight manual suggestion cancel (nil when none).
func (c *NamingCoordinator) ManualCancel() context.CancelFunc { return c.manualCancel }

// SetManualCancel registers the in-flight manual suggestion cancel.
func (c *NamingCoordinator) SetManualCancel(cancel context.CancelFunc) {
	c.manualCancel = cancel
}

// Automatic fires the first-real-user-message capture. It is the ONE shared
// admission hook, called from UISession.AppendUser so keyboard, socket and
// queued-input paths all converge on it. No-op when smart rename is disabled,
// the session is not an auto-named new interactive root, or the attempt was
// already made. The result is posted via push and applied by the UI adapter.
func (c *NamingCoordinator) Automatic() {
	settings := c.settingsProvider()
	if !settings.Enabled {
		return
	}
	s := c.sessionProvider()
	// Only root sessions may be automatically named; children are never.
	if s == nil || s.Doc.Identity.Depth != 0 {
		return
	}
	// Only fire when the session still has the generated default (timestamp)
	// name. An explicitly supplied name (via --save-name or a manual save) is
	// preserved and not replaced; resumed sessions are not eligible.
	if !s.AutoNameEligible {
		return
	}
	if c.automaticAttempted {
		return
	}
	userMessages := c.collectUserMessages(s)
	if len(userMessages) == 0 {
		// No real user message yet: do not mark attempted, so the next
		// admission can retry.
		return
	}
	c.automaticAttempted = true
	c.automaticGeneration++
	gen := c.automaticGeneration
	sessionID := s.Doc.Identity.ID
	originalName := s.Doc.Config.Name
	inf := c.inferenceProvider()
	if c.push == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	push, suggest := c.push, c.suggest
	go func() {
		defer cancel()
		name, err := suggest(ctx, inf, userMessages)
		// program.Send may block on Tea's unbuffered event channel. Keep it
		// on this worker, never on the UI goroutine; program exit releases it.
		push(smartRenameResultMsg{
			sessionID:    sessionID,
			originalName: originalName,
			generation:   gen,
			name:         name,
			err:          err,
		})
	}()
}

// OnUserMessage is the centralized first-user-message capture. It is wired
// into UISession.AppendUser so every interactive admission path (keyboard,
// socket, queued boundary) triggers it exactly once per eligible session.
func (c *NamingCoordinator) OnUserMessage() {
	c.Automatic()
}

// CancelManualNaming terminates the in-flight manual suggestion subprocess
// (if any). Called on prompt cancel (Escape / Ctrl+C) so cancellation is
// immediate, not bounded only by the suggestion's wall-clock timeout.
func (c *NamingCoordinator) CancelManualNaming() {
	if c.manualCancel != nil {
		c.manualCancel()
		c.manualCancel = nil
	}
}

// Invalidate clears the naming lifecycle state. Called on session switch,
// clear, or quit so a stale result from the previous session can never apply.
func (c *NamingCoordinator) Invalidate() {
	c.automaticAttempted = false
	c.automaticGeneration++
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if c.manualCancel != nil {
		c.manualCancel()
		c.manualCancel = nil
	}
}

// RequestManual starts a fresh manual Save/Rename suggestion in the
// background (workflow 2). It bumps the automatic generation so a stale
// automatic result cannot apply, registers the cancel for prompt cancellation,
// and posts the result via push. No-op when there are no user messages or the
// resolved inference has no provider/model.
func (c *NamingCoordinator) RequestManual(gen int64, sessionID string) {
	settings := c.settingsProvider()
	if !settings.Enabled {
		return
	}
	s := c.sessionProvider()
	if s == nil {
		return
	}
	userMessages := c.collectUserMessages(s)
	if len(userMessages) == 0 {
		return
	}
	inf := c.inferenceProvider()
	if inf.Provider == "" || inf.Model == "" {
		return
	}
	if c.push == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	c.manualCancel = cancel
	push, suggest := c.push, c.suggest
	go func() {
		defer cancel()
		suggestion, err := suggest(ctx, inf, userMessages)
		push(manualNamingResultMsg{
			generation: gen,
			sessionID:  sessionID,
			value:      suggestion,
			err:        err,
		})
	}()
}

// namingResolveInference returns the session's effective inference config with
// the optional smart-rename provider/model overrides applied in one place. The
// parent conversation's inference is never changed — a copy is returned.
func (m *Model) namingResolveInference() config.InferenceConfig {
	inf := m.session.EffectiveInference()
	if m.settings.SmartRename.Provider != "" {
		inf.Provider = m.settings.SmartRename.Provider
	}
	if m.settings.SmartRename.Model != "" {
		inf.Model = m.settings.SmartRename.Model
	}
	return inf
}

// collectUserMessages returns all real user-message texts in chronological
// order, excluding system, assistant, tool output, and synthetic/internal
// messages. Both automatic and manual naming use this so they see the same
// conversation content.
func (c *NamingCoordinator) collectUserMessages(s *UISession) []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, msg := range s.Doc.Messages {
		if msg.Role == config.RoleUser {
			out = append(out, msg.Text)
		}
	}
	return out
}
