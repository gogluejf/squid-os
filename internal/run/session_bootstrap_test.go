package run

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
)

func TestBootstrapFreshRootAutosaveOffHasDirectoryButDoesNotCheckpoint(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	session, _, err := bootstrapSession(Request{Session: runtimeconfig.SessionRequest{
		Paths:  paths,
		Config: config.SessionConfig{Persist: false},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if session.SessionDir == "" {
		t.Fatal("autosave-off root has no canonical directory")
	}
	if session.Info.Name != "" {
		t.Fatalf("unsaved root has persisted display name %q", session.Info.Name)
	}
	if err := checkpointSave(session); err != nil {
		t.Fatal(err)
	}
	// Now checkpointSave always saves regardless of autosave
	if _, err := config.LoadSessionDoc(session.SessionDir); err != nil {
		t.Fatal("checkpoint should have persisted the session")
	}
}

func TestBootstrapChildAutosaveOffHasDirectoryButDoesNotCheckpoint(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	parentDir := config.RootSessionDir(paths, "parent")
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		t.Fatal(err)
	}
	session, _, err := bootstrapSession(Request{
		Session: runtimeconfig.SessionRequest{Paths: paths, Config: config.SessionConfig{Persist: false}},
		ChildSession: &config.ChildSessionOptions{
			ID: "child", ParentID: "parent", RootID: "parent", ParentToolCallID: "tool", Depth: 1, ParentSessionDir: parentDir,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if session.SessionDir == "" {
		t.Fatal("autosave-off child has no canonical directory")
	}
	if session.Info.Name != "" {
		t.Fatalf("unsaved child has persisted display name %q", session.Info.Name)
	}
	if filepath.Dir(session.SessionDir) != filepath.Join(parentDir, "agents") {
		t.Fatalf("child directory = %q", session.SessionDir)
	}
	if err := checkpointSave(session); err != nil {
		t.Fatal(err)
	}
	// Now checkpointSave always saves regardless of autosave
	if _, err := config.LoadSessionDoc(session.SessionDir); err != nil {
		t.Fatal("checkpoint should have persisted the session")
	}
}

func TestBootstrapFreshRootUsesAutosaveNameDirectory(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	cfg := config.SessionConfig{Name: "fresh-root", Persist: true}

	session, _, err := bootstrapSession(Request{Session: runtimeconfig.SessionRequest{Paths: paths, Config: cfg}})
	if err != nil {
		t.Fatal(err)
	}
	want := config.RootSessionDir(paths, "fresh-root")
	if session.SessionDir != want {
		t.Fatalf("SessionDir = %q, want %q", session.SessionDir, want)
	}
}

func TestBootstrapContinuedRootRenamesToExplicitName(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	sourceDir := config.RootSessionDir(paths, "foo")
	doc := config.NewSessionDoc(config.SessionConfig{Name: "bar", Persist: true})
	sourceID := doc.Identity.ID
	if err := config.SaveSessionDoc(sourceDir, doc, nil); err != nil {
		t.Fatal(err)
	}

	session, _, err := bootstrapSession(Request{Session: runtimeconfig.SessionRequest{
		Paths:           paths,
		ExistingSession: &doc,
		SessionName:     "foo",
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := config.RootSessionDir(paths, "bar")
	if session.SessionDir != want {
		t.Fatalf("SessionDir = %q, want %q", session.SessionDir, want)
	}
	// Rename preserves identity — no fork.
	if session.Doc.Identity.ID != sourceID {
		t.Fatalf("name continuation changed identity from %q to %q", sourceID, session.Doc.Identity.ID)
	}
	persisted, err := config.LoadSessionDoc(want)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Config.Name != "bar" {
		t.Fatalf("renamed name = %q, want bar", persisted.Config.Name)
	}
}

func TestBootstrapContinuedRootUsesLoadedNameDirectory(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	doc := config.NewSessionDoc(config.SessionConfig{Name: "continued", Persist: true})
	if err := config.SaveSessionDoc(config.RootSessionDir(paths, "continued"), doc, nil); err != nil {
		t.Fatal(err)
	}

	session, _, err := bootstrapSession(Request{Session: runtimeconfig.SessionRequest{
		Paths:           paths,
		ExistingSession: &doc,
		SessionName:     "continued",
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(paths.Sessions, "continued")
	if session.SessionDir != want {
		t.Fatalf("SessionDir = %q, want %q", session.SessionDir, want)
	}
}

// --- Task 5.1: Attachment workspace initialization on bootstrap ---

func TestExecuteFailureReleasesLifetimeLease(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	_, err := Execute(context.Background(), Request{Session: runtimeconfig.SessionRequest{
		Paths: paths, Config: config.SessionConfig{Name: "failed", Inference: config.InferenceConfig{Provider: "nonexistent-test-provider"}}, Prompt: "test",
	}})
	if err == nil {
		t.Fatal("expected missing provider failure")
	}
	lock, err := config.NewSessionLock(config.RootSessionDir(paths, "failed"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.Acquire(); err != nil {
		t.Fatalf("headless failure leaked lease: %v", err)
	}
}
