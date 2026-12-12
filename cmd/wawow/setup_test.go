package main

import (
	"encoding/json"
	"testing"
)

func TestMergeDesktopConfig(t *testing.T) {
	exe := "/Users/x/.local/bin/wawow"

	// empty / missing file
	out, changed, err := mergeDesktopConfig(nil, exe)
	if err != nil || !changed {
		t.Fatalf("empty: changed=%v err=%v", changed, err)
	}
	var got struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.MCPServers["wawow"].Command != exe || got.MCPServers["wawow"].Args[0] != "mcp" {
		t.Fatalf("empty: bad output %s", out)
	}

	// keeps other servers and top-level keys, including large numbers
	in := []byte(`{"preferences":{"n":12345678901234567890,"x":true},"mcpServers":{"other":{"command":"o","env":{"K":"v"}}}}`)
	out, changed, err = mergeDesktopConfig(in, exe)
	if err != nil || !changed {
		t.Fatalf("merge: changed=%v err=%v", changed, err)
	}
	var m map[string]map[string]json.RawMessage
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if string(m["preferences"]["n"]) != "12345678901234567890" {
		t.Fatalf("number not preserved: %s", m["preferences"]["n"])
	}
	if _, ok := m["mcpServers"]["other"]; !ok {
		t.Fatal("other server dropped")
	}

	// idempotent
	if _, changed, err = mergeDesktopConfig(out, exe); err != nil || changed {
		t.Fatalf("second merge: changed=%v err=%v", changed, err)
	}

	// invalid JSON is refused, not overwritten
	if _, _, err = mergeDesktopConfig([]byte(`{nope`), exe); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}
