package app

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/chat"
	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
)

// newNamingTestModel builds a Model with a root session and a wired naming
// coordinator, suitable for driving the automatic/manual naming workflow.
// The coordinator is bound to the model and the shared admission hook
// (Session.Append) is wired so all three input paths converge on it.
func newNamingTestModel(t *testing.T, name string, persist bool) Model {
	t.Helper()
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	cfg := config.SessionConfig{Name: name, Persist: persist, AutoNameEligible: name == "2026-11-30_10-17-19"}
	ta := textarea.New()
	ta.SetHeight(2)
	ta.MaxHeight = 20
	ta.Focus()
	m := Model{
		textarea: ta,
		paths:    paths,
		width:    80,
		height:   24,
		session:  NewRootUISession(cfg, paths, runtimeconfig.Catalog{}),
	}
	m.settings.SmartRename.Enabled = true
	m.naming = NewNamingCoordinator(&m)
	// Wire the shared admission hook so Append triggers the coordinator.
	m.session.naming = m.naming
	m.session.SetUserMessageCallback(func(s *chat.Session) {
		m.naming.OnUserMessage(s)
	})
	return m
}

// pushCapture wires the naming coordinator to push into a buffered channel
// that the test drains. The channel is buffered so the async goroutine never
// blocks.
func pushCapture(m *Model, ch chan tea.Msg) {
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })
}

// fakeSuggestName installs a deterministic fake on the model's naming
// coordinator for the duration of the test. It does not mutate any global;
// each test model has its own coordinator.
func fakeSuggestName(t *testing.T, m *Model, name string) {
	t.Helper()
	m.naming.SetSuggest(func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
		return name, nil
	})
}

// waitForAutoResult drains the push channel for a smartRenameResultMsg with a
// timeout, failing the test if none arrives.
func waitForAutoResult(t *testing.T, ch chan tea.Msg) smartRenameResultMsg {
	t.Helper()
	select {
	case msg := <-ch:
		return msg.(smartRenameResultMsg)
	case <-time.After(2 * time.Second):
		t.Fatal("no automatic naming result pushed")
		return smartRenameResultMsg{}
	}
}

// assertNoAutoResult asserts that no automatic naming result arrives within a
// short window.
func assertNoAutoResult(t *testing.T, ch chan tea.Msg) {
	t.Helper()
	select {
	case msg := <-ch:
		t.Fatalf("unexpected automatic naming result: %+v", msg)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestAutomaticNamingFiresOnceOnFirstMessage verifies that automatic naming
// fires exactly once for a new root session with an auto-generated name after
// the first user message, and not on subsequent messages. Driven through the
// shared admission hook (Append), not a per-transport trigger.
func TestAutomaticNamingFiresOnceOnFirstMessage(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)

	// First user message → automatic naming fires (via Append hook).
	m.session.Append(chat.NewUserMessage("msg_1", "hello there"))
	waitForAutoResult(t, ch)

	// Second user message → no second fire.
	m.session.Append(chat.NewUserMessage("msg_2", "second message"))
	assertNoAutoResult(t, ch)
}

// TestAutomaticNamingSkipsExplicitName verifies that a session with an explicit
// (non-timestamp) name does not get automatic naming.
func TestAutomaticNamingSkipsExplicitName(t *testing.T) {
	m := newNamingTestModel(t, "my explicit name", true)
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)

	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	assertNoAutoResult(t, ch)
}

// TestAutomaticNamingSkipsChild verifies that child sessions never get
// automatic naming.
func TestAutomaticNamingSkipsChild(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	cfg := config.SessionConfig{Name: "2026-11-30_10-17-19", Persist: true}
	m := Model{
		paths:  paths,
		width:  80,
		height: 24,
		session: &UISession{Session: chat.NewChildSession(
			cfg,
			config.SessionIdentity{ID: "c", ParentID: "r", RootID: "r", Depth: 1},
			config.RootSessionDir(paths, "root"), paths, runtimeconfig.Catalog{},
		)},
	}
	m.settings.SmartRename.Enabled = true
	m.naming = NewNamingCoordinator(&m)
	m.session.naming = m.naming
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)

	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	assertNoAutoResult(t, ch)
}

// TestAutomaticNamingDisabledSkips verifies that when smart rename is disabled,
// no naming is fired.
func TestAutomaticNamingDisabledSkips(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	m.settings.SmartRename.Enabled = false
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	var calls int64
	m.naming.SetSuggest(func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
		atomic.AddInt64(&calls, 1)
		return "suggested name", nil
	})

	// Drive the coordinator DIRECTLY (bypassing the Append hook): with
	// smart rename disabled, Automatic() must be a no-op — no suggestion
	// call, no result pushed. (The hook itself is also gated on eligibility;
	// this isolates the disabled-settings guard.)
	m.naming.Automatic()
	assertNoAutoResult(t, ch)
	if got := atomic.LoadInt64(&calls); got != 0 {
		t.Fatalf("disabled: naming fired %d times, want 0", got)
	}
}

// TestSmartRenameResultApplied verifies that a valid automatic naming result is
// applied via saveTo (renaming the session) when generation/session/name match.
func TestSmartRenameResultApplied(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", false)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)
	res.name = "suggested name"

	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "suggested name" {
		t.Fatalf("session name = %q, want %q", um.session.Doc.Config.Name, "suggested name")
	}
	// persist=false must be preserved (automatic naming does not promote).
	if um.session.Doc.Config.Persist {
		t.Fatal("automatic naming must not promote persist")
	}
}

// TestSmartRenameResultStaleDiscarded verifies that a stale result (generation
// mismatch) is discarded and does not rename.
func TestSmartRenameResultStaleDiscarded(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)
	res.name = "suggested name"
	// Bump the generation so the result is stale.
	m.naming.Invalidate()

	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "2026-11-30_10-17-19" {
		t.Fatalf("stale result should not rename; name = %q", um.session.Doc.Config.Name)
	}
}

// TestSmartRenameResultWrongSessionDiscarded verifies that a result for a
// different session ID is discarded.
func TestSmartRenameResultWrongSessionDiscarded(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)
	res.name = "suggested name"
	res.sessionID = "different-session-id"

	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "2026-11-30_10-17-19" {
		t.Fatalf("wrong-session result should not rename; name = %q", um.session.Doc.Config.Name)
	}
}

// TestSmartRenameResultManuallyRenamedDiscarded verifies that if the session was
// manually renamed (name changed) before the result arrives, the result is
// discarded (originalName no longer matches).
func TestSmartRenameResultManuallyRenamedDiscarded(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)
	res.name = "suggested name"
	// Manually rename the session before the result arrives.
	m.session.Doc.Config.Name = "manually renamed"

	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "manually renamed" {
		t.Fatalf("manually renamed session should not be overwritten; name = %q", um.session.Doc.Config.Name)
	}
}

// TestSmartRenameResultBusyDefersRename verifies that a result arriving while
// a turn is in flight is not applied immediately: the tree must never be moved
// underneath active writers. It is deferred and applied at the next turn
// boundary (setChatMode) if still valid.
func TestSmartRenameResultBusyDefersRename(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)

	// A turn is in flight: the rename must be deferred, not applied.
	m.mode = ModeStreaming
	m.turnActive = true
	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "2026-11-30_10-17-19" {
		t.Fatalf("busy rename applied immediately; name = %q", um.session.Doc.Config.Name)
	}
	if um.pendingAutoRename == nil {
		t.Fatal("busy rename not deferred for the turn boundary")
	}

	// The turn becomes quiescent: the deferred rename is applied.
	(&um).setChatMode()
	if um.session.Doc.Config.Name != "suggested name" {
		t.Fatalf("deferred rename not applied at turn boundary; name = %q", um.session.Doc.Config.Name)
	}
	if um.pendingAutoRename != nil {
		t.Fatal("pending rename retained after application")
	}
}

// TestAutomaticNamingBusyDefersUntilTurnBoundary verifies the end-to-end
// keyboard admission path: the first user message fires automatic naming while
// the turn is in flight, the in-flight result is deferred (never moves the
// tree under active writers), and the deferred rename is applied at the next
// turn boundary (setChatMode).
func TestAutomaticNamingBusyDefersUntilTurnBoundary(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	m.session.Doc.Config.Inference = config.InferenceConfig{Provider: "openai", Model: "gpt-4o"}
	m.endpoints = config.EndpointsConfig{Providers: []config.ProviderSettings{{
		Name:        "openai",
		Credentials: &config.ProviderCreds{ActiveAuthMethod: config.AuthAPIKey, APIKey: "test-key"},
	}}}
	fakeSuggestName(t, &m, "suggested name")
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)

	prev := startStreamStub
	startStreamStub = func(*Model) tea.Cmd { return nil }
	t.Cleanup(func() { startStreamStub = prev })

	// First user message: admission fires automatic naming, then the turn
	// starts (turnActive=true, ModeStreaming).
	m.textarea.SetValue("hello there")
	updated, _ := m.handleKey(keyEnter())
	m = asModel(updated)
	if !m.turnActive {
		t.Fatalf("turn not active after sendMessage: %s", m.notification.Message)
	}

	res := waitForAutoResult(t, ch)

	// Result arrives while the turn is in flight: deferred, not applied.
	updated, _ = m.Update(res)
	m = asModel(updated)
	if m.session.Doc.Config.Name != "2026-11-30_10-17-19" {
		t.Fatalf("busy rename applied immediately; name = %q", m.session.Doc.Config.Name)
	}
	if m.pendingAutoRename == nil {
		t.Fatal("in-flight rename not deferred")
	}

	// Turn becomes quiescent: the deferred rename is applied.
	m.setChatMode()
	if m.session.Doc.Config.Name != "suggested name" {
		t.Fatalf("deferred rename not applied at turn boundary; name = %q", m.session.Doc.Config.Name)
	}
}

// TestInvalidateNamingOnSwitch clears automatic-naming state so a stale result
// from the old session cannot apply to the new one.
func TestInvalidateNamingOnSwitch(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	pushCapture(&m, ch)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)

	// Switch session → invalidate naming.
	m.naming.Invalidate()
	// The stale result must now be discarded (generation bumped).
	updated, _ := m.Update(res)
	um := updated.(Model)
	if um.session.Doc.Config.Name != "2026-11-30_10-17-19" {
		t.Fatalf("stale result after switch should not rename; name = %q", um.session.Doc.Config.Name)
	}
}

// TestManualPromptConfirmSavesAndPromotes verifies that confirming the manual
// save prompt saves the session and promotes persist=true.
func TestManualPromptConfirmSavesAndPromotes(t *testing.T) {
	m := newNamingTestModel(t, "current name", false)
	m.settings.SmartRename.Enabled = false

	updated, _ := m.openSaveSessionPrompt()
	um := updated
	prompt := um.activePrompt
	if prompt == nil {
		t.Fatal("activePrompt is nil after openSaveSessionPrompt")
	}
	if prompt.Value != "current name" {
		t.Fatalf("prompt value = %q, want current name", prompt.Value)
	}
	if prompt.Title != "Save Session" {
		t.Fatalf("prompt title = %q, want Save Session", prompt.Title)
	}

	// Confirm with the current name. The OnConfirm callback runs saveTo with
	// promotePersist=true, which must set persist=true.
	_ = prompt.OnConfirm(prompt.Value, &um)
	if !um.session.Doc.Config.Persist {
		t.Fatal("confirming a save must promote persist=true")
	}
}

// TestManualPromptCancelHasNoSideEffects verifies that cancelling the manual
// save prompt performs no rename and does not change persistence.
func TestManualPromptCancelHasNoSideEffects(t *testing.T) {
	m := newNamingTestModel(t, "current name", false)
	m.settings.SmartRename.Enabled = false
	originalPersist := m.session.Doc.Config.Persist
	originalName := m.session.Doc.Config.Name

	updated, _ := m.openSaveSessionPrompt()
	um := updated
	// Cancel through the prompt's OnCancel.
	_ = um.activePrompt.OnCancel(&um)

	if m.session.Doc.Config.Persist != originalPersist {
		t.Fatalf("cancel changed persist to %v", m.session.Doc.Config.Persist)
	}
	if m.session.Doc.Config.Name != originalName {
		t.Fatalf("cancel changed name to %q", m.session.Doc.Config.Name)
	}
}

// TestManualPromptStaleResultDoesNotOverwriteManualInput verifies that a
// late suggestion result does not overwrite a value the user has already edited.
func TestManualPromptStaleResultDoesNotOverwriteManualInput(t *testing.T) {
	m := newNamingTestModel(t, "current name", false)
	m.settings.SmartRename.Enabled = false // no async suggestion

	updated, _ := m.openSaveSessionPrompt()
	um := updated
	prompt := um.activePrompt
	if prompt == nil {
		t.Fatal("activePrompt is nil")
	}
	// User edits the value (value no longer equals the current name).
	prompt.Value = "user edited"

	// A late suggestion result for the same generation/session arrives.
	// It must NOT overwrite the user's edit.
	_, _ = um.Update(manualNamingResultMsg{
		generation: um.activePromptGeneration,
		sessionID:  um.session.Doc.Identity.ID,
		value:      "suggested name",
		err:        nil,
	})
	if prompt.Value != "user edited" {
		t.Fatalf("late result overwrote user input: %q", prompt.Value)
	}
}

// TestManualPromptResultAppliedWhenUnedited verifies that a suggestion result
// applies when the user has not edited the value.
func TestManualPromptResultAppliedWhenUnedited(t *testing.T) {
	m := newNamingTestModel(t, "current name", false)
	m.settings.SmartRename.Enabled = false

	updated, _ := m.openSaveSessionPrompt()
	um := updated
	prompt := um.activePrompt
	if prompt == nil {
		t.Fatal("activePrompt is nil")
	}
	if prompt.Value != "current name" {
		t.Fatalf("prompt value should be current name, got %q", prompt.Value)
	}

	_, _ = um.Update(manualNamingResultMsg{
		generation: um.activePromptGeneration,
		sessionID:  um.session.Doc.Identity.ID,
		value:      "suggested name",
		err:        nil,
	})
	if prompt.Value != "suggested name" {
		t.Fatalf("suggestion should apply to unedited value; got %q", prompt.Value)
	}
}

// TestManualPromptCancelCancelsInFlightSuggestion verifies that cancelling the
// prompt (Escape / Ctrl+C) actually cancels the in-flight suggestion context,
// not just its generation guard. The fake suggestion observes ctx.Done.
func TestManualPromptCancelCancelsInFlightSuggestion(t *testing.T) {
	m := newNamingTestModel(t, "current name", false)
	m.session.Doc.Config.Inference = config.InferenceConfig{Provider: "openai", Model: "gpt-4o"}
	m.settings.SmartRename.Enabled = true
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))

	var observed context.Context
	started := make(chan struct{})
	m.naming.SetSuggest(func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
		observed = ctx
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})

	// The suggestion goroutine pushes via the coordinator's push. Wire it to a
	// buffered channel so the goroutine never blocks on program.Send.
	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	updated, _ := m.openSaveSessionPrompt()
	um := updated
	if m.naming.ManualCancel() == nil {
		t.Fatal("manual suggestion context not tracked for cancellation")
	}
	// Wait for the suggestion to actually start.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("suggestion never started")
	}
	// Cancel through the prompt's OnCancel (Escape / Ctrl+C).
	_ = um.activePrompt.OnCancel(&um)

	select {
	case <-observed.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight suggestion context was not cancelled on prompt cancel")
	}
	// Cancel performs no rename and does not change persistence.
	if um.session.Doc.Config.Persist {
		t.Fatal("cancel promoted persist")
	}
	if um.session.Doc.Config.Name != "current name" {
		t.Fatalf("cancel changed name to %q", um.session.Doc.Config.Name)
	}
}
