# Migrations

`Open` applies these files on every start. `PRAGMA user_version` holds the number of the last applied file. The binary embeds the `*.sql` files.

## Add a migration

- Name the file `NNNN_name.sql`. Use the next number with four digits, for example `0003_due_dates.sql`. The runner rejects a bad name or a duplicate number before it applies any file.
- Do not edit a released file. Add a new file for each change.
- Do not write `BEGIN`, `COMMIT`, `PRAGMA foreign_keys` or `PRAGMA user_version`. The runner applies each file in its own transaction and sets the version in the same transaction.
- Prefer additive changes: new tables, new columns with a default, new indexes.
- Add a test in `db_test.go` that seeds a database at the earlier version with raw SQL, opens it, and compares the rows.

## Foreign keys

The runner turns foreign keys off for each file, on one connection, and turns them on again after the file. Thus `DROP TABLE` does not cascade to child tables during a migration.

The runner runs `PRAGMA foreign_key_check` before and after the file and counts the violations per child and parent table. The file fails if a count goes up. A violation that was in the database before the file does not stop it.

## Failures

If a file fails, the runner rolls back that file and `Open` returns an error with the file name and the backup path. Earlier files stay applied.

## Table rebuilds

To change a column of a table, for example a `CHECK` on `tasks`, rebuild the table in one file:

1. `CREATE TABLE tasks_new (...)` with the new definition.
2. `INSERT INTO tasks_new SELECT ... FROM tasks;` Keep the `id` values.
3. For an `AUTOINCREMENT` table, copy the counter, so the id of a deleted top row is not used again. The `DELETE` is necessary because the `INSERT` adds a counter row for `tasks_new` only when it copies rows:
   ```sql
   DELETE FROM sqlite_sequence WHERE name = 'tasks_new';
   INSERT INTO sqlite_sequence (name, seq) SELECT 'tasks_new', seq FROM sqlite_sequence WHERE name = 'tasks';
   ```
4. `DROP TABLE tasks;`
5. `ALTER TABLE tasks_new RENAME TO tasks;` The rename also renames the counter row.
6. Create the indexes, triggers and views of the old table again.

Child tables keep their rows, because foreign keys are off. The check after the file fails if a child row lost its parent row.

## Backups

Before `Open` migrates a database at version 1 or higher, it writes a copy next to the database:

```
<db>.v<old version>-<UTC time>-<process id>.bak
```

For example `kanban.db.v1-20260724T150405Z-4242.bak`, with mode 0600. `Open` uses `VACUUM INTO`, so the copy also has the commits that are only in the `-wal` file. If the backup fails, `Open` fails and applies no migration. A new database gets no backup.

If two processes start at the same time, both write a backup and one applies the files. A process that applied no file removes its backup. `Open` does not delete other backups.

To restore a backup:

1. Stop all kanban processes: `serve`, `mcp` and the CLI.
2. Copy the backup over the database, so the backup stays: `cp kanban.db.v1-....bak kanban.db`
3. Delete `kanban.db-wal` and `kanban.db-shm`.

All writes after the backup time are lost. The next start of a current binary migrates the restored file again and writes a new backup. To stay on the old schema, start the old binary.

## Downgrades

A binary refuses to open a database with a version above its latest file. After an upgrade, stop old processes and rebuild old binaries, for example an MCP config that points at an old build.
