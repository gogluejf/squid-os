package chat

import (
	"os"
	"path/filepath"
	"testing"

	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
)

// TestSaveAdoptsSameIdentityDoc reproduces the "tool checkpoint: session ...
// already exists" failure: a new in-memory root whose target directory already
// holds a chat.json carrying this same identity (e.g. a previous run of the
// same session that saved before dying) must save, not refuse.
func TestSaveAdoptsSameIdentityDoc(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	name := "2026-12-04_15-10-08"

	cfg := config.SessionConfig{Name: name}
	first := NewRootSession(cfg, paths, runtimeconfig.Catalog{})
	if err := first.Start(); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if err := first.Save(); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	identity := first.Doc.Identity
	first.Close()

	// A fresh process-level root for the same name: new UUID, but we adopt the
	// persisted identity to model re-opening the same session doc.
	second := NewRootSession(cfg, paths, runtimeconfig.Catalog{})
	second.Doc.Identity = identity
	if err := second.Start(); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if err := second.Save(); err != nil {
		t.Fatalf("second Save with same identity must succeed, got: %v", err)
	}
	second.Close()
}

// TestSaveRejectsForeignIdentityDoc guards the original intent: a brand-new
// root pointing at a directory owned by a different session must fail rather
// than overwrite it.
func TestSaveRejectsForeignIdentityDoc(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Root: root, Sessions: filepath.Join(root, "sessions")}
	name := "2026-12-04_15-10-08"

	cfg := config.SessionConfig{Name: name}
	first := NewRootSession(cfg, paths, runtimeconfig.Catalog{})
	if err := first.Start(); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if err := first.Save(); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	first.Close()

	second := NewRootSession(cfg, paths, runtimeconfig.Catalog{}) // fresh UUID
	if err := second.Start(); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	err := second.Save()
	if err == nil {
		t.Fatal("second Save with foreign identity must fail")
	}
	if _, statErr := os.Stat(config.SessionFilePath(second.SessionDir)); statErr != nil {
		t.Fatalf("foreign save must not clobber the existing document: %v", statErr)
	}
	second.Close()
}
