package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoSessionArtifactsInSourceTree is a tripwire: session runtime artifacts
// (lock/gate/use files, session dirs) must never appear inside the source tree.
// They are created next to Paths.Sessions at first save; any occurrence under
// the repository means code or a test resolved a session path against the
// working directory. Failing here beats discovering the junk in Nautilus.
func TestNoSessionArtifactsInSourceTree(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..") // repo root from internal/config

	var offenders []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // unreadable dir: skip, don't fail the walk
		}
		if info.IsDir() {
			if info.Name() == ".git" || info.Name() == "vendor" {
				return filepath.SkipDir
			}
			if info.Name() == "sessions" && !strings.HasPrefix(path, filepath.Join(root, ".squid-os")) {
				// A "sessions" dir directly under the repo or a package dir is
				// always suspect; allow only the top-level config layout which
				// does not exist in-repo.
				offenders = append(offenders, path)
			}
			return nil
		}
		switch info.Name() {
		case ".squid-os.lock", ".squid-os.gate", ".squid-os.use":
			offenders = append(offenders, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offenders) > 0 {
		t.Errorf("session runtime artifacts found in source tree (%d): %v — a session path resolved against the working directory; set Paths.Sessions explicitly or save into a temp dir", len(offenders), offenders)
	}
}
