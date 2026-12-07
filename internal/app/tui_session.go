package app

import (
	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/chat"
	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
	"squid-os/internal/ui"
	"squid-os/internal/ui/component"
	"squid-os/internal/util"
)

func (m *Model) loadUISession(doc config.SessionDoc, name string) bool {
	if m.turnActive {
		return false
	}
	resolved, err := runtimeconfig.Resolve(runtimeconfig.Inputs{Settings: m.settings, Paths: m.paths, ExistingSession: &doc, SessionName: name, Target: runtimeconfig.TargetInteractive})
	if err != nil {
		return false
	}
	runtimeconfig.ApplyToExistingSession(&doc, resolved.Config)
	loaded, err := LoadRootUISession(doc, name, m.paths, resolved.Catalog)
	if err != nil {
		return false
	}
	if m.session != m.sessionSnapshot {
		m.releaseSession(m.session)
	}
	m.ownSession(loaded)
	m.session = loaded
	// Wire the naming callback to the session
	if m.naming != nil {
		loaded.SetUserMessageCallback(func(s *chat.Session) {
			m.naming.OnUserMessage(loaded.Session)
		})
	}
	// Voice: a session switch tears down any in-flight speech group so no
	// audio from the old session keeps playing. (Indicator clear is task 1.6.)
	m.narrator.cancelActive()
	// A session switch invalidates any in-flight automatic naming for the old
	// session; its stale result must never apply to the new one.
	m.naming.Invalidate()
	// Update the naming coordinator's current session reference so it doesn't
	// use stale session data from the previous session.
	m.naming.SetCurrentSession(loaded.Session)
	// Rebind the shared admission hook to the new session so keyboard,
	// socket and queued-input admissions converge on it here too.
	loaded.naming = m.naming
	return true
}

// openSaveSessionPrompt opens a prompt so the user can confirm or edit the
// session name. When smart rename is enabled, it fetches a fresh suggestion
// from all user messages in the background (non-blocking); the prompt is shown
// immediately with the current name, and the suggestion is applied when it
// arrives (guarded against overwriting newer manual input). On failure or when
// disabled, the current name is shown directly.
//
// The prompt is cancellable via Escape / Ctrl+C; cancellation performs no
// rename and does not change persistence. The in-flight suggestion is cancelled
// through its context.
func (m Model) openSaveSessionPrompt() (Model, tea.Cmd) {
	title := "Save Session"
	if m.session.Doc.Config.Persist {
		title = "Rename Session"
	}
	description := ""
	if m.session.Doc.Config.Persist {
		description = "Current name: " + m.session.Doc.Config.Name
	} else {
		description = "Choose a name to keep this conversation."
	}

	value := m.session.Doc.Config.Name
	// A fresh suggestion request: bump the generation so a stale result from a
	// previous request (or from automatic naming) cannot overwrite this prompt.
	m.naming.Invalidate()
	m.manualNamingGeneration++
	gen := m.manualNamingGeneration
	// Track which session this request belongs to, so a session switch invalidates it.
	sessionID := m.session.Doc.Identity.ID

	prompt := &component.Prompt{
		Title:       title,
		Description: description,
		Label:       "Name:",
		Value:       value,
		OnConfirm: func(value string, ctx any) tea.Cmd {
			m := ctx.(*Model)
			// Validate the final edited name.
			if err := config.ValidateSessionName(value); err != nil {
				m.setNotification(ui.NotificationError, "invalid session name: "+err.Error())
				return nil
			}
			// Apply the save/rename through the shared operation. Manual save
			// promotes persist=true on success only; a failed save does not.
			destinationDir := config.RootSessionDir(m.paths, value)
			nm, cmd := m.saveTo(destinationDir, true)
			*m = nm
			if m.session.Doc.Config.Name != value || !m.session.Doc.Config.Persist {
				return nil
			}
			if cmd != nil {
				return tea.Batch(m.setChatMode(), cmd)
			}
			return m.setChatMode()
		},
		OnCancel: func(ctx any) tea.Cmd {
			m := ctx.(*Model)
			// Cancel performs no rename and does not change persistence. The
			// in-flight suggestion's context is cancelled now so the helper
			// subprocess is terminated, not bounded only by its timeout.
			m.naming.CancelManualNaming()
			return m.setChatMode()
		},
	}
	(&m).setComponent(prompt)
	m.activePrompt = prompt
	m.activePromptGeneration = gen

	// Fire the suggestion in the background (if enabled and there are user
	// messages). The NamingCoordinator owns the request: it snapshots the
	// user messages, resolves the naming inference, posts the result, and
	// registers the cancel for prompt cancellation.
	m.naming.RequestManual(gen, sessionID)
	return m, nil
}

// clearSession resets all messages and session state to start fresh.
func (m Model) clearSession() (Model, tea.Cmd) {
	// v1: never move queued instructions to another session (design §3 rule 6).
	if m.turnActive || (m).guardIdentityChange("clear") {
		return m, nil
	}
	sessionConfig, err := runtimeconfig.Resolve(runtimeconfig.Inputs{
		Settings: m.settings,
		Paths:    m.paths,
		Target:   runtimeconfig.TargetInteractive,
		CLI:      runtimeconfig.Overrides{WorkingDir: m.session.Doc.Config.WorkingDir},
	})
	if err != nil {
		(&m).setNotification(ui.NotificationError, err.Error())
		return m, nil
	}
	// Clear session = fresh session = eligible for auto-rename
	sessionConfig.Config.AutoNameEligible = true
	next := NewRootUISession(sessionConfig.Config, m.paths, sessionConfig.Catalog)
	if err := next.Start(); err != nil {
		next.Close()
		m.setNotification(ui.NotificationError, "start session: "+err.Error())
		return m, nil
	}
	// Wire the naming callback to the new session
	if m.naming != nil {
		next.SetUserMessageCallback(func(s *chat.Session) {
			m.naming.OnUserMessage(next.Session)
		})
	}
	m.releaseSession(m.session)
	m.ownSession(next)
	m.session = next
	m.settings.LastSessionName = ""
	_ = config.SaveSettings(m.paths, m.settings)
	// A fresh session resets the automatic-naming eligibility so the new
	// session's first user message can trigger it (if the name is still the
	// auto-generated timestamp).
	m.naming.Invalidate()
	// Update the naming coordinator's current session reference.
	m.naming.SetCurrentSession(next.Session)
	// Rebind the shared admission hook to the fresh session.
	next.naming = m.naming
	if m.session.Doc.Config.Persist {
		(&m).setNotification(ui.NotificationInfo, "new session started, will be saved")
	} else {
		(&m).setNotification(ui.NotificationInfo, "new session started  ·  ctrl+s to save")
	}
	return m, m.setChatMode()
}

// openSessionPicker opens the session picker, snapshots current state so Esc can restore it,
// and immediately previews the first (or last-used) session.
func (m Model) openSessionPicker() (Model, tea.Cmd) {
	if m.turnActive {
		return m, nil
	}
	sessions := config.ListSessions(m.paths)
	if len(sessions) == 0 {
		return m, nil
	}

	m.sessionSnapshot = m.session

	items := make([]component.PickerItem, len(sessions))
	for i, s := range sessions {
		items[i] = component.PickerItem{
			Label: s.Name,
			Meta:  []string{util.FriendlyModDate(s.ModTime)},
			Value: s.Name,
		}
	}

	picker := component.Picker{
		Title:        "Load Session",
		Items:        items,
		DefaultValue: m.settings.LastSessionName,
		OnSelectionChange: func(idx int, item component.PickerItem, ctx any) {
			m := ctx.(*Model)
			name := item.Value
			if name == "" {
				return
			}
			doc, err := config.LoadSessionDoc(config.RootSessionDir(m.paths, name))
			if err != nil {
				return
			}
			m.loadUISession(doc, name)
			m.refreshViewportAtBottom()
		},
		OnConfirm: func(item component.PickerItem, ctx any) tea.Cmd {
			m := ctx.(*Model)
			selected := item.Value
			if selected == "" {
				return m.setChatMode()
			}
			// v1: never move queued instructions to another session (design §3 rule 6).
			if (m).guardIdentityChange("session switch") {
				return m.setChatMode()
			}
			m.settings.LastSessionName = selected
			_ = config.SaveSettings(m.paths, m.settings)
			sessionDir := config.RootSessionDir(m.paths, selected)
			doc, err := config.LoadSessionDoc(sessionDir)
			if err != nil {
				return m.setChatMode()
			}
			m.loadUISession(doc, selected)
			if m.sessionSnapshot != m.session {
				m.releaseSession(m.sessionSnapshot)
			}
			m.sessionSnapshot = nil
			m.setNotification(ui.NotificationInfo, "session loaded from "+sessionDir)
			if msgIdx, ok := m.session.lastPendingToolMsgIdx(); ok {
				return tea.Batch(m.setChatMode(), func() tea.Msg { return pendingToolResumeMsg{msgIdx: msgIdx} })
			}
			return m.setChatMode()
		},
		OnCancel: func(ctx any) tea.Cmd {
			m := ctx.(*Model)
			if m.sessionSnapshot != nil {
				if m.session != m.sessionSnapshot {
					m.releaseSession(m.session)
				}
				m.session = m.sessionSnapshot
				m.sessionSnapshot = nil
				m.naming.Invalidate()
			}
			return m.setChatMode()
		},
	}

	(&m).setComponent(&picker)
	return m, nil
}
