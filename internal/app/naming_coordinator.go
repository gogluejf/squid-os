package app

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/chat"
	"squid-os/internal/config"
	"squid-os/internal/log"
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
// Session.Append, which routes here. There are no per-transport naming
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
	// collection. This must always reference the CURRENT session, not a stale one.
	sessionProvider func() *chat.Session
	// suggest is the name-generation function. Defaults to suggestName
	// (naming.SuggestSessionName); tests may replace it with a deterministic
	// fake. Read on the UI goroutine at fire time; the worker goroutine
	// captures it into a local before running.
	suggest func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error)
	
	// currentSession is updated whenever the session changes to avoid stale captures.
	currentSession *chat.Session
}

// NewNamingCoordinator creates the coordinator bound to the owning Model.
func NewNamingCoordinator(m *Model) *NamingCoordinator {
	return &NamingCoordinator{
		settingsProvider:  func() config.SmartRenameConfig { return m.settings.SmartRename },
		inferenceProvider: m.namingResolveInference,
		sessionProvider:   func() *chat.Session { return m.session.Session },
		suggest:           suggestName,
	}
}

// SetCurrentSession updates the coordinator's reference to the current session.
// This must be called after any session switch to ensure the coordinator doesn't
// use stale session data from a previous session.
func (c *NamingCoordinator) SetCurrentSession(s *chat.Session) {
	c.currentSession = s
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
// admission hook, called from Session.Append so keyboard, socket and
// queued-input paths all converge on it. No-op when smart rename is disabled,
// the session is not an auto-named new interactive root, or the attempt was
// already made. The result is posted via push and applied by the UI adapter.
func (c *NamingCoordinator) Automatic() {
	c.automatic(c.currentSession)
}

func (c *NamingCoordinator) automatic(s *chat.Session) {
	settings := c.settingsProvider()
	if !settings.Enabled {
		log.LogSmartRename("skip", "reason=disabled")
		return
	}
	// Only root sessions may be automatically named; children are never.
	if s == nil || s.Doc.Identity.Depth != 0 {
		log.LogSmartRename("skip", "reason=no_session_or_child")
		return
	}
	// Only fire when the session still has the generated default (timestamp)
	// name. An explicitly supplied name (via --save-name or a manual save) is
	// preserved and not replaced; resumed sessions are not eligible.
	log.LogSmartRename("session", "session_id=%s eligible=%t messages=%d", s.Doc.Identity.ID, s.AutoNameEligible, len(s.Doc.Messages))
	if !s.AutoNameEligible {
		log.LogSmartRename("skip", "reason=ineligible session_id=%s", s.Doc.Identity.ID)
		return
	}
	if c.automaticAttempted {
		log.LogSmartRename("skip", "reason=already_attempted session_id=%s", s.Doc.Identity.ID)
		return
	}
	userMessages := c.collectUserMessages(s)
	if len(userMessages) == 0 {
		log.LogSmartRename("skip", "reason=no_user_messages session_id=%s", s.Doc.Identity.ID)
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
		log.LogSmartRename("skip", "reason=result_channel_unwired session_id=%s", s.Doc.Identity.ID)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	push, suggest := c.push, c.suggest
	go func() {
		defer cancel()
		log.LogSmartRename("start", "mode=automatic session_id=%s generation=%d provider=%s model=%s user_messages=%d", sessionID, gen, inf.Provider, inf.Model, len(userMessages))
		started := time.Now()
		name, err := suggest(ctx, inf, userMessages)
		log.LogSmartRename("result", "mode=automatic session_id=%s generation=%d duration=%s suggestion=%q error=%v", sessionID, gen, time.Since(started), name, err)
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
// into Session.Append so every interactive admission path (keyboard,
// socket, queued boundary) triggers it exactly once per eligible session.
// The session is passed explicitly so the coordinator always uses the session
// that fired the callback, not a captured Model copy.
func (c *NamingCoordinator) OnUserMessage(s *chat.Session) {
	log.LogSmartRename("user_message", "generation=%d session_id=%s", c.automaticGeneration, s.Doc.Identity.ID)
	c.automatic(s)
}

// CancelManualNaming terminates the in-flight manual suggestion subprocess
// (if any). Called on prompt cancel (Escape / Ctrl+C) so cancellation is
// immediate, not bounded only by the suggestion's wall-clock timeout.
func (c *NamingCoordinator) CancelManualNaming() {
	if c.manualCancel != nil {
		log.LogSmartRename("cancel", "mode=manual")
		c.manualCancel()
		c.manualCancel = nil
	}
}

// Invalidate clears the naming lifecycle state. Called on session switch,
// clear, or quit so a stale result from the previous session can never apply.
func (c *NamingCoordinator) Invalidate() {
	log.LogSmartRename("invalidate", "generation=%d", c.automaticGeneration)
	c.automaticAttempted = false
	c.automaticGeneration++
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if c.manualCancel != nil {
		log.LogSmartRename("cancel", "mode=manual")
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
	log.LogSmartRename("check", "generation=%d", c.automaticGeneration)
	settings := c.settingsProvider()
	if !settings.Enabled {
		log.LogSmartRename("skip", "reason=disabled")
		return
	}
	s := c.currentSession
	if s == nil {
		log.LogSmartRename("skip", "reason=no_session mode=manual")
		return
	}
	userMessages := c.collectUserMessages(s)
	if len(userMessages) == 0 {
		log.LogSmartRename("skip", "reason=no_user_messages session_id=%s", s.Doc.Identity.ID)
		return
	}
	inf := c.inferenceProvider()
	if inf.Provider == "" || inf.Model == "" {
		log.LogSmartRename("skip", "reason=missing_inference session_id=%s", sessionID)
		return
	}
	if c.push == nil {
		log.LogSmartRename("skip", "reason=result_channel_unwired session_id=%s", s.Doc.Identity.ID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	c.manualCancel = cancel
	push, suggest := c.push, c.suggest
	go func() {
		defer cancel()
		log.LogSmartRename("start", "mode=manual session_id=%s generation=%d provider=%s model=%s user_messages=%d", sessionID, gen, inf.Provider, inf.Model, len(userMessages))
		started := time.Now()
		suggestion, err := suggest(ctx, inf, userMessages)
		log.LogSmartRename("result", "mode=manual session_id=%s generation=%d duration=%s suggestion=%q error=%v", sessionID, gen, time.Since(started), suggestion, err)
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
func (c *NamingCoordinator) collectUserMessages(s *chat.Session) []string {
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
