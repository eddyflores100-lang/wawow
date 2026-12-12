// Package logx provides a slog handler that only lets through allowlisted
// attribute keys, so message content can never reach a log file.
package logx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	waLog "go.mau.fi/whatsmeow/util/log"
)

// Allowed attribute keys. Values under these keys must never be message text.
var allowed = map[string]bool{
	"err": true, "chat": true, "msg_id": true, "count": true, "ms": true,
	"state": true, "type": true, "event": true, "progress": true, "status": true,
	"requests": true, "attempt": true, "delay": true, "tool": true, "bytes": true,
	"sync_type": true, "chunk": true, "wa": true, "jid": true, "version": true,
	"path": true, "retry_in": true, "conversations": true, "messages": true,
	// backfill diagnostics: counts, offsets, JIDs and stub types only
	"dup": true, "skipped": true, "oldest_rel_s": true, "newest_rel_s": true,
	"req_jid": true, "skip_kinds": true,
}

type handler struct{ inner slog.Handler }

func New(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(&handler{inner: slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})})
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if allowed[a.Key] {
			nr.AddAttrs(a)
		}
		return true
	})
	return h.inner.Handle(ctx, nr)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	var keep []slog.Attr
	for _, a := range as {
		if allowed[a.Key] {
			keep = append(keep, a)
		}
	}
	return &handler{inner: h.inner.WithAttrs(keep)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{inner: h.inner.WithGroup(name)}
}

// WALogger adapts slog to whatsmeow's waLog.Logger interface (Warn and above only).
type WALogger struct {
	L      *slog.Logger
	Module string
}

func (w WALogger) Debugf(string, ...any) {}
func (w WALogger) Infof(string, ...any)  {}
func (w WALogger) Warnf(f string, a ...any) {
	w.L.Warn("whatsmeow", "wa", scrub(w.Module+": "+fmt.Sprintf(f, a...)))
}
func (w WALogger) Errorf(f string, a ...any) {
	w.L.Error("whatsmeow", "wa", scrub(w.Module+": "+fmt.Sprintf(f, a...)))
}

// scrub caps whatsmeow log lines; they carry IDs/errors, never bodies, but a
// cap keeps an unexpected protobuf dump out of the log.
func scrub(s string) string {
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return strings.ReplaceAll(s, "\n", " ")
}

// Sub implements waLog.Logger.
func (w WALogger) Sub(module string) waLog.Logger {
	return WALogger{L: w.L, Module: w.Module + "/" + module}
}
