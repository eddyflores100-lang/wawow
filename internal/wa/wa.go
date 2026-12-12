// Package wa is the ONLY package that imports go.mau.fi/whatsmeow.
//
// ReadOnlyClient keeps the *whatsmeow.Client in an unexported field and
// exposes only connection, query and download capabilities. It cannot send
// messages, receipts, reactions, typing or presence-available, and it cannot
// change groups, contacts, profile or privacy. The two outbound calls it does
// make are:
//
//   - SetPresenceUnavailable: tells the server this device is NOT online.
//   - RequestOlderHistory: asks MY OWN phone for older messages (a peer
//     message to my own JID, exactly what WhatsApp Web does on scroll-up).
//
// internal/guard enforces this at test time.
package wa

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// Event is any whatsmeow event (see go.mau.fi/whatsmeow/types/events).
type Event = any

// Downloadable is a media message that can be fetched from the CDN.
type Downloadable = whatsmeow.DownloadableMessage

type ReadOnlyClient struct {
	cli       *whatsmeow.Client
	container *sqlstore.Container
}

// Options for New.
type Options struct {
	RequireFullSync bool
}

// New opens the whatsmeow device store on sessionDB (an already-keyed
// SQLCipher handle) and builds a client for the first device.
func New(ctx context.Context, sessionDB *sql.DB, log waLog.Logger, opts Options) (*ReadOnlyClient, error) {
	container := sqlstore.NewWithDB(sessionDB, "sqlite3", log.Sub("store"))
	if err := container.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("session store upgrade: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	store.SetOSInfo("wawow (read-only)", [3]uint32{0, 1, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()
	store.DeviceProps.RequireFullSync = &opts.RequireFullSync
	if opts.RequireFullSync {
		days, mb := uint32(3650), uint32(10240)
		store.DeviceProps.HistorySyncConfig.FullSyncDaysLimit = &days
		store.DeviceProps.HistorySyncConfig.FullSyncSizeMbLimit = &mb
	}

	cli := whatsmeow.NewClient(device, log)
	cli.EnableAutoReconnect = true
	cli.SynchronousAck = true                     // ack only after our handler has stored the message
	cli.EmitAppStateEventsOnFullSync = true       // archive/mute/pin/contact names on first sync
	cli.AutomaticMessageRerequestFromPhone = true // undecryptable → ask MY phone (peer), never the sender's UI
	return &ReadOnlyClient{cli: cli, container: container}, nil
}

// ---- connection ----

func (c *ReadOnlyClient) Connect() error                           { return c.cli.Connect() }
func (c *ReadOnlyClient) Disconnect()                              { c.cli.Disconnect() }
func (c *ReadOnlyClient) IsConnected() bool                        { return c.cli.IsConnected() }
func (c *ReadOnlyClient) IsLoggedIn() bool                         { return c.cli.IsLoggedIn() }
func (c *ReadOnlyClient) HasSession() bool                         { return c.cli.Store.ID != nil }
func (c *ReadOnlyClient) AddEventHandler(h func(evt Event)) uint32 { return c.cli.AddEventHandler(h) }

// QRItem is one event from the pairing QR channel.
type QRItem struct {
	Event string // "code", "success", "timeout", "error", ...
	Code  string
	Err   error
}

// PairQR returns the QR channel. Call before Connect.
func (c *ReadOnlyClient) PairQR(ctx context.Context) (<-chan QRItem, error) {
	ch, err := c.cli.GetQRChannel(ctx)
	if err != nil {
		return nil, err
	}
	out := make(chan QRItem)
	go func() {
		defer close(out)
		for it := range ch {
			out <- QRItem{Event: it.Event, Code: it.Code, Err: it.Error}
		}
	}()
	return out, nil
}

// Logout unlinks this device from the phone (data stays on disk).
func (c *ReadOnlyClient) Logout(ctx context.Context) error {
	if c.cli.Store.ID == nil {
		return nil
	}
	return c.cli.Logout(ctx)
}

// DeleteSession removes local device credentials without contacting WhatsApp.
func (c *ReadOnlyClient) DeleteSession(ctx context.Context) error {
	if c.cli.Store.ID == nil {
		return nil
	}
	return c.cli.Store.Delete(ctx)
}

// ---- identity ----

// Me returns my phone JID and LID (non-AD, i.e. without device part).
func (c *ReadOnlyClient) Me() (pn, lid types.JID) {
	if c.cli.Store.ID != nil {
		pn = c.cli.Store.ID.ToNonAD()
	}
	return pn, c.cli.Store.LID.ToNonAD()
}

func (c *ReadOnlyClient) PushName() string { return c.cli.Store.PushName }

// ---- the two allowed outbound calls ----

// SetPresenceUnavailable tells the server this device is not online. It only
// ever reduces visibility.
func (c *ReadOnlyClient) SetPresenceUnavailable(ctx context.Context) error {
	return c.cli.SendPresence(ctx, types.PresenceUnavailable)
}

// ErrNotPaired is returned when no own JID is known.
var ErrNotPaired = errors.New("not paired")

// RequestOlderHistory asks my own phone for up to count messages older than
// anchor. The recipient is hard-coded to my own JID; it never reaches a contact.
func (c *ReadOnlyClient) RequestOlderHistory(ctx context.Context, anchor *types.MessageInfo, count int) error {
	if c.cli.Store.ID == nil {
		return ErrNotPaired
	}
	msg := c.cli.BuildHistorySyncRequest(anchor, count)
	_, err := c.cli.SendMessage(ctx, c.cli.Store.ID.ToNonAD(), msg, whatsmeow.SendRequestExtra{Peer: true})
	return err
}

// ---- queries (read-only) ----

func (c *ReadOnlyClient) GetJoinedGroups(ctx context.Context) ([]*types.GroupInfo, error) {
	return c.cli.GetJoinedGroups(ctx)
}

func (c *ReadOnlyClient) GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	return c.cli.GetGroupInfo(ctx, jid)
}

func (c *ReadOnlyClient) AllContacts(ctx context.Context) (map[types.JID]types.ContactInfo, error) {
	return c.cli.Store.Contacts.GetAllContacts(ctx)
}

func (c *ReadOnlyClient) PNForLID(ctx context.Context, lid types.JID) types.JID {
	pn, err := c.cli.Store.LIDs.GetPNForLID(ctx, lid)
	if err != nil {
		return types.EmptyJID
	}
	return pn
}

func (c *ReadOnlyClient) LIDForPN(ctx context.Context, pn types.JID) types.JID {
	lid, err := c.cli.Store.LIDs.GetLIDForPN(ctx, pn)
	if err != nil {
		return types.EmptyJID
	}
	return lid
}

// ParseWebMessage converts a history-sync message into a normal event.
func (c *ReadOnlyClient) ParseWebMessage(chat types.JID, m *waWeb.WebMessageInfo) (*events.Message, error) {
	return c.cli.ParseWebMessage(chat, m)
}

// Download fetches and decrypts a media attachment from WhatsApp's CDN.
func (c *ReadOnlyClient) Download(ctx context.Context, msg Downloadable) ([]byte, error) {
	return c.cli.Download(ctx, msg)
}

// MediaOf returns the downloadable part of a message, if any.
func MediaOf(m *waE2E.Message) Downloadable {
	switch {
	case m.GetImageMessage() != nil:
		return m.GetImageMessage()
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage()
	case m.GetAudioMessage() != nil:
		return m.GetAudioMessage()
	case m.GetStickerMessage() != nil:
		return m.GetStickerMessage()
	}
	return nil
}
