-- migrations/0001_init.sql
CREATE TABLE projects (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(trim(name)) > 0),
  color      TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE labels (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(trim(name)) > 0),
  color      TEXT NOT NULL,
  created_at TEXT NOT NULL
);

-- AUTOINCREMENT stops SQLite from reusing the id of a deleted task.
CREATE TABLE tasks (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  title        TEXT NOT NULL CHECK (length(trim(title)) > 0),
  description  TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL CHECK (status IN
                 ('backlog','todo','in_progress','blocked','in_review','done')),
  position     INTEGER NOT NULL DEFAULT 0,
  project_id   INTEGER REFERENCES projects(id) ON DELETE SET NULL,
  created_at   TEXT NOT NULL,
  updated_at   TEXT NOT NULL,
  completed_at TEXT
);
CREATE INDEX tasks_status_position ON tasks(status, position);
CREATE INDEX tasks_project ON tasks(project_id);

CREATE TABLE task_labels (
  task_id  INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  label_id INTEGER NOT NULL REFERENCES labels(id) ON DELETE CASCADE,
  PRIMARY KEY (task_id, label_id)
) WITHOUT ROWID;

CREATE TABLE task_links (
  id       INTEGER PRIMARY KEY,
  task_id  INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  kind     TEXT NOT NULL CHECK (kind IN ('ticket','pr','url')),
  label    TEXT NOT NULL,
  url      TEXT NOT NULL DEFAULT '',
  position INTEGER NOT NULL
);
CREATE INDEX task_links_task ON task_links(task_id, position);

CREATE TABLE checklists (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  title      TEXT NOT NULL DEFAULT '',
  ordered    INTEGER NOT NULL DEFAULT 0 CHECK (ordered IN (0,1)),
  created_at TEXT NOT NULL
);
CREATE INDEX checklists_task ON checklists(task_id);

CREATE TABLE checklist_items (
  id           INTEGER PRIMARY KEY,
  checklist_id INTEGER NOT NULL REFERENCES checklists(id) ON DELETE CASCADE,
  text         TEXT NOT NULL CHECK (length(trim(text)) > 0),
  done         INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0,1)),
  position     INTEGER NOT NULL
);
CREATE INDEX checklist_items_list ON checklist_items(checklist_id, position);
