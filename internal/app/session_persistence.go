package app

import (
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/config"
	"squid-os/internal/ui"
)

// saveTo persists the current session to an explicit resolved destination.
// Saving to the current directory writes in place. A different destination
// renames the session tree to the new name (preserving identity and media).
func (m Model) saveTo(destinationDir string) (Model, tea.Cmd) {
	if destinationDir == "" {
		return m, nil
	}

	name := filepath.Base(destinationDir)
	m.session.Doc.Config.Name = name
	// Manual save makes the session persistent (irreversible).
	m.session.Doc.Config.Persist = true
	m.session.RefreshTokenTally()

	if destinationDir == m.session.SessionDir {
		if err := m.session.Save(); err != nil {
			(&m).setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
			return m, nil
		}
	} else {
		// Save to a different directory. If the session is not yet persisted
		// (no directory on disk), this is a first save: just move the
		// destination and write. Otherwise, rename the session tree in place,
		// keeping the session's identity, media, and child sessions intact.
		if _, err := os.Stat(m.session.SessionDir); os.IsNotExist(err) {
			m.session.SessionDir = destinationDir
			m.session.InitWorkspace()
			if err := m.session.Save(); err != nil {
				(&m).setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
				return m, nil
			}
		} else {
			if _, err := os.Stat(destinationDir); err == nil {
				(&m).setNotification(ui.NotificationError, "couldn't save session: destination already exists: "+destinationDir)
				return m, nil
			}
			if err := os.MkdirAll(filepath.Dir(destinationDir), 0755); err != nil {
				(&m).setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
				return m, nil
			}
			if err := os.Rename(m.session.SessionDir, destinationDir); err != nil {
				(&m).setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
				return m, nil
			}
			m.session.SessionDir = destinationDir
			// Re-initialize the workspace so media paths follow the new directory.
			m.session.InitWorkspace()
			if err := m.session.Save(); err != nil {
				(&m).setNotification(ui.NotificationError, "couldn't save session: "+err.Error())
				return m, nil
			}
		}
	}

	if m.settings.LastSessionName != name {
		m.settings.LastSessionName = name
		_ = config.SaveSettings(m.paths, m.settings)
	}
	m.session.Info.Name = name
	m.session.Info.ModTime = time.Now()
	(&m).setNotification(ui.NotificationInfo, "session saved to "+config.SessionFilePath(m.session.SessionDir))
	return m, nil
}

// saveSession writes the current session and, after the first successful
// root-session write, registers it as the TUI's last session. Autonomous runs
// do not use this helper and never update LastSessionName.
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
