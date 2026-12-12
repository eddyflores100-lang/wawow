package cryptox

import (
	"encoding/hex"
	"testing"
)

// Derived keys must never change, or existing installs can no longer open
// their databases. These vectors are fixed; do not regenerate them.
func TestDeriveIsStable(t *testing.T) {
	master := make([]byte, 32)
	for i := range master {
		master[i] = byte(i)
	}
	want := map[string]string{
		PurposeSession: "68096ebd1a500962aedc12d2fb7658863f7ead0b22cf4b643007183328555a81",
		PurposeData:    "c877bb561e2300acc22997151455e897c19dffc0cfc505452c8f39791845b538",
		PurposeAudit:   "e3ab331373f8950c1cdf769ada09b5a941e5864841fa3af54b922f229deb474e",
		PurposeMedia:   "27f01c80dc6aff67bc14fc80fe118682c789f344370bad6e1cc18d84ec4b71bf",
	}
	if len(want) != 4 {
		t.Fatal("purpose constants collide")
	}
	for p, w := range want {
		if got := hex.EncodeToString(Derive(master, p)); got != w {
			t.Errorf("Derive(%q) changed: got %s want %s — existing databases would become unreadable", p, got, w)
		}
	}
}
