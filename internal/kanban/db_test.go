package kanban

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// This file is an internal test. It reads s.db and the migrations directory.

func openInternal(t *testing.T, path string) *Service {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	if s == nil || s.db == nil {
		t.Fatal("Open returned a Service with no database")
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// migrationFile matches a migration file name and captures its number.
var migrationFile = regexp.MustCompile(`^(\d{4})_.+\.sql$`)

// latestMigration returns the highest NNNN prefix in migrations/.
func latestMigration(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	latest := 0
	for _, e := range entries {
		if m := migrationFile.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			latest = max(latest, n)
		}
	}
	if latest == 0 {
		t.Fatal("no migration files found")
	}
	return latest
}

// realMigrations returns a copy of the embedded migration files.
func realMigrations(t *testing.T) fstest.MapFS {
	t.Helper()
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for _, name := range files {
		data, err := fs.ReadFile(migrations, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data}
	}
	return fsys
}

// withMigration returns a copy of fsys with one more migration file. It returns the file name.
func withMigration(fsys fstest.MapFS, n int, name, body string) (fstest.MapFS, string) {
	out := maps.Clone(fsys)
	file := fmt.Sprintf("%04d_%s.sql", n, name)
	out["migrations/"+file] = &fstest.MapFile{Data: []byte(body)}
	return out, file
}

// syntheticSQL is the body of a test migration that only adds a table.
const syntheticSQL = "CREATE TABLE synthetic (id INTEGER PRIMARY KEY, note TEXT);"

// withSynthetic returns the real migrations plus a synthetic migration after the latest one.
func withSynthetic(t *testing.T) fstest.MapFS {
	t.Helper()
	fsys, _ := withMigration(realMigrations(t), latestMigration(t)+1, "synthetic", syntheticSQL)
	return fsys
}

// backupTime is the clock time of the tests that check the backup name.
var backupTime = time.Date(2026, 7, 24, 15, 4, 5, 0, time.UTC)

func fixedClock(at time.Time) Option { return WithClock(func() time.Time { return at }) }

// backupName returns the backup path that this process writes for path at version v and clock time at.
func backupName(path string, v int, at time.Time) string {
	return fmt.Sprintf("%s.v%d-%s-%d.bak", path, v, at.Format("20060102T150405Z"), os.Getpid())
}

// backups returns the backup files of path that match the version pattern, such as "v1-*" or "v*".
func backups(t *testing.T, path, pattern string) []string {
	t.Helper()
	got, err := filepath.Glob(path + "." + pattern + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// tryOpenWith calls openWith. It closes a returned service at the end of the test.
func tryOpenWith(t *testing.T, path string, fsys fs.FS, opts ...Option) (*Service, error) {
	t.Helper()
	s, err := openWith(path, fsys, opts...)
	if s != nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

// openFS calls openWith and fails the test on an error.
func openFS(t *testing.T, path string, fsys fs.FS, opts ...Option) *Service {
	t.Helper()
	s, err := tryOpenWith(t, path, fsys, opts...)
	if err != nil {
		t.Fatalf("openWith(%q): %v", path, err)
	}
	return s
}

// seedTime is the time of all seeded rows.
const seedTime = "2026-01-02T03:04:05Z"

// seedV1 makes a version 1 database at path with raw SQL only, so it does not depend on later migrations.
// It returns the dump of the seeded database.
func seedV1(t *testing.T, path string) map[string]tableRows {
	t.Helper()
	schema, err := fs.ReadFile(migrations, "migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	db := rawDB(t, path)
	for _, stmt := range []string{
		string(schema),
		"PRAGMA user_version = 1",
		"INSERT INTO projects (id, name, color, created_at) VALUES (1, 'Kanban', '#527bde', '" + seedTime + "')",
		"INSERT INTO labels (id, name, color, created_at) VALUES (1, 'backend', '#26b5ce', '" + seedTime + "')",
		"INSERT INTO tasks (id, title, description, status, position, project_id, created_at, updated_at, completed_at) VALUES " +
			"(1, 'Seeded one', 'first task', 'todo', 0, 1, '" + seedTime + "', '" + seedTime + "', NULL), " +
			"(2, 'Seeded two', '', 'done', 0, NULL, '" + seedTime + "', '" + seedTime + "', '" + seedTime + "'), " +
			"(3, 'Deleted', '', 'todo', 1, NULL, '" + seedTime + "', '" + seedTime + "', NULL)",
		// The top task is deleted, so sqlite_sequence is above the highest id that exists.
		"DELETE FROM tasks WHERE id = 3",
		"INSERT INTO task_labels (task_id, label_id) VALUES (1, 1)",
		"INSERT INTO task_links (id, task_id, kind, label, url, position) VALUES (1, 1, 'ticket', 'PRO-1', '', 0)",
		"INSERT INTO checklists (id, task_id, title, ordered, created_at) VALUES (1, 1, 'Steps', 1, '" + seedTime + "')",
		"INSERT INTO checklist_items (id, checklist_id, text, done, position) VALUES (1, 1, 'first', 1, 0), (2, 1, 'second', 0, 1)",
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}
	want := dump(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return want
}

// tableRows is the column names and the sorted rows, as text, of one table.
type tableRows struct {
	cols []string
	rows []string
}

// dump returns every column of every row of every table in db, with sqlite_sequence.
func dump(t *testing.T, db *sql.DB) map[string]tableRows {
	t.Helper()
	var tables []string
	rows, err := db.QueryContext(t.Context(), "SELECT name FROM sqlite_master WHERE type = 'table' AND (name NOT LIKE 'sqlite_%' OR name = 'sqlite_sequence')")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()

	out := map[string]tableRows{}
	for _, table := range tables {
		out[table] = dumpTable(t, db, table, "*")
	}
	return out
}

// dumpTable returns the given columns of every row of table. cols is "*" or a list for SELECT.
func dumpTable(t *testing.T, db *sql.DB, table, cols string) tableRows {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT "+cols+" FROM "+table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for rows.Next() {
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, fmt.Sprintf("%#v", vals))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	return tableRows{cols: names, rows: lines}
}

// wantSameRows checks that each table in want has exactly the same rows in db.
// It compares only the columns in want, so a column that a later migration adds does not count.
func wantSameRows(t *testing.T, db *sql.DB, want map[string]tableRows) {
	t.Helper()
	for table, w := range want {
		// Brackets make a missing column an error. SQLite reads an unknown double-quoted name as a string.
		got := dumpTable(t, db, table, "["+strings.Join(w.cols, "], [")+"]")
		if !slices.Equal(got.rows, w.rows) {
			t.Fatalf("table %s rows:\n got %v\nwant %v", table, got.rows, w.rows)
		}
	}
}

// wantSeededTasks checks the seeded tasks through the service.
func wantSeededTasks(t *testing.T, s *Service) {
	t.Helper()
	seeded, _ := parseTime(seedTime)
	one, err := s.GetTask(t.Context(), 1)
	if err != nil {
		t.Fatalf("GetTask(1): %v", err)
	}
	if one.Title != "Seeded one" || one.Description != "first task" || one.Status != Todo || !one.CreatedAt.Equal(seeded) {
		t.Fatalf("task 1 = %+v", one)
	}
	if one.Project == nil || one.Project.Name != "Kanban" || len(one.Labels) != 1 || one.Labels[0].Name != "backend" {
		t.Fatalf("task 1 project, labels = %+v, %+v", one.Project, one.Labels)
	}
	if len(one.Links) != 1 || one.Links[0] != (Link{Kind: LinkTicket, Label: "PRO-1"}) {
		t.Fatalf("task 1 links = %+v", one.Links)
	}
	if len(one.Checklists) != 1 || one.Checklists[0].Title != "Steps" || !one.Checklists[0].Ordered {
		t.Fatalf("task 1 checklists = %+v", one.Checklists)
	}
	items := one.Checklists[0].Items
	if len(items) != 2 || items[0].Text != "first" || !items[0].Done || items[1].Text != "second" || items[1].Done {
		t.Fatalf("task 1 items = %+v", items)
	}
	if one.ChecklistProgress != (Progress{Done: 1, Total: 2}) {
		t.Fatalf("task 1 progress = %+v, want 1/2", one.ChecklistProgress)
	}
	two, err := s.GetTask(t.Context(), 2)
	if err != nil {
		t.Fatalf("GetTask(2): %v", err)
	}
	if two.Title != "Seeded two" || two.Status != Done || two.CompletedAt == nil || two.Project != nil {
		t.Fatalf("task 2 = %+v", two)
	}
}

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// upgraded seeds a version 1 file and opens it with the synthetic migration at backupTime.
// It returns the dump of the seeded database.
func upgraded(t *testing.T) (string, *Service, map[string]tableRows) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	return path, openFS(t, path, withSynthetic(t), fixedClock(backupTime)), want
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&v); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	return v
}

// rawDB opens the file with the driver and no service.
func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOpenCreatesFilesAndMigrates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", ".kanban")
	path := filepath.Join(dir, "kanban.db")
	s := openInternal(t, path)

	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("mode of %s = %o, want %o", p, got, want)
		}
	}

	task, err := s.CreateTask(t.Context(), CreateTaskInput{Title: "kept"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A second Open applies nothing and keeps the data.
	again := openInternal(t, path)
	if v := userVersion(t, again.db); v != latestMigration(t) {
		t.Fatalf("user_version after reopen = %d", v)
	}
	if got, err := again.GetTask(t.Context(), task.ID); err != nil || got.Title != "kept" {
		t.Fatalf("GetTask after reopen = %+v, %v", got, err)
	}

	// A new database gets no backup.
	if got := backups(t, path, "v*"); len(got) != 0 {
		t.Fatalf("backups of a new database = %v, want none", got)
	}
}

func TestUpgradeKeepsRows(t *testing.T) {
	_, s, want := upgraded(t)
	if v := userVersion(t, s.db); v != latestMigration(t)+1 {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t)+1)
	}
	wantSameRows(t, s.db, want)
	wantSeededTasks(t, s)
	if !tableExists(t, s.db, "synthetic") {
		t.Fatal("the synthetic migration did not run")
	}
}

func TestUpgradeWritesBackup(t *testing.T) {
	path, _, want := upgraded(t)
	got := backups(t, path, "v1-*")
	if names := []string{backupName(path, 1, backupTime)}; !slices.Equal(got, names) {
		t.Fatalf("backups = %v, want %v", got, names)
	}
	info, err := os.Stat(got[0])
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("backup mode = %o, want 600", mode)
	}

	// The backup is a standalone copy of the database before the migration.
	bak := rawDB(t, got[0])
	if v := userVersion(t, bak); v != 1 {
		t.Fatalf("backup user_version = %d, want 1", v)
	}
	wantSameRows(t, bak, want)
	if tableExists(t, bak, "synthetic") {
		t.Fatal("backup has the table of the new migration")
	}
}

// The seeded commits are only in the WAL file when the backup runs. The backup must still have them.
func TestBackupHasCommitsOnlyInWAL(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "k.db")
	// An open connection stops the checkpoint when seedV1 closes its database.
	holder, err := rawDB(t, path).Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Close() })
	var mode string
	if err := holder.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v, want wal", mode, err)
	}
	// A read opens the WAL index, so SQLite counts this connection as open on the file.
	if _, err := holder.ExecContext(ctx, "SELECT count(*) FROM sqlite_master"); err != nil {
		t.Fatal(err)
	}
	want := seedV1(t, path)

	// A copy of the main file alone has no tables, so the seeded rows are only in the WAL file.
	main, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mainOnly := filepath.Join(t.TempDir(), "main.db")
	if err := os.WriteFile(mainOnly, main, 0o600); err != nil {
		t.Fatal(err)
	}
	if tableExists(t, rawDB(t, mainOnly), "tasks") {
		t.Fatal("the main file has the seeded tables, want them only in the WAL file")
	}

	openFS(t, path, withSynthetic(t), fixedClock(backupTime))
	bak := rawDB(t, backupName(path, 1, backupTime))
	if v := userVersion(t, bak); v != 1 {
		t.Fatalf("backup user_version = %d, want 1", v)
	}
	wantSameRows(t, bak, want)
}

func TestUpgradeTwiceChangesNothing(t *testing.T) {
	path, s, want := upgraded(t)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A later clock gives a second backup a different name.
	again := openFS(t, path, withSynthetic(t), fixedClock(backupTime.Add(time.Hour)))
	if v := userVersion(t, again.db); v != latestMigration(t)+1 {
		t.Fatalf("user_version after reopen = %d, want %d", v, latestMigration(t)+1)
	}
	wantSameRows(t, again.db, want)
	wantSeededTasks(t, again)
	if got := backups(t, path, "v*"); len(got) != 1 {
		t.Fatalf("backups after reopen = %v, want one", got)
	}
}

// Another process applies all files after this process reads the version and before it migrates.
// This process applies nothing, so it removes its backup.
func TestBackupRemovedWhenNothingApplied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	fsys := withSynthetic(t)
	other := backupTime.Add(time.Hour)
	// The clock runs when this process names its backup, after it reads the version.
	var once sync.Once
	clock := WithClock(func() time.Time {
		once.Do(func() { openFS(t, path, fsys, fixedClock(other)).Close() })
		return backupTime
	})

	s := openFS(t, path, fsys, clock)
	if v := userVersion(t, s.db); v != latestMigration(t)+1 {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t)+1)
	}
	wantSameRows(t, s.db, want)
	if got, names := backups(t, path, "v*"), []string{backupName(path, 1, other)}; !slices.Equal(got, names) {
		t.Fatalf("backups = %v, want only the backup of the process that migrated %v", got, names)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	synthetic := latestMigration(t) + 1
	fsys, broken := withMigration(withSynthetic(t), synthetic+1, "broken",
		"CREATE TABLE broken_table (id INTEGER);\nTHIS IS NOT SQL;")

	_, err := tryOpenWith(t, path, fsys, fixedClock(backupTime))
	if err == nil {
		t.Fatal("openWith with a broken migration succeeded, want an error")
	}
	if !strings.Contains(err.Error(), broken) {
		t.Fatalf("error %q does not name %s", err, broken)
	}
	bak := backupName(path, 1, backupTime)
	if !strings.Contains(err.Error(), bak) {
		t.Fatalf("error %q does not name the backup %s", err, bak)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("backup after a failed migration: %v, want it kept", err)
	}

	db := rawDB(t, path)
	if v := userVersion(t, db); v != synthetic {
		t.Fatalf("user_version = %d, want %d", v, synthetic)
	}
	if tableExists(t, db, "broken_table") {
		t.Fatal("the failed migration left its table")
	}
	if !tableExists(t, db, "synthetic") {
		t.Fatal("the migration before the failed one is missing")
	}
	wantSameRows(t, db, want)
}

// orphanSQL inserts a checklist whose task does not exist.
const orphanSQL = "INSERT INTO checklists (id, task_id, title, ordered, created_at) VALUES (2, 9999, 'orphan', 0, '" + seedTime + "');"

// Foreign keys are off during a migration, so only the check after the body finds the orphan.
func TestNewForeignKeyViolationFailsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	latest := latestMigration(t)
	fsys, file := withMigration(realMigrations(t), latest+1, "fk", orphanSQL)

	_, err := tryOpenWith(t, path, fsys)
	if err == nil {
		t.Fatal("openWith with a foreign key violation succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "foreign key violation") || !strings.Contains(err.Error(), file) {
		t.Fatalf("error %q does not name the foreign key violation in %s", err, file)
	}
	db := rawDB(t, path)
	if v := userVersion(t, db); v != latest {
		t.Fatalf("user_version = %d, want %d", v, latest)
	}
	wantSameRows(t, db, want)
}

// A violation that is in the file before the migration does not stop the upgrade.
func TestOldOrphanDoesNotBlockUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	seedV1(t, path)
	db := rawDB(t, path)
	if _, err := db.ExecContext(t.Context(), orphanSQL); err != nil {
		t.Fatal(err)
	}
	want := dump(t, db)
	db.Close()

	s := openFS(t, path, withSynthetic(t))
	if v := userVersion(t, s.db); v != latestMigration(t)+1 {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t)+1)
	}
	wantSameRows(t, s.db, want)
}

// A table with no rowid gives the same check row for each orphan. One old orphan must not hide a new one.
func TestNewOrphanInTableWithNoRowidFailsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	seedV1(t, path)
	db := rawDB(t, path)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO task_labels (task_id, label_id) VALUES (9999, 1)"); err != nil {
		t.Fatal(err)
	}
	want := dump(t, db)
	db.Close()
	latest := latestMigration(t)
	fsys, _ := withMigration(realMigrations(t), latest+1, "fk", "INSERT INTO task_labels (task_id, label_id) VALUES (9998, 1);")

	_, err := tryOpenWith(t, path, fsys)
	if err == nil || !strings.Contains(err.Error(), "foreign key violation") {
		t.Fatalf("openWith error = %v, want a foreign key violation", err)
	}
	db = rawDB(t, path)
	if v := userVersion(t, db); v != latest {
		t.Fatalf("user_version = %d, want %d", v, latest)
	}
	wantSameRows(t, db, want)
}

// Another process holds a write lock on a file in rollback journal mode. The first connection
// cannot switch the file to WAL until the lock goes, and Open waits for it.
func TestOpenWaitsForLockOnSwitchToWAL(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "k.db")
	seedV1(t, path)
	holder, err := rawDB(t, path).Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Close() })
	var mode string
	if err := holder.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal_mode = %q, %v, want delete", mode, err)
	}
	// COMMIT in rollback mode waits for the short shared locks of the retries in Open.
	if _, err := holder.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, "UPDATE tasks SET title = title WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, err := holder.ExecContext(context.Background(), "COMMIT")
		released <- err
	}()

	s := openFS(t, path, realMigrations(t))
	if err := <-released; err != nil {
		t.Fatalf("COMMIT: %v", err)
	}
	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
}

// rebuildTasksSQL rebuilds the tasks table with the steps in migrations/README.md.
const rebuildTasksSQL = `CREATE TABLE tasks_new (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  title        TEXT NOT NULL CHECK (length(trim(title)) > 0),
  description  TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL CHECK (status IN
                 ('backlog','todo','in_progress','blocked','in_review','done')),
  position     INTEGER NOT NULL DEFAULT 0,
  project_id   INTEGER REFERENCES projects(id) ON DELETE SET NULL,
  created_at   TEXT NOT NULL,
  updated_at   TEXT NOT NULL,
  completed_at TEXT,
  assignee     TEXT NOT NULL DEFAULT 'user',
  assignee_name TEXT NOT NULL DEFAULT '',
  restored_at  TEXT,
  role_id      INTEGER REFERENCES roles(id) ON DELETE SET NULL
);
INSERT INTO tasks_new SELECT * FROM tasks;
DELETE FROM sqlite_sequence WHERE name = 'tasks_new';
INSERT INTO sqlite_sequence (name, seq) SELECT 'tasks_new', seq FROM sqlite_sequence WHERE name = 'tasks';
DROP TABLE tasks;
ALTER TABLE tasks_new RENAME TO tasks;
CREATE INDEX tasks_status_position ON tasks(status, position);
CREATE INDEX tasks_project ON tasks(project_id);
CREATE INDEX tasks_done_clock ON tasks(status, completed_at);
CREATE INDEX tasks_role ON tasks(role_id);`

// A migration can rebuild a parent table. DROP TABLE does not cascade, so the child rows stay.
// The AUTOINCREMENT counter moves to the new table, so the id of the deleted top task is not used again.
func TestMigrationRebuildsParentTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	fsys, _ := withMigration(realMigrations(t), latestMigration(t)+1, "rebuild", rebuildTasksSQL)

	s := openFS(t, path, fsys)
	if v := userVersion(t, s.db); v != latestMigration(t)+1 {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t)+1)
	}
	wantSameRows(t, s.db, want)
	wantSeededTasks(t, s)
	next, err := s.CreateTask(t.Context(), CreateTaskInput{Title: "next"})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != 4 {
		t.Fatalf("next task id = %d, want 4 (id 3 was deleted)", next.ID)
	}
}

// The migration connection goes back to the pool with foreign keys on.
func TestForeignKeysOnAfterMigration(t *testing.T) {
	_, s, _ := upgraded(t)
	ctx := t.Context()
	// Hold more connections than the pool keeps idle, so the migration connection is one of them.
	var conns []*sql.Conn
	for range 3 {
		c, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		var fk int
		if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if fk != 1 {
			t.Fatalf("conn %d: foreign_keys = %d, want 1", i, fk)
		}
	}
	for _, c := range conns {
		c.Close()
	}
	if _, err := s.db.ExecContext(ctx, orphanSQL); err == nil {
		t.Fatal("insert of an orphan checklist succeeded, want a foreign key error")
	}
}

func TestBadMigrationNames(t *testing.T) {
	tests := []struct {
		name string
		file string
		want string // a substring of the error
	}{
		{"no underscore", "abc.sql", "bad migration name"},
		{"no number", "abc_init.sql", "bad migration name"},
		{"empty number", "_init.sql", "bad migration name"},
		{"duplicate number", "0001_again.sql", "have the same number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := realMigrations(t)
			fsys["migrations/"+tt.file] = &fstest.MapFile{Data: []byte(syntheticSQL)}
			path := filepath.Join(t.TempDir(), "k.db")

			_, err := tryOpenWith(t, path, fsys)
			if err == nil {
				t.Fatalf("openWith with %s succeeded, want an error", tt.file)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %q does not contain %q", err, tt.want)
			}
			// The runner checks all names before it applies a file.
			if v := userVersion(t, rawDB(t, path)); v != 0 {
				t.Fatalf("user_version = %d, want 0", v)
			}
		})
	}
}

func TestFailedBackupStopsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	// A file at the backup path makes the O_EXCL create of the backup fail.
	bak := backupName(path, 1, backupTime)
	if err := os.WriteFile(bak, []byte("taken"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := tryOpenWith(t, path, withSynthetic(t), fixedClock(backupTime)); err == nil {
		t.Fatal("openWith with a failed backup succeeded, want an error")
	}
	db := rawDB(t, path)
	if v := userVersion(t, db); v != 1 {
		t.Fatalf("user_version = %d, want 1", v)
	}
	if tableExists(t, db, "synthetic") {
		t.Fatal("a migration ran after the backup failed")
	}
	wantSameRows(t, db, want)
	if data, err := os.ReadFile(bak); err != nil || string(data) != "taken" {
		t.Fatalf("file at the backup path = %q, %v, want it unchanged", data, err)
	}
}

// The real Open upgrades a version 1 database to the latest schema.
func TestOpenUpgradesSeededV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	s := openInternal(t, path)

	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	wantSameRows(t, s.db, want)
	wantSeededTasks(t, s)
	for _, id := range []int64{1, 2} {
		task, err := s.GetTask(t.Context(), id)
		if err != nil {
			t.Fatalf("GetTask(%d): %v", id, err)
		}
		if task.Comments == nil || len(task.Comments) != 0 || task.CommentCount != 0 {
			t.Fatalf("task %d comments, count = %#v, %d, want empty and 0", id, task.Comments, task.CommentCount)
		}
	}
	task, err := s.AddComment(t.Context(), 1, CommentInput{Body: "after upgrade"})
	if err != nil {
		t.Fatalf("AddComment on a seeded task: %v", err)
	}
	if len(task.Comments) != 1 || task.Comments[0].Body != "after upgrade" || task.CommentCount != 1 {
		t.Fatalf("comments, count = %+v, %d", task.Comments, task.CommentCount)
	}

	// Rows from before the assignee column belong to the user.
	user := fmt.Sprintf("%#v", []any{"user"})
	if got := dumpTable(t, s.db, "tasks", "assignee").rows; !slices.Equal(got, []string{user, user}) {
		t.Fatalf("raw assignees = %v, want two of %s", got, user)
	}
	for _, id := range []int64{1, 2} {
		if task, err := s.GetTask(t.Context(), id); err != nil || task.Assignee != AuthorUser {
			t.Fatalf("GetTask(%d) assignee = %q, %v, want user", id, task.Assignee, err)
		}
	}
	agent := AuthorAgent
	task, err = s.UpdateTask(t.Context(), 1, UpdateTaskInput{Assignee: &agent})
	if err != nil || task.Assignee != AuthorAgent {
		t.Fatalf("UpdateTask(assignee agent) on a seeded task = %q, %v, want agent", task.Assignee, err)
	}

	// The seeded project has an empty description and no notes.
	if p, err := s.FindProject(t.Context(), "Kanban"); err != nil || p.Description != "" {
		t.Fatalf("seeded project = %+v, %v, want an empty description", p, err)
	}
	if !tableExists(t, s.db, "project_notes") || len(dumpTable(t, s.db, "project_notes", "*").rows) != 0 {
		t.Fatal("project_notes is missing or not empty")
	}
	task, err = s.GetTask(t.Context(), 1)
	if err != nil {
		t.Fatalf("GetTask(1): %v", err)
	}
	if pc := task.ProjectContext; pc == nil || pc.Description != "" || pc.PinnedNotes == nil || len(pc.PinnedNotes) != 0 || pc.OtherNotes == nil || len(pc.OtherNotes) != 0 {
		t.Fatalf("task 1 project block = %#v, want empty and non-nil slices", task.ProjectContext)
	}
	note, err := s.CreateNote(t.Context(), "Kanban", NoteInput{Title: new("after upgrade")})
	if err != nil || note.ProjectID != 1 {
		t.Fatalf("CreateNote on the seeded project = %+v, %v", note, err)
	}

	if got := backups(t, path, "v1-*"); len(got) != 1 {
		t.Fatalf("backups = %v, want one", got)
	}
}

// migrationsThrough returns the real migration files with a number of at most n.
func migrationsThrough(t *testing.T, n int) fstest.MapFS {
	t.Helper()
	fsys := realMigrations(t)
	for name := range fsys {
		if v, err := migrationNumber(name); err != nil || v > n {
			delete(fsys, name)
		}
	}
	return fsys
}

// The real Open upgrades a version 4 database and adds the attachments table.
func TestUpgradeV4AddsAttachments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV1(t, path)
	v4 := openFS(t, path, migrationsThrough(t, 4))
	if v := userVersion(t, v4.db); v != 4 {
		t.Fatalf("user_version = %d, want 4", v)
	}
	if tableExists(t, v4.db, "attachments") {
		t.Fatal("attachments exists at version 4")
	}
	want["project_notes"] = dumpTable(t, v4.db, "project_notes", "*")
	if err := v4.Close(); err != nil {
		t.Fatal(err)
	}

	s := openInternal(t, path)
	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	wantSameRows(t, s.db, want)
	wantSeededTasks(t, s)
	if !tableExists(t, s.db, "attachments") || len(dumpTable(t, s.db, "attachments", "*").rows) != 0 {
		t.Fatal("attachments is missing or not empty")
	}
	var n int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'attachments_task'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("index attachments_task count = %d, %v, want 1", n, err)
	}
	if got := backups(t, path, "v4-*"); len(got) != 1 {
		t.Fatalf("v4 backups = %v, want one", got)
	}

	// A seeded task takes an attachment, and DeleteTask removes it.
	a, err := s.AddAttachment(t.Context(), 1, "a.txt", []byte("hello"))
	if err != nil {
		t.Fatalf("AddAttachment on a seeded task: %v", err)
	}
	if _, data, err := s.GetAttachment(t.Context(), a.ID); err != nil || string(data) != "hello" {
		t.Fatalf("GetAttachment = %q, %v", data, err)
	}
	if err := s.DeleteTask(t.Context(), 1); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if got := dumpTable(t, s.db, "attachments", "id").rows; len(got) != 0 {
		t.Fatalf("attachments after DeleteTask = %v, want none", got)
	}
}

// seedV5 makes a version 5 database at path with raw SQL only. It returns the dump of the seeded database.
func seedV5(t *testing.T, path string) map[string]tableRows {
	t.Helper()
	seedV1(t, path)
	db := rawDB(t, path)
	var stmts []string
	for n := 2; n <= 5; n++ {
		files, err := fs.Glob(migrations, fmt.Sprintf("migrations/%04d_*.sql", n))
		if err != nil || len(files) != 1 {
			t.Fatalf("migration %d files = %v, %v", n, files, err)
		}
		body, err := fs.ReadFile(migrations, files[0])
		if err != nil {
			t.Fatal(err)
		}
		stmts = append(stmts, string(body))
	}
	stmts = append(stmts, "PRAGMA user_version = 5")
	for _, stmt := range stmts {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}
	want := dump(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return want
}

// epochPattern matches the epoch of the event log: 8 lowercase hex characters.
var epochPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// wantEventTables checks the events table, its indexes, and the one event_log row. It returns the epoch.
func wantEventTables(t *testing.T, db *sql.DB) string {
	t.Helper()
	for _, table := range []string{"events", "event_log"} {
		if !tableExists(t, db, table) {
			t.Fatalf("table %s is missing", table)
		}
	}
	if got := dumpTable(t, db, "events", "*"); len(got.rows) != 0 ||
		!slices.Equal(got.cols, []string{"seq", "tx_seq", "name", "created_at", "actor_kind", "actor_name", "task_id", "project_id", "prev_project_id", "data", "task_title"}) {
		t.Fatalf("events cols, rows = %v, %v", got.cols, got.rows)
	}
	for _, index := range []string{"events_task", "events_project", "events_prev_project", "events_created"} {
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'events' AND name = ?", index).Scan(&n); err != nil || n != 1 {
			t.Fatalf("index %s count = %d, %v, want 1", index, n, err)
		}
	}
	var id int
	var epoch string
	if err := db.QueryRowContext(t.Context(), "SELECT id, epoch FROM event_log").Scan(&id, &epoch); err != nil {
		t.Fatalf("read event_log: %v", err)
	}
	if id != 1 || !epochPattern.MatchString(epoch) {
		t.Fatalf("event_log row = %d, %q, want 1 and 8 hex characters", id, epoch)
	}
	if got := dumpTable(t, db, "event_log", "id").rows; len(got) != 1 {
		t.Fatalf("event_log rows = %v, want one", got)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO event_log (id, epoch) VALUES (2, 'x')"); err == nil {
		t.Fatal("insert of a second event_log row succeeded, want a CHECK error")
	}
	return epoch
}

// The real Open upgrades a version 5 database and adds the event tables.
func TestUpgradeV5AddsEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	want := seedV5(t, path)
	s := openInternal(t, path)

	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	wantSameRows(t, s.db, want)
	wantSeededTasks(t, s)
	wantEventTables(t, s.db)
	if got := backups(t, path, "v5-*"); len(got) != 1 {
		t.Fatalf("v5 backups = %v, want one", got)
	}
}

// A new database gets the event tables. Each database file gets its own epoch.
func TestNewDatabaseHasEventTables(t *testing.T) {
	a := openInternal(t, filepath.Join(t.TempDir(), "a.db"))
	b := openInternal(t, filepath.Join(t.TempDir(), "b.db"))
	if wantEventTables(t, a.db) == wantEventTables(t, b.db) {
		t.Fatal("two new databases have the same epoch")
	}
}

// DeleteTask removes the comments of the task through the foreign key cascade.
func TestDeleteTaskRemovesComments(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))
	ctx := t.Context()
	task, err := s.CreateTask(ctx, CreateTaskInput{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	task, err = s.AddComment(ctx, task.ID, CommentInput{Body: "top"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if _, err := s.AddComment(ctx, task.ID, CommentInput{Body: "reply", ParentID: task.Comments[0].ID}); err != nil {
		t.Fatalf("AddComment reply: %v", err)
	}
	if err := s.DeleteTask(ctx, task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}

	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM comments").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("comments after DeleteTask = %d, want 0", n)
	}
	next, err := s.CreateTask(ctx, CreateTaskInput{Title: "y"})
	if err != nil {
		t.Fatal(err)
	}
	if next.CommentCount != 0 || next.Comments == nil || len(next.Comments) != 0 {
		t.Fatalf("new task comments, count = %#v, %d, want empty and 0", next.Comments, next.CommentCount)
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	s := openInternal(t, path)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	db := rawDB(t, path)
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = "+strconv.Itoa(latestMigration(t)+1)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err == nil {
		s.Close()
		t.Fatal("Open on a newer schema succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "upgrade") {
		t.Fatalf("error %q does not tell the user to upgrade", err)
	}
}

func TestPragmasOnPooledConnections(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))

	// Hold several connections at once so the pool opens new ones.
	var conns []*sql.Conn
	for range 3 {
		c, err := s.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		var fk, busy int
		var mode string
		if err := c.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if err := c.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if err := c.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busy); err != nil {
			t.Fatal(err)
		}
		if fk != 1 || mode != "wal" || busy != 5000 {
			t.Fatalf("conn %d: foreign_keys=%d journal_mode=%q busy_timeout=%d, want 1, wal, 5000", i, fk, mode, busy)
		}
	}
	for _, c := range conns {
		c.Close()
	}
}

func TestTwoServicesShareFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	a := openInternal(t, path)
	b := openInternal(t, path)

	fromA, err := a.CreateTask(t.Context(), CreateTaskInput{Title: "from a"})
	if err != nil {
		t.Fatalf("a.CreateTask: %v", err)
	}
	fromB, err := b.CreateTask(t.Context(), CreateTaskInput{Title: "from b"})
	if err != nil {
		t.Fatalf("b.CreateTask: %v", err)
	}
	if got, err := b.GetTask(t.Context(), fromA.ID); err != nil || got.Title != "from a" {
		t.Fatalf("b reads a's task: %+v, %v", got, err)
	}
	if got, err := a.GetTask(t.Context(), fromB.ID); err != nil || got.Title != "from b" {
		t.Fatalf("a reads b's task: %+v, %v", got, err)
	}
	if fromB.Position != 1 {
		t.Fatalf("b's task position = %d, want 1", fromB.Position)
	}
}

// The real Open upgrades a version 6 database. Old event rows stay and get no task title.
func TestUpgradeV6AddsEventTaskTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	old := openFS(t, path, migrationsThrough(t, 6))
	if _, err := old.db.ExecContext(t.Context(), `INSERT INTO events
		(tx_seq, name, created_at, actor_kind, actor_name, task_id, data) VALUES (1, 'task.moved', ?, 'user', 'user', 3, '{}')`, seedTime); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openInternal(t, path)
	var seq, taskID int64
	var title sql.NullString
	if err := s.db.QueryRowContext(t.Context(), "SELECT seq, task_id, task_title FROM events").Scan(&seq, &taskID, &title); err != nil {
		t.Fatalf("read event: %v", err)
	}
	if seq != 1 || taskID != 3 || title.Valid {
		t.Fatalf("event = %d, %d, %v, want 1, 3, NULL", seq, taskID, title)
	}
}

// The real Open upgrades a version 7 database. Old tasks get an empty assignee_name.
func TestUpgradeV7AddsAssigneeName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	old := openFS(t, path, migrationsThrough(t, 7))
	if _, err := old.db.ExecContext(t.Context(), `INSERT INTO tasks
		(id, title, status, position, created_at, updated_at, assignee) VALUES (1, 'Seeded', 'todo', 0, ?, ?, 'agent')`,
		seedTime, seedTime); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openInternal(t, path)
	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	var name string
	if err := s.db.QueryRowContext(t.Context(), "SELECT assignee_name FROM tasks WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("read assignee_name: %v", err)
	}
	if name != "" {
		t.Fatalf("assignee_name = %q, want empty", name)
	}
	task, err := s.GetTask(t.Context(), 1)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if task.Assignee != AuthorAgent || task.AssigneeName != "" {
		t.Fatalf("assignee, assignee_name = %q, %q, want agent, empty", task.Assignee, task.AssigneeName)
	}
}

// The real Open upgrades a version 9 database. Old tasks have no role.
func TestUpgradeV9AddsRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	old := openFS(t, path, migrationsThrough(t, 9))
	if tableExists(t, old.db, "roles") {
		t.Fatal("roles exists at version 9")
	}
	if _, err := old.db.ExecContext(t.Context(), `INSERT INTO tasks
		(id, title, status, position, created_at, updated_at) VALUES (1, 'Seeded', 'todo', 0, ?, ?)`, seedTime, seedTime); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openInternal(t, path)
	if v := userVersion(t, s.db); v != latestMigration(t) {
		t.Fatalf("user_version = %d, want %d", v, latestMigration(t))
	}
	var roleID sql.NullInt64
	if err := s.db.QueryRowContext(t.Context(), "SELECT role_id FROM tasks WHERE id = 1").Scan(&roleID); err != nil {
		t.Fatalf("read role_id: %v", err)
	}
	if roleID.Valid {
		t.Fatalf("role_id = %d, want NULL", roleID.Int64)
	}
	task, err := s.GetTask(t.Context(), 1)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if task.Role != nil {
		t.Fatalf("role = %+v, want nil", task.Role)
	}
}

// A new role never gets the id of a deleted role.
func TestRoleIDNotReused(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))
	ctx := t.Context()
	first, err := s.SaveRole(ctx, RoleInput{Name: "QA"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRole(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := s.SaveRole(ctx, RoleInput{Name: "QA"})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID <= first.ID {
		t.Fatalf("new role id = %d, want above the deleted id %d", second.ID, first.ID)
	}
}
