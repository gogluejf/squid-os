package config

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// SessionLock protects a root tree from cleanup. Runtime owners (including
// children) independently acquire shared leases; cleanup acquires exclusive.
// These are NOT writer/rename locks. Descriptors are not inherited across exec.
// Release never unlinks the stable .squid-os.lock file.
type SessionLock struct {
	// dir is the session root directory the lock protects.
	dir string
	// f is the open file descriptor for the lock file. Nil after Close.
	f    *os.File
	held bool
}

// NewSessionLock opens (creating if needed) the advisory lock file for the
// session root at dir. The lock is not acquired yet — call Acquire() to take
// it. The lock file itself is a stable, per-session file: it is never
// renamed, removed, or recreated while held.
func NewSessionLock(dir string) (*SessionLock, error) {
	if dir == "" {
		return nil, fmt.Errorf("session lock requires non-empty directory")
	}
	lockFile := filepath.Join(dir, ".squid-os.lock")
	f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open session lock %s: %w", lockFile, err)
	}
	return &SessionLock{dir: dir, f: f}, nil
}

// Acquire takes exclusive nonblocking cleanup protection.
func (l *SessionLock) Acquire() error { return l.acquire(syscall.LOCK_EX | syscall.LOCK_NB) }

// AcquireShared takes a nonblocking runtime lifetime lease.
func (l *SessionLock) AcquireShared() error { return l.acquire(syscall.LOCK_SH | syscall.LOCK_NB) }

// AcquireBlocking takes exclusive protection, waiting for runtime leases.
func (l *SessionLock) AcquireBlocking() error { return l.acquire(syscall.LOCK_EX) }

func (l *SessionLock) acquire(mode int) error {
	if l.f == nil {
		return fmt.Errorf("lock already closed")
	}
	if err := syscall.Flock(int(l.f.Fd()), mode); err != nil {
		return fmt.Errorf("acquire session lock %s: %w", l.dir, err)
	}
	// Cleanup may have removed the tree after open but before flock. Never
	// authorize work on an unlinked inode or a replacement directory's lock.
	opened, err := l.f.Stat()
	if err == nil {
		var current os.FileInfo
		current, err = os.Stat(SessionLockFile(l.dir))
		if err == nil && !os.SameFile(opened, current) {
			err = fmt.Errorf("session lock replaced")
		}
	}
	if err != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		return fmt.Errorf("verify session lock %s: %w", l.dir, err)
	}
	l.held = true
	return nil
}

// Close releases the lock and closes the file descriptor. The lock file is
// left in place (not unlinked) so that future processes can re-acquire it
// without a race.
func (l *SessionLock) Close() error {
	if l.f == nil {
		return nil
	}
	// Release the lock. The fd close will also release it.
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	err := l.f.Close()
	l.f = nil
	l.held = false
	return err
}

// IsHeld reports whether this lock has been acquired by this process.
// It does NOT report whether another process holds the lock.
func (l *SessionLock) IsHeld() bool {
	return l.held
}

// SessionLockFile returns the path to the lock file for a session directory.
func SessionLockFile(sessionDir string) string {
	return filepath.Join(sessionDir, ".squid-os.lock")
}

// Rebind updates path verification after the protected tree has moved.
func (l *SessionLock) Rebind(dir string) { l.dir = dir }

// TreeUse coordinates cached paths independently from cleanup protection.
// Every admission/conversion holds gate; failed exclusive conversion restores
// the owner's shared lease before another admission can proceed.
type TreeUse struct{ gate, use *os.File }

func OpenTreeUse(dir string) (*TreeUse, error) {
	g, err := os.OpenFile(filepath.Join(dir, ".squid-os.gate"), os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, err
	}
	u, err := os.OpenFile(filepath.Join(dir, ".squid-os.use"), os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		g.Close()
		return nil, err
	}
	t := &TreeUse{g, u}
	if err := syscall.Flock(int(g.Fd()), syscall.LOCK_EX); err != nil {
		t.Close()
		return nil, err
	}
	defer syscall.Flock(int(g.Fd()), syscall.LOCK_UN)
	opened, err := u.Stat()
	current, statErr := os.Stat(filepath.Join(dir, ".squid-os.use"))
	if err != nil || statErr != nil || !os.SameFile(opened, current) {
		t.Close()
		return nil, fmt.Errorf("session tree moved during admission")
	}
	if err := syscall.Flock(int(u.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}
func (t *TreeUse) Exclusive() (func(), error) {
	if err := syscall.Flock(int(t.gate.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("session tree busy: %w", err)
	}
	if err := syscall.Flock(int(t.use.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Flock(int(t.use.Fd()), syscall.LOCK_SH)
		_ = syscall.Flock(int(t.gate.Fd()), syscall.LOCK_UN)
		return nil, fmt.Errorf("session tree busy: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(t.use.Fd()), syscall.LOCK_SH)
		_ = syscall.Flock(int(t.gate.Fd()), syscall.LOCK_UN)
	}, nil
}
func (t *TreeUse) Close() { t.use.Close(); t.gate.Close() }
