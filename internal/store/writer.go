package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// Writer is the collector's read-write handle on wawow.db.
type Writer struct{ db *sql.DB }

// OpenWriter opens (and migrates) wawow.db for writing.
func OpenWriter(path string, key []byte) (*Writer, error) {
	db, err := OpenRaw(path, key, false)
	if err != nil {
		return nil, err
	}
	if err := migrate(db, "0"); err != nil {
		db.Close()
		return nil, err
	}
	return &Writer{db: db}, nil
}

func (w *Writer) Close() error { return w.db.Close() }
func (w *Writer) DB() *sql.DB  { return w.db }
func now() int64               { return time.Now().Unix() }
func nz(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func nzi(i int64) any {
	if i == 0 {
		return nil
	}
	return i
}
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// UpsertMessage inserts or refreshes a message. Existing deleted/edited state
// is preserved so a late history-sync copy cannot resurrect revoked content.
func (w *Writer) UpsertMessage(m Message) (inserted bool, err error) {
	var mentions any
	if len(m.MentionedJIDs) > 0 {
		b, _ := json.Marshal(m.MentionedJIDs)
		mentions = string(b)
	}
	var exists int
	_ = w.db.QueryRow(`SELECT 1 FROM messages WHERE chat_jid=? AND id=?`, m.ChatJID, m.ID).Scan(&exists)
	_, err = w.db.Exec(`
INSERT INTO messages (chat_jid, id, sender_jid, sender_alt, from_me, ts, type, raw_type, body,
  quoted_id, quoted_sender, mentioned_jids, is_forwarded, is_view_once, expires_at,
  media_mime, media_filename, media_size, media_status)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (chat_jid, id) DO UPDATE SET
  sender_jid = coalesce(excluded.sender_jid, sender_jid),
  sender_alt = coalesce(excluded.sender_alt, sender_alt),
  body = CASE WHEN messages.is_deleted = 1 OR messages.edited_at IS NOT NULL THEN messages.body ELSE excluded.body END,
  quoted_id = coalesce(excluded.quoted_id, quoted_id),
  quoted_sender = coalesce(excluded.quoted_sender, quoted_sender),
  mentioned_jids = coalesce(excluded.mentioned_jids, mentioned_jids),
  media_mime = coalesce(excluded.media_mime, media_mime),
  media_filename = coalesce(excluded.media_filename, media_filename),
  media_size = coalesce(excluded.media_size, media_size)`,
		m.ChatJID, m.ID, nz(m.SenderJID), nz(m.SenderAlt), b2i(m.FromMe), m.TS, m.Type, nz(m.RawType), nz(m.Body),
		nz(m.QuotedID), nz(m.QuotedSender), mentions, b2i(m.IsForwarded), b2i(m.IsViewOnce), nzi(m.ExpiresAt),
		nz(m.MediaMime), nz(m.MediaFilename), nzi(m.MediaSize), nz(m.MediaStatus))
	if err != nil {
		return false, err
	}
	inserted = exists == 0
	_, err = w.db.Exec(`UPDATE chats SET last_message_at = max(coalesce(last_message_at,0), ?) WHERE jid = ?`, m.TS, m.ChatJID)
	return inserted, err
}

// ApplyEdit replaces the body of an existing message.
func (w *Writer) ApplyEdit(chat, id, body string, editedAt int64) error {
	_, err := w.db.Exec(`UPDATE messages SET body = ?, edited_at = ? WHERE chat_jid = ? AND id = ? AND is_deleted = 0`,
		nz(body), editedAt, chat, id)
	return err
}

// ApplyRevoke marks a message deleted, clearing its content unless keep.
func (w *Writer) ApplyRevoke(chat, id string, keep bool) error {
	q := `UPDATE messages SET is_deleted = 1, body = NULL, media_path = NULL WHERE chat_jid = ? AND id = ?`
	if keep {
		q = `UPDATE messages SET is_deleted = 1 WHERE chat_jid = ? AND id = ?`
	}
	_, err := w.db.Exec(q, chat, id)
	return err
}

func (w *Writer) MediaPathFor(chat, id string) string {
	var p sql.NullString
	_ = w.db.QueryRow(`SELECT media_path FROM messages WHERE chat_jid=? AND id=?`, chat, id).Scan(&p)
	return p.String
}

func (w *Writer) SetMedia(chat, id, path, status string) error {
	_, err := w.db.Exec(`UPDATE messages SET media_path = ?, media_status = ? WHERE chat_jid = ? AND id = ?`, nz(path), status, chat, id)
	return err
}

func (w *Writer) UpsertReaction(chat, msgID, sender, emoji string, ts int64) error {
	if emoji == "" {
		_, err := w.db.Exec(`DELETE FROM reactions WHERE chat_jid=? AND message_id=? AND sender_jid=?`, chat, msgID, sender)
		return err
	}
	_, err := w.db.Exec(`INSERT INTO reactions (chat_jid, message_id, sender_jid, emoji, ts) VALUES (?,?,?,?,?)
ON CONFLICT (chat_jid, message_id, sender_jid) DO UPDATE SET emoji = excluded.emoji, ts = excluded.ts`,
		chat, msgID, sender, emoji, ts)
	return err
}

// EnsureChat creates a chat row if missing and fills an empty name.
func (w *Writer) EnsureChat(c Chat) error {
	_, err := w.db.Exec(`INSERT INTO chats (jid, name, type, description, created_at, ephemeral_seconds, updated_at)
VALUES (?,?,?,?,?,?,?)
ON CONFLICT (jid) DO UPDATE SET
  name = coalesce(excluded.name, chats.name),
  description = coalesce(excluded.description, chats.description),
  created_at = coalesce(excluded.created_at, chats.created_at),
  updated_at = excluded.updated_at`,
		c.JID, nz(c.Name), c.Type, nz(c.Description), nzi(c.CreatedAt), c.EphemeralSeconds, now())
	return err
}

func (w *Writer) SetChatFlag(jid, column string, v bool) error {
	switch column {
	case "is_archived", "is_muted", "is_pinned":
	default:
		return errors.New("store: bad chat flag")
	}
	_, err := w.db.Exec(`UPDATE chats SET `+column+` = ?, updated_at = ? WHERE jid = ?`, b2i(v), now(), jid)
	return err
}

func (w *Writer) SetEphemeral(jid string, seconds int64) error {
	_, err := w.db.Exec(`UPDATE chats SET ephemeral_seconds = ?, updated_at = ? WHERE jid = ?`, seconds, now(), jid)
	return err
}

// UpsertContact merges non-empty fields into the contact row.
func (w *Writer) UpsertContact(c Contact) error {
	_, err := w.db.Exec(`INSERT INTO contacts (jid, phone, lid, saved_name, push_name, business_name, is_me, updated_at)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT (jid) DO UPDATE SET
  phone = coalesce(excluded.phone, contacts.phone),
  lid = coalesce(excluded.lid, contacts.lid),
  saved_name = coalesce(excluded.saved_name, contacts.saved_name),
  push_name = coalesce(excluded.push_name, contacts.push_name),
  business_name = coalesce(excluded.business_name, contacts.business_name),
  is_me = max(contacts.is_me, excluded.is_me),
  updated_at = excluded.updated_at`,
		c.JID, nz(c.Phone), nz(c.LID), nz(c.SavedName), nz(c.PushName), nz(c.BusinessName), b2i(c.IsMe), now())
	return err
}

// ReplaceParticipants overwrites a group's participant list.
func (w *Writer) ReplaceParticipants(chat string, ps []Participant) error {
	tx, err := w.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM group_participants WHERE chat_jid = ?`, chat); err != nil {
		return err
	}
	for _, p := range ps {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO group_participants (chat_jid, member_jid, member_alt, role) VALUES (?,?,?,?)`,
			chat, p.MemberJID, nz(p.MemberAlt), p.Role); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (w *Writer) SetState(key, value string) error {
	_, err := w.db.Exec(`INSERT INTO sync_state (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (w *Writer) GetState(key string) string {
	var v sql.NullString
	_ = w.db.QueryRow(`SELECT value FROM sync_state WHERE key = ?`, key).Scan(&v)
	return v.String
}

func (w *Writer) Touch() { _ = w.SetState("last_event_at", strconv.FormatInt(now(), 10)) }

// ChatName returns the stored name of a chat (for name-based exclusion).
func (w *Writer) ChatName(jid string) string {
	var v sql.NullString
	_ = w.db.QueryRow(`SELECT name FROM chats WHERE jid = ?`, jid).Scan(&v)
	return v.String
}

// PurgeChat removes everything stored for a chat. Returns messages removed.
func (w *Writer) PurgeChat(jid string) (int64, error) {
	tx, err := w.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM messages WHERE chat_jid = ?`, jid)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	for _, q := range []string{
		`DELETE FROM reactions WHERE chat_jid = ?`,
		`DELETE FROM group_participants WHERE chat_jid = ?`,
		`DELETE FROM backfill_state WHERE chat_jid = ?`,
		`DELETE FROM chats WHERE jid = ?`,
	} {
		if _, err := tx.Exec(q, jid); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// AllChats returns (jid, name) for every chat.
func (w *Writer) AllChats() (map[string]string, error) {
	rows, err := w.db.Query(`SELECT jid, coalesce(name,'') FROM chats`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var j, n string
		if err := rows.Scan(&j, &n); err != nil {
			return nil, err
		}
		out[j] = n
	}
	return out, rows.Err()
}

// DeleteExpired removes disappearing messages past their expiry; returns
// the media paths of removed rows so the caller can delete the files.
func (w *Writer) DeleteExpired(at int64) ([]string, error) {
	rows, err := w.db.Query(`SELECT coalesce(media_path,'') FROM messages WHERE expires_at IS NOT NULL AND expires_at < ?`, at)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil && p != "" {
			paths = append(paths, p)
		}
	}
	rows.Close()
	_, err = w.db.Exec(`DELETE FROM messages WHERE expires_at IS NOT NULL AND expires_at < ?`, at)
	return paths, err
}

// ---- backfill ----

// SeedBackfill adds a pending row for every chat that has none.
func (w *Writer) SeedBackfill() error {
	_, err := w.db.Exec(`INSERT OR IGNORE INTO backfill_state (chat_jid, status, updated_at)
SELECT jid, 'pending', ? FROM chats WHERE type IN ('dm','group')`, now())
	return err
}

// EnqueueBackfill (re)queues a chat with priority, optionally bounded by until.
func (w *Writer) EnqueueBackfill(chat string, untilTS int64, priority int) error {
	_, err := w.db.Exec(`INSERT INTO backfill_state (chat_jid, status, priority, until_ts, updated_at) VALUES (?, 'pending', ?, ?, ?)
ON CONFLICT (chat_jid) DO UPDATE SET status = 'pending', priority = excluded.priority, until_ts = excluded.until_ts,
  requests_made = CASE WHEN backfill_state.status = 'done' THEN 0 ELSE backfill_state.requests_made END,
  last_error = NULL, updated_at = excluded.updated_at`,
		chat, priority, nzi(untilTS), now())
	return err
}

// ResetRunning turns 'running' rows (left by a crash) back into 'pending'.
func (w *Writer) ResetRunning() error {
	_, err := w.db.Exec(`UPDATE backfill_state SET status = 'pending' WHERE status = 'running'`)
	return err
}

// NextBackfill picks the highest-priority, most recently active pending chat.
func (w *Writer) NextBackfill() (*BackfillItem, error) {
	var it BackfillItem
	var until, oldest sql.NullInt64
	err := w.db.QueryRow(`SELECT b.chat_jid, b.status, b.until_ts, b.oldest_ts, b.requests_made
FROM backfill_state b LEFT JOIN chats c ON c.jid = b.chat_jid
WHERE b.status = 'pending'
ORDER BY b.priority DESC, coalesce(c.last_message_at, 0) DESC LIMIT 1`).
		Scan(&it.ChatJID, &it.Status, &until, &oldest, &it.RequestsMade)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	it.UntilTS, it.OldestTS = until.Int64, oldest.Int64
	return &it, err
}

func (w *Writer) PendingBackfills() int {
	var n int
	_ = w.db.QueryRow(`SELECT count(*) FROM backfill_state WHERE status IN ('pending','running')`).Scan(&n)
	return n
}

func (w *Writer) UpdateBackfill(chat, status string, oldestTS int64, requestsDelta int, lastErr string) error {
	_, err := w.db.Exec(`UPDATE backfill_state SET status = ?, oldest_ts = coalesce(?, oldest_ts),
  requests_made = requests_made + ?, last_error = ?, updated_at = ? WHERE chat_jid = ?`,
		status, nzi(oldestTS), requestsDelta, nz(lastErr), now(), chat)
	return err
}

// WakeNoAnchor requeues a chat that was waiting for its first message.
func (w *Writer) WakeNoAnchor(chat string) {
	_, _ = w.db.Exec(`UPDATE backfill_state SET status = 'pending', updated_at = ? WHERE chat_jid = ? AND status = 'no_anchor'`, now(), chat)
}

// OldestMessage returns the oldest stored message in a chat, or nil.
func (w *Writer) OldestMessage(chat string) (*Anchor, error) {
	var a Anchor
	var sender sql.NullString
	var fromMe int
	err := w.db.QueryRow(`SELECT chat_jid, id, sender_jid, from_me, ts FROM messages WHERE chat_jid = ?
ORDER BY ts ASC, pk ASC LIMIT 1`, chat).Scan(&a.ChatJID, &a.ID, &sender, &fromMe, &a.TS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	a.SenderJID, a.FromMe = sender.String, fromMe == 1
	return &a, err
}

// ChatMessageCount counts stored messages in a chat.
func (w *Writer) ChatMessageCount(chat string) int64 {
	var n int64
	_ = w.db.QueryRow(`SELECT count(*) FROM messages WHERE chat_jid = ?`, chat).Scan(&n)
	return n
}
