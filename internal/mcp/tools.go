package mcp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aysakaysa/wawow/internal/store"
)

type (
	StatusIn    struct{}
	ListChatsIn struct {
		Type        string `json:"type,omitempty" jsonschema:"dm, group or all (default all)"`
		ActiveSince string `json:"active_since,omitempty" jsonschema:"only chats active since: 7d, 24h, today, 2026-12-01"`
		Query       string `json:"query,omitempty" jsonschema:"substring of chat or contact name, or JID"`
		Limit       int    `json:"limit,omitempty" jsonschema:"default 50, max 200"`
		Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call"`
	}
	GetMessagesIn struct {
		Chat   string `json:"chat" jsonschema:"chat JID, phone number or name"`
		Since  string `json:"since,omitempty" jsonschema:"7d, 24h, today, 2026-12-01, RFC3339"`
		Until  string `json:"until,omitempty" jsonschema:"same formats as since; a bare date means end of that day"`
		Limit  int    `json:"limit,omitempty" jsonschema:"default 100; the newest messages in range are returned, oldest first"`
		Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call: fetches the page of older messages"`
	}
	SearchIn struct {
		Query  string `json:"query" jsonschema:"words to find (all must match; last word prefix-matches). FTS5 syntax with quotes/OR/NEAR is passed through"`
		Chat   string `json:"chat,omitempty" jsonschema:"limit to one chat (JID, phone or name)"`
		Sender string `json:"sender,omitempty" jsonschema:"limit to a sender: name, phone, JID, or 'me'"`
		Since  string `json:"since,omitempty"`
		Until  string `json:"until,omitempty"`
		Limit  int    `json:"limit,omitempty" jsonschema:"default 50"`
		Cursor string `json:"cursor,omitempty"`
	}
	ContextIn struct {
		MessageID string `json:"message_id" jsonschema:"message ID from {id:…}"`
		Chat      string `json:"chat,omitempty" jsonschema:"optional chat, if the ID is ambiguous"`
		Before    int    `json:"before,omitempty" jsonschema:"messages before (default 10)"`
		After     int    `json:"after,omitempty" jsonschema:"messages after (default 10)"`
	}
	AwaitingIn struct {
		Since           string `json:"since,omitempty" jsonschema:"default 7d"`
		IncludeAnswered bool   `json:"include_answered,omitempty" jsonschema:"also show items I already replied after"`
		Limit           int    `json:"limit,omitempty" jsonschema:"default 100"`
	}
	ContactsIn struct {
		Query  string `json:"query,omitempty"`
		Limit  int    `json:"limit,omitempty" jsonschema:"default 50, max 200"`
		Cursor string `json:"cursor,omitempty"`
	}
	GroupIn struct {
		Chat string `json:"chat" jsonschema:"group JID or name"`
	}
	ActivityIn struct {
		Since string `json:"since,omitempty" jsonschema:"default 7d"`
		Limit int    `json:"limit,omitempty" jsonschema:"default 20"`
	}
	MediaIn struct {
		MessageID string `json:"message_id"`
		Chat      string `json:"chat,omitempty"`
	}
)

func (s *Server) register(srv *sdk.Server) {
	add(s, srv, "status", "Status", "Collector connection state, freshness, counts, history-sync and backfill progress.", s.status)
	add(s, srv, "list_chats", "List chats", "List chats by recent activity with a last-message preview.", s.listChats)
	add(s, srv, "get_messages", "Get messages", "Read messages from one chat (newest page first, shown oldest→newest). Use next_cursor for older pages.", s.getMessages)
	add(s, srv, "search_messages", "Search messages", "Full-text search across chats (English, Hinglish, Hindi/Devanagari).", s.search)
	add(s, srv, "get_message_context", "Message context", "Messages surrounding one message ID.", s.context)
	add(s, srv, "awaiting_me", "Awaiting me", "Messages that @mention me, quote my messages, or are DMs after my last reply; flagged answered if I wrote later in that chat.", s.awaiting)
	add(s, srv, "list_contacts", "List contacts", "Search contacts (saved, push and business names).", s.contacts)
	add(s, srv, "get_group_info", "Group info", "Group name, description, created date, participants with roles, and my role.", s.groupInfo)
	add(s, srv, "chat_activity", "Chat activity", "Most active chats in a window, with message and participant counts. Use it to decide where to read.", s.activity)
	add(s, srv, "get_media", "Get media", "Return a downloaded attachment: images inline, other files as an embedded resource.", s.getMedia)
}

func (s *Server) since(v, def string) (int64, error) {
	if v == "" {
		v = def
	}
	return parseWhen(v, s.cfg.Location, s.now())
}

// ---- status ----

func (s *Server) status(ctx context.Context, _ StatusIn) ([]sdk.Content, int, error) {
	st, err := s.r.Status()
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	now := s.now().Unix()
	var b strings.Builder
	state := st.State
	if state == "" {
		state = "unknown (collector never ran)"
	}
	hb, _ := strconv.ParseInt(s.r.State("heartbeat_at"), 10, 64)
	if state == "connected" && now-hb > 180 {
		state = "collector not running (last heartbeat " + f.ts(hb) + ")"
	}
	fmt.Fprintf(&b, "connection: %s\n", state)
	last, _ := strconv.ParseInt(st.LastEventAt, 10, 64)
	stale := ""
	if last == 0 || now-last > 3600 {
		stale = "  [STALE: no events for over 1h; data may be out of date]"
	}
	fmt.Fprintf(&b, "last event: %s%s\n", f.ts(last), stale)
	if st.MeJID != "" {
		fmt.Fprintf(&b, "account: %s\n", f.phone(st.MeJID))
	}
	fmt.Fprintf(&b, "chats: %d  messages: %d  contacts: %d\n", st.Chats, st.Messages, st.Contacts)
	fmt.Fprintf(&b, "messages span: %s → %s\n", f.ts(st.OldestTS), f.ts(st.NewestTS))
	if st.HistoryProgress != "" {
		fmt.Fprintf(&b, "initial history sync: %s%%\n", st.HistoryProgress)
	}
	if len(st.Backfill) > 0 {
		var parts []string
		for _, k := range []string{"pending", "running", "done", "no_anchor", "error"} {
			if n := st.Backfill[k]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", k, n))
			}
		}
		fmt.Fprintf(&b, "backfill: %s\n", strings.Join(parts, ", "))
	}
	fmt.Fprintf(&b, "database: %.1f MB (encrypted)\n", float64(st.DBBytes)/1e6)
	fmt.Fprintf(&b, "timezone: %s\n", s.cfg.Timezone)
	return text(b.String()), 1, nil
}

// ---- list_chats ----

func (s *Server) listChats(ctx context.Context, in ListChatsIn) ([]sdk.Content, int, error) {
	limit := clampLimit(in.Limit, 50, 200)
	cur, err := decCursor(in.Cursor, 1)
	if err != nil {
		return nil, 0, err
	}
	since, err := parseWhen(in.ActiveSince, s.cfg.Location, s.now())
	if err != nil {
		return nil, 0, err
	}
	typ := strings.ToLower(in.Type)
	if typ == "all" {
		typ = ""
	}
	rows, more, err := s.r.ListChats(store.ChatQuery{Type: typ, ActiveSince: since, Query: in.Query, Limit: limit, Offset: int(cur[0])})
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	for _, c := range rows {
		name := clean(nameOr(c.Name, f.phone(c.JID)))
		if name == "" {
			name = c.JID
		}
		extra := ""
		if c.Type == "group" && c.Members > 0 {
			extra = fmt.Sprintf(", %d members", c.Members)
		}
		if c.IsArchived {
			extra += ", archived"
		}
		if c.IsMuted {
			extra += ", muted"
		}
		fmt.Fprintf(&b, "- %s  [%s%s]  jid:%s  last:%s\n", name, c.Type, extra, c.JID, f.ts(c.LastActivity))
		if c.Preview != "" {
			fmt.Fprintf(&b, "    %s: %s\n", clean(nameOr(c.PreviewFrom, "?")), strings.ReplaceAll(truncRunes(clean(c.Preview), 80, "…"), "\n", " "))
		}
	}
	if len(rows) == 0 {
		b.WriteString("(no chats)\n")
	}
	if more {
		fmt.Fprintf(&b, "next_cursor: %s\n", encCursor(cur[0]+int64(limit)))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- get_messages ----

func (s *Server) getMessages(ctx context.Context, in GetMessagesIn) ([]sdk.Content, int, error) {
	chat, err := s.resolveChat(in.Chat)
	if err != nil {
		return nil, 0, err
	}
	since, err := parseWhen(in.Since, s.cfg.Location, s.now())
	if err != nil {
		return nil, 0, err
	}
	until, err := parseUntil(in.Until, s.cfg.Location, s.now())
	if err != nil {
		return nil, 0, err
	}
	cur, err := decCursor(in.Cursor, 2)
	if err != nil {
		return nil, 0, err
	}
	limit := clampLimit(in.Limit, 100, s.cfg.MCP.MaxMessagesPerCall)
	rows, more, err := s.r.Messages(store.MsgQuery{Chat: chat.JID, Since: since, Until: until, Limit: limit, BeforeTS: cur[0], BeforePK: cur[1]})
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	fmt.Fprintf(&b, "chat: %s (%s, jid:%s) — %d messages\n", clean(nameOr(chat.Name, chat.JID)), chat.Type, chat.JID, len(rows))
	for _, m := range rows {
		b.WriteString(f.line(m, false) + "\n")
	}
	if more && len(rows) > 0 {
		fmt.Fprintf(&b, "next_cursor (older): %s\n", encCursor(rows[0].TS, rows[0].PK))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- search ----

func (s *Server) search(ctx context.Context, in SearchIn) ([]sdk.Content, int, error) {
	q := ftsQuery(in.Query)
	if q == "" {
		return nil, 0, errors.New("query is required")
	}
	sq := store.SearchQuery{Match: q, Limit: clampLimit(in.Limit, 50, s.cfg.MCP.MaxMessagesPerCall)}
	if in.Chat != "" {
		c, err := s.resolveChat(in.Chat)
		if err != nil {
			return nil, 0, err
		}
		sq.Chat = c.JID
	}
	if in.Sender != "" {
		if strings.EqualFold(in.Sender, "me") {
			sq.FromMe = true
		} else {
			js, err := s.r.SenderJIDsByName(in.Sender)
			if err != nil {
				return nil, 0, err
			}
			if len(js) == 0 {
				return text(fmt.Sprintf("no contact matches sender %q", in.Sender)), 0, nil
			}
			sq.SenderJIDs = js
		}
	}
	var err error
	if sq.Since, err = parseWhen(in.Since, s.cfg.Location, s.now()); err != nil {
		return nil, 0, err
	}
	if sq.Until, err = parseUntil(in.Until, s.cfg.Location, s.now()); err != nil {
		return nil, 0, err
	}
	cur, err := decCursor(in.Cursor, 1)
	if err != nil {
		return nil, 0, err
	}
	sq.Offset = int(cur[0])
	rows, more, err := s.r.Search(sq)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") || strings.Contains(err.Error(), "syntax") {
			return nil, 0, fmt.Errorf("invalid search query; use plain words or valid FTS5 syntax")
		}
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	fmt.Fprintf(&b, "%d hits (newest first)\n", len(rows))
	for _, m := range rows {
		b.WriteString(f.line(m, true) + "\n")
	}
	if more {
		fmt.Fprintf(&b, "next_cursor: %s\n", encCursor(cur[0]+int64(sq.Limit)))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- get_message_context ----

func (s *Server) context(ctx context.Context, in ContextIn) ([]sdk.Content, int, error) {
	chat := ""
	if in.Chat != "" {
		c, err := s.resolveChat(in.Chat)
		if err != nil {
			return nil, 0, err
		}
		chat = c.JID
	}
	t, err := s.r.FindMessage(strings.TrimSpace(in.MessageID), chat)
	if err != nil {
		return nil, 0, err
	}
	if t == nil {
		return nil, 0, fmt.Errorf("message %q not found", in.MessageID)
	}
	before, after := clampLimit(in.Before, 10, 100), clampLimit(in.After, 10, 100)
	rows, err := s.r.Around(*t, before, after)
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	fmt.Fprintf(&b, "chat: %s (jid:%s)\n", clean(nameOr(t.ChatName, t.ChatJID)), t.ChatJID)
	for _, m := range rows {
		prefix := "  "
		if m.ID == t.ID {
			prefix = "▶ "
		}
		b.WriteString(prefix + f.line(m, false) + "\n")
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- awaiting_me ----

func (s *Server) awaiting(ctx context.Context, in AwaitingIn) ([]sdk.Content, int, error) {
	since, err := s.since(in.Since, "7d")
	if err != nil {
		return nil, 0, err
	}
	var me []string
	for _, k := range []string{"me_jid", "me_lid"} {
		if v := s.r.State(k); v != "" {
			me = append(me, v)
		}
	}
	rows, err := s.r.AwaitingMe(me, since, in.IncludeAnswered, clampLimit(in.Limit, 100, s.cfg.MCP.MaxMessagesPerCall))
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	fmt.Fprintf(&b, "%d items since %s (heuristic: mention/reply/unanswered DM; 'answered' = I wrote later in that chat)\n", len(rows), f.ts(since))
	for _, a := range rows {
		flag := "OPEN"
		if a.Answered {
			flag = "answered"
		}
		fmt.Fprintf(&b, "[%s · %s] %s\n", a.Reason, flag, f.line(a.MsgRow, true))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- list_contacts ----

func (s *Server) contacts(ctx context.Context, in ContactsIn) ([]sdk.Content, int, error) {
	limit := clampLimit(in.Limit, 50, 200)
	cur, err := decCursor(in.Cursor, 1)
	if err != nil {
		return nil, 0, err
	}
	rows, more, err := s.r.Contacts(in.Query, limit, int(cur[0]))
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	for _, c := range rows {
		var names []string
		if c.SavedName != "" {
			names = append(names, "saved: "+clean(c.SavedName))
		}
		if c.PushName != "" {
			names = append(names, "push: "+clean(c.PushName))
		}
		if c.BusinessName != "" {
			names = append(names, "business: "+clean(c.BusinessName))
		}
		fmt.Fprintf(&b, "- %s  %s  jid:%s\n", f.phone(c.JID), strings.Join(names, " | "), c.JID)
	}
	if len(rows) == 0 {
		b.WriteString("(no contacts)\n")
	}
	if more {
		fmt.Fprintf(&b, "next_cursor: %s\n", encCursor(cur[0]+int64(limit)))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- get_group_info ----

func (s *Server) groupInfo(ctx context.Context, in GroupIn) ([]sdk.Content, int, error) {
	c, err := s.resolveChat(in.Chat)
	if err != nil {
		return nil, 0, err
	}
	if c.Type != "group" {
		return nil, 0, fmt.Errorf("%s is not a group", c.JID)
	}
	info, err := s.r.ChatInfo(c.JID)
	if err != nil {
		return nil, 0, err
	}
	ps, err := s.r.Participants(c.JID)
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	me := map[string]bool{s.r.State("me_jid"): true, s.r.State("me_lid"): true}
	myRole := "not a member (or participant list not synced yet)"
	var b strings.Builder
	fmt.Fprintf(&b, "group: %s  jid:%s\n", clean(info.Name), info.JID)
	if info.CreatedAt > 0 {
		fmt.Fprintf(&b, "created: %s\n", f.ts(info.CreatedAt))
	}
	if info.Description != "" {
		fmt.Fprintf(&b, "description: %s\n", truncRunes(clean(info.Description), 1000, "…"))
	}
	fmt.Fprintf(&b, "participants (%d):\n", len(ps))
	for _, p := range ps {
		if me[p.JID] || me[p.Alt] {
			myRole = p.Role
		}
		ph := f.phone(p.JID)
		if ph == "" {
			ph = f.phone(p.Alt)
		}
		if ph == "" && p.Phone != "" {
			ph = p.Phone
		}
		fmt.Fprintf(&b, "- %s %s [%s]\n", clean(nameOr(p.Name, "?")), ph, p.Role)
	}
	fmt.Fprintf(&b, "my role: %s\n", myRole)
	return text(frame(b.String())), len(ps), nil
}

// ---- chat_activity ----

func (s *Server) activity(ctx context.Context, in ActivityIn) ([]sdk.Content, int, error) {
	since, err := s.since(in.Since, "7d")
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.r.Activity(since, clampLimit(in.Limit, 20, 200))
	if err != nil {
		return nil, 0, err
	}
	f := s.fmt()
	var b strings.Builder
	fmt.Fprintf(&b, "most active chats since %s\n", f.ts(since))
	for _, c := range rows {
		fmt.Fprintf(&b, "- %s [%s] jid:%s — %d msgs (%d mine), %d participants active, last %s\n",
			clean(nameOr(c.Name, nameOr(f.phone(c.JID), c.JID))), c.Type, c.JID, c.MsgCount, c.Members, c.Senders, f.ts(c.LastActivity))
	}
	return text(frame(b.String())), len(rows), nil
}

// ---- get_media ----

const maxInline = 5 << 20

func (s *Server) getMedia(ctx context.Context, in MediaIn) ([]sdk.Content, int, error) {
	chat := ""
	if in.Chat != "" {
		c, err := s.resolveChat(in.Chat)
		if err != nil {
			return nil, 0, err
		}
		chat = c.JID
	}
	m, err := s.r.FindMessage(strings.TrimSpace(in.MessageID), chat)
	if err != nil {
		return nil, 0, err
	}
	if m == nil {
		return nil, 0, fmt.Errorf("message %q not found", in.MessageID)
	}
	meta := fmt.Sprintf("type: %s  mime: %s  file: %s  size: %d bytes  sent: %s",
		m.Type, m.MediaMime, clean(m.MediaFilename), m.MediaSize, s.fmt().ts(m.TS))
	if m.IsViewOnce {
		return text("view-once media is never stored. " + meta), 0, nil
	}
	if m.MediaPath == "" {
		status := m.MediaStatus
		if status == "" {
			status = "no attachment"
		}
		return text(frame("not downloaded (" + status + "). " + meta)), 0, nil
	}
	data, err := s.media.Read(m.MediaPath, m.ChatJID, m.ID)
	if err != nil {
		return nil, 0, fmt.Errorf("media unreadable: %v", err)
	}
	mime := strings.Split(m.MediaMime, ";")[0]
	out := []sdk.Content{&sdk.TextContent{Text: frame(meta + "\ncaption: " + truncRunes(clean(m.Body), s.cfg.MCP.MaxBodyChars, "…"))}}
	switch {
	case strings.HasPrefix(mime, "image/") && len(data) <= maxInline:
		out = append(out, &sdk.ImageContent{Data: data, MIMEType: mime})
	case len(data) <= maxInline:
		name := m.MediaFilename
		if name == "" {
			name = m.ID
		}
		out = append(out, &sdk.EmbeddedResource{Resource: &sdk.ResourceContents{
			URI: "wawow://media/" + m.ID + "/" + name, MIMEType: mime, Blob: data}})
	default:
		out[0] = &sdk.TextContent{Text: frame(meta + "\n(too large to return inline: " + strconv.Itoa(len(data)) + " bytes)")}
	}
	return out, 1, nil
}

var _ = time.Second
