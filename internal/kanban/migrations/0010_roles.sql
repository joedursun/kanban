-- migrations/0010_roles.sql
-- A role tells the agent that does a task how to work. AUTOINCREMENT stops SQLite
-- from using the id of a deleted role again.
CREATE TABLE roles (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  name         TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(trim(name)) > 0),
  instructions TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL
);
-- NULL means no role.
ALTER TABLE tasks ADD COLUMN role_id INTEGER REFERENCES roles(id) ON DELETE SET NULL;
CREATE INDEX tasks_role ON tasks(role_id);
