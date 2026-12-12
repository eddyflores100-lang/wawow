CREATE TABLE chats (
  jid TEXT PRIMARY KEY,
  name TEXT,
  type TEXT NOT NULL CHECK (type IN ('dm','group','broadcast','newsletter','status')),
  description TEXT,
  is_archived INTEGER NOT NULL DEFAULT 0,
  is_muted INTEGER NOT NULL DEFAULT 0,
  is_pinned INTEGER NOT NULL DEFAULT 0,
  ephemeral_seconds INTEGER NOT NULL DEFAULT 0,
  last_message_at INTEGER,
  created_at INTEGER,
  updated_at INTEGER NOT NULL
);

CREATE TABLE contacts (
  jid TEXT PRIMARY KEY,
  phone TEXT,
  lid TEXT,
  saved_name TEXT,
  push_name TEXT,
  business_name TEXT,
  is_me INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
);
CREATE INDEX idx_contacts_lid ON contacts(lid);

CREATE TABLE group_participants (
  chat_jid TEXT NOT NULL,
  member_jid TEXT NOT NULL,
  member_alt TEXT,
  role TEXT CHECK (role IN ('member','admin','superadmin')),
  PRIMARY KEY (chat_jid, member_jid)
);

CREATE TABLE messages (
  pk INTEGER PRIMARY KEY,
  chat_jid TEXT NOT NULL,
  id TEXT NOT NULL,
  sender_jid TEXT,
  sender_alt TEXT,
  from_me INTEGER NOT NULL,
  ts INTEGER NOT NULL,
  type TEXT NOT NULL,
  raw_type TEXT,
  body TEXT,
  quoted_id TEXT,
  quoted_sender TEXT,
  mentioned_jids TEXT,
  is_forwarded INTEGER NOT NULL DEFAULT 0,
  is_view_once INTEGER NOT NULL DEFAULT 0,
  is_deleted INTEGER NOT NULL DEFAULT 0,
  edited_at INTEGER,
  expires_at INTEGER,
  media_mime TEXT,
  media_filename TEXT,
  media_size INTEGER,
  media_path TEXT,
  media_status TEXT,
  UNIQUE (chat_jid, id)
);
CREATE INDEX idx_msg_chat_ts ON messages(chat_jid, ts);
CREATE INDEX idx_msg_ts ON messages(ts);
CREATE INDEX idx_msg_id ON messages(id);
CREATE INDEX idx_msg_quoted ON messages(quoted_id);
CREATE INDEX idx_msg_expires ON messages(expires_at) WHERE expires_at IS NOT NULL;

-- Mc/Mn included so Devanagari vowel signs stay inside words.
CREATE VIRTUAL TABLE messages_fts USING fts5(
  body, content='messages', content_rowid='pk',
  tokenize = "unicode61 remove_diacritics 2 categories 'L* N* Co Mc Mn'"
);
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, body) VALUES (new.pk, coalesce(new.body, ''));
END;
CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body) VALUES ('delete', old.pk, coalesce(old.body, ''));
END;
CREATE TRIGGER messages_au AFTER UPDATE OF body ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body) VALUES ('delete', old.pk, coalesce(old.body, ''));
  INSERT INTO messages_fts(rowid, body) VALUES (new.pk, coalesce(new.body, ''));
END;

CREATE TABLE reactions (
  chat_jid TEXT NOT NULL,
  message_id TEXT NOT NULL,
  sender_jid TEXT NOT NULL,
  emoji TEXT,
  ts INTEGER,
  PRIMARY KEY (chat_jid, message_id, sender_jid)
);

CREATE TABLE backfill_state (
  chat_jid TEXT PRIMARY KEY,
  status TEXT NOT NULL CHECK (status IN ('pending','running','done','no_anchor','error')),
  priority INTEGER NOT NULL DEFAULT 0,
  until_ts INTEGER,
  oldest_ts INTEGER,
  requests_made INTEGER NOT NULL DEFAULT 0,
  last_error TEXT,
  updated_at INTEGER NOT NULL
);

CREATE TABLE sync_state (key TEXT PRIMARY KEY, value TEXT);
