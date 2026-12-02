-- migrations/0005_attachments.sql
-- A file that the user attached to a task. The bytes are in data.
-- AUTOINCREMENT stops SQLite from reusing the id of a deleted attachment, so an old reference does not show a new file.
CREATE TABLE attachments (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id      INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  name         TEXT NOT NULL CHECK (length(name) > 0),
  content_type TEXT NOT NULL,
  size         INTEGER NOT NULL,
  data         BLOB NOT NULL,
  created_at   TEXT NOT NULL
);
CREATE INDEX attachments_task ON attachments(task_id);
