// Package audit records MCP tool calls without their content.
package audit

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/aysakaysa/wawow/internal/store"
)

type Log struct{ db *sql.DB }

func Open(path string, key []byte) (*Log, error) {
	db, err := store.OpenAudit(path, key)
	if err != nil {
		return nil, err
	}
	return &Log{db: db}, nil
}

func (l *Log) Close() error { return l.db.Close() }

// HashArgs returns the SHA-256 of the canonical JSON encoding of args.
func HashArgs(args any) string {
	b, _ := json.Marshal(args)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Record writes one entry. errMsg must be a generic error string, never content.
func (l *Log) Record(tool string, args any, count int, d time.Duration, errMsg string) {
	if l == nil {
		return
	}
	var e any
	if errMsg != "" {
		if len(errMsg) > 200 {
			errMsg = errMsg[:200]
		}
		e = errMsg
	}
	_, _ = l.db.Exec(`INSERT INTO audit_log (ts, tool, args_hash, result_count, duration_ms, error) VALUES (?,?,?,?,?,?)`,
		time.Now().Unix(), tool, HashArgs(args), count, d.Milliseconds(), e)
}

// DB exposes the handle for tests and status.
func (l *Log) DB() *sql.DB { return l.db }
