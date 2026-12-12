// Package media stores attachments encrypted at rest (AES-256-GCM).
package media

import (
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aysakaysa/wawow/internal/cryptox"
)

type Store struct {
	Dir string
	Key []byte // media key derived from the master key
}

func aad(chat, id string) []byte { return []byte(chat + "\x00" + id) }

// PathFor returns media/<chat_hash>/<yyyy-mm>/<id>.<ext>.enc (relative to Dir).
func PathFor(chat, id, mimeType string, ts int64) string {
	h := sha256.Sum256([]byte(chat))
	ext := ".bin"
	if exts, _ := mime.ExtensionsByType(strings.Split(mimeType, ";")[0]); len(exts) > 0 {
		ext = exts[len(exts)-1]
	}
	safe := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, id)
	return filepath.Join(hex.EncodeToString(h[:8]), time.Unix(ts, 0).UTC().Format("2006-01"), safe+ext+".enc")
}

// Write encrypts data and writes it (0600). Returns the relative path.
func (s Store) Write(chat, id, mimeType string, ts int64, data []byte) (string, error) {
	rel := PathFor(chat, id, mimeType, ts)
	full := filepath.Join(s.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return "", err
	}
	sealed, err := cryptox.Seal(s.Key, data, aad(chat, id))
	if err != nil {
		return "", err
	}
	tmp := full + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return "", err
	}
	return rel, os.Rename(tmp, full)
}

// Read decrypts a stored attachment in memory.
func (s Store) Read(rel, chat, id string) ([]byte, error) {
	sealed, err := os.ReadFile(filepath.Join(s.Dir, filepath.Clean(rel)))
	if err != nil {
		return nil, err
	}
	return cryptox.Open(s.Key, sealed, aad(chat, id))
}

func (s Store) Remove(rel string) {
	if rel != "" {
		_ = os.Remove(filepath.Join(s.Dir, filepath.Clean(rel)))
	}
}
