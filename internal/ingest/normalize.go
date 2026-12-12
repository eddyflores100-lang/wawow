// Package ingest turns whatsmeow events into normalized database rows.
package ingest

import (
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/aysakaysa/wawow/internal/store"
)

type Kind int

const (
	KindSkip Kind = iota
	KindMessage
	KindEdit
	KindRevoke
	KindReaction
	KindEphemeralSetting
)

// Result is what one message event means for the database.
type Result struct {
	Kind      Kind
	Msg       store.Message // KindMessage
	TargetID  string        // edit/revoke/reaction target
	Body      string        // edit: new body
	Emoji     string        // reaction ("" = removed)
	Seconds   int64         // ephemeral setting
	MediaType string        // KindMessage with downloadable media
	Inner     *waE2E.Message
}

// ChatType classifies a chat JID.
func ChatType(j types.JID) string {
	switch j.Server {
	case types.GroupServer:
		return "group"
	case types.NewsletterServer:
		return "newsletter"
	case types.BroadcastServer:
		if j.User == "status" {
			return "status"
		}
		return "broadcast"
	default:
		return "dm"
	}
}

// Normalize interprets a (already unwrapped) message event. chat is the
// canonical chat JID chosen by the caller.
func Normalize(evt *events.Message, chat types.JID, respectDisappearing bool) Result {
	m := evt.Message
	if m == nil {
		return Result{Kind: KindSkip}
	}
	info := evt.Info
	ts := info.Timestamp.Unix()

	if pm := m.GetProtocolMessage(); pm != nil {
		switch pm.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			return Result{Kind: KindRevoke, TargetID: pm.GetKey().GetID()}
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			_, body, _, _, _ := Content(pm.GetEditedMessage())
			return Result{Kind: KindEdit, TargetID: pm.GetKey().GetID(), Body: body}
		case waE2E.ProtocolMessage_EPHEMERAL_SETTING:
			return Result{Kind: KindEphemeralSetting, Seconds: int64(pm.GetEphemeralExpiration())}
		}
		return Result{Kind: KindSkip}
	}
	if r := m.GetReactionMessage(); r != nil {
		return Result{Kind: KindReaction, TargetID: r.GetKey().GetID(), Emoji: r.GetText()}
	}
	if m.GetPollUpdateMessage() != nil || m.GetEncReactionMessage() != nil || m.GetKeepInChatMessage() != nil ||
		m.GetPinInChatMessage() != nil {
		return Result{Kind: KindSkip}
	}

	typ, body, mime, filename, size := Content(m)
	if typ == "" {
		return Result{Kind: KindSkip} // e.g. sender-key distribution only
	}
	viewOnce := evt.IsViewOnce || isViewOnceMedia(m)
	msg := store.Message{
		ChatJID:   chat.String(),
		ID:        info.ID,
		SenderJID: info.Sender.ToNonAD().String(),
		FromMe:    info.IsFromMe,
		TS:        ts,
		Type:      typ,
		Body:      body,
	}
	if !info.SenderAlt.IsEmpty() {
		msg.SenderAlt = info.SenderAlt.ToNonAD().String()
	}
	if info.Sender.IsEmpty() {
		msg.SenderJID = ""
	}
	if typ == "unknown" {
		msg.RawType = firstField(m)
	}
	if ci := contextInfo(m); ci != nil {
		msg.QuotedID = ci.GetStanzaID()
		msg.QuotedSender = ci.GetParticipant()
		msg.MentionedJIDs = ci.GetMentionedJID()
		msg.IsForwarded = ci.GetIsForwarded()
		if exp := int64(ci.GetExpiration()); exp > 0 && respectDisappearing {
			msg.ExpiresAt = ts + exp
		}
	}
	if viewOnce {
		// View-once: metadata only. Never the content, caption or media.
		msg.IsViewOnce = true
		msg.Body = ""
		msg.QuotedID, msg.MentionedJIDs = "", nil
		return Result{Kind: KindMessage, Msg: msg}
	}
	msg.MediaMime, msg.MediaFilename, msg.MediaSize = mime, filename, size
	res := Result{Kind: KindMessage, Msg: msg, Inner: m}
	switch typ {
	case "image", "video", "audio", "voice", "document", "sticker":
		res.MediaType = typ
		if typ == "voice" {
			res.MediaType = "audio"
		}
	}
	return res
}

func isViewOnceMedia(m *waE2E.Message) bool {
	return m.GetImageMessage().GetViewOnce() || m.GetVideoMessage().GetViewOnce() || m.GetAudioMessage().GetViewOnce()
}

func join(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// Content extracts (type, text, mime, filename, size) from a message.
// type is "" when the message carries no user-visible content.
func Content(m *waE2E.Message) (typ, body, mime, filename string, size int64) {
	if m == nil {
		return "", "", "", "", 0
	}
	switch {
	case m.Conversation != nil:
		return "text", m.GetConversation(), "", "", 0
	case m.ExtendedTextMessage != nil:
		return "text", m.GetExtendedTextMessage().GetText(), "", "", 0
	case m.ImageMessage != nil:
		x := m.GetImageMessage()
		return "image", x.GetCaption(), x.GetMimetype(), "", int64(x.GetFileLength())
	case m.VideoMessage != nil:
		x := m.GetVideoMessage()
		return "video", x.GetCaption(), x.GetMimetype(), "", int64(x.GetFileLength())
	case m.PtvMessage != nil:
		x := m.GetPtvMessage()
		return "video", x.GetCaption(), x.GetMimetype(), "", int64(x.GetFileLength())
	case m.AudioMessage != nil:
		x := m.GetAudioMessage()
		t := "audio"
		if x.GetPTT() {
			t = "voice"
		}
		return t, "", x.GetMimetype(), "", int64(x.GetFileLength())
	case m.DocumentMessage != nil:
		x := m.GetDocumentMessage()
		return "document", join(x.GetTitle(), x.GetCaption()), x.GetMimetype(), x.GetFileName(), int64(x.GetFileLength())
	case m.StickerMessage != nil:
		x := m.GetStickerMessage()
		return "sticker", "", x.GetMimetype(), "", int64(x.GetFileLength())
	case m.LocationMessage != nil:
		x := m.GetLocationMessage()
		return "location", join(x.GetName(), x.GetAddress(), x.GetComment()), "", "", 0
	case m.LiveLocationMessage != nil:
		return "live_location", m.GetLiveLocationMessage().GetCaption(), "", "", 0
	case m.ContactMessage != nil:
		return "contact", m.GetContactMessage().GetDisplayName(), "", "", 0
	case m.ContactsArrayMessage != nil:
		x := m.GetContactsArrayMessage()
		names := []string{x.GetDisplayName()}
		for _, c := range x.GetContacts() {
			names = append(names, c.GetDisplayName())
		}
		return "contact", join(names...), "", "", 0
	case m.PollCreationMessage != nil || m.PollCreationMessageV2 != nil || m.PollCreationMessageV3 != nil:
		p := m.GetPollCreationMessage()
		if p == nil {
			p = m.GetPollCreationMessageV2()
		}
		if p == nil {
			p = m.GetPollCreationMessageV3()
		}
		parts := []string{p.GetName()}
		for _, o := range p.GetOptions() {
			parts = append(parts, "○ "+o.GetOptionName())
		}
		return "poll", join(parts...), "", "", 0
	case m.EventMessage != nil:
		x := m.GetEventMessage()
		return "event", join(x.GetName(), x.GetDescription()), "", "", 0
	case m.ButtonsResponseMessage != nil:
		return "reply", m.GetButtonsResponseMessage().GetSelectedDisplayText(), "", "", 0
	case m.ListResponseMessage != nil:
		x := m.GetListResponseMessage()
		return "reply", join(x.GetTitle(), x.GetDescription()), "", "", 0
	case m.TemplateButtonReplyMessage != nil:
		return "reply", m.GetTemplateButtonReplyMessage().GetSelectedDisplayText(), "", "", 0
	case m.InteractiveResponseMessage != nil:
		return "reply", m.GetInteractiveResponseMessage().GetBody().GetText(), "", "", 0
	case m.ButtonsMessage != nil:
		x := m.GetButtonsMessage()
		return "buttons", join(x.GetContentText(), x.GetFooterText()), "", "", 0
	case m.ListMessage != nil:
		x := m.GetListMessage()
		return "list", join(x.GetTitle(), x.GetDescription()), "", "", 0
	case m.TemplateMessage != nil:
		x := m.GetTemplateMessage().GetHydratedTemplate()
		return "template", join(x.GetHydratedTitleText(), x.GetHydratedContentText(), x.GetHydratedFooterText()), "", "", 0
	case m.InteractiveMessage != nil:
		x := m.GetInteractiveMessage()
		return "interactive", join(x.GetHeader().GetTitle(), x.GetBody().GetText(), x.GetFooter().GetText()), "", "", 0
	case m.GroupInviteMessage != nil:
		x := m.GetGroupInviteMessage()
		return "group_invite", join(x.GetGroupName(), x.GetCaption()), "", "", 0
	case m.ProductMessage != nil:
		x := m.GetProductMessage()
		return "product", join(x.GetProduct().GetTitle(), x.GetProduct().GetDescription(), x.GetBody()), "", "", 0
	case m.OrderMessage != nil:
		x := m.GetOrderMessage()
		return "order", join(x.GetOrderTitle(), x.GetMessage()), "", "", 0
	case m.RequestPaymentMessage != nil:
		_, b, _, _, _ := Content(m.GetRequestPaymentMessage().GetNoteMessage())
		return "payment_request", b, "", "", 0
	case m.SendPaymentMessage != nil:
		_, b, _, _, _ := Content(m.GetSendPaymentMessage().GetNoteMessage())
		return "payment", b, "", "", 0
	case m.Call != nil:
		return "call", "", "", "", 0
	}
	if firstField(m) == "" {
		return "", "", "", "", 0
	}
	return "unknown", "", "", "", 0
}

// ignorable fields carry no user-visible content on their own.
var ignorable = map[protoreflect.Name]bool{
	"senderKeyDistributionMessage":               true,
	"messageContextInfo":                         true,
	"fastRatchetKeySenderKeyDistributionMessage": true,
}

// firstField returns the name of the first content field set on m.
func firstField(m *waE2E.Message) string {
	name := ""
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if ignorable[fd.Name()] {
			return true
		}
		name = string(fd.Name())
		return false
	})
	return name
}

// contextInfo finds the ContextInfo on whichever sub-message carries it.
func contextInfo(m *waE2E.Message) *waE2E.ContextInfo {
	var ci *waE2E.ContextInfo
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind || ignorable[fd.Name()] {
			return true
		}
		sub := v.Message()
		f := sub.Descriptor().Fields().ByName("contextInfo")
		if f != nil && sub.Has(f) {
			if c, ok := sub.Get(f).Message().Interface().(*waE2E.ContextInfo); ok {
				ci = c
				return false
			}
		}
		return true
	})
	return ci
}
