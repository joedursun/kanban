-- migrations/0002_comments.sql
-- A thread is a top-level comment (parent_id NULL) and its replies. A reply has no replies.
-- The service checks author, so a new author value needs no table rebuild.
CREATE TABLE comments (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  parent_id  INTEGER REFERENCES comments(id) ON DELETE CASCADE,
  author     TEXT NOT NULL,
  body       TEXT NOT NULL CHECK (length(trim(body)) > 0),
  created_at TEXT NOT NULL,
  edited_at  TEXT
);
CREATE INDEX comments_task ON comments(task_id, id);
CREATE INDEX comments_parent ON comments(parent_id);
