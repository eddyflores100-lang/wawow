package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"rsc.io/qr"
)

// qrPage renders the pairing QR into a local HTML page that reloads itself,
// so it can be scanned from a browser tab. Nothing is served over the network.
type qrPage struct {
	dir    string
	opened bool
}

func newQRPage(dir string) *qrPage { return &qrPage{dir: dir} }

const pageHTML = `<!doctype html><html><head><meta charset="utf-8">%s<title>wawow — link device</title>
<style>body{font-family:-apple-system,system-ui,sans-serif;background:#f4f4f2;color:#222;display:flex;flex-direction:column;align-items:center;padding:40px}
img{background:#fff;padding:16px;border-radius:12px;width:320px;height:320px;image-rendering:pixelated}
p{max-width:460px;text-align:center;line-height:1.5}</style></head><body>%s</body></html>`

func (p *qrPage) write(head, body string) error {
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(p.dir, "index.html.tmp")
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf(pageHTML, head, body)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(p.dir, "index.html"))
}

func (p *qrPage) show(code string) error {
	c, err := qr.Encode(code, qr.L)
	if err != nil {
		return err
	}
	c.Scale = 8
	tmp := filepath.Join(p.dir, "qr.png.tmp")
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, c.PNG(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(p.dir, "qr.png")); err != nil {
		return err
	}
	err = p.write(`<meta http-equiv="refresh" content="2">`,
		`<h2>Link wawow (read-only)</h2><img src="qr.png" alt="QR">
<p>On your phone: WhatsApp (or WhatsApp Business) → <b>Linked devices</b> → <b>Link a device</b> → scan.<br>
<small>iPhone: Settings → Linked devices · Android: ⋮ menu → Linked devices</small><br>
The code changes every ~20 s; this page refreshes itself.<br><small>Local file on this Mac. Nothing is sent anywhere.</small></p>`)
	if err == nil && !p.opened {
		p.opened = true
		_ = exec.Command("open", filepath.Join(p.dir, "index.html")).Run()
	}
	return err
}

func (p *qrPage) done() {
	_ = os.Remove(filepath.Join(p.dir, "qr.png"))
	_ = p.write("", `<h2>✓ Linked</h2><p>wawow is receiving your chat history. You can close this tab.</p>`)
}

// cleanup deletes the QR files (a QR is a short-lived pairing secret).
func (p *qrPage) cleanup() { _ = os.RemoveAll(p.dir) }
