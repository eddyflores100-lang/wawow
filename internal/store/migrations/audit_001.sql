CREATE TABLE audit_log (
  id INTEGER PRIMARY KEY,
  ts INTEGER NOT NULL,
  tool TEXT NOT NULL,
  args_hash TEXT NOT NULL,
  result_count INTEGER,
  duration_ms INTEGER,
  error TEXT
);
