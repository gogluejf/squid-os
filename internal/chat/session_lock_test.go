package chat

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"squid-os/internal/config"
	runtimeconfig "squid-os/internal/runtime"
)

// pythonLockCheck opens the given lock file and attempts a non-blocking
// exclusive flock, printing "LOCKED" if it succeeds or "BLOCKED" if another
// process holds it.
const pythonLockCheck = `
import fcntl, sys
fd = open(sys.argv[1], "r")
try:
    fcntl.flock(fd, fcntl.LOCK_EX|fcntl.LOCK_NB)
    print("LOCKED")
    fcntl.flock(fd, fcntl.LOCK_UN)
except BlockingIOError:
    print("BLOCKED")
`

func runPythonLockCheck(t *testing.T, lockFile string) (string, error) {
	t.Helper()
	cmd := exec.Command("python3", "-c", pythonLockCheck, lockFile)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// TestLoadSessionHoldsLifetimeLock verifies that loading a root session acquires
// the cross-process lifetime lock, so a concurrent cleanup process cannot
// delete it. The lock is held for the process lifetime (until Close).
func TestLoadSessionHoldsLifetimeLock(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Sessions: filepath.Join(root, "sessions")}

	// Create a non-persistent session on disk (persist=false) so cleanup would
	// target it.
	doc := config.NewSessionDoc(config.SessionConfig{Name: "live", Persist: false})
	if err := config.SaveSessionDoc(config.RootSessionDir(paths, "live"), doc, nil); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Load it through the normal load path, which must acquire the lock.
	loadedDoc, err := config.LoadSessionDoc(config.RootSessionDir(paths, "live"))
	if err != nil {
		t.Fatalf("load doc: %v", err)
	}
	s, err := LoadRootSession(loadedDoc, "live", paths, runtimeconfig.Catalog{})
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	defer s.Close()

	// The lock file must exist and be held: a second process must be blocked.
	lockFile := config.SessionLockFile(s.SessionDir)
	if _, err := os.Stat(lockFile); err != nil {
		t.Fatalf("lock file not created: %v", err)
	}
	out, err := runPythonLockCheck(t, lockFile)
	if err != nil {
		t.Fatalf("child lock check: %v", err)
	}
	if out != "BLOCKED\n" {
		t.Fatalf("second process should be BLOCKED while session is loaded, got %q", out)
	}
}

// TestCloseSessionReleasesLock verifies that closing the session releases the
// cross-process lock, so cleanup can then delete the (non-persistent) tree.
func TestCloseSessionReleasesLock(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Sessions: filepath.Join(root, "sessions")}

	doc := config.NewSessionDoc(config.SessionConfig{Name: "live", Persist: false})
	if err := config.SaveSessionDoc(config.RootSessionDir(paths, "live"), doc, nil); err != nil {
		t.Fatalf("save: %v", err)
	}
	loadedDoc, err := config.LoadSessionDoc(config.RootSessionDir(paths, "live"))
	if err != nil {
		t.Fatalf("load doc: %v", err)
	}
	s, err := LoadRootSession(loadedDoc, "live", paths, runtimeconfig.Catalog{})
	if err != nil {
		t.Fatalf("load session: %v", err)
	}

	// Close releases the lock.
	s.Close()

	// After close, cleanup should be able to remove the non-persistent tree.
	removed, err := config.RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(removed) != 1 || removed[0] != "live" {
		t.Fatalf("expected [live] to be removed after close, got %v", removed)
	}
}

// TestSaveAcquiresLock verifies that saving a not-yet-persisted root session
// creates the directory and acquires the lifetime lock, so a concurrent
// cleanup process is blocked.
func TestSaveAcquiresLock(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Sessions: filepath.Join(root, "sessions")}

	// A fresh root session (not persisted yet).
	s := NewRootSession(config.SessionConfig{Name: "transient", Persist: false}, paths, runtimeconfig.Catalog{})
	defer s.Close()

	// First save creates the dir and acquires the lock.
	if err := s.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	lockFile := config.SessionLockFile(s.SessionDir)
	if _, err := os.Stat(lockFile); err != nil {
		t.Fatalf("lock file not created after save: %v", err)
	}
	out, err := runPythonLockCheck(t, lockFile)
	if err != nil {
		t.Fatalf("child lock check: %v", err)
	}
	if out != "BLOCKED\n" {
		t.Fatalf("second process should be BLOCKED after save, got %q", out)
	}
}

// TestChildSessionSharesRootLock verifies that a child session's lock resolves
// to the root directory (not the child's own directory), so the whole root tree
// is protected as a unit.
func TestChildSessionSharesRootLock(t *testing.T) {
	root := t.TempDir()
	paths := config.Paths{Sessions: filepath.Join(root, "sessions")}

	// Create a root session.
	rootDoc := config.NewSessionDoc(config.SessionConfig{Name: "root", Persist: true})
	if err := config.SaveSessionDoc(config.RootSessionDir(paths, "root"), rootDoc, nil); err != nil {
		t.Fatalf("save root: %v", err)
	}

	// Create a child beneath the root (root/agents/child/).
	childDir := config.ChildSessionDir(config.RootSessionDir(paths, "root"), "child")
	childDoc := config.NewSessionDocWithIdentity(
		config.SessionConfig{Name: "child", Persist: true},
		config.SessionIdentity{ID: "child-id", ParentID: rootDoc.Identity.ID, RootID: rootDoc.Identity.ID, Depth: 1},
	)
	if err := config.SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	// Build the child session directly (the load path for children is separate).
	child := NewChildSession(config.SessionConfig{Name: "child"}, childDoc.Identity, config.RootSessionDir(paths, "root"), paths, runtimeconfig.Catalog{})
	// The root dir the child locks must be the root session dir.
	if child.rootDir() != config.RootSessionDir(paths, "root") {
		t.Fatalf("child rootDir = %q, want root %q", child.rootDir(), config.RootSessionDir(paths, "root"))
	}
	// Acquiring the child's lock should block a second process from the root.
	// Materializing the child's tree (first save) takes the root lease.
	if err := child.ensureTree(); err != nil {
		t.Fatalf("child ensureTree: %v", err)
	}
	defer child.Close()
	out, err := runPythonLockCheck(t, config.SessionLockFile(config.RootSessionDir(paths, "root")))
	if err != nil {
		t.Fatalf("child lock check: %v", err)
	}
	if out != "BLOCKED\n" {
		t.Fatalf("second process should be BLOCKED at root while child is loaded, got %q", out)
	}
}

func TestLifetimeAcquisitionFailurePreventsSaveAndLoad(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	s := NewRootSession(config.SessionConfig{Name: "blocked"}, paths, runtimeconfig.Catalog{})
	if err := os.MkdirAll(s.SessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	lock, err := config.NewSessionLock(s.SessionDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.Acquire(); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err == nil {
		t.Fatal("save allowed without lease")
	}
	if _, err := os.Stat(config.SessionFilePath(s.SessionDir)); !os.IsNotExist(err) {
		t.Fatalf("unexpected write: %v", err)
	}
	if _, err := LoadRootSession(s.Doc, "blocked", paths, runtimeconfig.Catalog{}); err == nil {
		t.Fatal("load allowed without lease")
	}
	s.Close()
	if err := s.ensureTree(); err == nil {
		t.Fatal("closed session materialized its tree")
	}
}

func TestLifetimeParentCloseKeepsChildAndWorkerProtected(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	parent := NewRootSession(config.SessionConfig{Name: "root"}, paths, runtimeconfig.Catalog{})
	if err := parent.Save(); err != nil {
		t.Fatal(err)
	}
	child := NewChildSession(config.SessionConfig{Name: "child"}, config.SessionIdentity{Depth: 1}, parent.SessionDir, paths, runtimeconfig.Catalog{})
	if err := child.Save(); err != nil {
		t.Fatal(err)
	}
	release, err := child.retainWorker()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	parent.Close()
	child.Close()
	removed, err := config.RemoveNonPersistentSessions(paths, "")
	if err != nil || len(removed) != 0 {
		t.Fatalf("live worker removed: %v %v", removed, err)
	}
	release()
	removed, err = config.RemoveNonPersistentSessions(paths, "")
	if err != nil || len(removed) != 1 {
		t.Fatalf("inactive tree retained: %v %v", removed, err)
	}
}

func TestLifetimeCrossProcessChildSurvivesParentRelease(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	parent := NewRootSession(config.SessionConfig{Name: "root"}, paths, runtimeconfig.Catalog{})
	if err := parent.Save(); err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	cmd := exec.Command("python3", "-c", `import fcntl,sys
f=open(sys.argv[1],"r+")
fcntl.flock(f,fcntl.LOCK_SH|fcntl.LOCK_NB)
print("ready",flush=True)
sys.stdin.read()
`, config.SessionLockFile(parent.SessionDir))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	ready := make([]byte, 6)
	if _, err := io.ReadFull(stdout, ready); err != nil {
		t.Fatal(err)
	}
	parent.Close()
	removed, err := config.RemoveNonPersistentSessions(paths, "")
	if err != nil || len(removed) != 0 {
		t.Fatalf("child unprotected: %v %v", removed, err)
	}
	// Abrupt child death must release its independent shared lease.
	_ = stdin.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	removed, err = config.RemoveNonPersistentSessions(paths, "")
	if err != nil || len(removed) != 1 {
		t.Fatalf("crash lease retained: %v %v", removed, err)
	}
}

func TestLifetimeLoadRejectsReplacementAndReleasesOnError(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	old := config.NewSessionDoc(config.SessionConfig{Name: "source"})
	replacement := config.NewSessionDoc(config.SessionConfig{Name: "source"})
	dir := config.RootSessionDir(paths, "source")
	if err := config.SaveSessionDoc(dir, replacement, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRootSession(old, "source", paths, runtimeconfig.Catalog{}); err == nil {
		t.Fatal("accepted replaced session")
	}
	lock, err := config.NewSessionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.Acquire(); err != nil {
		t.Fatalf("load failure leaked lease: %v", err)
	}
}

func TestSaveAsTransactionBusyAndMedia(t *testing.T) {
	paths := config.Paths{Sessions: filepath.Join(t.TempDir(), "sessions")}
	s := NewRootSession(config.SessionConfig{Name: "before"}, paths, runtimeconfig.Catalog{})
	defer s.Close()
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	old := s.SessionDir
	identity, initial := s.Doc.Identity, s.Doc.Initial
	s.InitWorkspace()
	if err := os.MkdirAll(s.Workspace.Dir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Workspace.Dir(), "image"), []byte("image"), 0644); err != nil {
		t.Fatal(err)
	}
	child := NewChildSession(config.SessionConfig{Name: "child"}, config.SessionIdentity{Depth: 1, ParentID: identity.ID}, old, paths, runtimeconfig.Catalog{})
	if err := child.ensureTree(); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAs("after", true); err == nil {
		t.Fatal("renamed under live child")
	}
	child.Close()
	release, err := s.retainWorker()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAs("after", true); err == nil {
		t.Fatal("renamed under worker")
	}
	release()
	if err := s.SaveAs("after", false); err != nil {
		t.Fatal(err)
	}
	if s.Doc.Identity != identity || !reflect.DeepEqual(s.Doc.Initial, initial) || s.Doc.Config.Persist {
		t.Fatal("rename changed identity/provenance/persist")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("source survived: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(s.Workspace.Dir(), "image")); err != nil || string(b) != "image" {
		t.Fatalf("media: %q %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(s.Workspace.Dir(), "new"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old path resurrected")
	}
}

func TestSaveAsCommitFailureRollsBack(t *testing.T) {
	paths := config.Paths{Sessions: filepath.Join(t.TempDir(), "sessions")}
	s := NewRootSession(config.SessionConfig{Name: "before"}, paths, runtimeconfig.Catalog{})
	defer s.Close()
	old := config.RootSessionDir(paths, "before")
	// Materialize the tree (dir + lease) without writing a document, then place
	// a directory at chat.json to deterministically reject the document commit.
	if err := s.ensureTree(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config.SessionFilePath(old), 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAs("after", true); err == nil {
		t.Fatal("expected commit failure")
	}
	if s.SessionDir != old || s.Doc.Config.Name != "before" || s.Doc.Config.Persist {
		t.Fatal("failed rename mutated state")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.RootSessionDir(paths, "after")); !os.IsNotExist(err) {
		t.Fatal("destination remains")
	}
}

// TestSaveAsRejectsConcurrentWriter verifies that a concurrent process holding
// the exclusive admission (another process's in-place writer or rename)
// rejects a rename from this process: writers and the rename transaction
// never interleave across processes.
func TestSaveAsRejectsConcurrentWriter(t *testing.T) {
	paths := config.Paths{Sessions: filepath.Join(t.TempDir(), "sessions")}
	s := NewRootSession(config.SessionConfig{Name: "before"}, paths, runtimeconfig.Catalog{})
	defer s.Close()
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	// Simulate a concurrent process that attempted the exclusive admission:
	// it took the gate (EX) and failed at the use-file conversion (session
	// holds SH). Its Exclusive failure path restores its own use SH and
	// releases the gate. After that, it holds a shared lease on the use file.
	gate, err := os.OpenFile(filepath.Join(s.SessionDir, ".squid-os.gate"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	use, err := os.OpenFile(filepath.Join(s.SessionDir, ".squid-os.use"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer use.Close()
	if err := syscall.Flock(int(gate.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Flock(int(use.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // fails: session holds SH
	_ = syscall.Flock(int(use.Fd()), syscall.LOCK_SH)                 // Exclusive failure cleanup
	_ = syscall.Flock(int(gate.Fd()), syscall.LOCK_UN)                // release gate
	// The rename must be rejected at the exclusive admission (the concurrent
	// writer's shared lease blocks the use-file conversion).
	if err := s.SaveAs("after", true); err == nil {
		t.Fatal("rename allowed under an active exclusive writer")
	}
	if s.Doc.Config.Name != "before" || s.Doc.Config.Persist {
		t.Fatal("failed rename mutated state")
	}
}

func TestNewRootExclusiveCreation(t *testing.T) {
	paths := config.Paths{Sessions: filepath.Join(t.TempDir(), "sessions")}
	first := NewRootSession(config.SessionConfig{Name: "same"}, paths, runtimeconfig.Catalog{})
	defer first.Close()
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	second := NewRootSession(config.SessionConfig{Name: "same"}, paths, runtimeconfig.Catalog{})
	defer second.Close()
	if err := second.Save(); err == nil {
		t.Fatal("overwrote existing root")
	}
	if second.Doc.Config.Persist {
		t.Fatal("failed exclusive creation promoted persist")
	}
}

// TestSaveAsExistingDestinationDocumentIsRejected verifies that a rename whose
// destination directory already contains a chat.json (an external writer that
// raced the NOREPLACE move, or a stale destination left from a crash) is
// rejected without overwriting the existing document, and the source tree is
// rolled back untouched.
func TestSaveAsExistingDestinationDocumentIsRejected(t *testing.T) {
	paths := config.Paths{Sessions: t.TempDir()}
	src := NewRootSession(config.SessionConfig{Name: "before", Persist: true}, paths, runtimeconfig.Catalog{})
	defer src.Close()
	if err := src.Save(); err != nil {
		t.Fatal(err)
	}
	// An external process creates the destination tree with its own document.
	dest := config.RootSessionDir(paths, "after")
	other := config.NewSessionDoc(config.SessionConfig{Name: "after"})
	if err := config.SaveSessionDoc(dest, other, nil); err != nil {
		t.Fatal(err)
	}
	if err := src.SaveAs("after", true); err == nil {
		t.Fatal("rename committed over an existing destination document")
	}
	// The destination document must be the external one, untouched.
	got, err := config.LoadSessionDoc(dest)
	if err != nil {
		t.Fatalf("load destination: %v", err)
	}
	if got.Identity.ID != other.Identity.ID {
		t.Fatal("destination document was overwritten")
	}
	// The source tree rolled back: still named before, still loadable.
	if src.Doc.Config.Name != "before" || !src.Doc.Config.Persist {
		t.Fatal("source state mutated by failed rename")
	}
	if _, err := config.LoadSessionDoc(config.RootSessionDir(paths, "before")); err != nil {
		t.Fatalf("source tree lost after rollback: %v", err)
	}
	if _, err := os.Stat(config.RootSessionDir(paths, "after")); err == nil {
		// The destination dir was created externally and is not ours to
		// delete; only its document must be untouched.
	}
}
