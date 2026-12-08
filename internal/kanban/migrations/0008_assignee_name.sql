-- migrations/0008_assignee_name.sql
-- The name of the worker agent of a task with assignee agent. '' means no name.
ALTER TABLE tasks ADD COLUMN assignee_name TEXT NOT NULL DEFAULT '';
