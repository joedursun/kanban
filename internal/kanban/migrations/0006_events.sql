-- migrations/0006_events.sql
-- One row per change. AUTOINCREMENT keeps seq unique after a prune.
-- task_id and project_id have no foreign keys, so a delete keeps the history.
CREATE TABLE events (
  seq             INTEGER PRIMARY KEY AUTOINCREMENT,
  tx_seq          INTEGER NOT NULL,
  name            TEXT NOT NULL,
  created_at      TEXT NOT NULL,
  actor_kind      TEXT NOT NULL,
  actor_name      TEXT NOT NULL,
  task_id         INTEGER,
  project_id      INTEGER,
  prev_project_id INTEGER,
  data            TEXT NOT NULL
);
CREATE INDEX events_task ON events(task_id, seq) WHERE task_id IS NOT NULL;
CREATE INDEX events_project ON events(project_id, seq) WHERE project_id IS NOT NULL;
CREATE INDEX events_prev_project ON events(prev_project_id, seq) WHERE prev_project_id IS NOT NULL;
CREATE INDEX events_created ON events(created_at);

-- One row. A new database file gets a new epoch, so old cursors do not match it.
CREATE TABLE event_log (
  id    INTEGER PRIMARY KEY CHECK (id = 1),
  epoch TEXT NOT NULL
);
INSERT INTO event_log (id, epoch) VALUES (1, lower(hex(randomblob(4))));
