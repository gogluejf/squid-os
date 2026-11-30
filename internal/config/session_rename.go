package config

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// RenameSessionTree moves a root directory without replacing any destination.
// The caller must separately coordinate runtime writers and hold a lifetime
// lease. This filesystem primitive is NOT a save/rename transaction.
// Unsupported renameat2 filesystems fail closed; never fall back to os.Rename.
func RenameSessionTree(paths Paths, oldName, newName string) (string, error) {
	return renameSessionTree(paths, oldName, newName, func(oldDir, newDir string) error {
		return unix.Renameat2(unix.AT_FDCWD, oldDir, unix.AT_FDCWD, newDir, unix.RENAME_NOREPLACE)
	})
}

// move is injected per call for deterministic failure/race tests, not globally.
func renameSessionTree(paths Paths, oldName, newName string, move func(string, string) error) (newDir string, err error) {
	if err := ValidateSessionName(oldName); err != nil {
		return "", fmt.Errorf("invalid source name: %w", err)
	}
	if err := ValidateSessionName(newName); err != nil {
		return "", fmt.Errorf("invalid new name: %w", err)
	}

	oldDir := RootSessionDir(paths, oldName)
	newDir = RootSessionDir(paths, newName)

	// Source must be an actual directory, not a symlink to another tree.
	source, err := os.Lstat(oldDir)
	if err != nil {
		return "", fmt.Errorf("source session %s: %w", oldDir, err)
	}
	if !source.IsDir() {
		return "", fmt.Errorf("source session %s is not a directory", oldDir)
	}
	if oldDir == newDir {
		return oldDir, nil
	}

	// Destination must not exist (no overwriting, including dangling
	// symlinks). os.Lstat does not follow symlinks, so a dangling symlink at
	// the destination is treated as "already exists" and rejected rather than
	// silently replaced.
	if _, err := os.Lstat(newDir); err == nil {
		return "", fmt.Errorf("destination session %s already exists", newDir)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("lstat destination %s: %w", newDir, err)
	}

	// Ensure the parent directory exists (it should, but be safe).
	if err := os.MkdirAll(filepath.Dir(newDir), 0755); err != nil {
		return "", fmt.Errorf("create parent dir: %w", err)
	}

	// Perform the atomic rename. This is the authoritative collision check.
	if err := move(oldDir, newDir); err != nil {
		return "", fmt.Errorf("rename session %s -> %s: %w", oldDir, newDir, err)
	}

	return newDir, nil
}

// ValidateNewSessionName checks that creating a brand-new session with the
// given name would not overwrite an existing session directory (including a
// dangling symlink). This is used for the `--save-name new` case (no
// --session), where the session does not exist yet. A rename of an existing
// session uses RenameSessionTree instead.
func ValidateNewSessionName(paths Paths, name string) error {
	if err := ValidateSessionName(name); err != nil {
		return err
	}
	destDir := RootSessionDir(paths, name)
	// os.Lstat does not follow symlinks, so a dangling symlink is rejected.
	if _, err := os.Lstat(destDir); err == nil {
		return fmt.Errorf("session %q already exists", name)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("lstat session %s: %w", destDir, err)
	}
	return nil
}

// SaveSessionTo creates an exclusively reserved new destination. Runtime
// renames use chat.Session.SaveAs instead; this is a low-level creation helper.
func SaveSessionTo(paths Paths, sessionDir, destName string, doc SessionDoc, tally *TokenTally) error {
	if err := ValidateSessionName(destName); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.Sessions, 0755); err != nil {
		return err
	}
	destDir := RootSessionDir(paths, destName)
	if err := os.Mkdir(destDir, 0755); err != nil {
		return err
	}
	return SaveSessionDoc(destDir, doc, tally)
}
