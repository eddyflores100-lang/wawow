# Live acceptance checks (need your phone + a second phone)

Automated (`make test`): encryption & wrong-key rejection, SQLCipher-only linking, FTS in English /
Hinglish / Devanagari, edits & revokes, view-once metadata-only, exclusion across every tool, MCP works
with the collector stopped, injection framing & sanitisation, audit and logs free of content, read-only
guard (incl. planted SendMessage / wrong recipient / Peer:false / MarkRead / method values).

Manual — tick each:

1. [ ] `wawow login` → QR → paired; history progress shows; `wawow status` shows messages.
       Restart `wawow run` → no new QR.
2. [ ] `sqlite3 ~/Library/Application\ Support/wawow/wawow.db .tables` fails.
3. [ ] **Blue ticks:** from phone B, message your business number. Within ~5 s `wawow status` /
       `get_messages` shows it. Phone B sees **grey** ticks until you open the chat on your phone.
4. [ ] **Presence:** phone locked, wawow running 10 min → phone B never sees you "online".
       Your phone still shows notifications for new messages.
5. [ ] `make test` passes; add `c.cli.MarkRead(...)` anywhere → `make test` fails. Remove it.
6. [ ] `wawow uninstall-agent`; in Claude call `status` → "collector not running"/STALE; other tools work.
7. [ ] Every tool works from Claude Code and Claude Desktop. Add a chat to `[chats] exclude`, restart
       the agent → that chat appears in no tool.
8. [ ] `search_messages` finds an English phrase, a Hinglish phrase and a Devanagari phrase.
9. [ ] Edit a message from phone B → body updates. Delete for everyone → body cleared.
       Send a view-once photo → only `[view-once image, content not stored]`.
10. [ ] Phone B sends an image and a PDF → `get_media` returns the image; files under
        `media/` are not readable images. A video shows metadata only.
11. [ ] `grep -r "<known phrase>" ~/Library/Application\ Support/wawow/logs` → no match.
12. [ ] Reboot → collector running (`wawow status`). Toggle Wi-Fi off/on → reconnects.
        Unlink from the phone → daemon stops and stays stopped (state `logged_out`).
13. [ ] `wawow wipe` → data dir gone, Keychain item gone, device gone from phone.
14. [ ] `wawow backfill --chat <old chat>` → older messages arrive; during it phone B sees no
        blue ticks / typing / online. Ctrl-C midway and rerun → resumes, no duplicates.
