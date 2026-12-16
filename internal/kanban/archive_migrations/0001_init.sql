-- archive_migrations/0001_init.sql
-- One row per archived task. id is the live task id. It is not AUTOINCREMENT,
-- because the live file assigns the ids.
CREATE TABLE archived_tasks (
  id                 INTEGER PRIMARY KEY,
  title              TEXT NOT NULL,
  status             TEXT NOT NULL,
  assignee           TEXT NOT NULL,
  assignee_name      TEXT NOT NULL DEFAULT '',
  project_id         INTEGER,
  project_name       TEXT,
  project_color      TEXT,
  project_created_at TEXT,
  comment_count      INTEGER NOT NULL DEFAULT 0,
  attachment_count   INTEGER NOT NULL DEFAULT 0,
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  completed_at       TEXT,
  archived_at        TEXT NOT NULL,
  format             INTEGER NOT NULL,
  sha256             BLOB NOT NULL CHECK (length(sha256) = 32),
  doc                BLOB NOT NULL
);
CREATE INDEX archived_tasks_archived ON archived_tasks(archived_at, id);
CREATE INDEX archived_tasks_created ON archived_tasks(created_at);
CREATE INDEX archived_tasks_project ON archived_tasks(project_name COLLATE NOCASE);

CREATE TABLE archived_labels (
  task_id INTEGER NOT NULL REFERENCES archived_tasks(id) ON DELETE CASCADE,
  name    TEXT NOT NULL COLLATE NOCASE,
  color   TEXT NOT NULL,
  PRIMARY KEY (task_id, name)
) WITHOUT ROWID;
CREATE INDEX archived_labels_name ON archived_labels(name, task_id);

-- The bytes of the attachments of archived tasks. id is the live attachment id.
CREATE TABLE archived_attachments (
  id           INTEGER PRIMARY KEY,
  task_id      INTEGER NOT NULL REFERENCES archived_tasks(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,
  content_type TEXT NOT NULL,
  size         INTEGER NOT NULL,
  data         BLOB NOT NULL,
  created_at   TEXT NOT NULL,
  sha256       BLOB NOT NULL CHECK (length(sha256) = 32)
);
CREATE INDEX archived_attachments_task ON archived_attachments(task_id);

-- The highest id that the archive ever held per live AUTOINCREMENT table.
-- It only goes up, also after a delete, so the live file never uses the id again.
CREATE TABLE id_floor (
  name TEXT PRIMARY KEY CHECK (name IN ('tasks', 'comments', 'attachments')),
  seq  INTEGER NOT NULL
) WITHOUT ROWID;

-- board_epoch: event_log.epoch of the live file that owns this archive.
-- board_file: the base name of that live file.
CREATE TABLE archive_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
) WITHOUT ROWID;

-- rowid = task id. title holds the title; body holds the description, comments,
-- checklist titles and items, and link labels, one per line.
CREATE VIRTUAL TABLE archive_fts USING fts5(title, body, content='', contentless_delete=1);
