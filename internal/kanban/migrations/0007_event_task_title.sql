-- migrations/0007_event_task_title.sql
-- The title of the task at the time of the event. A deleted task has no row, so the event keeps it.
ALTER TABLE events ADD COLUMN task_title TEXT;
