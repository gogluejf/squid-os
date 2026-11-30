package app

import (
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/config"
	"squid-os/internal/ui"
)

// saveTo adapts the shared runtime transaction to UI notifications/settings.
// The session tree is never moved while a turn is in flight: the deferred
// automatic-naming rename applies at the turn boundary instead.
func (m Model) saveTo(destinationDir string, promotePersist bool) (Model, tea.Cmd) {
	if destinationDir == "" {
		return m, nil
	}
	if m.turnActive {
		m.setNotification(ui.NotificationError, "session tree busy")
		return m, nil
	}
	name := filepath.Base(destinationDir)
	if err := m.session.SaveAs(name, promotePersist); err != nil {
		m.setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
		return m, nil
	}
	if m.settings.LastSessionName != name {
		m.settings.LastSessionName = name
		if err := config.SaveSettings(m.paths, m.settings); err != nil {
			m.setNotification(ui.NotificationError, "session saved; settings update failed: "+err.Error())
			return m, nil
		}
	}
	m.setNotification(ui.NotificationInfo, "session saved to "+config.SessionFilePath(m.session.SessionDir))
	return m, nil
}

// saveSession writes the current session in place (no rename) and, after the
// first successful root-session write, registers it as the TUI's last session.
// Autonomous runs do not use this helper and never update LastSessionName.
// It is a no-op if there is no user message yet.
func (m *Model) saveSession() error {
	if !m.session.HasUserMessage() {
		return nil
	}
	if err := m.session.Save(); err != nil {
		return err
	}
	name := filepath.Base(m.session.SessionDir)
	m.session.Info.Name = name
	m.session.Info.ModTime = time.Now()
	if m.session.Doc.Identity.Depth == 0 && m.settings.LastSessionName != name {
		m.settings.LastSessionName = name
		_ = config.SaveSettings(m.paths, m.settings)
	}
	return nil
}
