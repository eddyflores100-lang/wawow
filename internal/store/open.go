// Package store opens the SQLCipher databases and provides typed access.
// Writer is used only by the collector; Reader is used by the MCP server.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"sort"
	"strings"

	sqlite3 "github.com/mattn/go-sqlite3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var drv = &sqlite3.SQLiteDriver{}

// connector opens a SQLCipher connection (keyed via the hexkey URI
// parameter) and applies per-connection settings.
type connector struct {
	dsn      string
	readOnly bool
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	sc := conn.(*sqlite3.SQLiteConn)
	// Refuse to run on plain SQLite: it would ignore the key and write plaintext.
	if v := connCipherVersion(sc); v == "" {
		sc.Close()
		return nil, errors.New("store: binary is not linked against SQLCipher; refusing to open (rebuild with `make build`)")
	}
	stmts := []string{
		"PRAGMA cipher_memory_security = OFF",
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 10000",
		"PRAGMA synchronous = NORMAL",
	}
	if c.readOnly {
		stmts = append(stmts, "PRAGMA query_only = ON")
	}
	for _, s := range stmts {
		if _, err := sc.Exec(s, nil); err != nil {
			sc.Close()
			return nil, fmt.Errorf("sqlcipher %q: %w", strings.SplitN(s, " =", 2)[0], err)
		}
	}
	// Verify the key: this read fails on a wrong key or a non-SQLCipher file.
	rows, err := sc.Query("SELECT count(*) FROM sqlite_master", nil)
	if err != nil {
		sc.Close()
		return nil, fmt.Errorf("open encrypted db (wrong key?): %w", err)
	}
	rows.Close()
	return sc, nil
}

func connCipherVersion(sc *sqlite3.SQLiteConn) string {
	rows, err := sc.Query("PRAGMA cipher_version", nil)
	if err != nil {
		return ""
	}
	defer rows.Close()
	dest := make([]driver.Value, 1)
	if rows.Next(dest) != nil {
		return ""
	}
	switch v := dest[0].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func (c *connector) Driver() driver.Driver { return drv }

// OpenRaw opens an encrypted database file. readOnly sets query_only, which
// blocks writes at the SQL layer while still allowing WAL reads when no
// writer is running.
func OpenRaw(path string, key []byte, readOnly bool) (*sql.DB, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("store: key must be 32 bytes")
	}
	q := url.Values{}
	// SQLCipher reads the raw 256-bit key from the URI, so the database is
	// keyed before the driver runs any statement. (No PBKDF2: the key is random.)
	q.Set("hexkey", hex.EncodeToString(key))
	q.Set("_txlock", "immediate")
	q.Set("_busy_timeout", "10000")
	dsn := "file:" + path + "?" + q.Encode()
	db := sql.OpenDB(&connector{dsn: dsn, readOnly: readOnly})
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if !readOnly {
		if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
			db.Close()
			return nil, err
		}
		_ = os.Chmod(path, 0o600)
	}
	return db, nil
}

// migrate applies embedded migrations with the given prefix, tracking the
// version in PRAGMA user_version.
func migrate(db *sql.DB, prefix string) error {
	names, err := fs.Glob(migrationsFS, "migrations/"+prefix+"*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for i, name := range names {
		if i < version {
			continue
		}
		body, err := migrationsFS.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// CipherVersion reports the linked SQLCipher version ("" if not SQLCipher).
func CipherVersion(db *sql.DB) string {
	var v sql.NullString
	_ = db.QueryRow("PRAGMA cipher_version").Scan(&v)
	return v.String
}

// OpenAudit opens (and migrates) the audit database.
func OpenAudit(path string, key []byte) (*sql.DB, error) {
	db, err := OpenRaw(path, key, false)
	if err != nil {
		return nil, err
	}
	if err := migrate(db, "audit_"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
