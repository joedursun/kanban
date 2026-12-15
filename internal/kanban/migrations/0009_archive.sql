-- migrations/0009_archive.sql
-- Settings that all processes share. The service checks the values.
-- Keys: auto_archive_days (public), archive_created_at, archive_changed_at,
-- archive_copy_at, archive_copy_lease, archive_delete_at (internal).
CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
) WITHOUT ROWID;
INSERT INTO settings (key, value) VALUES ('auto_archive_days', '14');

-- The time of the last restore. The auto-archive clock of a done task is the
-- later of completed_at and restored_at.
ALTER TABLE tasks ADD COLUMN restored_at TEXT;
CREATE INDEX tasks_done_clock ON tasks(status, completed_at);
