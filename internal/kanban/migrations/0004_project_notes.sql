-- migrations/0004_project_notes.sql
-- A project has a description and notes. The service checks the lengths and the pinned limit.
ALTER TABLE projects ADD COLUMN description TEXT NOT NULL DEFAULT '';

-- AUTOINCREMENT stops SQLite from reusing the id of a deleted note.
CREATE TABLE project_notes (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title      TEXT NOT NULL CHECK (length(trim(title)) > 0),
  body       TEXT NOT NULL DEFAULT '',
  pinned     INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0,1)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX project_notes_project ON project_notes(project_id, pinned);
