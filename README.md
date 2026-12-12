<div align="center">

# wawow

### The WhatsApp MCP that can't send.

Ask Claude what's waiting on you in WhatsApp. It reads your chats from an encrypted database on your Mac.
It can never reply, react, mark anything read or show you online. A test fails the build if anyone adds a way to.

[![CI](https://github.com/aysakaysa/wawow/actions/workflows/ci.yml/badge.svg)](https://github.com/aysakaysa/wawow/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-25D366)](LICENSE)
![macOS](https://img.shields.io/badge/macOS-Apple%20Silicon%20%7C%20Intel-111)
![MCP](https://img.shields.io/badge/MCP-Claude%20Code%20%2B%20Desktop-111)
![Go](https://img.shields.io/github/go-mod/go-version/aysakaysa/wawow)

<img src="docs/assets/demo-awaiting.gif" alt="Claude answering 'What's waiting on me in WhatsApp?' using wawow" width="820">

<sub>Demo uses synthetic chats.</sub>

</div>

## One-command install (macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/aysakaysa/wawow/main/install.sh | bash
```

Scan the QR with WhatsApp → **Linked devices** → **Link a device**. wawow registers itself with Claude Code and
Claude Desktop. Then ask:

| Ask Claude | Tool it uses |
|---|---|
| *"What's waiting on me in WhatsApp?"* | `awaiting_me` |
| *"Summarise the Ops Team group since Monday."* | `get_messages`, `chat_activity` |
| *"Did anyone send me the invoice PDF last week?"* | `search_messages`, `get_media` |
| *"Find every message about the wedding venue, in English or Hindi."* | `search_messages` (FTS: English, Hinglish, Devanagari) |
| *"Give me a daily digest of my chats."* | prompt `daily_digest` |

<details>
<summary>What the installer does (click)</summary>

<img src="docs/assets/demo-install.gif" alt="wawow install and setup" width="760">

</details>

## Why another WhatsApp MCP?

Most WhatsApp MCP servers give the model a **send** tool. That's the setup security researchers
[used to leak a user's WhatsApp history through a malicious MCP server](https://invariantlabs.ai/blog/whatsapp-mcp-exploited).
If the model can send, a prompt injection can send.

wawow takes the send button away and proves it:

<img src="docs/assets/demo-cant-send.gif" alt="Adding a SendMessage call makes make test fail" width="760">

| | wawow | Typical WhatsApp MCP |
|---|---|---|
| Send / reply / react tools | **None.** Enforced by `internal/guard` in `make test` | Yes |
| Read receipts (blue ticks), typing, "online" | **Never sent** | Varies |
| Message storage | **SQLCipher**, key in macOS Keychain; media AES-256-GCM | Usually plain SQLite |
| Chat content in logs | **No** (allowlisted log fields, hashed audit log) | Varies |
| Prompt-injection framing | Content wrapped in `<whatsapp_data>`, control/invisible chars stripped | Rarely |
| Install | One command, auto-registers with Claude | Usually manual config |
| Platforms | macOS only (for now) | Often cross-platform |

**Honest limits.** Read-only removes the most dangerous tool. It doesn't make prompt injection disappear: if Claude
also has tools that can send data out (web fetch, email, other MCPs), a malicious message could still try to steer
it. Treat chat content as untrusted, and think before combining MCPs.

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

## Install details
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

## Contributing & security
Issues and PRs welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).
Design history: [docs/build-notes.md](docs/build-notes.md).

## License
MIT (see `LICENSE`). wawow uses [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0) to speak
WhatsApp's multi-device protocol.
