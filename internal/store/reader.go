package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Reader is a query-only handle on wawow.db (PRAGMA query_only = ON).
// It has no methods that modify data.
type Reader struct {
	db     *sql.DB
	path   string
	filter ChatFilter
}

// ChatFilter limits which chats are visible (exclusion is enforced in SQL).
type ChatFilter struct {
	Allow []string // if non-nil, only these JIDs are visible
	Deny  []string
}

func OpenReader(path string, key []byte) (*Reader, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("no database at %s (run `wawow login` first): %w", path, err)
	}
	db, err := OpenRaw(path, key, true)
	if err != nil {
		return nil, err
	}
	return &Reader{db: db, path: path}, nil
}

func (r *Reader) Close() error           { return r.db.Close() }
func (r *Reader) SetFilter(f ChatFilter) { r.filter = f }
func (r *Reader) Path() string           { return r.path }

// visible returns a SQL predicate on col restricting to visible chats.
func (r *Reader) visible(col string) (string, []any) {
	var parts []string
	var args []any
	if r.filter.Allow != nil {
		if len(r.filter.Allow) == 0 {
			return "0", nil
		}
		parts = append(parts, col+" IN ("+ph(len(r.filter.Allow))+")")
		for _, j := range r.filter.Allow {
			args = append(args, j)
		}
	}
	if len(r.filter.Deny) > 0 {
		parts = append(parts, col+" NOT IN ("+ph(len(r.filter.Deny))+")")
		for _, j := range r.filter.Deny {
			args = append(args, j)
		}
	}
	parts = append(parts, col+" != 'status@broadcast'")
	return strings.Join(parts, " AND "), args
}

func ph(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// ---- row types returned to the MCP layer ----

type MsgRow struct {
	PK            int64
	ChatJID       string
	ChatName      string
	ID            string
	SenderJID     string
	SenderAlt     string
	SenderName    string
	FromMe        bool
	TS            int64
	Type          string
	Body          string
	QuotedID      string
	QuotedBody    string
	Mentioned     []string
	IsForwarded   bool
	IsViewOnce    bool
	IsDeleted     bool
	EditedAt      int64
	MediaMime     string
	MediaFilename string
	MediaSize     int64
	MediaPath     string
	MediaStatus   string
	Snippet       string
	Reactions     string
}

type ChatRow struct {
	JID          string
	Name         string
	Type         string
	Description  string
	LastActivity int64
	Preview      string
	PreviewFrom  string
	Members      int
	IsArchived   bool
	IsMuted      bool
	CreatedAt    int64
	MsgCount     int
	Senders      int
}

// messageSelect resolves sender display names via contacts (by JID or LID).
const messageSelect = `
SELECT m.pk, m.chat_jid, coalesce(c.name, cc.saved_name, cc.push_name, ''), m.id,
  coalesce(m.sender_jid,''), coalesce(m.sender_alt,''),
  coalesce(s.saved_name, s.push_name, s.business_name, s2.saved_name, s2.push_name, s2.business_name, ''),
  m.from_me, m.ts, m.type, coalesce(m.body,''), coalesce(m.quoted_id,''),
  coalesce((SELECT q.body FROM messages q WHERE q.chat_jid = m.chat_jid AND q.id = m.quoted_id), ''),
  coalesce(m.mentioned_jids,''), m.is_forwarded, m.is_view_once, m.is_deleted, coalesce(m.edited_at,0),
  coalesce(m.media_mime,''), coalesce(m.media_filename,''), coalesce(m.media_size,0), coalesce(m.media_path,''),
  coalesce(m.media_status,''),
  coalesce((SELECT group_concat(emoji, '') FROM reactions r WHERE r.chat_jid = m.chat_jid AND r.message_id = m.id), '')`

const messageFrom = `
FROM messages m
LEFT JOIN chats c ON c.jid = m.chat_jid
LEFT JOIN contacts cc ON cc.jid = m.chat_jid
LEFT JOIN contacts s ON s.jid = m.sender_jid
LEFT JOIN contacts s2 ON s2.jid = m.sender_alt`

func scanMsgs(rows *sql.Rows, withSnippet bool) ([]MsgRow, error) {
	defer rows.Close()
	var out []MsgRow
	for rows.Next() {
		var m MsgRow
		var fromMe, fwd, vo, del int
		var mentions string
		dest := []any{&m.PK, &m.ChatJID, &m.ChatName, &m.ID, &m.SenderJID, &m.SenderAlt, &m.SenderName,
			&fromMe, &m.TS, &m.Type, &m.Body, &m.QuotedID, &m.QuotedBody, &mentions, &fwd, &vo, &del, &m.EditedAt,
			&m.MediaMime, &m.MediaFilename, &m.MediaSize, &m.MediaPath, &m.MediaStatus, &m.Reactions}
		if withSnippet {
			dest = append(dest, &m.Snippet)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		m.FromMe, m.IsForwarded, m.IsViewOnce, m.IsDeleted = fromMe == 1, fwd == 1, vo == 1, del == 1
		if mentions != "" {
			_ = json.Unmarshal([]byte(mentions), &m.Mentioned)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- status ----

type Status struct {
	State, LastEventAt, HistoryProgress, MeJID string
	Chats, Messages, Contacts                  int64
	OldestTS, NewestTS                         int64
	Backfill                                   map[string]int
	DBBytes                                    int64
}

func (r *Reader) State(key string) string {
	var v sql.NullString
	_ = r.db.QueryRow(`SELECT value FROM sync_state WHERE key = ?`, key).Scan(&v)
	return v.String
}

func (r *Reader) Status() (Status, error) {
	s := Status{
		State:           r.State("connection_state"),
		LastEventAt:     r.State("last_event_at"),
		HistoryProgress: r.State("history_sync_progress"),
		MeJID:           r.State("me_jid"),
		Backfill:        map[string]int{},
	}
	vis, args := r.visible("jid")
	_ = r.db.QueryRow(`SELECT count(*) FROM chats WHERE `+vis, args...).Scan(&s.Chats)
	vis, args = r.visible("chat_jid")
	_ = r.db.QueryRow(`SELECT count(*), coalesce(min(ts),0), coalesce(max(ts),0) FROM messages WHERE `+vis, args...).
		Scan(&s.Messages, &s.OldestTS, &s.NewestTS)
	_ = r.db.QueryRow(`SELECT count(*) FROM contacts`).Scan(&s.Contacts)
	rows, err := r.db.Query(`SELECT status, count(*) FROM backfill_state GROUP BY status`)
	if err == nil {
		for rows.Next() {
			var st string
			var n int
			if rows.Scan(&st, &n) == nil {
				s.Backfill[st] = n
			}
		}
		rows.Close()
	}
	for _, suffix := range []string{"", "-wal"} {
		if fi, err := os.Stat(r.path + suffix); err == nil {
			s.DBBytes += fi.Size()
		}
	}
	return s, nil
}

// ---- chats ----

type ChatQuery struct {
	Type        string // "dm" | "group" | "" (all)
	ActiveSince int64
	Query       string
	Limit       int
	Offset      int
}

func (r *Reader) ListChats(q ChatQuery) ([]ChatRow, bool, error) {
	vis, args := r.visible("c.jid")
	where := []string{vis}
	switch q.Type {
	case "dm", "group":
		where = append(where, "c.type = ?")
		args = append(args, q.Type)
	default:
		where = append(where, "c.type IN ('dm','group','broadcast','newsletter')")
	}
	if q.ActiveSince > 0 {
		where = append(where, "c.last_message_at >= ?")
		args = append(args, q.ActiveSince)
	}
	if q.Query != "" {
		where = append(where, "(c.name LIKE ? OR cc.saved_name LIKE ? OR cc.push_name LIKE ? OR c.jid LIKE ?)")
		like := "%" + q.Query + "%"
		args = append(args, like, like, like, like)
	}
	args = append(args, q.Limit+1, q.Offset)
	rows, err := r.db.Query(`
SELECT c.jid, coalesce(c.name, cc.saved_name, cc.push_name, cc.business_name, ''), c.type, coalesce(c.last_message_at,0),
  c.is_archived, c.is_muted,
  (SELECT count(*) FROM group_participants g WHERE g.chat_jid = c.jid),
  coalesce((SELECT CASE WHEN lm.from_me = 1 THEN 'Me' ELSE coalesce(ls.saved_name, ls.push_name, '') END || '|' ||
     CASE WHEN lm.is_deleted = 1 THEN '[deleted]' WHEN coalesce(lm.body,'') = '' THEN '['||lm.type||']' ELSE lm.body END
   FROM messages lm LEFT JOIN contacts ls ON ls.jid = lm.sender_jid
   WHERE lm.chat_jid = c.jid ORDER BY lm.ts DESC, lm.pk DESC LIMIT 1), '')
FROM chats c LEFT JOIN contacts cc ON cc.jid = c.jid
WHERE `+strings.Join(where, " AND ")+`
ORDER BY coalesce(c.last_message_at,0) DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []ChatRow
	for rows.Next() {
		var c ChatRow
		var arch, mute int
		var prev string
		if err := rows.Scan(&c.JID, &c.Name, &c.Type, &c.LastActivity, &arch, &mute, &c.Members, &prev); err != nil {
			return nil, false, err
		}
		c.IsArchived, c.IsMuted = arch == 1, mute == 1
		if i := strings.Index(prev, "|"); i >= 0 {
			c.PreviewFrom, c.Preview = prev[:i], prev[i+1:]
		}
		out = append(out, c)
	}
	more := len(out) > q.Limit
	if more {
		out = out[:q.Limit]
	}
	return out, more, rows.Err()
}

// ResolveChat maps a JID, phone number or name to chats. Exactly one result
// means resolved; several means ambiguous.
func (r *Reader) ResolveChat(ref string) ([]ChatRow, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("chat is required")
	}
	vis, vargs := r.visible("c.jid")
	base := `SELECT c.jid, coalesce(c.name, cc.saved_name, cc.push_name, cc.business_name, ''), c.type, coalesce(c.last_message_at,0)
FROM chats c LEFT JOIN contacts cc ON cc.jid = c.jid WHERE ` + vis + ` AND `
	try := func(cond string, a ...any) ([]ChatRow, error) {
		rows, err := r.db.Query(base+cond+` ORDER BY coalesce(c.last_message_at,0) DESC LIMIT 20`, append(append([]any{}, vargs...), a...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []ChatRow
		for rows.Next() {
			var c ChatRow
			if err := rows.Scan(&c.JID, &c.Name, &c.Type, &c.LastActivity); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
	if strings.Contains(ref, "@") {
		return try("c.jid = ?", ref)
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, ref)
	if len(digits) >= 7 && len(digits) >= len(strings.TrimSpace(ref))-4 {
		if out, err := try("c.jid = ?", digits+"@s.whatsapp.net"); err != nil || len(out) > 0 {
			return out, err
		}
	}
	nameExpr := "coalesce(c.name, cc.saved_name, cc.push_name, cc.business_name, '')"
	if out, err := try(nameExpr+" = ? COLLATE NOCASE", ref); err != nil || len(out) > 0 {
		return out, err
	}
	return try(nameExpr+" LIKE ?", "%"+ref+"%")
}

func (r *Reader) ChatInfo(jid string) (ChatRow, error) {
	var c ChatRow
	vis, args := r.visible("c.jid")
	err := r.db.QueryRow(`SELECT c.jid, coalesce(c.name, cc.saved_name, cc.push_name, ''), c.type, coalesce(c.description,''),
  coalesce(c.created_at,0), coalesce(c.last_message_at,0)
FROM chats c LEFT JOIN contacts cc ON cc.jid = c.jid WHERE c.jid = ? AND `+vis, append([]any{jid}, args...)...).
		Scan(&c.JID, &c.Name, &c.Type, &c.Description, &c.CreatedAt, &c.LastActivity)
	return c, err
}

type ParticipantRow struct {
	JID, Alt, Name, Phone, Role string
}

func (r *Reader) Participants(chat string) ([]ParticipantRow, error) {
	rows, err := r.db.Query(`SELECT g.member_jid, coalesce(g.member_alt,''),
  coalesce(c.saved_name, c.push_name, c.business_name, c2.saved_name, c2.push_name, ''),
  coalesce(c.phone, c2.phone, ''), coalesce(g.role,'member')
FROM group_participants g
LEFT JOIN contacts c ON c.jid = g.member_jid
LEFT JOIN contacts c2 ON c2.jid = g.member_alt
WHERE g.chat_jid = ? ORDER BY CASE g.role WHEN 'superadmin' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, 3`, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ParticipantRow
	for rows.Next() {
		var p ParticipantRow
		if err := rows.Scan(&p.JID, &p.Alt, &p.Name, &p.Phone, &p.Role); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- messages ----

type MsgQuery struct {
	Chat         string
	Since, Until int64
	Limit        int
	BeforeTS     int64 // cursor: page strictly older than (BeforeTS, BeforePK)
	BeforePK     int64
}

// Messages returns the newest Limit messages in range, in chronological
// order, and whether older ones exist.
func (r *Reader) Messages(q MsgQuery) ([]MsgRow, bool, error) {
	vis, args := r.visible("m.chat_jid")
	where := []string{vis, "m.chat_jid = ?"}
	args = append(args, q.Chat)
	if q.Since > 0 {
		where = append(where, "m.ts >= ?")
		args = append(args, q.Since)
	}
	if q.Until > 0 {
		where = append(where, "m.ts <= ?")
		args = append(args, q.Until)
	}
	if q.BeforePK > 0 {
		where = append(where, "(m.ts < ? OR (m.ts = ? AND m.pk < ?))")
		args = append(args, q.BeforeTS, q.BeforeTS, q.BeforePK)
	}
	args = append(args, q.Limit+1)
	rows, err := r.db.Query(messageSelect+messageFrom+` WHERE `+strings.Join(where, " AND ")+
		` ORDER BY m.ts DESC, m.pk DESC LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	out, err := scanMsgs(rows, false)
	if err != nil {
		return nil, false, err
	}
	more := len(out) > q.Limit
	if more {
		out = out[:q.Limit]
	}
	reverse(out)
	return out, more, nil
}

func reverse(m []MsgRow) {
	for i, j := 0, len(m)-1; i < j; i, j = i+1, j-1 {
		m[i], m[j] = m[j], m[i]
	}
}

type SearchQuery struct {
	Match        string // FTS5 expression
	Chat         string
	SenderJIDs   []string
	FromMe       bool
	Since, Until int64
	Limit        int
	Offset       int
}

func (r *Reader) Search(q SearchQuery) ([]MsgRow, bool, error) {
	vis, args := r.visible("m.chat_jid")
	args = append([]any{q.Match}, args...)
	where := []string{"messages_fts MATCH ?", vis, "m.is_deleted = 0"}
	if q.Chat != "" {
		where = append(where, "m.chat_jid = ?")
		args = append(args, q.Chat)
	}
	if q.FromMe {
		where = append(where, "m.from_me = 1")
	} else if len(q.SenderJIDs) > 0 {
		where = append(where, "(m.sender_jid IN ("+ph(len(q.SenderJIDs))+") OR m.sender_alt IN ("+ph(len(q.SenderJIDs))+"))")
		for i := 0; i < 2; i++ {
			for _, s := range q.SenderJIDs {
				args = append(args, s)
			}
		}
	}
	if q.Since > 0 {
		where = append(where, "m.ts >= ?")
		args = append(args, q.Since)
	}
	if q.Until > 0 {
		where = append(where, "m.ts <= ?")
		args = append(args, q.Until)
	}
	args = append(args, q.Limit+1, q.Offset)
	rows, err := r.db.Query(messageSelect+`, snippet(messages_fts, 0, '«', '»', '…', 16)`+messageFrom+`
JOIN messages_fts ON messages_fts.rowid = m.pk
WHERE `+strings.Join(where, " AND ")+` ORDER BY m.ts DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, false, err
	}
	out, err := scanMsgs(rows, true)
	if err != nil {
		return nil, false, err
	}
	more := len(out) > q.Limit
	if more {
		out = out[:q.Limit]
	}
	return out, more, nil
}

// FindMessage locates a message by ID (optionally within a chat).
func (r *Reader) FindMessage(id, chat string) (*MsgRow, error) {
	vis, args := r.visible("m.chat_jid")
	where := "m.id = ? AND " + vis
	args = append([]any{id}, args...)
	if chat != "" {
		where += " AND m.chat_jid = ?"
		args = append(args, chat)
	}
	rows, err := r.db.Query(messageSelect+messageFrom+` WHERE `+where+` ORDER BY m.ts DESC LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	out, err := scanMsgs(rows, false)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

// Around returns up to before/after messages surrounding target (inclusive).
func (r *Reader) Around(t MsgRow, before, after int) ([]MsgRow, error) {
	rows, err := r.db.Query(messageSelect+messageFrom+` WHERE m.chat_jid = ? AND (m.ts < ? OR (m.ts = ? AND m.pk < ?))
ORDER BY m.ts DESC, m.pk DESC LIMIT ?`, t.ChatJID, t.TS, t.TS, t.PK, before)
	if err != nil {
		return nil, err
	}
	b, err := scanMsgs(rows, false)
	if err != nil {
		return nil, err
	}
	reverse(b)
	rows, err = r.db.Query(messageSelect+messageFrom+` WHERE m.chat_jid = ? AND (m.ts > ? OR (m.ts = ? AND m.pk > ?))
ORDER BY m.ts ASC, m.pk ASC LIMIT ?`, t.ChatJID, t.TS, t.TS, t.PK, after)
	if err != nil {
		return nil, err
	}
	a, err := scanMsgs(rows, false)
	if err != nil {
		return nil, err
	}
	out := append(b, t)
	return append(out, a...), nil
}

// ---- awaiting_me ----

type AwaitRow struct {
	MsgRow
	Reason   string // "mention" | "reply" | "dm"
	Answered bool
}

// AwaitingMe finds messages that mention me, quote me, or are unanswered DMs.
func (r *Reader) AwaitingMe(meJIDs []string, since int64, includeAnswered bool, limit int) ([]AwaitRow, error) {
	if len(meJIDs) == 0 {
		return nil, errors.New("own JID unknown (not paired yet?)")
	}
	vis, vargs := r.visible("m.chat_jid")
	var mentionConds []string
	var args []any
	for _, j := range meJIDs {
		mentionConds = append(mentionConds, "m.mentioned_jids LIKE ?")
		args = append(args, `%"`+j+`"%`)
	}
	quotedConds := "m.quoted_sender IN (" + ph(len(meJIDs)) + ") OR m.quoted_id IN (SELECT id FROM messages mm WHERE mm.chat_jid = m.chat_jid AND mm.from_me = 1)"
	for _, j := range meJIDs {
		args = append(args, j)
	}
	q := messageSelect + `,
  CASE WHEN (` + strings.Join(mentionConds, " OR ") + `) THEN 'mention'
       WHEN (` + quotedConds + `) THEN 'reply'
       ELSE 'dm' END AS reason,
  EXISTS (SELECT 1 FROM messages a WHERE a.chat_jid = m.chat_jid AND a.from_me = 1 AND a.ts >= m.ts AND a.pk != m.pk) AS answered` +
		messageFrom + `
WHERE m.from_me = 0 AND m.is_deleted = 0 AND m.ts >= ? AND ` + vis + ` AND c.type IN ('dm','group') AND (
  (` + strings.Join(mentionConds, " OR ") + `) OR (` + quotedConds + `)
  OR (c.type = 'dm' AND m.ts > coalesce((SELECT max(ts) FROM messages x WHERE x.chat_jid = m.chat_jid AND x.from_me = 1), 0))
)
ORDER BY m.ts DESC LIMIT ?`
	// args order: mention(CASE), quoted(CASE), since, vis, mention(WHERE), quoted(WHERE), limit
	var all []any
	all = append(all, args...) // CASE mention + quoted
	all = append(all, since)
	all = append(all, vargs...)
	all = append(all, args...) // WHERE mention + quoted
	all = append(all, limit*4)
	rows, err := r.db.Query(q, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AwaitRow
	perChatDM := map[string]int{}
	for rows.Next() {
		var a AwaitRow
		var fromMe, fwd, vo, del, answered int
		var mentions string
		if err := rows.Scan(&a.PK, &a.ChatJID, &a.ChatName, &a.ID, &a.SenderJID, &a.SenderAlt, &a.SenderName,
			&fromMe, &a.TS, &a.Type, &a.Body, &a.QuotedID, &a.QuotedBody, &mentions, &fwd, &vo, &del, &a.EditedAt,
			&a.MediaMime, &a.MediaFilename, &a.MediaSize, &a.MediaPath, &a.MediaStatus, &a.Reactions, &a.Reason, &answered); err != nil {
			return nil, err
		}
		a.Answered = answered == 1
		if a.Answered && !includeAnswered {
			continue
		}
		if a.Reason == "dm" {
			perChatDM[a.ChatJID]++
			if perChatDM[a.ChatJID] > 5 { // keep the 5 newest unanswered DMs per chat
				continue
			}
		}
		out = append(out, a)
		if len(out) >= limit {
			break
		}
	}
	// chronological within the result
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// ---- contacts ----

type ContactRow struct {
	JID, Phone, LID, SavedName, PushName, BusinessName string
}

func (r *Reader) Contacts(query string, limit, offset int) ([]ContactRow, bool, error) {
	where := "is_me = 0"
	var args []any
	if query != "" {
		where += " AND (saved_name LIKE ? OR push_name LIKE ? OR business_name LIKE ? OR phone LIKE ? OR jid LIKE ?)"
		l := "%" + query + "%"
		args = append(args, l, l, l, l, l)
	}
	args = append(args, limit+1, offset)
	rows, err := r.db.Query(`SELECT jid, coalesce(phone,''), coalesce(lid,''), coalesce(saved_name,''), coalesce(push_name,''), coalesce(business_name,'')
FROM contacts WHERE `+where+` AND jid NOT LIKE '%@lid'
ORDER BY (saved_name IS NULL), coalesce(saved_name, push_name, business_name, jid) COLLATE NOCASE LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []ContactRow
	for rows.Next() {
		var c ContactRow
		if err := rows.Scan(&c.JID, &c.Phone, &c.LID, &c.SavedName, &c.PushName, &c.BusinessName); err != nil {
			return nil, false, err
		}
		out = append(out, c)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, rows.Err()
}

// SenderJIDsByName finds contact JIDs (and their LIDs) whose names match.
func (r *Reader) SenderJIDsByName(name string) ([]string, error) {
	l := "%" + name + "%"
	rows, err := r.db.Query(`SELECT jid, coalesce(lid,'') FROM contacts WHERE saved_name LIKE ? OR push_name LIKE ? OR business_name LIKE ? OR phone LIKE ? OR jid = ? LIMIT 50`, l, l, l, l, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var j, lid string
		if rows.Scan(&j, &lid) == nil {
			out = append(out, j)
			if lid != "" {
				out = append(out, lid)
			}
		}
	}
	return out, rows.Err()
}

// ---- activity ----

func (r *Reader) Activity(since int64, limit int) ([]ChatRow, error) {
	vis, args := r.visible("m.chat_jid")
	args = append([]any{since}, args...)
	args = append(args, limit)
	rows, err := r.db.Query(`SELECT m.chat_jid, coalesce(c.name, cc.saved_name, cc.push_name, ''), coalesce(c.type,'dm'),
  count(*), count(DISTINCT CASE WHEN m.from_me = 1 THEN 'me' ELSE coalesce(m.sender_jid,'') END), max(m.ts),
  sum(m.from_me)
FROM messages m LEFT JOIN chats c ON c.jid = m.chat_jid LEFT JOIN contacts cc ON cc.jid = m.chat_jid
WHERE m.ts >= ? AND `+vis+`
GROUP BY m.chat_jid ORDER BY count(*) DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatRow
	for rows.Next() {
		var c ChatRow
		var mine int
		if err := rows.Scan(&c.JID, &c.Name, &c.Type, &c.MsgCount, &c.Senders, &c.LastActivity, &mine); err != nil {
			return nil, err
		}
		c.Members = mine // reused: messages from me
		out = append(out, c)
	}
	return out, rows.Err()
}

// ContactName returns a display name for a JID.
func (r *Reader) ContactName(jid string) string {
	var n string
	_ = r.db.QueryRow(`SELECT coalesce(saved_name, push_name, business_name, '') FROM contacts WHERE jid = ? OR lid = ? LIMIT 1`, jid, jid).Scan(&n)
	return n
}

// ChatJIDsByName resolves exact chat names (for exclusion lists).
func (r *Reader) ChatJIDsByName(name string) []string {
	rows, err := r.db.Query(`SELECT c.jid FROM chats c LEFT JOIN contacts cc ON cc.jid = c.jid
WHERE c.name = ? COLLATE NOCASE OR cc.saved_name = ? COLLATE NOCASE`, name, name)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var j string
		if rows.Scan(&j) == nil {
			out = append(out, j)
		}
	}
	return out
}
