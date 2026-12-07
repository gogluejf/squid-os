package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/chat"
	"squid-os/internal/config"
	"squid-os/internal/inputqueue"
	"squid-os/internal/localinput"
	runtimeconfig "squid-os/internal/runtime"
)

// namingPathTestModel builds a Model whose session is a NEW eligible
// interactive root (timestamp name, GeneratedName=true) with a wired naming
// coordinator and a shared admission hook. The provider is configured so the
// send paths (sendMessage / sendLocalSocketMessage) are not blocked. The
// startStreamStub is installed so no real provider stream is started.
func namingPathTestModel(t *testing.T) Model {
	t.Helper()
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	cfg := config.SessionConfig{
		Name:          "2026-11-30_10-17-19",
		Persist:       true,
		AutoNameEligible: true,
		Inference:     config.InferenceConfig{Provider: "openai", Model: "gpt-4o"},
	}
	sess := NewRootUISession(cfg, paths, runtimeconfig.Catalog{})
	m := Model{
		textarea:    namingTestTextarea(),
		paths:       paths,
		width:       80,
		height:      24,
		session:     sess,
		endpoints:   config.EndpointsConfig{Providers: []config.ProviderSettings{{Name: "openai", Credentials: &config.ProviderCreds{ActiveAuthMethod: config.AuthAPIKey, APIKey: "test-key"}}}},
		submissions: NewSubmissionCoordinator(filepath.Join(root, "queue")),
		voiceWiring: &voiceWiringState{},
	}
	t.Cleanup(m.submissions.Close)
	m.settings.SmartRename.Enabled = true
	m.naming = NewNamingCoordinator(&m)
	sess.naming = m.naming
	sess.SetUserMessageCallback(func(s *chat.Session) {
		m.naming.OnUserMessage(s)
	})
	withStartStreamStub(t)
	return m
}

func namingTestTextarea() (ta textarea.Model) {
	ta = textarea.New()
	ta.SetHeight(2)
	ta.MaxHeight = 20
	ta.Focus()
	return ta
}

// TestNamingTriggersExactlyOnceAcrossAllPaths drives all three input
// transports (keyboard Enter, socket idle delivery, queued boundary drain)
// and proves the shared admission hook (Session.Append →
// NamingCoordinator.OnUserMessage) fires automatic naming EXACTLY ONCE: on
// the first user message, regardless of which transport delivered it, and
// never again. This is the centralized common message trigger: there are no
// per-transport naming hooks.
func TestNamingTriggersExactlyOnceAcrossAllPaths(t *testing.T) {
	m := namingPathTestModel(t)
	var calls int64
	m.naming.SetSuggest(func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
		atomic.AddInt64(&calls, 1)
		return "suggested name", nil
	})

	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	// 1. KEYBOARD: first user message via idle Enter → exactly one fire.
	m.textarea.SetValue("hello keyboard")
	updated, _ := m.handleKey(keyEnter())
	m = asModel(updated)
	if !m.turnActive {
		t.Fatalf("keyboard path: turn not active: %s", m.notification.Message)
	}
	waitForAutoResult(t, ch)
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("keyboard path: naming fired %d times, want 1", got)
	}

	// 2. SOCKET: a second user message via idle socket delivery must NOT
	// re-fire (attempted already). The socket path appends through the same
	// Append hook.
	m2, _ := m.Update(localSocketMsg{requestID: reqIDFor(1), sessionID: m.liveSessionID(), text: "hello socket", source: "socket"})
	m = asModel(m2)
	assertNoAutoResult(t, ch)
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("socket path: naming fired %d times total, want 1", got)
	}

	// 3. QUEUED: a third user message via boundary drain must NOT re-fire.
	// Admit a step-boundary entry, then drain it at a ToolEventDone boundary
	// (the production drain site).
	updated, _ = m.Update(localAdmissionMsg{
		req:   inputqueue.AdmissionRequest{RequestID: reqIDFor(2), SessionID: m.liveSessionID(), Source: "keyboard", Text: "hello queued", Boundary: inputqueue.BoundaryStep},
		reply: make(chan localinput.ReceiptInfo, 1),
	})
	m = asModel(updated)
	// The admission is busy (turn active) so it parks in the queue. Drain at
	// the safe boundary.
	updated, _ = m.handleToolEvent(chat.ToolEvent{Type: chat.ToolEventDone})
	m = asModel(updated)
	assertNoAutoResult(t, ch)
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("queued path: naming fired %d times total, want 1", got)
	}
}

// TestNamingSocketPathFiresOnFirstMessage verifies that when the SOCKET is the
// first transport (no prior keyboard message), the shared hook fires automatic
// naming exactly once. This proves the socket path is not a second, separate
// trigger — it converges on the same coordinator state.
func TestNamingSocketPathFiresOnFirstMessage(t *testing.T) {
	m := namingPathTestModel(t)
	fakeSuggestName(t, &m, "suggested name")
	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	// Socket idle delivery is the FIRST user message.
	updated, _ := m.Update(localSocketMsg{requestID: reqIDFor(1), sessionID: m.liveSessionID(), text: "first socket", source: "socket"})
	m = asModel(updated)
	waitForAutoResult(t, ch)

	// A second socket message must not re-fire.
	updated, _ = m.Update(localSocketMsg{requestID: reqIDFor(2), sessionID: m.liveSessionID(), text: "second socket", source: "socket"})
	m = asModel(updated)
	assertNoAutoResult(t, ch)
}

// TestNamingQueuedPathFiresOnFirstMessage verifies that when a QUEUED boundary
// drain is the first user message, the shared hook fires automatic naming
// exactly once.
func TestNamingQueuedPathFiresOnFirstMessage(t *testing.T) {
	m := namingPathTestModel(t)
	fakeSuggestName(t, &m, "suggested name")
	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	// Admit a step-boundary entry (busy, so it parks), then drain at the
	// ToolEventDone boundary — the first user message is the drained entry.
	updated, _ := m.Update(localAdmissionMsg{
		req:   inputqueue.AdmissionRequest{RequestID: reqIDFor(1), SessionID: m.liveSessionID(), Source: "keyboard", Text: "first queued", Boundary: inputqueue.BoundaryStep},
		reply: make(chan localinput.ReceiptInfo, 1),
	})
	m = asModel(updated)
	updated, _ = m.handleToolEvent(chat.ToolEvent{Type: chat.ToolEventDone})
	m = asModel(updated)
	waitForAutoResult(t, ch)

	// A second drained entry must not re-fire.
	updated, _ = m.Update(localAdmissionMsg{
		req:   inputqueue.AdmissionRequest{RequestID: reqIDFor(2), SessionID: m.liveSessionID(), Source: "keyboard", Text: "second queued", Boundary: inputqueue.BoundaryStep},
		reply: make(chan localinput.ReceiptInfo, 1),
	})
	m = asModel(updated)
	updated, _ = m.handleToolEvent(chat.ToolEvent{Type: chat.ToolEventDone})
	m = asModel(updated)
	assertNoAutoResult(t, ch)
}

// TestNamingInvalidateOnSessionSwitch proves that a session switch (loadUISession)
// invalidates the naming coordinator, so a stale result from the old session
// cannot apply to the new one, AND the new session's first user message can
// fire automatic naming (eligibility reset).
func TestNamingInvalidateOnSessionSwitch(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	res := waitForAutoResult(t, ch)

	// Persist a second session's document to disk so loadUISession (which
	// loads from disk) succeeds.
	doc := config.NewSessionDocWithIdentity(config.SessionConfig{
		Name: "2026-11-30_11-17-19", Persist: true, AutoNameEligible: true,
	}, config.SessionIdentity{ID: "new-id", RootID: "new-id"})
	if err := config.SaveSessionDoc(config.RootSessionDir(m.paths, "2026-11-30_11-17-19"), doc, doc.TokenTally); err != nil {
		t.Fatalf("save second session doc: %v", err)
	}
	if !m.loadUISession(doc, "2026-11-30_11-17-19") {
		t.Fatal("loadUISession failed")
	}
	// The shared hook must now point at the NEW session.
	if m.session.naming != m.naming {
		t.Fatal("session switch did not rebind the shared naming hook")
	}

	// The stale result (old session ID) must be discarded.
	updated, _ := m.Update(res)
	um := asModel(updated)
	if um.session.Doc.Config.Name != "2026-11-30_11-17-19" {
		t.Fatalf("stale result applied to new session; name = %q", um.session.Doc.Config.Name)
	}

	// The NEW session's first user message must be able to fire (eligibility
	// reset by Invalidate).
	m2, _ := m.Update(localSocketMsg{requestID: reqIDFor(9), sessionID: m.liveSessionID(), text: "new session first", source: "socket"})
	m = asModel(m2)
	waitForAutoResult(t, ch)
}

// TestNamingNoRecursionFromAppendUser proves the shared hook does not recurse:
// Append → OnUserMessage → Automatic must not re-enter Append or
// re-trigger itself. A single Append with an eligible session yields
// exactly one suggestion call and no unbounded recursion.
func TestNamingNoRecursionFromAppendUser(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	var calls int64
	m.naming.SetSuggest(func(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
		// If this were recursing, calls would exceed 1 for a single
		// Append. Guard with a hard cap so a true infinite loop fails
		// fast instead of hanging.
		if atomic.AddInt64(&calls, 1) > 10 {
			t.Error("naming hook recursed beyond 10 calls for one user message")
			return "", fmt.Errorf("recursion guard")
		}
		return "suggested name", nil
	})

	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	// One user message → exactly one suggestion call, no recursion.
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	waitForAutoResult(t, ch)
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Fatalf("recursion: naming fired %d times for one user message, want 1", got)
	}
}

// TestNamingExplicitCLIRenameIsSeparate verifies that an explicit CLI rename
// (--session old --save-name new via LoadSession → SaveAs) is a SEPARATE
// trigger: it renames immediately and clears eligibility, so the first-message
// automatic trigger does NOT fire afterward.
func TestNamingExplicitCLIRenameIsSeparate(t *testing.T) {
	m := newNamingTestModel(t, "2026-11-30_10-17-19", true)
	fakeSuggestName(t, &m, "suggested name")
	if err := m.session.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	ch := make(chan tea.Msg, 8)
	m.naming.SetPush(func(msg tea.Msg) { ch <- msg })

	// Explicit CLI rename via the shared SaveAs transaction.
	if err := m.session.SaveAs("explicit cli name", false); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	if m.session.Doc.Config.Name != "explicit cli name" {
		t.Fatalf("explicit rename did not apply; name = %q", m.session.Doc.Config.Name)
	}
	// Eligibility is cleared by SaveAs.
	if m.session.AutoNameEligible {
		t.Fatal("explicit rename must clear AutoNameEligible")
	}

	// The first user message after an explicit rename must NOT auto-name.
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	assertNoAutoResult(t, ch)
}
