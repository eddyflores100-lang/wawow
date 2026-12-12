# wawow — read-only WhatsApp context for AI

wawow links to your WhatsApp or WhatsApp Business number as a **linked device** (like WhatsApp Web), stores your
chats in an **encrypted local database**, and lets Claude read them through **read-only MCP tools**.

> Unofficial; not affiliated with WhatsApp or Meta. Unofficial clients may violate WhatsApp's Terms.
> Being read-only minimises ban-triggering behaviour; it does not eliminate the risk. Use at your own risk.

## Guarantees
- **Cannot send.** No messages, reactions, read receipts (blue ticks), typing, "online" presence, or
  group/profile changes. Only two outbound calls exist (`internal/wa`): presence **unavailable**, and
  history requests addressed to **your own phone**. `internal/guard` fails `make test` if any other
  send-capable whatsmeow call appears.
- **Encrypted at rest.** `session.db`, `wawow.db`, `audit.db` are SQLCipher (raw 256-bit keys derived
  via HKDF from one master key in the macOS Keychain). Media files are AES-256-GCM. The binary refuses
  to open a database unless it is linked against SQLCipher.
- **Local only.** Network traffic goes to WhatsApp's servers and media CDN, nowhere else.
- **No content in logs.** The log handler drops every attribute that isn't allowlisted; the audit log
  stores tool name, SHA-256 of arguments, counts and timings only.
- **Protocol-automatic traffic** (whatsmeow, invisible to contacts): grey-tick delivery receipts
  (sent as "inactive"), decryption-retry receipts, prekey uploads, app-state key requests and undecryptable-message re-requests to your own phone.

## Install (macOS)
```sh
curl -fsSL https://raw.githubusercontent.com/aysakaysa/wawow/main/install.sh | bash
```
That one command:
1. installs what's missing: Xcode Command Line Tools (prompts once), then `go` and `sqlcipher` via Homebrew
   ([install Homebrew](https://brew.sh) first if you don't have it);
2. builds wawow from source into `~/.local/bin/wawow`;
3. runs **`wawow setup`**, which
   - opens a **QR code in your browser** (and in the terminal): on your phone open WhatsApp or WhatsApp
     Business → **Linked devices** → **Link a device** and scan it. Your chat history then syncs in;
   - starts the background collector (LaunchAgent `dev.wawow.collector`, survives reboots);
   - registers the MCP server with **Claude Code** (all projects) and **Claude Desktop**, if installed.
     Quit and reopen Claude Desktop afterwards.

Then ask Claude: *"What's waiting on me in WhatsApp?"*

Requirements: macOS (Apple Silicon or Intel) and a phone with WhatsApp. Each person runs their own copy;
data never leaves the Mac it was collected on.

**Update:** run the same command again. Your pairing and data are kept, and the collector restarts on the new build.
**Build from a clone:** `git clone https://github.com/aysakaysa/wawow && cd wawow && ./install.sh`
(or `make test && make install`, then `wawow setup`).

## Use
```sh
wawow status                             # connection, counts, sync progress
wawow backfill --chat "Ops Team"         # older history from your phone (phone must be online)
wawow backfill --all --until 2025-01-01
wawow login                              # re-pair after `wawow logout` (QR in browser; --browser=false for terminal only)
```
Other commands: `logout` (unlink, keep data), `wipe` (delete data + key + unlink), `install-agent`,
`uninstall-agent`, `config`.
Config: `~/Library/Application Support/wawow/config.toml` (created on first run; exclusions, media, privacy).

Manual Claude registration, if `setup` couldn't do it:
```sh
claude mcp add --scope user wawow -- ~/.local/bin/wawow mcp
```
Claude Desktop (`~/Library/Application Support/Claude/claude_desktop_config.json`):
```json
{"mcpServers":{"wawow":{"command":"/Users/YOU/.local/bin/wawow","args":["mcp"]}}}
```

## Uninstall
```sh
wawow wipe                                # unlink from WhatsApp, delete data dir + Keychain key + LaunchAgent
claude mcp remove wawow -s user
rm ~/.local/bin/wawow && rm -rf ~/.local/share/wawow
```
and remove `wawow` from `mcpServers` in the Claude Desktop config.

## MCP tools
`status` · `list_chats` · `get_messages` · `search_messages` · `get_message_context` · `awaiting_me` ·
`list_contacts` · `get_group_info` · `chat_activity` · `get_media` — plus prompts `pending_tasks`,
`chat_brief`, `daily_digest`. All output that contains chat content is wrapped in
`<whatsapp_data …>` with control/invisible characters stripped.

## Limits
- History: the phone decides how much it sends at pairing. Backfill asks your phone for older messages
  50 at a time, slowly (3 s apart; pauses 15 min after 3 timeouts). The phone must be online and only
  returns what it still has.
- Unread counts are not tracked (v1). `awaiting_me` is a heuristic.
- Audio, video and stickers: metadata only. View-once: metadata only, never content.
- Disappearing messages are deleted locally when they expire (`privacy.respect_disappearing`).

## Layout
`cmd/wawow` CLI · `internal/wa` (only whatsmeow importer) · `ingest` (events → rows) · `daemon`
(connection, backfill, media) · `store` (SQLCipher, schema, Reader/Writer) · `mcp` (tools) ·
`guard` (read-only enforcement) · `keychain`, `cryptox`, `media`, `audit`, `logx`, `lock`, `agent`.

## License
MIT (see `LICENSE`). wawow uses [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0) to speak
WhatsApp's multi-device protocol.
