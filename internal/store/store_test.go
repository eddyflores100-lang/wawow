package store

import (
	"bytes"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func key(t *testing.T) []byte {
	k := make([]byte, 32)
	rand.Read(k)
	return k
}

func seed(t *testing.T, w *Writer) {
	t.Helper()
	must(t, w.EnsureChat(Chat{JID: "120363000000000001@g.us", Name: "Ops Team", Type: "group"}))
	must(t, w.EnsureChat(Chat{JID: "15550100001@s.whatsapp.net", Type: "dm"}))
	must(t, w.UpsertContact(Contact{JID: "15550100001@s.whatsapp.net", Phone: "+15550100001", SavedName: "Rahul Test"}))
	msgs := []Message{
		{ChatJID: "120363000000000001@g.us", ID: "A1", SenderJID: "15550100001@s.whatsapp.net", TS: 1000, Type: "text", Body: "Please send the purchase order today"},
		{ChatJID: "120363000000000001@g.us", ID: "A2", SenderJID: "15550100001@s.whatsapp.net", TS: 1001, Type: "text", Body: "kal meeting rakhte hain, payment pending hai"},
		{ChatJID: "120363000000000001@g.us", ID: "A3", SenderJID: "15550100001@s.whatsapp.net", TS: 1002, Type: "text", Body: "कल मीटिंग में भुगतान की बात करेंगे"},
		{ChatJID: "15550100001@s.whatsapp.net", ID: "B1", SenderJID: "15550100001@s.whatsapp.net", TS: 1003, Type: "text", Body: "café résumé naïve"},
	}
	for _, m := range msgs {
		if _, err := w.UpsertMessage(m); err != nil {
			t.Fatal(err)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedAndSearchable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wawow.db")
	k := key(t)
	w, err := OpenWriter(path, k)
	must(t, err)
	if v := CipherVersion(w.DB()); v == "" {
		t.Fatal("not linked against SQLCipher")
	} else {
		t.Logf("SQLCipher %s", v)
	}
	seed(t, w)

	r, err := OpenReader(path, k)
	must(t, err)
	defer r.Close()

	for _, q := range []string{`"purchase" "order"`, `"payment" "pending"`, `"भुगतान"`, `"मीटिंग"`, `"cafe"`, `"resume"`} {
		res, _, err := r.Search(SearchQuery{Match: q, Limit: 10})
		must(t, err)
		if len(res) != 1 {
			t.Errorf("search %s: got %d hits, want 1", q, len(res))
		}
	}

	// Reader is query-only.
	if _, err := r.db.Exec(`DELETE FROM messages`); err == nil {
		t.Fatal("reader was able to write")
	}

	// Edit + revoke keep FTS in sync.
	must(t, w.ApplyEdit("120363000000000001@g.us", "A1", "Send the invoice instead", 2000))
	must(t, w.ApplyRevoke("120363000000000001@g.us", "A2", false))
	if res, _, _ := r.Search(SearchQuery{Match: `"purchase"`, Limit: 10}); len(res) != 0 {
		t.Error("edited-away text still searchable")
	}
	if res, _, _ := r.Search(SearchQuery{Match: `"invoice"`, Limit: 10}); len(res) != 1 {
		t.Error("edited text not searchable")
	}
	if res, _, _ := r.Search(SearchQuery{Match: `"payment"`, Limit: 10}); len(res) != 0 {
		t.Error("revoked text still searchable")
	}
	// A late history copy must not resurrect revoked content.
	_, err = w.UpsertMessage(Message{ChatJID: "120363000000000001@g.us", ID: "A2", TS: 1001, Type: "text", Body: "kal meeting rakhte hain, payment pending hai"})
	must(t, err)
	if res, _, _ := r.Search(SearchQuery{Match: `"payment"`, Limit: 10}); len(res) != 0 {
		t.Error("history upsert resurrected revoked text")
	}
	w.Close()

	// Reader works with the writer closed (daemon stopped).
	r2, err := OpenReader(path, k)
	must(t, err)
	if msgs, _, err := r2.Messages(MsgQuery{Chat: "120363000000000001@g.us", Limit: 10}); err != nil || len(msgs) != 3 {
		t.Fatalf("reader with daemon stopped: %v, %d msgs", err, len(msgs))
	}
	r2.Close()

	// Wrong key fails.
	if _, err := OpenReader(path, key(t)); err == nil {
		t.Fatal("opened with wrong key")
	}
	// File is not plaintext SQLite.
	raw, _ := os.ReadFile(path)
	if bytes.HasPrefix(raw, []byte("SQLite format 3")) || bytes.Contains(raw, []byte("purchase")) {
		t.Fatal("database file is not encrypted")
	}
	if sq, err := exec.LookPath("sqlite3"); err == nil {
		out, err := exec.Command(sq, path, ".tables").CombinedOutput()
		if err == nil && bytes.Contains(out, []byte("messages")) {
			t.Fatalf("sqlite3 could read the db: %s", out)
		}
	}
}
