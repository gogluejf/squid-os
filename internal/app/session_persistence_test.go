package app

import (
	"os"
	"path/filepath"
	"testing"

	"squid-os/internal/chat"
	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
)

func testRootModel(t *testing.T, name string, autosave bool) Model {
	t.Helper()
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	cfg := config.SessionConfig{Name: name, Persist: autosave}
	return Model{
		paths:   paths,
		session: &UISession{Session: chat.NewRootSession(cfg, paths, runtimeconfig.Catalog{})},
	}
}

func TestNewRootSessionAlwaysHasCanonicalDirectory(t *testing.T) {
	m := testRootModel(t, "", false)
	if m.session.SessionDir == "" {
		t.Fatal("fresh root SessionDir is empty")
	}
	if filepath.Dir(m.session.SessionDir) != m.paths.Sessions {
		t.Fatalf("SessionDir %q is not below sessions root %q", m.session.SessionDir, m.paths.Sessions)
	}
	if m.session.Info.Name != "" {
		t.Fatalf("fresh unsaved session displays name %q", m.session.Info.Name)
	}
	if _, err := os.Stat(config.SessionFilePath(m.session.SessionDir)); !os.IsNotExist(err) {
		t.Fatalf("fresh session should not be persisted yet: %v", err)
	}
}

func TestAutoSaveWritesCurrentDirectoryInPlace(t *testing.T) {
	m := testRootModel(t, "autosaved", true)
	originalDir := m.session.SessionDir
	originalID := m.session.Doc.Identity.ID
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))

	_ = m.saveSession()

	if m.session.SessionDir != originalDir {
		t.Fatalf("autosave changed SessionDir from %q to %q", originalDir, m.session.SessionDir)
	}
	if m.session.Doc.Identity.ID != originalID {
		t.Fatal("autosave forked the session identity")
	}
	if _, err := os.Stat(config.SessionFilePath(originalDir)); err != nil {
		t.Fatalf("autosave did not write current session: %v", err)
	}
	if m.session.Info.Name != "autosaved" {
		t.Fatalf("saved session display name = %q", m.session.Info.Name)
	}
	if m.settings.LastSessionName != "autosaved" {
		t.Fatalf("LastSessionName = %q, want autosaved", m.settings.LastSessionName)
	}
}

func TestSaveToDifferentUnpersistedDirectoryIsFirstSave(t *testing.T) {
	m := testRootModel(t, "generated", false)
	oldID := m.session.Doc.Identity.ID
	destination := config.RootSessionDir(m.paths, "chosen")

	m, _ = m.saveTo(destination, true)

	if m.session.SessionDir != destination {
		t.Fatalf("SessionDir = %q, want %q", m.session.SessionDir, destination)
	}
	if m.session.Doc.Identity.ID != oldID {
		t.Fatal("first save unexpectedly forked identity")
	}
	if _, err := os.Stat(config.SessionFilePath(destination)); err != nil {
		t.Fatalf("first save missing destination file: %v", err)
	}
}

func TestSaveToDifferentPersistedDirectoryRenames(t *testing.T) {
	m := testRootModel(t, "source", true)
	m.session.Append(chat.NewUserMessage("msg_1", "hello"))
	if err := m.session.Save(); err != nil {
		t.Fatalf("save source: %v", err)
	}
	sourceID := m.session.Doc.Identity.ID
	sourceDir := m.session.SessionDir
	destination := config.RootSessionDir(m.paths, "renamed")

	m, _ = m.saveTo(destination, true)

	if m.session.SessionDir != destination {
		t.Fatalf("SessionDir = %q, want %q", m.session.SessionDir, destination)
	}
	// Rename preserves identity — no fork.
	if m.session.Doc.Identity.ID != sourceID {
		t.Fatalf("rename changed identity from %q to %q", sourceID, m.session.Doc.Identity.ID)
	}
	// Source directory should be gone (renamed, not copied).
	if _, err := os.Stat(config.SessionFilePath(sourceDir)); !os.IsNotExist(err) {
		t.Fatalf("source session should be gone after rename, but exists: %v", err)
	}
	// The destination should have the session document.
	if _, err := os.Stat(config.SessionFilePath(m.session.SessionDir)); err != nil {
		t.Fatalf("renamed session missing destination file: %v", err)
	}
}

// TestSaveToFirstSaveRejectsExistingDestination verifies that a first save
// (session not yet on disk) to an existing destination is rejected and the
// session is not mutated.
func TestSaveToFirstSaveRejectsExistingDestination(t *testing.T) {
	m := testRootModel(t, "generated", false)
	// Create an existing session at the destination.
	destination := config.RootSessionDir(m.paths, "existing")
	if err := config.SaveSessionDoc(destination, config.NewSessionDoc(config.SessionConfig{Name: "existing", Persist: true}), nil); err != nil {
		t.Fatalf("save existing: %v", err)
	}
	originalDir := m.session.SessionDir
	originalName := m.session.Doc.Config.Name

	m, _ = m.saveTo(destination, true)

	// The session must be unchanged (no overwrite, no mutation).
	if m.session.SessionDir != originalDir {
		t.Fatalf("SessionDir changed to %q after rejected first save", m.session.SessionDir)
	}
	if m.session.Doc.Config.Name != originalName {
		t.Fatalf("name changed to %q after rejected first save", m.session.Doc.Config.Name)
	}
	if m.session.Doc.Config.Persist {
		t.Fatal("rejected first save must not promote persist")
	}
}

// TestSaveToChildSessionIsRejected verifies that renaming a child session is
// rejected at the core boundary.
func TestSaveToChildSessionIsRejected(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	// Build a child session.
	childCfg := config.SessionConfig{Name: "child", Persist: true}
	m := Model{
		paths:   paths,
		session: &UISession{Session: chat.NewChildSession(childCfg, config.SessionIdentity{ID: "child-id", ParentID: "root-id", RootID: "root-id", Depth: 1}, config.RootSessionDir(paths, "root"), paths, runtimeconfig.Catalog{})},
	}
	originalName := m.session.Doc.Config.Name
	destination := config.RootSessionDir(m.paths, "renamed-child")

	m, _ = m.saveTo(destination, true)

	// The session must be unchanged.
	if m.session.Doc.Config.Name != originalName {
		t.Fatalf("child rename should be rejected; name = %q", m.session.Doc.Config.Name)
	}
}

func TestLifetimeUIModelCopiesReleaseOwnedSessions(t *testing.T) {
	m := testRootModel(t, "original", false)
	m.sessionOwners = map[*UISession]struct{}{m.session: {}}
	if err := m.session.Save(); err != nil {
		t.Fatal(err)
	}
	cliOwner := m
	snapshot := m.session
	next := NewRootUISession(config.SessionConfig{Name: "next"}, m.paths, runtimeconfig.Catalog{})
	if err := next.Save(); err != nil {
		t.Fatal(err)
	}
	m.ownSession(next)
	m.sessionSnapshot = snapshot
	m.session = next
	// Picker preview release must not release its cancel snapshot.
	m.releaseSession(next)
	if err := snapshot.Save(); err != nil {
		t.Fatalf("snapshot lost lease: %v", err)
	}
	// CLI cleanup sees ownership changes made on Bubble Tea value copies.
	cliOwner.CloseSessions()
	cliOwner.CloseSessions()
	for _, s := range []*UISession{snapshot, next} {
		lock, err := config.NewSessionLock(s.SessionDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := lock.Acquire(); err != nil {
			t.Fatalf("UI lease leaked: %v", err)
		}
		_ = lock.Close()
		if err := s.Save(); err == nil {
			t.Fatal("released UI session wrote again")
		}
	}
}
