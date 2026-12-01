-- migrations/0003_assignee.sql
-- The assignee is user or agent. The service checks the value.
ALTER TABLE tasks ADD COLUMN assignee TEXT NOT NULL DEFAULT 'user';
