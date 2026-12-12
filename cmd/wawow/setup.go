package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/aysakaysa/wawow/internal/agent"
	"github.com/aysakaysa/wawow/internal/lock"
	"github.com/aysakaysa/wawow/internal/paths"
)

// cmdSetup is the one-step path for a new Mac: pair (QR in the browser),
// start the background collector, and register the MCP server with Claude.
// It is safe to re-run: an existing pairing and registrations are kept, and
// the collector is restarted on the current binary (which is how updates land).
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	browser := fs.Bool("browser", true, "show the pairing QR in a browser tab as well as the terminal")
	noClaude := fs.Bool("no-claude", false, "don't register wawow with Claude Code / Claude Desktop")
	_ = fs.Parse(args)
	exe := exePath()

	fmt.Println("── 1/3  Link WhatsApp ─────────────────────────────")
	if err := stopCollector(); err != nil {
		return err
	}
	if _, err := login(*browser, 90*time.Second, false); err != nil {
		return err
	}

	fmt.Println("\n── 2/3  Background collector ──────────────────────")
	if err := cmdInstallAgent(nil); err != nil {
		return err
	}

	fmt.Println("\n── 3/3  Connect to editors ─────────────────────────")
	if *noClaude {
		fmt.Println("skipped (--no-claude). Register later with:")
		fmt.Printf("  claude mcp add --scope user wawow -- %s mcp\n", exe)
	} else {
		registerClaudeCode(exe)
		registerClaudeDesktop(exe)
		registerCursor(exe)
		registerWindsurf(exe)
		registerVSCode(exe)
	}

	fmt.Print(`
✓ wawow is set up.
  Ask Claude: "What's waiting on me in WhatsApp?"
  Check health:   wawow status
  Older history:  wawow backfill --all --until 2025-01-01
`)
	return nil
}

// stopCollector stops a running LaunchAgent so login can take the connection lock.
func stopCollector() error {
	if !agent.Loaded() {
		return nil
	}
	fmt.Println("Pausing the running collector…")
	if err := agent.Stop(); err != nil {
		return err
	}
	dirs, err := paths.Resolve()
	if err != nil {
		return err
	}
	for i := 0; i < 40 && lock.Held(dirs.Lock); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func findClaude() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, c := range []string{
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".claude", "local", "claude"),
		"/opt/homebrew/bin/claude",
		"/usr/local/bin/claude",
	} {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func registerClaudeCode(exe string) {
	cl := findClaude()
	if cl == "" {
		fmt.Printf("Claude Code: not found. After installing it, run:\n  claude mcp add --scope user wawow -- %s mcp\n", exe)
		return
	}
	if out, err := exec.Command(cl, "mcp", "get", "wawow").CombinedOutput(); err == nil {
		if strings.Contains(string(out), exe) {
			fmt.Println("Claude Code: ✓ already registered")
			return
		}
		_ = exec.Command(cl, "mcp", "remove", "wawow", "-s", "user").Run()
	}
	out, err := exec.Command(cl, "mcp", "add", "--scope", "user", "wawow", "--", exe, "mcp").CombinedOutput()
	if err != nil {
		fmt.Printf("Claude Code: could not register (%v): %s\n  run: claude mcp add --scope user wawow -- %s mcp\n", err, strings.TrimSpace(string(out)), exe)
		return
	}
	fmt.Println("Claude Code: ✓ registered (all projects)")
}

func desktopConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
}

func registerClaudeDesktop(exe string) {
	p := desktopConfigPath()
	_, appErr := os.Stat("/Applications/Claude.app")
	_, dirErr := os.Stat(filepath.Dir(p))
	if appErr != nil && dirErr != nil {
		fmt.Println("Claude Desktop: not installed (skipped)")
		return
	}
	old, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		fmt.Println("Claude Desktop: could not read config:", err)
		return
	}
	out, changed, err := mergeDesktopConfig(old, exe)
	if err != nil {
		fmt.Printf("Claude Desktop: config is not valid JSON (%v); left untouched. Add manually:\n  \"wawow\": {\"command\": %q, \"args\": [\"mcp\"]}\n", err, exe)
		return
	}
	if !changed {
		fmt.Println("Claude Desktop: ✓ already registered")
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		fmt.Println("Claude Desktop:", err)
		return
	}
	if len(old) > 0 {
		_ = os.WriteFile(p+".wawow-backup", old, 0o600)
	}
	tmp := p + ".wawow-tmp"
	if err := os.WriteFile(tmp, out, 0o600); err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		fmt.Println("Claude Desktop: could not write config:", err)
		return
	}
	fmt.Println("Claude Desktop: ✓ registered — quit and reopen Claude Desktop to load it")
}

// mergeDesktopConfig sets mcpServers.wawow in a claude_desktop_config.json,
// keeping every other value byte-for-byte (as raw JSON).
func mergeDesktopConfig(data []byte, exe string) ([]byte, bool, error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &top); err != nil {
			return nil, false, err
		}
	}
	servers := map[string]json.RawMessage{}
	if raw, ok := top["mcpServers"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, false, fmt.Errorf("mcpServers: %w", err)
		}
	}
	want, _ := json.Marshal(map[string]any{"command": exe, "args": []string{"mcp"}})
	if cur, ok := servers["wawow"]; ok {
		var a, b any
		if json.Unmarshal(cur, &a) == nil && json.Unmarshal(want, &b) == nil && fmt.Sprint(a) == fmt.Sprint(b) {
			return data, false, nil
		}
	}
	servers["wawow"] = want
	s, err := json.Marshal(servers)
	if err != nil {
		return nil, false, err
	}
	top["mcpServers"] = s
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// registerCursor writes wawow into Cursor's mcp.json (~/.cursor/mcp.json).
func registerCursor(exe string) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Printf("Cursor: could not determine home dir (%v)\n", err)
		return
	}
	cursorDir := filepath.Join(home, ".cursor")
	configPath := filepath.Join(cursorDir, "mcp.json")
	if _, err := os.Stat(filepath.Join(cursorDir)); os.IsNotExist(err) {
		fmt.Printf("Cursor: not installed (no ~/.cursor directory). After installing, run:\n  See: https://docs.cursor.com/context/model-context-protocol\n")
		return
	}
	writeMCPConfig(configPath, "Cursor", exe)
}

// registerWindsurf writes wawow into Windsurf's mcp_config.json (~/.codeium/windsurf/mcp_config.json).
func registerWindsurf(exe string) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Printf("Windsurf: could not determine home dir (%v)\n", err)
		return
	}
	wsDir := filepath.Join(home, ".codeium", "windsurf")
	configPath := filepath.Join(wsDir, "mcp_config.json")
	if _, err := os.Stat(wsDir); os.IsNotExist(err) {
		fmt.Printf("Windsurf: not installed (no ~/.codeium/windsurf directory). After installing, run:\n  See: https://docs.codeium.com/windsurf/mcp\n")
		return
	}
	writeMCPConfig(configPath, "Windsurf", exe)
}

// registerVSCode writes wawow into VS Code's settings.json mcp.servers section.
func registerVSCode(exe string) {
	code := findVSCode()
	if code == "" {
		fmt.Printf("VS Code: not found. After installing, add wawow to your settings.json:\n  \"chat.mcp.servers\": {\"wawow\": {\"command\": \"%s\", \"args\": [\"mcp\"]}}\n", exe)
		return
	}
	// VS Code MCP servers are configured via settings.json — we just print guidance
	// because modifying user settings.json programmatically is risky.
	fmt.Printf("VS Code: found at %s. Add to settings.json:\n  \"chat.mcp.servers.wawow\": {\"command\": \"%s\", \"args\": [\"mcp\"]}\n", code, exe)
}

// writeMCPConfig reads an existing mcp.json (or creates one), adds the wawow server entry,
// and writes it back. Existing servers are preserved.
func writeMCPConfig(path, editor, exe string) {
	type mcpServer struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	type mcpConfig struct {
		Servers map[string]mcpServer `json:"mcpServers"`
	}

	cfg := mcpConfig{Servers: make(map[string]mcpServer)}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &cfg)
		if cfg.Servers == nil {
			cfg.Servers = make(map[string]mcpServer)
		}
	}

	// Check if already registered with the same exe
	if existing, ok := cfg.Servers["wawow"]; ok && existing.Command == exe {
		fmt.Printf("%s: ✓ already registered\n", editor)
		return
	}

	cfg.Servers["wawow"] = mcpServer{Command: exe, Args: []string{"mcp"}}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		fmt.Printf("%s: could not marshal config (%v)\n", editor, err)
		return
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		fmt.Printf("%s: could not write %s (%v)\n", editor, path, err)
		return
	}
	fmt.Printf("%s: ✓ registered (%s)\n", editor, path)
}

func findVSCode() string {
	for _, name := range []string{"code", "code-insiders", "code-exploration"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}
