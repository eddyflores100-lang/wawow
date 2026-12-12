package daemon

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/aysakaysa/wawow/internal/config"
	"github.com/aysakaysa/wawow/internal/media"
	"github.com/aysakaysa/wawow/internal/store"
	"github.com/aysakaysa/wawow/internal/wa"
)

type mediaJob struct {
	chat, id, typ string
	size, ts      int64
	inner         *waE2E.Message
}

// downloader fetches attachments in the background so the event handler
// never blocks on the CDN.
type downloader struct {
	cli   *wa.ReadOnlyClient
	w     *store.Writer
	store media.Store
	cfg   config.Config
	log   *slog.Logger
	ch    chan mediaJob
	wg    sync.WaitGroup
	once  sync.Once
}

func newDownloader(cli *wa.ReadOnlyClient, w *store.Writer, s media.Store, cfg config.Config, log *slog.Logger) *downloader {
	return &downloader{cli: cli, w: w, store: s, cfg: cfg, log: log, ch: make(chan mediaJob, 512)}
}

func (d *downloader) start(ctx context.Context) {
	d.once.Do(func() {
		for i := 0; i < 2; i++ {
			d.wg.Add(1)
			go func() {
				defer d.wg.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case j, ok := <-d.ch:
						if !ok {
							return
						}
						d.fetch(ctx, j)
					}
				}
			}()
		}
	})
}

func (d *downloader) stop() {}

// Enqueue implements ingest.MediaSink. Never blocks.
func (d *downloader) Enqueue(chat, id, typ string, size, ts int64, inner *waE2E.Message) {
	select {
	case d.ch <- mediaJob{chat: chat, id: id, typ: typ, size: size, ts: ts, inner: inner}:
	default:
		_ = d.w.SetMedia(chat, id, "", "skipped")
	}
}

func (d *downloader) fetch(ctx context.Context, j mediaJob) {
	dl := wa.MediaOf(j.inner)
	if dl == nil {
		_ = d.w.SetMedia(j.chat, j.id, "", "skipped")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	data, err := d.cli.Download(cctx, dl)
	if err != nil {
		d.log.Warn("media download failed", "msg_id", j.id, "err", err.Error())
		_ = d.w.SetMedia(j.chat, j.id, "", "failed")
		return
	}
	if int64(len(data)) > d.cfg.Media.MaxBytes {
		_ = d.w.SetMedia(j.chat, j.id, "", "skipped")
		return
	}
	mime := ""
	switch {
	case j.inner.GetImageMessage() != nil:
		mime = j.inner.GetImageMessage().GetMimetype()
	case j.inner.GetDocumentMessage() != nil:
		mime = j.inner.GetDocumentMessage().GetMimetype()
	}
	rel, err := d.store.Write(j.chat, j.id, mime, j.ts, data)
	if err != nil {
		d.log.Warn("media write failed", "msg_id", j.id, "err", err.Error())
		_ = d.w.SetMedia(j.chat, j.id, "", "failed")
		return
	}
	_ = d.w.SetMedia(j.chat, j.id, rel, "downloaded")
	d.log.Info("media stored", "msg_id", j.id, "bytes", len(data))
}
