package daemon

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"
)

const (
	backfillTimeout      = 60 * time.Second
	backfillPause        = 15 * time.Minute
	maxConsecTimeouts    = 3
	maxChatTimeouts      = 3
	idlePoll             = 60 * time.Second
	settleAfterConnect   = 45 * time.Second
	historyQuietRequired = 30 * time.Second
)

// backfillLoop walks chats backwards by asking my own phone for older
// messages, one request at a time. drain=true returns when the queue is empty.
func (d *Daemon) backfillLoop(ctx context.Context, drain bool) {
	consec := 0
	chatTimeouts := map[string]int{}
	usePN := map[string]bool{} // DMs: try the LID form first, PN after a timeout
	seeded := false
	for {
		if err := d.waitConnected(ctx); err != nil {
			return
		}
		// Let pairing-time / offline history settle before adding traffic.
		if !d.quiet(ctx) {
			return
		}
		if !seeded && d.Cfg.History.AutoBackfill && !drain {
			if err := d.W.SeedBackfill(); err != nil {
				d.Log.Warn("backfill seed failed", "err", err.Error())
			}
			seeded = true
		}
		it, err := d.W.NextBackfill()
		if err != nil {
			d.Log.Warn("backfill query failed", "err", err.Error())
		}
		if it == nil {
			if drain {
				return
			}
			if !sleep(ctx, idlePoll) {
				return
			}
			seeded = false // pick up chats created since
			continue
		}
		chat := it.ChatJID
		if it.RequestsMade >= d.Cfg.History.MaxRequestsPerChat {
			_ = d.W.UpdateBackfill(chat, "done", 0, 0, "max_requests_per_chat reached")
			continue
		}
		anchor, err := d.W.OldestMessage(chat)
		if err != nil {
			_ = d.W.UpdateBackfill(chat, "error", 0, 0, "anchor query failed")
			continue
		}
		if anchor == nil {
			_ = d.W.UpdateBackfill(chat, "no_anchor", 0, 0, "")
			continue
		}
		if it.UntilTS > 0 && anchor.TS <= it.UntilTS {
			_ = d.W.UpdateBackfill(chat, "done", anchor.TS, 0, "")
			continue
		}
		chatJID, err := types.ParseJID(chat)
		if err != nil {
			_ = d.W.UpdateBackfill(chat, "error", 0, 0, "bad jid")
			continue
		}
		if chatJID.Server == types.DefaultUserServer && !usePN[chat] {
			if lid := d.Cli.LIDForPN(ctx, chatJID); !lid.IsEmpty() {
				chatJID = lid
			}
		}
		info := &types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chatJID, IsFromMe: anchor.FromMe, IsGroup: chatJID.Server == types.GroupServer},
			ID:            anchor.ID,
			Timestamp:     time.Unix(anchor.TS, 0),
		}
		if s, err := types.ParseJID(anchor.SenderJID); err == nil {
			info.Sender = s
		}
		_ = d.W.UpdateBackfill(chat, "running", 0, 0, "")
		for len(d.historyCh) > 0 { // drop stale responses
			<-d.historyCh
		}
		if err := d.Cli.RequestOlderHistory(ctx, info, d.Cfg.History.MessagesPerRequest); err != nil {
			d.Log.Warn("backfill request failed", "chat", chat, "err", err.Error())
			_ = d.W.UpdateBackfill(chat, "pending", 0, 1, "request failed")
			if !sleep(ctx, time.Duration(d.Cfg.History.RequestDelayMS)*time.Millisecond*5) {
				return
			}
			continue
		}

		select {
		case <-ctx.Done():
			_ = d.W.UpdateBackfill(chat, "pending", 0, 0, "")
			return
		case res := <-d.historyCh:
			consec = 0
			chatTimeouts[chat] = 0
			received, inserted, dup, skipped, oldest, newest := 0, 0, 0, 0, int64(0), int64(0)
			var skipKinds []string
			for _, b := range res.Chats { // one request in flight: every chat in the reply is ours
				received += b.Received
				inserted += b.Inserted
				dup += b.Dup
				skipped += b.Skipped
				skipKinds = append(skipKinds, b.SkipKinds...)
				if b.OldestTS > 0 && (oldest == 0 || b.OldestTS < oldest) {
					oldest = b.OldestTS
				}
				newest = max(newest, b.NewestTS)
			}
			rel := func(ts int64) int64 { // seconds relative to the anchor; negative = older
				if ts == 0 {
					return 0
				}
				return ts - anchor.TS
			}
			d.Log.Info("backfill reply", "chat", chat, "messages", received, "count", inserted,
				"dup", dup, "skipped", skipped, "oldest_rel_s", rel(oldest), "newest_rel_s", rel(newest),
				"req_jid", chatJID.String(), "skip_kinds", skipKinds,
				"requests", it.RequestsMade+1)
			switch {
			case received == 0:
				_ = d.W.UpdateBackfill(chat, "done", anchor.TS, 1, "")
			case inserted == 0:
				// Nothing stored (e.g. only reactions/protocol messages came
				// back), so the anchor can't move and the next request would
				// return the same batch. Stop rather than loop to the cap.
				_ = d.W.UpdateBackfill(chat, "done", anchor.TS, 1, "no storable older messages")
			case it.UntilTS > 0 && oldest > 0 && oldest <= it.UntilTS:
				_ = d.W.UpdateBackfill(chat, "done", oldest, 1, "")
			default:
				_ = d.W.UpdateBackfill(chat, "pending", oldest, 1, "")
			}
		case <-time.After(backfillTimeout):
			consec++
			chatTimeouts[chat]++
			d.Log.Warn("backfill timeout", "chat", chat, "attempt", chatTimeouts[chat])
			status := "pending"
			if chatTimeouts[chat] >= maxChatTimeouts {
				status = "error"
			}
			// For DMs, alternate between the LID and phone-number forms.
			if chatJID.Server == types.DefaultUserServer || chatJID.Server == types.HiddenUserServer {
				usePN[chat] = !usePN[chat]
			}
			_ = d.W.UpdateBackfill(chat, status, 0, 1, "timeout (is the phone online?)")
			if consec >= maxConsecTimeouts {
				d.Log.Warn("backfill paused after consecutive timeouts", "delay", backfillPause.String())
				consec = 0
				if !sleep(ctx, backfillPause) {
					return
				}
			}
		}
		if !sleep(ctx, time.Duration(d.Cfg.History.RequestDelayMS)*time.Millisecond) {
			return
		}
	}
}

// quiet waits until the connection has been up for a while and no bulk
// (non-on-demand) history chunk has arrived recently, so backfill never
// competes with pairing-time or offline sync.
func (d *Daemon) quiet(ctx context.Context) bool {
	for {
		up := time.Since(time.Unix(d.connectedAt.Load(), 0))
		idle := time.Since(time.Unix(d.lastBulkHistory.Load(), 0))
		if up >= settleAfterConnect && idle >= historyQuietRequired {
			return true
		}
		if !sleep(ctx, 5*time.Second) {
			return false
		}
	}
}

func sleep(ctx context.Context, dur time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(dur):
		return true
	}
}
