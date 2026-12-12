# wawow: original build plan

> Historical design notes from the first build (written for a single-Mac, personal setup).
> For installing and using wawow, see README.md.

Goal: a working read-only WhatsApp → Claude MCP tool **for our own use on this Mac**.
Not built for publishing, so open-source scaffolding is cut. Revised 2026-12-12.

## What we depend on
- **whatsmeow** (`go.mau.fi/whatsmeow`) is the library that speaks WhatsApp's multi-device protocol (pairing, Signal encryption, history sync). It is our engine, not a competitor. Pin it to one commit.
- **mattn/go-sqlite3 + Homebrew `sqlcipher`** for an encrypted SQLite with FTS5 (`-tags libsqlite3,sqlite_fts5`, linked to the brew dylib, which is fine for one machine).
- **modelcontextprotocol/go-sdk** (the spec's `gdk` is a typo), **zalando/go-keyring**, **mdp/qrterminal**, **BurntSushi/toml**.

## Kept (this is what makes it safe and useful)
- Read-only `internal/wa` wrapper. The only outbound calls are `SetPresenceUnavailable` and `RequestOlderHistory` to my own JID.
- A `go test` guard that fails if any forbidden whatsmeow call (`SendMessage` outside the one allowed function, `MarkRead`, `SendChatPresence`, …) appears in the source.
- SQLCipher for `session.db` and `wawow.db`. The key lives in the Keychain, and HKDF derives separate per-DB keys from it.
- Daemon via a LaunchAgent; the MCP opens the DB read-only and works when the daemon is down.
- Backfill from my phone, throttled and resumable.
- All MCP tools and the 3 prompts, untrusted-content framing, caps, the exclude list, and an audit log in its own `audit.db`.
- Media: images and PDFs under the size cap, AES-GCM encrypted on disk.
- Logs contain IDs, counts and errors only.

## Correctness fixes (needed whatever the audience)
1. **One connection owner:** a file lock. `wawow backfill` queues work for the running daemon instead of opening a second connection, which would make WhatsApp keep disconnecting one of them.
2. **`login` stays connected** until history sync goes quiet. The daemon also handles history chunks that arrive later.
3. **Archive and mute events** update `is_archived`/`is_muted`.
4. **`awaiting_me` matches my phone JID *and* my `@lid`**, since groups now address mentions by LID.
5. **`LoggedOut` stops the daemon** without launchd restarting it in a loop.

## Cut (open-source only)
GoReleaser, the release workflow, the Homebrew tap, universal/Intel binaries, CI, golangci-lint and govulncheck, the AST analyzer (replaced by the `go test` guard), LICENSE/CONTRIBUTING/SECURITY/FAQ docs, the fixture phone-number scan, `tenant_id` columns, and the static SQLCipher build.

## Build (one session)
1. `brew install go sqlcipher`, `git init`
2. Write the whole codebase: CLI, config, keychain, store and migrations, wa wrapper, ingest, daemon and backfill, media, MCP tools and prompts, guard test
3. Compile against the pinned whatsmeow and fix errors; unit tests on synthetic messages (normalize, store, FTS in English, Hinglish and Devanagari, MCP output, exclusion, no-content-in-logs)
4. **Our part:** `wawow login`, scan the QR with WhatsApp Business
5. `wawow install-agent`, `claude mcp add wawow -- $(which wawow) mcp`
6. Live checks with a second phone: no blue ticks, never shown "online", phone notifications still arrive, backfill pulls older messages

## Default calls (change any)
- Disappearing messages: deleted locally when they expire
- Status updates (`status@broadcast`): never stored
- Excluded chats: data purged at daemon start

## Status (2026-12-12)
Built in one session: all commands, all 10 MCP tools + 3 prompts, daemon, backfill, encrypted media.
`make test` green (guard, ingest, store, wa session-on-SQLCipher, MCP incl. protocol end-to-end).
Live-verified: connects to WhatsApp and renders the pairing QR; DBs encrypted (no SQLite header).
Remaining: QR scan + the manual checks in docs/ACCEPTANCE.md (need your phone + a second phone).
Later (option 2): vendor whatsmeow and delete its send APIs at the source.
