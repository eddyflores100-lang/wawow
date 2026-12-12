package guard

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// TestRepoIsReadOnly is the gate: the real source tree must be clean.
func TestRepoIsReadOnly(t *testing.T) {
	vs, err := Check(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		t.Error(v)
	}
}

const goodWA = `package wa
import ("context"; "go.mau.fi/whatsmeow"; "go.mau.fi/whatsmeow/types")
type C struct{ cli *whatsmeow.Client }
func (c *C) SetPresenceUnavailable(ctx context.Context) error { return c.cli.SendPresence(ctx, types.PresenceUnavailable) }
func (c *C) RequestOlderHistory(ctx context.Context) error {
	_, err := c.cli.SendMessage(ctx, c.cli.Store.ID.ToNonAD(), nil, whatsmeow.SendRequestExtra{Peer: true})
	return err
}
`

// The checker must catch each kind of violation (testing the test).
func TestGuardCatchesViolations(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"clean": {files: map[string]string{"internal/wa/wa.go": goodWA}},
		"send elsewhere": {files: map[string]string{
			"internal/wa/wa.go":   goodWA,
			"internal/wa/evil.go": "package wa\nfunc (c *C) Reply(){ c.cli.SendMessage(nil, x, nil) }\n",
		}, want: "only allowed inside wa.RequestOlderHistory"},
		"second send site": {files: map[string]string{
			"internal/wa/wa.go": strings.Replace(goodWA, "return err\n}", "c.cli.SendMessage(ctx, c.cli.Store.ID.ToNonAD(), nil, whatsmeow.SendRequestExtra{Peer: true})\nreturn err\n}", 1),
		}, want: "exactly one is allowed"},
		"wrong recipient": {files: map[string]string{
			"internal/wa/wa.go": strings.Replace(goodWA, "c.cli.Store.ID.ToNonAD()", "someone", 1),
		}, want: "recipient must be"},
		"peer false": {files: map[string]string{
			"internal/wa/wa.go": strings.Replace(goodWA, "Peer: true", "Peer: false", 1),
		}, want: "extra must be"},
		"presence available": {files: map[string]string{
			"internal/wa/wa.go": strings.Replace(goodWA, "types.PresenceUnavailable", "types.PresenceAvailable", 1),
		}, want: "PresenceUnavailable"},
		"mark read": {files: map[string]string{
			"internal/daemon/d.go": "package daemon\nfunc f(){ cli.MarkRead(nil) }\n",
		}, want: "MarkRead"},
		"method value": {files: map[string]string{
			"internal/daemon/d.go": "package daemon\nvar f = cli.SendMessage\n",
		}, want: "SendMessage"},
		"import outside wa": {files: map[string]string{
			"internal/ingest/i.go": "package ingest\nimport \"go.mau.fi/whatsmeow\"\nvar _ whatsmeow.Client\n",
		}, want: "only internal/wa may import"},
		"mcp writer": {files: map[string]string{
			"internal/mcp/m.go": "package mcp\nfunc f(){ store.OpenWriter(\"\", nil) }\n",
		}, want: "store.Reader"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			files := map[string][]byte{}
			for k, v := range tc.files {
				files[k] = []byte(v)
			}
			vs, err := CheckFiles(t.TempDir(), files)
			if err != nil {
				t.Fatal(err)
			}
			var all []string
			for _, v := range vs {
				all = append(all, v.Msg)
			}
			joined := strings.Join(all, "\n")
			if tc.want == "" && len(vs) > 0 {
				t.Fatalf("unexpected violations:\n%s", joined)
			}
			if tc.want != "" && !strings.Contains(joined, tc.want) {
				t.Fatalf("want violation containing %q, got:\n%s", tc.want, joined)
			}
		})
	}
}
