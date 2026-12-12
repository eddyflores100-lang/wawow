package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// End-to-end over the MCP protocol: schemas, read-only annotations, a tool
// call, prompts, and the audit log.
func TestProtocol(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	if _, err := s.SDKServer().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 10 {
		t.Fatalf("want 10 tools, got %d", len(tools.Tools))
	}
	for _, tl := range tools.Tools {
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s not marked read-only", tl.Name)
		}
		for _, bad := range []string{"send", "reply", "react", "mark", "delete", "post"} {
			if strings.Contains(tl.Name, bad) {
				t.Errorf("suspicious tool name %s", tl.Name)
			}
		}
	}
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "search_messages", Arguments: map[string]any{"query": "invoice"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	txt := res.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(txt, "«invoice»") {
		t.Fatalf("search via protocol:\n%s", txt)
	}
	bad, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "get_messages", Arguments: map[string]any{"chat": "nonexistent chat"}})
	if err != nil || !bad.IsError {
		t.Fatalf("want tool error for unknown chat: %v", err)
	}

	ps, err := cs.ListPrompts(ctx, nil)
	if err != nil || len(ps.Prompts) != 3 {
		t.Fatalf("prompts: %v %d", err, len(ps.Prompts))
	}
	gp, err := cs.GetPrompt(ctx, &sdk.GetPromptParams{Name: "chat_brief", Arguments: map[string]string{"chat": "Ops Team"}})
	if err != nil || !strings.Contains(gp.Messages[0].Content.(*sdk.TextContent).Text, "Ops Team") {
		t.Fatalf("prompt: %v", err)
	}

	// Audit: one row per call, hashes only, no content.
	var n int
	var hash string
	if err := s.audit.DB().QueryRow(`SELECT count(*), max(args_hash) FROM audit_log`).Scan(&n, &hash); err != nil || n != 2 || len(hash) != 64 {
		t.Fatalf("audit rows=%d hash=%q err=%v", n, hash, err)
	}
	var leaked int
	_ = s.audit.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE args_hash LIKE '%invoice%' OR error LIKE '%invoice%'`).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("audit log contains query text")
	}
}
