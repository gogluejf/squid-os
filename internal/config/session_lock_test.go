package config

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// --- SessionLock tests ---

func TestSessionLockAcquireAndRelease(t *testing.T) {
	dir := t.TempDir()
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Acquire(); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if !lock.IsHeld() {
		t.Fatal("lock should be held after Acquire")
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if lock.IsHeld() {
		t.Fatal("lock should not be held after Close")
	}
}

func TestSessionLockDoubleCloseIsSafe(t *testing.T) {
	dir := t.TempDir()
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Acquire(); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestSessionLockAcquireAfterCloseFails(t *testing.T) {
	dir := t.TempDir()
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := lock.Acquire(); err == nil {
		t.Fatal("Acquire after Close should fail")
	}
}

func TestSessionLockFileIsCreated(t *testing.T) {
	dir := t.TempDir()
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	defer lock.Close()
	lockFile := SessionLockFile(dir)
	if _, err := os.Stat(lockFile); err != nil {
		t.Fatalf("lock file not created: %v", err)
	}
}

func TestSessionLockEmptyDirFails(t *testing.T) {
	if _, err := NewSessionLock(""); err == nil {
		t.Fatal("NewSessionLock with empty dir should fail")
	}
}

// Python helper that tries to acquire an exclusive non-blocking flock and
// prints LOCKED or BLOCKED.
const pythonFlockCheck = `
import fcntl, sys
fd = open(sys.argv[1], "r")
try:
    fcntl.flock(fd, fcntl.LOCK_EX|fcntl.LOCK_NB)
    print("LOCKED")
    fcntl.flock(fd, fcntl.LOCK_UN)
except BlockingIOError:
    print("BLOCKED")
`

func runPythonFlockCheck(t *testing.T, lockFile string) (string, error) {
	t.Helper()
	cmd := exec.Command("python3", "-c", pythonFlockCheck, lockFile)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// TestSessionLockBlocksAnotherProcess verifies that a second process cannot
// acquire the lock while the first holds it.
func TestSessionLockBlocksAnotherProcess(t *testing.T) {
	dir := t.TempDir()

	// Hold the lock in this process.
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Acquire(); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer lock.Close()

	out, err := runPythonFlockCheck(t, SessionLockFile(dir))
	if err != nil {
		t.Fatalf("child process failed: %v", err)
	}
	if out != "BLOCKED\n" {
		t.Fatalf("child process should report BLOCKED, got %q", out)
	}
}

// TestSessionLockReleasedOnCrash verifies that a crash releases the lock.
// We spawn a process that acquires the lock and then kills itself with SIGKILL.
func TestSessionLockReleasedOnCrash(t *testing.T) {
	dir := t.TempDir()

	// Spawn a process that acquires the lock, then crashes.
	crashCode := `
import fcntl, os, sys
fd = open(sys.argv[1], "w")
fcntl.flock(fd, fcntl.LOCK_EX)
os.kill(os.getpid(), 9)
`
	cmd := exec.Command("python3", "-c", crashCode, SessionLockFile(dir))
	_ = cmd.Run() // SIGKILL returns non-zero, that's expected

	// Now try to acquire the lock in this process. The OS should have released
	// it when the child was killed.
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	defer lock.Close()
	if err := lock.Acquire(); err != nil {
		t.Fatalf("should be able to acquire after crash, but got: %v", err)
	}
}

// TestSessionLockInheritedByChild verifies that a child process inherits the
// lock from its parent via the inherited file descriptor.
func TestSessionLockExclusiveBlocksIndependentChild(t *testing.T) {
	dir := t.TempDir()

	// Hold the lock in this process.
	lock, err := NewSessionLock(dir)
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Acquire(); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer lock.Close()

	out, err := runPythonFlockCheck(t, SessionLockFile(dir))
	if err != nil {
		t.Fatalf("child process failed: %v", err)
	}
	if out != "BLOCKED\n" {
		t.Fatalf("child should report BLOCKED (parent holds lock), got %q", out)
	}
}

// --- RemoveNonPersistentSessions with cross-process protection ---

func TestRemoveNonPersistentSessionsSkipsLockedSession(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a non-persistent session.
	nonPersistCfg := SessionConfig{}
	nonPersistCfg.Persist = false
	if err := SaveSessionDoc(RootSessionDir(paths, "no-save"), NewSessionDoc(nonPersistCfg), nil); err != nil {
		t.Fatalf("save no-save: %v", err)
	}

	// Create a persistent session (should be kept).
	persistCfg := SessionConfig{}
	persistCfg.Persist = true
	if err := SaveSessionDoc(RootSessionDir(paths, "persisted"), NewSessionDoc(persistCfg), nil); err != nil {
		t.Fatalf("save persisted: %v", err)
	}

	// Now acquire the lock on the non-persistent session to simulate
	// another process holding it.
	lock, err := NewSessionLock(RootSessionDir(paths, "no-save"))
	if err != nil {
		t.Fatalf("NewSessionLock: %v", err)
	}
	if err := lock.Acquire(); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer lock.Close()

	removed, err := RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}
	// The non-persistent session should NOT be removed (lock held).
	// The persistent session should also not be removed.
	if len(removed) != 0 {
		t.Fatalf("expected no sessions removed, got %v", removed)
	}
	if _, err := os.Stat(RootSessionDir(paths, "no-save")); err != nil {
		t.Fatalf("no-save session should remain (locked): %v", err)
	}
	if _, err := os.Stat(RootSessionDir(paths, "persisted")); err != nil {
		t.Fatalf("persisted session should remain: %v", err)
	}
}

func TestRemoveNonPersistentSessionsPreservesLegacySession(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a session with a chat.json that has no "persist" key (legacy).
	legacyDir := RootSessionDir(paths, "legacy")
	if err := os.MkdirAll(legacyDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Write a minimal chat.json without the persist key.
	legacyJSON := `{"identity":{"id":"test","root_id":"test"},"config":{"name":"legacy"},"messages":[]}`
	if err := os.WriteFile(filepath.Join(legacyDir, "chat.json"), []byte(legacyJSON), 0644); err != nil {
		t.Fatal(err)
	}

	removed, err := RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("expected no sessions removed (legacy should be preserved), got %v", removed)
	}
	if _, err := os.Stat(legacyDir); err != nil {
		t.Fatalf("legacy session should be preserved: %v", err)
	}
}

func TestRemoveNonPersistentSessionsRemovesTransientSession(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a non-persistent session (persist=false explicitly in JSON).
	nonPersistCfg := SessionConfig{}
	nonPersistCfg.Persist = false
	if err := SaveSessionDoc(RootSessionDir(paths, "no-save"), NewSessionDoc(nonPersistCfg), nil); err != nil {
		t.Fatalf("save no-save: %v", err)
	}

	removed, err := RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}
	if len(removed) != 1 || removed[0] != "no-save" {
		t.Fatalf("expected [no-save] to be removed, got %v", removed)
	}
	if _, err := os.Stat(RootSessionDir(paths, "no-save")); !os.IsNotExist(err) {
		t.Fatalf("no-save session should be removed, but exists")
	}
}

// --- Concurrent cleanup tests ---

func TestRemoveNonPersistentSessionsConcurrent(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create 10 non-persistent sessions.
	for i := 0; i < 10; i++ {
		cfg := SessionConfig{}
		cfg.Persist = false
		if err := SaveSessionDoc(RootSessionDir(paths, fmt.Sprintf("s%d", i)), NewSessionDoc(cfg), nil); err != nil {
			t.Fatalf("save s%d: %v", i, err)
		}
	}

	// Hold locks on 5 of them.
	var locks []*SessionLock
	for i := 0; i < 5; i++ {
		lock, err := NewSessionLock(RootSessionDir(paths, fmt.Sprintf("s%d", i)))
		if err != nil {
			t.Fatalf("NewSessionLock: %v", err)
		}
		if err := lock.Acquire(); err != nil {
			t.Fatalf("Acquire s%d: %v", i, err)
		}
		locks = append(locks, lock)
	}
	defer func() {
		for _, l := range locks {
			_ = l.Close()
		}
	}()

	// Remove: should only remove the 5 unlocked sessions.
	removed, err := RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}
	if len(removed) != 5 {
		t.Fatalf("expected 5 sessions removed, got %v", removed)
	}
}

func TestSessionLockRejectsDeletedOrReplacedInode(t *testing.T) {
	for _, replace := range []bool{false, true} {
		dir := t.TempDir()
		lock, err := NewSessionLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(SessionLockFile(dir)); err != nil {
			t.Fatal(err)
		}
		if replace {
			if err := os.WriteFile(SessionLockFile(dir), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := lock.AcquireShared(); err == nil {
			t.Fatal("acquired stale inode")
		}
		_ = lock.Close()
	}
}
