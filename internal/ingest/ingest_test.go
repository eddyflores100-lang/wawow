package ingest

import (
	"bytes"
	"context"
	"crypto/rand"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/aysakaysa/wawow/internal/config"
	"github.com/aysakaysa/wawow/internal/logx"
	"github.com/aysakaysa/wawow/internal/store"
)

// Synthetic identities only (555-01xx is reserved for fiction).
var (
	group = types.NewJID("120363000000000001", types.GroupServer)
	alice = types.NewJID("15550100001", types.DefaultUserServer)
	me    = types.NewJID("15550100099", types.DefaultUserServer)
	meLID = types.NewJID("99000000000099", types.HiddenUserServer)
)

func evt(chat, sender types.JID, id string, m *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == types.GroupServer, IsFromMe: sender == me},
			ID:            id, Timestamp: time.Unix(1_765_000_000, 0), PushName: "Alice Test",
		},
		Message: m, RawMessage: m,
	}
}

func TestNormalize(t *testing.T) {
	cases := []struct {
		name  string
		e     *events.Message
		kind  Kind
		typ   string
		body  string
		check func(t *testing.T, r Result)
	}{
		{name: "text", e: evt(group, alice, "M1", &waE2E.Message{Conversation: proto.String("hello")}), kind: KindMessage, typ: "text", body: "hello"},
		{name: "quote+mention", e: evt(group, alice, "M2", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String("@me can you check?"),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("Q1"), Participant: proto.String(me.String()), MentionedJID: []string{meLID.String()}, IsForwarded: proto.Bool(true), Expiration: proto.Uint32(86400)},
		}}), kind: KindMessage, typ: "text", body: "@me can you check?", check: func(t *testing.T, r Result) {
			if r.Msg.QuotedID != "Q1" || r.Msg.QuotedSender != me.String() || len(r.Msg.MentionedJIDs) != 1 || !r.Msg.IsForwarded {
				t.Fatalf("context not captured: %+v", r.Msg)
			}
			if r.Msg.ExpiresAt != 1_765_000_000+86400 {
				t.Fatalf("expires_at = %d", r.Msg.ExpiresAt)
			}
		}},
		{name: "image caption", e: evt(group, alice, "M3", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("invoice photo"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(1234)}}),
			kind: KindMessage, typ: "image", body: "invoice photo", check: func(t *testing.T, r Result) {
				if r.MediaType != "image" || r.Msg.MediaSize != 1234 {
					t.Fatal("media metadata missing")
				}
			}},
		{name: "document", e: evt(group, alice, "M4", &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("PO.pdf"), Mimetype: proto.String("application/pdf"), Caption: proto.String("PO attached")}}),
			kind: KindMessage, typ: "document", body: "PO attached"},
		{name: "view-once stores metadata only", e: func() *events.Message {
			e := evt(group, alice, "M5", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("secret caption")}})
			e.IsViewOnce = true
			return e
		}(), kind: KindMessage, typ: "image", body: "", check: func(t *testing.T, r Result) {
			if !r.Msg.IsViewOnce || r.MediaType != "" || r.Inner != nil {
				t.Fatal("view-once content leaked")
			}
		}},
		{name: "edit", e: evt(group, alice, "E1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("M1")},
			EditedMessage: &waE2E.Message{Conversation: proto.String("hello (edited)")},
		}}), kind: KindEdit, check: func(t *testing.T, r Result) {
			if r.TargetID != "M1" || r.Body != "hello (edited)" {
				t.Fatalf("%+v", r)
			}
		}},
		{name: "revoke", e: evt(group, alice, "R1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("M1")}}}), kind: KindRevoke},
		{name: "reaction", e: evt(group, alice, "X1", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: &waCommon.MessageKey{ID: proto.String("M1")}, Text: proto.String("👍")}}), kind: KindReaction},
		{name: "poll", e: evt(group, alice, "P1", &waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{Name: proto.String("Lunch?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Yes")}, {OptionName: proto.String("No")}}}}),
			kind: KindMessage, typ: "poll", body: "Lunch?\n○ Yes\n○ No"},
		{name: "sender key only is skipped", e: evt(group, alice, "S1", &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("g")}}), kind: KindSkip},
		{name: "unknown type does not crash", e: evt(group, alice, "U1", &waE2E.Message{PlaceholderMessage: &waE2E.PlaceholderMessage{}}), kind: KindMessage, typ: "unknown", check: func(t *testing.T, r Result) {
			if r.Msg.RawType == "" {
				t.Fatal("raw type not recorded")
			}
		}},
		{name: "nil message", e: &events.Message{}, kind: KindSkip},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Normalize(tc.e, tc.e.Info.Chat, true)
			if r.Kind != tc.kind {
				t.Fatalf("kind = %v, want %v", r.Kind, tc.kind)
			}
			if tc.kind == KindMessage {
				if r.Msg.Type != tc.typ || r.Msg.Body != tc.body {
					t.Fatalf("type/body = %q/%q, want %q/%q", r.Msg.Type, r.Msg.Body, tc.typ, tc.body)
				}
			}
			if tc.check != nil {
				tc.check(t, r)
			}
		})
	}
}

type fakeClient struct{}

func (fakeClient) Me() (types.JID, types.JID) { return me, meLID }
func (fakeClient) ParseWebMessage(chat types.JID, m *waWeb.WebMessageInfo) (*events.Message, error) {
	return nil, nil
}
func (fakeClient) PNForLID(context.Context, types.JID) types.JID { return types.EmptyJID }

func newHandler(t *testing.T, cfg config.Config, logs *bytes.Buffer) *Handler {
	k := make([]byte, 32)
	rand.Read(k)
	w, err := store.OpenWriter(filepath.Join(t.TempDir(), "wawow.db"), k)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return &Handler{W: w, Cfg: cfg, C: fakeClient{}, Log: logx.New(logs, slog.LevelDebug)}
}

func TestHandlerFlowAndNoContentInLogs(t *testing.T) {
	const sentinel = "WAWOW_SENTINEL_7f3a9c"
	var logs bytes.Buffer
	cfg := config.Default()
	cfg.Chats.Exclude = []string{"15550100002@s.whatsapp.net"}
	h := newHandler(t, cfg, &logs)
	ctx := context.Background()

	h.HandleEvent(ctx, evt(group, alice, "M1", &waE2E.Message{Conversation: proto.String("please pay " + sentinel)}))
	h.HandleEvent(ctx, evt(group, alice, "E1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("M1")},
		EditedMessage: &waE2E.Message{Conversation: proto.String("please pay today " + sentinel)}}}))
	h.HandleEvent(ctx, evt(group, alice, "M2", &waE2E.Message{Conversation: proto.String("to be deleted " + sentinel)}))
	h.HandleEvent(ctx, evt(group, alice, "R1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("M2")}}}))
	excluded := types.NewJID("15550100002", types.DefaultUserServer)
	h.HandleEvent(ctx, evt(excluded, excluded, "X1", &waE2E.Message{Conversation: proto.String("excluded " + sentinel)}))
	status := types.NewJID("status", types.BroadcastServer)
	h.HandleEvent(ctx, evt(status, alice, "ST1", &waE2E.Message{Conversation: proto.String("status " + sentinel)}))
	vo := evt(group, alice, "V1", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("view once " + sentinel)}})
	vo.IsViewOnce = true
	h.HandleEvent(ctx, vo)
	h.Log.Warn("store failed", "event", "x", "body", sentinel) // a non-allowlisted key must be dropped

	db := h.W.DB()
	var body string
	var edited int64
	if err := db.QueryRow(`SELECT body, coalesce(edited_at,0) FROM messages WHERE id='M1'`).Scan(&body, &edited); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body, "please pay today") || edited == 0 {
		t.Errorf("edit not applied: %q", body)
	}
	var deleted int
	var b2 *string
	_ = db.QueryRow(`SELECT is_deleted, body FROM messages WHERE id='M2'`).Scan(&deleted, &b2)
	if deleted != 1 || b2 != nil {
		t.Errorf("revoke did not clear body")
	}
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM messages WHERE chat_jid IN (?, ?)`, excluded.String(), status.String()).Scan(&n)
	if n != 0 {
		t.Errorf("excluded/status chat stored %d messages", n)
	}
	_ = db.QueryRow(`SELECT count(*) FROM messages WHERE id='V1' AND is_view_once=1 AND body IS NULL`).Scan(&n)
	if n != 1 {
		t.Errorf("view-once not stored as metadata-only")
	}
	_ = db.QueryRow(`SELECT count(*) FROM contacts WHERE jid=? AND push_name='Alice Test'`, alice.String()).Scan(&n)
	if n != 1 {
		t.Errorf("push name not captured")
	}
	if strings.Contains(logs.String(), sentinel) {
		t.Fatalf("message content reached the log:\n%s", logs.String())
	}
}
