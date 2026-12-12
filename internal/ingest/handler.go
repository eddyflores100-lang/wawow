package ingest

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/aysakaysa/wawow/internal/config"
	"github.com/aysakaysa/wawow/internal/store"
)

// Client is the subset of wa.ReadOnlyClient that ingest needs.
type Client interface {
	Me() (pn, lid types.JID)
	ParseWebMessage(chat types.JID, m *waWeb.WebMessageInfo) (*events.Message, error)
	PNForLID(ctx context.Context, lid types.JID) types.JID
}

// MediaSink receives downloadable media for a stored message.
type MediaSink interface {
	Enqueue(chat, id, mediaType string, size int64, ts int64, inner *waE2E.Message)
}

// HistoryResult summarises one history-sync chunk, per chat.
type HistoryResult struct {
	SyncType waHistorySync.HistorySync_HistorySyncType
	Chats    map[string]ChatBatch
}

type ChatBatch struct {
	Received  int      // messages in the chunk
	Inserted  int      // new rows
	Dup       int      // stored content messages that already existed
	Skipped   int      // non-content (protocol, reaction, edit, …) or excluded
	OldestTS  int64    // oldest message timestamp in the chunk
	NewestTS  int64    // newest message timestamp in the chunk
	SkipKinds []string // why each skipped message was skipped (stub type or kind; no content)
}

type Handler struct {
	W     *store.Writer
	Cfg   config.Config
	C     Client
	Media MediaSink
	Log   *slog.Logger

	// OnHistory is called after each history-sync chunk is stored.
	OnHistory func(HistoryResult)

	mu      sync.Mutex
	exclude map[string]bool // JIDs
	exNames map[string]bool // lower-cased names
	include map[string]bool
	inNames map[string]bool
}

func (h *Handler) init() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.exclude != nil {
		return
	}
	h.exclude, h.exNames, h.include, h.inNames = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range h.Cfg.Chats.Exclude {
		if strings.Contains(e, "@") {
			h.exclude[e] = true
		} else {
			h.exNames[strings.ToLower(strings.TrimSpace(e))] = true
		}
	}
	for _, e := range h.Cfg.Chats.Include {
		if strings.Contains(e, "@") {
			h.include[e] = true
		} else {
			h.inNames[strings.ToLower(strings.TrimSpace(e))] = true
		}
	}
}

// Excluded reports whether a chat must never be stored.
func (h *Handler) Excluded(jid, name string) bool {
	h.init()
	if strings.HasSuffix(jid, "@broadcast") && strings.HasPrefix(jid, "status@") && !h.Cfg.Chats.StoreStatuses {
		return true
	}
	if name == "" {
		name = h.W.ChatName(jid)
	}
	lname := strings.ToLower(strings.TrimSpace(name))
	if h.exclude[jid] || (lname != "" && h.exNames[lname]) {
		return true
	}
	if h.Cfg.Chats.Mode == "allowlist" {
		return !(h.include[jid] || (lname != "" && h.inNames[lname]))
	}
	return false
}

// canonicalChat maps a LID-addressed DM to the phone-number JID when known,
// so one person's conversation is never split in two.
func (h *Handler) canonicalChat(ctx context.Context, chat types.JID) types.JID {
	chat = chat.ToNonAD()
	if chat.Server == types.HiddenUserServer {
		if pn := h.C.PNForLID(ctx, chat); !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return chat
}

// HandleEvent dispatches one whatsmeow event. It never returns an error:
// failures are logged (without content) and skipped.
func (h *Handler) HandleEvent(ctx context.Context, evt any) {
	switch e := evt.(type) {
	case *events.Message:
		h.handleMessage(ctx, e, true)
		h.W.Touch()
	case *events.HistorySync:
		h.HandleHistory(ctx, e)
		h.W.Touch()
	case *events.PushName:
		if !e.JID.IsEmpty() {
			c := store.Contact{JID: e.JID.ToNonAD().String(), PushName: e.NewPushName}
			if e.JID.Server == types.DefaultUserServer {
				c.Phone = "+" + e.JID.User
				if !e.JIDAlt.IsEmpty() {
					c.LID = e.JIDAlt.ToNonAD().String()
				}
			}
			h.logErr("push_name", h.W.UpsertContact(c))
		}
	case *events.BusinessName:
		h.logErr("business_name", h.W.UpsertContact(store.Contact{JID: e.JID.ToNonAD().String(), BusinessName: e.NewBusinessName}))
	case *events.Contact:
		if e.Action != nil {
			c := store.Contact{JID: e.JID.ToNonAD().String(), SavedName: e.Action.GetFullName()}
			if c.SavedName == "" {
				c.SavedName = e.Action.GetFirstName()
			}
			if lid := e.Action.GetLidJID(); lid != "" {
				c.LID = lid
			}
			if e.JID.Server == types.DefaultUserServer {
				c.Phone = "+" + e.JID.User
			}
			h.logErr("contact", h.W.UpsertContact(c))
		}
	case *events.Archive:
		if e.Action != nil {
			h.logErr("archive", h.W.SetChatFlag(h.canonicalChat(ctx, e.JID).String(), "is_archived", e.Action.GetArchived()))
		}
	case *events.Pin:
		if e.Action != nil {
			h.logErr("pin", h.W.SetChatFlag(h.canonicalChat(ctx, e.JID).String(), "is_pinned", e.Action.GetPinned()))
		}
	case *events.Mute:
		if e.Action != nil {
			h.logErr("mute", h.W.SetChatFlag(h.canonicalChat(ctx, e.JID).String(), "is_muted", e.Action.GetMuted()))
		}
	case *events.GroupInfo:
		jid := e.JID.String()
		if h.Excluded(jid, "") {
			return
		}
		c := store.Chat{JID: jid, Type: "group"}
		if e.Name != nil {
			c.Name = e.Name.Name
		}
		if e.Topic != nil {
			c.Description = e.Topic.Topic
		}
		h.logErr("group_info", h.W.EnsureChat(c))
		if e.Ephemeral != nil {
			secs := int64(0)
			if e.Ephemeral.IsEphemeral {
				secs = int64(e.Ephemeral.DisappearingTimer)
			}
			h.logErr("group_ephemeral", h.W.SetEphemeral(jid, secs))
		}
	case *events.JoinedGroup:
		h.StoreGroup(&e.GroupInfo)
	}
}

// StoreGroup upserts a group's metadata and participants.
func (h *Handler) StoreGroup(g *types.GroupInfo) {
	jid := g.JID.String()
	if h.Excluded(jid, g.Name) {
		return
	}
	c := store.Chat{JID: jid, Name: g.Name, Type: "group", Description: g.Topic}
	if !g.GroupCreated.IsZero() {
		c.CreatedAt = g.GroupCreated.Unix()
	}
	if err := h.W.EnsureChat(c); err != nil {
		h.logErr("group", err)
		return
	}
	ps := make([]store.Participant, 0, len(g.Participants))
	for _, p := range g.Participants {
		role := "member"
		if p.IsSuperAdmin {
			role = "superadmin"
		} else if p.IsAdmin {
			role = "admin"
		}
		sp := store.Participant{MemberJID: p.JID.ToNonAD().String(), Role: role}
		if !p.PhoneNumber.IsEmpty() && p.PhoneNumber != p.JID {
			sp.MemberAlt = p.PhoneNumber.ToNonAD().String()
		} else if !p.LID.IsEmpty() && p.LID != p.JID {
			sp.MemberAlt = p.LID.ToNonAD().String()
		}
		ps = append(ps, sp)
		if !p.PhoneNumber.IsEmpty() && !p.LID.IsEmpty() {
			_ = h.W.UpsertContact(store.Contact{JID: p.PhoneNumber.ToNonAD().String(), Phone: "+" + p.PhoneNumber.User, LID: p.LID.ToNonAD().String()})
		}
	}
	h.logErr("participants", h.W.ReplaceParticipants(jid, ps))
}

// handleMessage stores one message event. live=false for history sync.
func (h *Handler) handleMessage(ctx context.Context, evt *events.Message, live bool) (inserted bool, ts int64, stored bool) {
	chat := h.canonicalChat(ctx, evt.Info.Chat)
	cj := chat.String()
	ctype := ChatType(chat)
	if ctype == "status" && !h.Cfg.Chats.StoreStatuses {
		return false, 0, false
	}
	if h.Excluded(cj, "") {
		return false, 0, false
	}
	res := Normalize(evt, chat, h.Cfg.Privacy.RespectDisappearing)
	switch res.Kind {
	case KindSkip:
		return false, 0, false
	case KindRevoke:
		h.logErr("revoke", h.W.ApplyRevoke(cj, res.TargetID, h.Cfg.Privacy.KeepDeletedContent))
		return false, 0, false
	case KindEdit:
		h.logErr("edit", h.W.ApplyEdit(cj, res.TargetID, res.Body, evt.Info.Timestamp.Unix()))
		return false, 0, false
	case KindReaction:
		sender := evt.Info.Sender.ToNonAD().String()
		if evt.Info.IsFromMe {
			if pn, _ := h.C.Me(); !pn.IsEmpty() {
				sender = pn.String()
			}
		}
		h.logErr("reaction", h.W.UpsertReaction(cj, res.TargetID, sender, res.Emoji, evt.Info.Timestamp.Unix()))
		return false, 0, false
	case KindEphemeralSetting:
		_ = h.W.EnsureChat(store.Chat{JID: cj, Type: ctype})
		h.logErr("ephemeral", h.W.SetEphemeral(cj, res.Seconds))
		return false, 0, false
	}

	if err := h.W.EnsureChat(store.Chat{JID: cj, Type: ctype}); err != nil {
		h.logErr("chat", err)
		return false, 0, false
	}
	if !evt.Info.IsFromMe && evt.Info.PushName != "" && !evt.Info.Sender.IsEmpty() {
		c := store.Contact{JID: evt.Info.Sender.ToNonAD().String(), PushName: evt.Info.PushName}
		if evt.Info.Sender.Server == types.DefaultUserServer {
			c.Phone = "+" + evt.Info.Sender.User
			if !evt.Info.SenderAlt.IsEmpty() {
				c.LID = evt.Info.SenderAlt.ToNonAD().String()
			}
		}
		_ = h.W.UpsertContact(c)
	}
	if res.MediaType != "" {
		res.Msg.MediaStatus = "skipped"
		if h.wantMedia(res, live) {
			res.Msg.MediaStatus = "pending"
		}
	}
	ins, err := h.W.UpsertMessage(res.Msg)
	if err != nil {
		h.logErr("message", err)
		return false, 0, false
	}
	if live {
		h.W.WakeNoAnchor(cj)
	}
	if ins && res.Msg.MediaStatus == "pending" && h.Media != nil {
		h.Media.Enqueue(cj, res.Msg.ID, res.MediaType, res.Msg.MediaSize, res.Msg.TS, res.Inner)
	}
	return ins, res.Msg.TS, true
}

func (h *Handler) wantMedia(res Result, live bool) bool {
	if h.Media == nil || !h.Cfg.MediaTypeEnabled(res.MediaType) || res.Msg.IsViewOnce {
		return false
	}
	if !live && !h.Cfg.Media.DownloadHistoryMedia {
		return false
	}
	if res.Msg.MediaSize > h.Cfg.Media.MaxBytes {
		return false
	}
	switch res.MediaType {
	case "image", "document":
		return true
	}
	return false // audio, video and stickers are metadata-only in v1
}

// HandleHistory stores one history-sync chunk.
func (h *Handler) HandleHistory(ctx context.Context, evt *events.HistorySync) {
	d := evt.Data
	if d == nil {
		return
	}
	start := time.Now()
	res := HistoryResult{SyncType: d.GetSyncType(), Chats: map[string]ChatBatch{}}

	for _, m := range d.GetPhoneNumberToLidMappings() {
		pn, err1 := types.ParseJID(m.GetPnJID())
		lid, err2 := types.ParseJID(m.GetLidJID())
		if err1 == nil && err2 == nil {
			_ = h.W.UpsertContact(store.Contact{JID: pn.ToNonAD().String(), Phone: "+" + pn.User, LID: lid.ToNonAD().String()})
		}
	}
	for _, p := range d.GetPushnames() {
		j, err := types.ParseJID(p.GetID())
		if err != nil || p.GetPushname() == "" || p.GetPushname() == "-" {
			continue
		}
		c := store.Contact{JID: j.ToNonAD().String(), PushName: p.GetPushname()}
		if j.Server == types.DefaultUserServer {
			c.Phone = "+" + j.User
		}
		_ = h.W.UpsertContact(c)
	}

	nMsgs := 0
	for _, conv := range d.GetConversations() {
		raw, err := types.ParseJID(conv.GetID())
		if err != nil {
			continue
		}
		chat := h.canonicalChat(ctx, raw)
		cj := chat.String()
		name := conv.GetName()
		if name == "" {
			name = conv.GetDisplayName()
		}
		ctype := ChatType(chat)
		if ctype == "status" || h.Excluded(cj, name) {
			continue
		}
		c := store.Chat{JID: cj, Name: name, Type: ctype, Description: conv.GetDescription(),
			EphemeralSeconds: int64(conv.GetEphemeralExpiration())}
		if ctype == "dm" {
			c.Name = "" // DM names come from contacts
		}
		if ts := int64(conv.GetCreatedAt()); ts > 0 {
			c.CreatedAt = ts
		}
		if err := h.W.EnsureChat(c); err != nil {
			h.logErr("history_chat", err)
			continue
		}
		if conv.Archived != nil {
			_ = h.W.SetChatFlag(cj, "is_archived", conv.GetArchived())
		}
		if conv.Pinned != nil {
			_ = h.W.SetChatFlag(cj, "is_pinned", conv.GetPinned() > 0)
		}
		if conv.MuteEndTime != nil {
			end := int64(conv.GetMuteEndTime())
			_ = h.W.SetChatFlag(cj, "is_muted", end < 0 || end > time.Now().Unix())
		}
		if conv.GetEphemeralExpiration() > 0 {
			_ = h.W.SetEphemeral(cj, int64(conv.GetEphemeralExpiration()))
		}
		batch := res.Chats[cj]
		for _, hm := range conv.GetMessages() {
			wm := hm.GetMessage()
			if wm == nil {
				continue
			}
			evt, err := h.C.ParseWebMessage(raw, wm)
			if err != nil {
				continue
			}
			batch.Received++
			nMsgs++
			if t := evt.Info.Timestamp.Unix(); t > batch.NewestTS {
				batch.NewestTS = t
			}
			ins, ts, ok := h.handleMessage(ctx, evt, false)
			switch {
			case ins:
				batch.Inserted++
			case ok:
				batch.Dup++
			default:
				batch.Skipped++
				batch.SkipKinds = append(batch.SkipKinds, skipKind(hm.GetMessage(), evt))
			}
			if ok && (batch.OldestTS == 0 || ts < batch.OldestTS) {
				batch.OldestTS = ts
			}
			// Non-content events (protocol, reactions) still anchor the oldest point.
			if !ok {
				if t := evt.Info.Timestamp.Unix(); t > 0 && (batch.OldestTS == 0 || t < batch.OldestTS) {
					batch.OldestTS = t
				}
			}
		}
		res.Chats[cj] = batch
	}
	if p := d.GetProgress(); p > 0 {
		_ = h.W.SetState("history_sync_progress", strconv.Itoa(int(p)))
	}
	_ = h.W.SetState("history_sync_last_chunk_at", strconv.FormatInt(time.Now().Unix(), 10))
	h.Log.Info("history chunk", "sync_type", d.GetSyncType().String(), "chunk", d.GetChunkOrder(),
		"progress", d.GetProgress(), "conversations", len(d.GetConversations()), "messages", nMsgs,
		"ms", time.Since(start).Milliseconds())
	if h.OnHistory != nil {
		h.OnHistory(res)
	}
}

// skipKind names why a history message was not stored, for diagnostics.
func skipKind(wm *waWeb.WebMessageInfo, evt *events.Message) string {
	if st := wm.GetMessageStubType(); st != 0 {
		return "stub:" + st.String()
	}
	if evt.Message == nil {
		return "no_message"
	}
	if pm := evt.Message.GetProtocolMessage(); pm != nil {
		return "protocol:" + pm.GetType().String()
	}
	if evt.Message.GetReactionMessage() != nil {
		return "reaction"
	}
	if typ, _, _, _, _ := Content(evt.Message); typ == "" {
		return "no_content"
	}
	return "other"
}

func (h *Handler) logErr(what string, err error) {
	if err != nil {
		h.Log.Warn("store failed", "event", what, "err", err.Error())
	}
}
