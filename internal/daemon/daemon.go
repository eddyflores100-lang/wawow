// Package daemon runs the collector: it owns the WhatsApp connection,
// stores events, reconciles groups/contacts and backfills history.
package daemon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/aysakaysa/wawow/internal/config"
	"github.com/aysakaysa/wawow/internal/cryptox"
	"github.com/aysakaysa/wawow/internal/ingest"
	"github.com/aysakaysa/wawow/internal/logx"
	"github.com/aysakaysa/wawow/internal/media"
	"github.com/aysakaysa/wawow/internal/paths"
	"github.com/aysakaysa/wawow/internal/store"
	"github.com/aysakaysa/wawow/internal/wa"
)

var (
	ErrLoggedOut      = errors.New("device was unlinked from the phone; run `wawow login` again")
	ErrNotLoggedIn    = errors.New("not logged in; run `wawow login` first")
	ErrStreamReplaced = errors.New("another client connected with this session (stream replaced)")
	ErrOutdated       = errors.New("WhatsApp rejected this client version; update whatsmeow and rebuild")
)

type Daemon struct {
	Dirs paths.Dirs
	Cfg  config.Config
	Log  *slog.Logger

	W         *store.Writer
	sessionDB *sql.DB
	Cli       *wa.ReadOnlyClient
	H         *ingest.Handler
	media     *downloader

	connected       atomic.Bool
	connCond        chan struct{} // closed+replaced on each Connected
	connMu          sync.Mutex
	fatal           chan error
	historyCh       chan ingest.HistoryResult // ON_DEMAND responses for backfill
	lastHistory     atomic.Int64              // unix time of the last history chunk (any type)
	lastBulkHistory atomic.Int64              // unix time of the last non-on-demand chunk
	connectedAt     atomic.Int64
	historyN        atomic.Int64
	OnHistory       func(ingest.HistoryResult) // optional UI hook (login progress)
}

// Open opens both databases and builds the client. It does not connect.
func Open(ctx context.Context, dirs paths.Dirs, cfg config.Config, master []byte, log *slog.Logger) (*Daemon, error) {
	sdb, err := store.OpenRaw(dirs.Session, cryptox.Derive(master, cryptox.PurposeSession), false)
	if err != nil {
		return nil, fmt.Errorf("open session db: %w", err)
	}
	w, err := store.OpenWriter(dirs.Data, cryptox.Derive(master, cryptox.PurposeData))
	if err != nil {
		sdb.Close()
		return nil, fmt.Errorf("open data db: %w", err)
	}
	cli, err := wa.New(ctx, sdb, logx.WALogger{L: log, Module: "wa"}, wa.Options{RequireFullSync: cfg.History.FullHistoryOnPair})
	if err != nil {
		w.Close()
		sdb.Close()
		return nil, err
	}
	d := &Daemon{
		Dirs: dirs, Cfg: cfg, Log: log, W: w, sessionDB: sdb, Cli: cli,
		connCond:  make(chan struct{}),
		fatal:     make(chan error, 4),
		historyCh: make(chan ingest.HistoryResult, 32),
	}
	ms := media.Store{Dir: dirs.Media, Key: cryptox.Derive(master, cryptox.PurposeMedia)}
	d.media = newDownloader(cli, w, ms, cfg, log)
	d.H = &ingest.Handler{W: w, Cfg: cfg, C: cli, Media: d.media, Log: log, OnHistory: d.onHistory}
	cli.AddEventHandler(d.handle)
	return d, nil
}

func (d *Daemon) Close() {
	d.Cli.Disconnect()
	d.media.stop()
	_ = d.W.SetState("connection_state", "stopped")
	d.W.Close()
	d.sessionDB.Close()
}

func (d *Daemon) onHistory(r ingest.HistoryResult) {
	d.lastHistory.Store(time.Now().Unix())
	d.historyN.Add(1)
	if r.SyncType.String() != "ON_DEMAND" {
		d.lastBulkHistory.Store(time.Now().Unix())
	} else {
		select {
		case d.historyCh <- r:
		default:
		}
	}
	if d.OnHistory != nil {
		d.OnHistory(r)
	}
}

func (d *Daemon) setState(s string) {
	_ = d.W.SetState("connection_state", s)
	_ = d.W.SetState("connection_state_at", strconv.FormatInt(time.Now().Unix(), 10))
	d.Log.Info("connection", "state", s)
}

func (d *Daemon) fail(err error) {
	select {
	case d.fatal <- err:
	default:
	}
}

func (d *Daemon) handle(evt any) {
	ctx := context.Background()
	switch e := evt.(type) {
	case *events.Connected:
		d.connectedAt.Store(time.Now().Unix())
		d.connected.Store(true)
		d.setState("connected")
		_ = d.W.SetState("heartbeat_at", strconv.FormatInt(time.Now().Unix(), 10))
		d.recordMe()
		go d.assertUnavailable()
		d.connMu.Lock()
		close(d.connCond)
		d.connCond = make(chan struct{})
		d.connMu.Unlock()
	case *events.PushNameSetting:
		// push name now known: (re)assert unavailable presence
		go d.assertUnavailable()
	case *events.Disconnected:
		d.connected.Store(false)
		d.setState("disconnected")
	case *events.KeepAliveTimeout:
		d.Log.Warn("keepalive timeout", "count", e.ErrorCount)
	case *events.StreamReplaced:
		d.connected.Store(false)
		d.setState("stream_replaced")
		d.fail(ErrStreamReplaced)
	case *events.LoggedOut:
		d.connected.Store(false)
		d.setState("logged_out")
		d.fail(ErrLoggedOut)
	case *events.ClientOutdated:
		d.setState("client_outdated")
		d.fail(ErrOutdated)
	case *events.TemporaryBan:
		d.setState("temporary_ban")
		d.Log.Error("WhatsApp temporary ban", "err", e.String())
		d.fail(errors.New(e.String()))
	case *events.ConnectFailure:
		d.Log.Warn("connect failure", "err", e.Reason.String())
	case *events.PairSuccess:
		d.Log.Info("paired", "jid", e.ID.ToNonAD().String())
		d.recordMe()
	case *events.OfflineSyncCompleted:
		d.Log.Info("offline sync completed", "count", e.Count)
	default:
		d.H.HandleEvent(ctx, evt)
	}
}

// assertUnavailable sends presence "unavailable", retrying until the push
// name (required by WhatsApp) has arrived via app-state sync.
func (d *Daemon) assertUnavailable() {
	for attempt := 1; attempt <= 60; attempt++ {
		if !d.connected.Load() {
			return
		}
		err := d.Cli.SetPresenceUnavailable(context.Background())
		if err == nil {
			_ = d.W.SetState("presence", "unavailable")
			d.Log.Info("presence set", "state", "unavailable", "attempt", attempt)
			return
		}
		if attempt == 1 || attempt%10 == 0 {
			d.Log.Warn("presence unavailable not sent yet", "attempt", attempt, "err", err.Error())
		}
		time.Sleep(10 * time.Second)
	}
}

func (d *Daemon) recordMe() {
	pn, lid := d.Cli.Me()
	if pn.IsEmpty() {
		return
	}
	_ = d.W.SetState("me_jid", pn.String())
	c := store.Contact{JID: pn.String(), Phone: "+" + pn.User, IsMe: true, PushName: d.Cli.PushName()}
	if !lid.IsEmpty() {
		_ = d.W.SetState("me_lid", lid.String())
		c.LID = lid.String()
	}
	_ = d.W.UpsertContact(c)
}

// waitConnected blocks until connected or ctx ends.
func (d *Daemon) waitConnected(ctx context.Context) error {
	for !d.connected.Load() {
		d.connMu.Lock()
		ch := d.connCond
		d.connMu.Unlock()
		if d.connected.Load() {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

// connect dials with exponential backoff (capped at 5 min) until it succeeds.
func (d *Daemon) connect(ctx context.Context) error {
	delay := 2 * time.Second
	for attempt := 1; ; attempt++ {
		err := d.Cli.Connect()
		if err == nil {
			return nil
		}
		d.Log.Warn("connect failed", "attempt", attempt, "err", err.Error(), "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, 5*time.Minute)
	}
}

// Run is the long-lived collector (`wawow run`).
func (d *Daemon) Run(ctx context.Context) error {
	if !d.Cli.HasSession() {
		return ErrNotLoggedIn
	}
	if d.W.GetState("connection_state") == "logged_out" && d.W.GetState("logged_out_ack") != "" {
		return ErrLoggedOut
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.purgeExcluded()
	_ = d.W.ResetRunning()
	d.media.start(ctx)
	if err := d.connect(ctx); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); d.periodic(ctx) }()
	go func() { defer wg.Done(); d.heartbeat(ctx) }()
	go func() {
		defer wg.Done()
		d.backfillLoop(ctx, false) // auto-seeds only if history.auto_backfill
	}()
	var err error
	select {
	case <-ctx.Done():
	case err = <-d.fatal:
	}
	cancel()
	d.Cli.Disconnect()
	wg.Wait()
	return err
}

// BackfillOnly connects, drains the backfill queue, then returns.
func (d *Daemon) BackfillOnly(ctx context.Context) error {
	if !d.Cli.HasSession() {
		return ErrNotLoggedIn
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_ = d.W.ResetRunning()
	d.media.start(ctx)
	if err := d.connect(ctx); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { d.backfillLoop(ctx, true); close(done) }()
	select {
	case <-done:
		return nil
	case err := <-d.fatal:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Daemon) heartbeat(ctx context.Context) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		if d.connected.Load() {
			_ = d.W.SetState("heartbeat_at", strconv.FormatInt(time.Now().Unix(), 10))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// periodic reconciles groups and contacts (every 30 min) and removes expired
// disappearing messages (every 10 min).
func (d *Daemon) periodic(ctx context.Context) {
	if err := d.waitConnected(ctx); err != nil {
		return
	}
	select { // let the initial offline sync settle
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
	}
	d.Reconcile(ctx)
	recon := time.NewTicker(30 * time.Minute)
	sweep := time.NewTicker(10 * time.Minute)
	defer recon.Stop()
	defer sweep.Stop()
	d.sweepExpired()
	for {
		select {
		case <-ctx.Done():
			return
		case <-recon.C:
			if d.connected.Load() {
				d.Reconcile(ctx)
			}
		case <-sweep.C:
			d.sweepExpired()
		}
	}
}

// Reconcile refreshes the joined-group list and the contact book.
func (d *Daemon) Reconcile(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	groups, err := d.Cli.GetJoinedGroups(cctx)
	if err != nil {
		d.Log.Warn("group reconcile failed", "err", err.Error())
	} else {
		for _, g := range groups {
			d.H.StoreGroup(g)
		}
		d.Log.Info("groups reconciled", "count", len(groups))
	}
	contacts, err := d.Cli.AllContacts(cctx)
	if err != nil {
		d.Log.Warn("contact sync failed", "err", err.Error())
		return
	}
	n := 0
	for j, ci := range contacts {
		c := store.Contact{JID: j.ToNonAD().String(), SavedName: ci.FullName, PushName: ci.PushName, BusinessName: ci.BusinessName}
		if c.SavedName == "" {
			c.SavedName = ci.FirstName
		}
		if j.Server == types.DefaultUserServer {
			c.Phone = "+" + j.User
			if lid := d.Cli.LIDForPN(cctx, j); !lid.IsEmpty() {
				c.LID = lid.ToNonAD().String()
			}
		}
		if d.W.UpsertContact(c) == nil {
			n++
		}
	}
	d.Log.Info("contacts synced", "count", n)
}

func (d *Daemon) sweepExpired() {
	if !d.Cfg.Privacy.RespectDisappearing {
		return
	}
	paths, err := d.W.DeleteExpired(time.Now().Unix())
	if err != nil {
		d.Log.Warn("expiry sweep failed", "err", err.Error())
		return
	}
	for _, p := range paths {
		d.media.store.Remove(p)
	}
	if len(paths) > 0 {
		d.Log.Info("expired media removed", "count", len(paths))
	}
}

// purgeExcluded deletes stored data for chats that are now excluded.
func (d *Daemon) purgeExcluded() {
	chats, err := d.W.AllChats()
	if err != nil {
		return
	}
	for jid, name := range chats {
		if d.H.Excluded(jid, name) {
			n, err := d.W.PurgeChat(jid)
			if err != nil {
				d.Log.Warn("purge failed", "chat", jid, "err", err.Error())
				continue
			}
			_ = os.RemoveAll(filepath.Join(d.Dirs.Media, filepath.Dir(filepath.Dir(media.PathFor(jid, "x", "", 0)))))
			d.Log.Info("purged excluded chat", "chat", jid, "messages", n)
		}
	}
}

// HistoryStats returns (#chunks received, unix time of the last chunk).
func (d *Daemon) HistoryStats() (int64, int64) { return d.historyN.Load(), d.lastHistory.Load() }

// Connected reports the live connection state.
func (d *Daemon) Connected() bool { return d.connected.Load() }

// WaitConnected blocks until connected or ctx ends.
func (d *Daemon) WaitConnected(ctx context.Context) error { return d.waitConnected(ctx) }
