package wa

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/aysakaysa/wawow/internal/logx"
	"github.com/aysakaysa/wawow/internal/store"
)

// whatsmeow's device store must work on top of an encrypted SQLCipher handle.
func TestSessionStoreOnSQLCipher(t *testing.T) {
	k := make([]byte, 32)
	rand.Read(k)
	path := filepath.Join(t.TempDir(), "session.db")
	db, err := store.OpenRaw(path, k, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := New(context.Background(), db, logx.WALogger{L: logx.New(io.Discard, slog.LevelInfo)}, Options{RequireFullSync: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.HasSession() || c.IsLoggedIn() {
		t.Fatal("fresh store should have no session")
	}
	var tables int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'whatsmeow_%'`).Scan(&tables); err != nil || tables < 5 {
		t.Fatalf("whatsmeow tables not created: %d %v", tables, err)
	}
	if store.CipherVersion(db) == "" {
		t.Fatal("session db is not SQLCipher")
	}
}
