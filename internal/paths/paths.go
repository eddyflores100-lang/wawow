// Package paths resolves the wawow data directory and its files.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dirs holds every on-disk location wawow uses.
type Dirs struct {
	Root    string
	Session string // whatsmeow device store (SQLCipher)
	Data    string // messages (SQLCipher)
	Audit   string // MCP audit log (SQLCipher)
	Media   string
	Logs    string
	Config  string
	Lock    string
}

// Resolve returns the data directory: $WAWOW_HOME if set, else
// ~/Library/Application Support/wawow.
func Resolve() (Dirs, error) {
	root := os.Getenv("WAWOW_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Dirs{}, err
		}
		root = filepath.Join(home, "Library", "Application Support", "wawow")
	}
	return Dirs{
		Root:    root,
		Session: filepath.Join(root, "session.db"),
		Data:    filepath.Join(root, "wawow.db"),
		Audit:   filepath.Join(root, "audit.db"),
		Media:   filepath.Join(root, "media"),
		Logs:    filepath.Join(root, "logs"),
		Config:  filepath.Join(root, "config.toml"),
		Lock:    filepath.Join(root, "wa.lock"),
	}, nil
}

// Ensure creates the directory tree with 0700 permissions.
func (d Dirs) Ensure() error {
	for _, p := range []string{d.Root, d.Media, d.Logs} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// CloudSyncWarning returns a non-empty warning if the data dir lives in a
// folder that a cloud service syncs.
func (d Dirs) CloudSyncWarning() string {
	home, _ := os.UserHomeDir()
	risky := []string{
		filepath.Join(home, "Library", "Mobile Documents"),
		filepath.Join(home, "Library", "CloudStorage"),
		filepath.Join(home, "Dropbox"),
		filepath.Join(home, "Google Drive"),
		filepath.Join(home, "OneDrive"),
	}
	abs, _ := filepath.Abs(d.Root)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	for _, r := range risky {
		if strings.HasPrefix(abs, r) {
			return fmt.Sprintf("data directory %s is inside a cloud-synced folder; move it (set WAWOW_HOME)", d.Root)
		}
	}
	return ""
}
