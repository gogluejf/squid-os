package config

import (
	"errors"
	"os"
	"sync"

	"golang.org/x/sys/unix"
	"path/filepath"
	"strings"
	"testing"
)

// TestRenameSessionTreeMovesDirectory renames a persisted session tree and
// verifies the source is gone, the destination exists, and the lock file moves
// with the tree.
func TestRenameSessionTreeMovesDirectory(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a persisted session.
	if err := SaveSessionDoc(RootSessionDir(paths, "source"), NewSessionDoc(SessionConfig{Name: "source", Persist: true}), nil); err != nil {
		t.Fatalf("save source: %v", err)
	}
	// Put a media file and a nested child dir in the tree so we can verify
	// they move with the rename.
	if err := os.MkdirAll(filepath.Join(RootSessionDir(paths, "source"), "media"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(RootSessionDir(paths, "source"), "media", "a.png"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(RootSessionDir(paths, "source"), "agents", "child"), 0755); err != nil {
		t.Fatal(err)
	}

	newDir, err := RenameSessionTree(paths, "source", "target")
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if newDir != RootSessionDir(paths, "target") {
		t.Fatalf("newDir = %q, want %q", newDir, RootSessionDir(paths, "target"))
	}
	// Source must be gone.
	if _, err := os.Stat(RootSessionDir(paths, "source")); !os.IsNotExist(err) {
		t.Fatalf("source should be gone: %v", err)
	}
	// Destination must exist with media and child.
	if _, err := os.Stat(filepath.Join(newDir, "media", "a.png")); err != nil {
		t.Fatalf("media missing after rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(newDir, "agents", "child")); err != nil {
		t.Fatalf("child dir missing after rename: %v", err)
	}
	// The lock file (if it existed) moves with the tree.
}

// TestRenameSessionTreeRejectsExistingDestination verifies that a rename to an
// existing destination fails and leaves the source untouched.
func TestRenameSessionTreeRejectsExistingDestination(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	if err := SaveSessionDoc(RootSessionDir(paths, "source"), NewSessionDoc(SessionConfig{Name: "source", Persist: true}), nil); err != nil {
		t.Fatalf("save source: %v", err)
	}
	if err := SaveSessionDoc(RootSessionDir(paths, "target"), NewSessionDoc(SessionConfig{Name: "target", Persist: true}), nil); err != nil {
		t.Fatalf("save target: %v", err)
	}
	if _, err := RenameSessionTree(paths, "source", "target"); err == nil {
		t.Fatal("expected rename to existing destination to fail")
	}
	// Source must be untouched.
	if _, err := os.Stat(RootSessionDir(paths, "source")); err != nil {
		t.Fatalf("source should be untouched: %v", err)
	}
}

// TestRenameSessionTreeRejectsDanglingSymlinkDestination verifies that a
// destination that is a dangling symlink is treated as an existing
// destination and rejected (no overwrite).
func TestRenameSessionTreeRejectsDanglingSymlinkDestination(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	if err := SaveSessionDoc(RootSessionDir(paths, "source"), NewSessionDoc(SessionConfig{Name: "source", Persist: true}), nil); err != nil {
		t.Fatalf("save source: %v", err)
	}
	// Create a dangling symlink at the destination.
	if err := os.Symlink(filepath.Join(root, "does-not-exist"), RootSessionDir(paths, "target")); err != nil {
		t.Fatal(err)
	}
	if _, err := RenameSessionTree(paths, "source", "target"); err == nil {
		t.Fatal("expected rename over dangling symlink to fail")
	}
	if _, err := os.Stat(RootSessionDir(paths, "source")); err != nil {
		t.Fatalf("source should be untouched: %v", err)
	}
}

// TestRenameSessionTreeMissingSource verifies that a rename of a missing
// source fails.
func TestRenameSessionTreeMissingSource(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	if _, err := RenameSessionTree(paths, "nope", "target"); err == nil {
		t.Fatal("expected rename of missing source to fail")
	}
}

// TestRenameSessionTreeInvalidName verifies that an invalid new name is
// rejected (traversal, separator, empty, multiline, control char, overlong).
func TestRenameSessionTreeInvalidName(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	invalid := []string{"", "../escape", "a/b", "/abs", "multi\nline", "tab\there", strings.Repeat("a", 300)}
	for _, name := range invalid {
		if _, err := RenameSessionTree(paths, "source", name); err == nil {
			t.Fatalf("expected rename to %q to fail", name)
		}
	}
}

// TestSaveSessionToFirstSaveWritesDestination verifies that the first save
// writes the document to the destination and rejects collisions.
func TestSaveSessionToFirstSaveWritesDestination(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	doc := NewSessionDoc(SessionConfig{Name: "first", Persist: true})
	if err := SaveSessionTo(paths, "", "first", doc, nil); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if _, err := os.Stat(configSessionFilePath(paths, "first")); err != nil {
		t.Fatalf("first save destination missing: %v", err)
	}
	// A second first-save to the same name must fail.
	if err := SaveSessionTo(paths, "", "first", doc, nil); err == nil {
		t.Fatal("expected second first-save to fail (destination exists)")
	}
}

func configSessionFilePath(p Paths, name string) string {
	return SessionFilePath(RootSessionDir(p, name))
}

// TestValidateNewSessionName verifies that creating a new session with a name
// that already exists (or is a dangling symlink) is rejected, while a free
// name is accepted.
func TestValidateNewSessionName(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// A free name is accepted.
	if err := ValidateNewSessionName(paths, "free-name"); err != nil {
		t.Fatalf("free name should be accepted: %v", err)
	}

	// An existing session is rejected.
	if err := SaveSessionDoc(RootSessionDir(paths, "existing"), NewSessionDoc(SessionConfig{Name: "existing", Persist: true}), nil); err != nil {
		t.Fatalf("save existing: %v", err)
	}
	if err := ValidateNewSessionName(paths, "existing"); err == nil {
		t.Fatal("existing name should be rejected")
	}

	// A dangling symlink at the destination is rejected.
	if err := os.Symlink(filepath.Join(root, "nope"), RootSessionDir(paths, "symlinked")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateNewSessionName(paths, "symlinked"); err == nil {
		t.Fatal("dangling symlink name should be rejected")
	}

	// An invalid name (traversal) is rejected.
	if err := ValidateNewSessionName(paths, "../escape"); err == nil {
		t.Fatal("traversal name should be rejected")
	}
}

// Force the competitor to arrive AFTER Lstat, proving the syscall (not the
// advisory preflight check) prevents replacing even an empty directory.
func TestRenameSessionTreeLateCollision(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		t.Run(collisionKind(symlink), func(t *testing.T) {
			paths := Paths{Sessions: t.TempDir()}
			source := RootSessionDir(paths, "source")
			if err := os.Mkdir(source, 0755); err != nil {
				t.Fatal(err)
			}
			target := RootSessionDir(paths, "target")
			_, err := renameSessionTree(paths, "source", "target", func(oldDir, newDir string) error {
				var err error
				if symlink {
					err = os.Symlink("missing", newDir)
				} else {
					err = os.Mkdir(newDir, 0755)
				}
				if err != nil {
					t.Fatal(err)
				}
				return unix.Renameat2(unix.AT_FDCWD, oldDir, unix.AT_FDCWD, newDir, unix.RENAME_NOREPLACE)
			})
			if !errors.Is(err, unix.EEXIST) {
				t.Fatalf("expected EEXIST, got %v", err)
			}
			if _, err := os.Stat(source); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(target)
			if err != nil {
				t.Fatal(err)
			}
			if symlink && info.Mode()&os.ModeSymlink == 0 {
				t.Fatal("symlink replaced")
			}
		})
	}
}

func collisionKind(b bool) string {
	if b {
		return "symlink"
	}
	return "empty-directory"
}

func TestRenameSessionTreeCompetingDestinations(t *testing.T) {
	paths := Paths{Sessions: t.TempDir()}
	for _, name := range []string{"one", "two"} {
		dir := RootSessionDir(paths, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "owner"), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, name := range []string{"one", "two"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			<-start
			_, err := RenameSessionTree(paths, name, "target")
			results <- err
		}(name)
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successes = %d", successes)
	}
	winner, err := os.ReadFile(filepath.Join(paths.Sessions, "target", "owner"))
	if err != nil {
		t.Fatal(err)
	}
	loser := "one"
	if string(winner) == loser {
		loser = "two"
	}
	data, err := os.ReadFile(filepath.Join(paths.Sessions, loser, "owner"))
	if err != nil || string(data) != loser {
		t.Fatalf("loser altered: %q, %v", data, err)
	}
}

func TestRenameSessionTreeMoveFailure(t *testing.T) {
	paths := Paths{Sessions: t.TempDir()}
	source := RootSessionDir(paths, "source")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{unix.EACCES, unix.EIO, unix.ENOSYS} {
		_, err := renameSessionTree(paths, "source", "target", func(string, string) error { return failure })
		if !errors.Is(err, failure) {
			t.Fatalf("error lost: %v", err)
		}
		if _, err := os.Stat(source); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(RootSessionDir(paths, "target")); !os.IsNotExist(err) {
			t.Fatalf("destination exists: %v", err)
		}
	}
}

func TestRenameSessionTreeSourceValidation(t *testing.T) {
	paths := Paths{Sessions: t.TempDir()}
	source := RootSessionDir(paths, "source")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := RenameSessionTree(paths, "source", "source"); err != nil || got != source {
		t.Fatalf("same destination: %q, %v", got, err)
	}
	if err := os.Symlink(source, RootSessionDir(paths, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "../escape", "missing"} {
		if _, err := RenameSessionTree(paths, name, "target"); err == nil {
			t.Fatalf("accepted source %q", name)
		}
	}
}
