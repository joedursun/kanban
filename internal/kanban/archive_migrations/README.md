# Archive migrations

These files migrate `archive/archive.db`. The rules of `../migrations/README.md` apply here too.
The same runner (`migrate` in `db.go`) applies them, with the same backup before a schema change.
The archive has its own `user_version`, so its numbers start at 0001.
