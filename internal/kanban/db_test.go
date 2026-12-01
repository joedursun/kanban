package kanban

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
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

// latestMigration returns the highest NNNN prefix in migrations/.
func latestMigration(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^(\d{4})_.+\.sql$`)
	latest := 0
	for _, e := range entries {
		if m := re.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			latest = max(latest, n)
		}
	}
	if latest == 0 {
		t.Fatal("no migration files found")
	}
	return latest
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
