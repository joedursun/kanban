package kanban_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S3 tests: integrity check, rolling copy and recover (plan 5.9, 5.10, 12.2, 12.19 to 12.21).

// copyStages are the hook stages of the rolling copy before the rename.
var copyStages = []string{"copy.checked", "copy.written", "copy.synced"}

func mustCopy(t *testing.T, s *kanban.Service) {
	t.Helper()
	ok, err := kanban.ForceCopy(t.Context(), s)
	if err != nil || !ok {
		t.Fatalf("ForceCopy = %v, %v, want true, nil", ok, err)
	}
}

func mustVerify(t *testing.T, s *kanban.Service) kanban.VerifyReport {
	t.Helper()
	rep, err := s.VerifyArchive(t.Context())
	if err != nil {
		t.Fatalf("VerifyArchive: %v", err)
	}
	return rep
}

// globArc returns the files in the archive folder of livePath whose names match pattern.
func globArc(t *testing.T, livePath, pattern string) []string {
	t.Helper()
	got, err := filepath.Glob(filepath.Join(filepath.Dir(arcFile(livePath)), pattern))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// wantNoTemp checks that no temp file of the copy or of recover stays.
func wantNoTemp(t *testing.T, livePath string) {
	t.Helper()
	if got := append(globArc(t, livePath, "archive-copy.db.tmp-*"), globArc(t, livePath, "archive.db.tmp-*")...); len(got) != 0 {
		t.Fatalf("temp files left: %v", got)
	}
}

// wantSameBytes checks that the file at path has the bytes want.
func wantSameBytes(t *testing.T, path string, want []byte, what string) {
	t.Helper()
	if got := readFile(t, path); !bytes.Equal(got, want) {
		t.Fatalf("%s: the bytes of %s changed (%d bytes, was %d)", what, filepath.Base(path), len(got), len(want))
	}
}

// openRO opens a SQLite file read only. The test closes it at the end.
func openRO(t *testing.T, path string) *sql.DB {
	t.Helper()
	if !fileExists(t, path) {
		t.Fatalf("%s does not exist", path)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// rowSums returns id and hex SHA-256 of each archived_tasks row of db, in id order.
func rowSums(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT id || ':' || hex(sha256) || ':' || length(doc) FROM archived_tasks ORDER BY id")
	if err != nil {
		t.Fatalf("read archived_tasks: %v", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// withRawArc runs fn on one raw connection to archive.db and closes it after.
func withRawArc(t *testing.T, livePath string, fn func(db *sql.DB)) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+arcFile(livePath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	fn(db)
}

func rawExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// junkIndexPage writes junk over the root page of the index archived_labels_name. The rows of all
// tables stay readable, and quick_check fails, so the state becomes damaged.
func junkIndexPage(t *testing.T, livePath string) {
	t.Helper()
	var root, size int64
	withRawArc(t, livePath, func(db *sql.DB) {
		checkpoint(t, db)
		root = queryInt(t, db, "SELECT rootpage FROM sqlite_master WHERE name = 'archived_labels_name'")
		size = queryInt(t, db, "PRAGMA page_size")
	})
	f, err := os.OpenFile(arcFile(livePath), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xa5}, int(size)), (root-1)*size); err != nil {
		t.Fatal(err)
	}
}

// staleIndex changes the schema text of the index archived_tasks_created, so its rows no longer
// match the table. quick_check passes and integrity_check fails. Open the archive with a new service after it.
func staleIndex(t *testing.T, livePath string) {
	t.Helper()
	withRawArc(t, livePath, func(db *sql.DB) {
		rawExec(t, db, "PRAGMA writable_schema = ON")
		rawExec(t, db, "UPDATE sqlite_master SET sql = 'CREATE INDEX archived_tasks_created ON archived_tasks(title)' WHERE name = 'archived_tasks_created'")
		rawExec(t, db, "PRAGMA writable_schema = OFF")
		checkpoint(t, db)
	})
}

// junkFTS writes random bytes over the segment blocks of the search index.
func junkFTS(t *testing.T, livePath string) {
	t.Helper()
	withRawArc(t, livePath, func(db *sql.DB) {
		rawExec(t, db, "UPDATE archive_fts_data SET block = randomblob(length(block)) WHERE id > 10")
	})
}

// setLease writes the copy lease of another process, taken at at.
func setLease(t *testing.T, s *kanban.Service, at time.Time) {
	t.Helper()
	if _, err := kanban.DB(s).ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES ('archive_copy_lease', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, stampOf(at)+"|99999"); err != nil {
		t.Fatal(err)
	}
}

// countStage returns a hook that counts the calls at stage into n.
func countStage(stage string, n *int) func(string) error {
	return func(got string) error {
		if got == stage {
			*n++
		}
		return nil
	}
}

func TestVerifyCleanArchive(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b"})
	mustArchive(t, e.s, a.ID, b.ID)
	// A crash left b in both files with equal content. The check runs the cleanup.
	insertLiveCopy(t, e.s, b, "", b.UpdatedAt)
	if fileExists(t, arcCopyFile(e.path)) {
		t.Fatal("precondition: a copy exists before VerifyArchive")
	}

	rep := mustVerify(t, e.s)
	if !slices.Equal(rep.Integrity, []string{"ok"}) || !rep.IndexOK || rep.IndexRebuilt || rep.BadRows == nil || len(rep.BadRows) != 0 {
		t.Fatalf("VerifyArchive = integrity %v, index ok %v, rebuilt %v, bad rows %v, want [ok], true, false, []",
			rep.Integrity, rep.IndexOK, rep.IndexRebuilt, rep.BadRows)
	}
	if !slices.Equal(rep.Settle.Removed, keysOf(b.ID)) || len(rep.Settle.Conflicts) != 0 {
		t.Fatalf("VerifyArchive settle = %+v, want removed %v", rep.Settle, keysOf(b.ID))
	}
	if rep.Status.State != kanban.ArchiveOK || rep.Status.CheckedAt == nil {
		t.Fatalf("VerifyArchive status = %+v, want state ok and checked_at set", rep.Status)
	}
	// 12.2: a clean check refreshes the rolling copy.
	if got, want := rowSums(t, openRO(t, arcCopyFile(e.path))), rowSums(t, rawArc(t, e.path)); !slices.Equal(got, want) || len(got) != 1 {
		t.Fatalf("copy rows = %v, want %v with one row", got, want)
	}
	wantNoTemp(t, e.path)
}

// A row that fails its SHA-256 is in bad_rows. The good rolling copy stays, because it may hold the good row.
func TestVerifyBadRowKeepsCopy(t *testing.T) {
	e := newArcEnv(t)
	good := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "good"})
	bad := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bad", Description: strings.Repeat("text ", 40)})
	mustArchive(t, e.s, good.ID, bad.ID)
	mustCopy(t, e.s)
	old := readFile(t, arcCopyFile(e.path))

	withRawArc(t, e.path, func(db *sql.DB) {
		var doc []byte
		if err := db.QueryRowContext(t.Context(), "SELECT doc FROM archived_tasks WHERE id = ?", bad.ID).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		doc[len(doc)/2] ^= 0xff
		rawExec(t, db, "UPDATE archived_tasks SET doc = ? WHERE id = ?", doc, bad.ID)
	})
	e.clk.Advance(7 * time.Hour)

	rep := mustVerify(t, e.s)
	if !slices.Equal(rep.BadRows, keysOf(bad.ID)) || !slices.Equal(rep.Integrity, []string{"ok"}) {
		t.Fatalf("VerifyArchive = bad rows %v, integrity %v, want %v, [ok]", rep.BadRows, rep.Integrity, keysOf(bad.ID))
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "VerifyArchive with a bad row")
	wantNoTemp(t, e.path)
}

// 12.2: VerifyArchive rebuilds a search index that does not match the rows.
func TestVerifyRebuildsIndex(t *testing.T) {
	damages := map[string]string{
		"all rows gone": "INSERT INTO archive_fts (archive_fts) VALUES ('delete-all')",
		"one row gone":  "DELETE FROM archive_fts WHERE rowid = ?",
	}
	for name, damage := range damages {
		t.Run(name, func(t *testing.T) {
			e := newArcEnv(t)
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "aardvark"})
			b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bonobo", Description: "capybara"})
			mustArchive(t, e.s, a.ID, b.ID)
			withRawArc(t, e.path, func(db *sql.DB) {
				args := []any{}
				if strings.Contains(damage, "?") {
					args = append(args, b.ID)
				}
				rawExec(t, db, damage, args...)
			})
			if got := ftsHits(t, e.path, "capybara"); len(got) != 0 {
				t.Fatalf("precondition: fts hits = %v after the damage", got)
			}

			rep := mustVerify(t, e.s)
			if !rep.IndexOK || !rep.IndexRebuilt {
				t.Fatalf("VerifyArchive = index ok %v, rebuilt %v, want true, true", rep.IndexOK, rep.IndexRebuilt)
			}
			// 12.34: after a good rebuild the check is clean, so the copy is refreshed.
			if got, want := rowSums(t, openRO(t, arcCopyFile(e.path))), rowSums(t, rawArc(t, e.path)); !slices.Equal(got, want) || len(got) != 2 {
				t.Fatalf("copy rows after the rebuild = %v, want %v", got, want)
			}
			for word, want := range map[string][]int64{"aardvark": {a.ID}, "bonobo": {b.ID}, "capybara": {b.ID}} {
				if got := ftsHits(t, e.path, word); !slices.Equal(got, want) {
					t.Fatalf("fts hits of %q after the rebuild = %v, want %v", word, got, want)
				}
			}
			again := mustVerify(t, e.s)
			if !again.IndexOK || again.IndexRebuilt || !slices.Equal(again.Integrity, []string{"ok"}) {
				t.Fatalf("second VerifyArchive = index ok %v, rebuilt %v, integrity %v, want true, false, [ok]",
					again.IndexOK, again.IndexRebuilt, again.Integrity)
			}
		})
	}
}

// 12.24: an index row with no archive row is found too, and the rebuild drops it.
func TestVerifyIndexExtraRow(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "aardvark"})
	mustArchive(t, e.s, a.ID)
	withRawArc(t, e.path, func(db *sql.DB) {
		rawExec(t, db, "INSERT INTO archive_fts (rowid, title, body) VALUES (?, 'ghostword', '')", a.ID+100)
	})
	rep := mustVerify(t, e.s)
	if !rep.IndexOK || !rep.IndexRebuilt {
		t.Fatalf("VerifyArchive = index ok %v, rebuilt %v, want true, true", rep.IndexOK, rep.IndexRebuilt)
	}
	if got := ftsHits(t, e.path, "ghostword"); len(got) != 0 {
		t.Fatalf("fts hits of the extra row after the rebuild = %v", got)
	}
	if got := ftsHits(t, e.path, "aardvark"); !slices.Equal(got, []int64{a.ID}) {
		t.Fatalf("fts hits after the rebuild = %v, want [%d]", got, a.ID)
	}
}

func TestCopyArchive(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustAttach(t, e.s, a.ID, "a.txt", attachedBytes)
	b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b"})
	mustArchive(t, e.s, a.ID, b.ID)
	e.clk.Advance(time.Minute)
	copyAt := e.clk.Now()
	mustCopy(t, e.s)

	if got, want := rowSums(t, openRO(t, arcCopyFile(e.path))), rowSums(t, rawArc(t, e.path)); !slices.Equal(got, want) || len(got) != 2 {
		t.Fatalf("copy rows = %v, want %v", got, want)
	}
	if n := queryInt(t, openRO(t, arcCopyFile(e.path)), "SELECT count(*) FROM archived_attachments WHERE task_id = ?", a.ID); n != 1 {
		t.Fatalf("copy attachments of %s = %d, want 1", a.Key, n)
	}
	if fi, err := os.Stat(arcCopyFile(e.path)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("copy mode = %v, %v, want 0600", fi, err)
	}
	wantNoTemp(t, e.path)
	if st := mustStatus(t, e.s); st.CopyAt == nil || !st.CopyAt.Equal(copyAt) {
		t.Fatalf("ArchiveStatus copy_at = %v, want %v", st.CopyAt, copyAt)
	}

	// Nothing changed: no copy.
	if ok, err := e.s.CopyArchive(ctx); ok || err != nil {
		t.Fatalf("CopyArchive with no change = %v, %v, want false, nil", ok, err)
	}
	// A change within 6 hours of the last copy: no copy yet.
	e.clk.Advance(time.Hour)
	c := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "c"})
	mustArchive(t, e.s, c.ID)
	if ok, err := e.s.CopyArchive(ctx); ok || err != nil {
		t.Fatalf("CopyArchive 1 h after the last copy = %v, %v, want false, nil", ok, err)
	}
	e.clk.Advance(6 * time.Hour)
	if ok, err := e.s.CopyArchive(ctx); !ok || err != nil {
		t.Fatalf("CopyArchive 7 h after the last copy with a change = %v, %v, want true, nil", ok, err)
	}
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 3 {
		t.Fatalf("copy rows = %v, want 3", got)
	}
}

// A failure at any step before the rename keeps the old copy byte for byte and leaves no temp file.
// The lease goes free, so the next copy runs at once.
func TestCopyFailureKeepsOldCopy(t *testing.T) {
	for _, stage := range copyStages {
		t.Run(stage, func(t *testing.T) {
			e := newArcEnv(t)
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			old := readFile(t, arcCopyFile(e.path))
			b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b"})
			mustArchive(t, e.s, b.ID)

			kanban.SetArchiveHook(e.s, failAt(stage))
			ok, err := kanban.ForceCopy(t.Context(), e.s)
			if ok || !errors.Is(err, errHook) {
				t.Fatalf("CopyArchive with a failure at %s = %v, %v, want false and the hook error", stage, ok, err)
			}
			wantSameBytes(t, arcCopyFile(e.path), old, "failure at "+stage)
			wantNoTemp(t, e.path)

			kanban.SetArchiveHook(e.s, nil)
			mustCopy(t, e.s)
			if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 2 {
				t.Fatalf("copy rows after the next copy = %v, want 2", got)
			}
		})
	}
}

// A temp file that fails its check never becomes the copy.
func TestCopyBadTempKeepsOldCopy(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	old := readFile(t, arcCopyFile(e.path))
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage != "copy.written" {
			return nil
		}
		tmps := globArc(t, e.path, "archive-copy.db.tmp-*")
		if len(tmps) != 1 {
			t.Errorf("temp files at copy.written = %v, want 1", tmps)
		}
		for _, tmp := range tmps {
			size := fileSize(t, tmp)
			if err := os.WriteFile(tmp, bytes.Repeat([]byte("junk page "), int(size/10)+1), 0o600); err != nil {
				return err
			}
		}
		return nil
	})
	ok, err := kanban.ForceCopy(t.Context(), e.s)
	if ok || err == nil {
		t.Fatalf("CopyArchive with a bad temp file = %v, %v, want false and an error", ok, err)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "bad temp file")
	wantNoTemp(t, e.path)
}

// 5.9 step 3: a damaged archive never replaces the copy, and the state becomes damaged.
// A problem of the search index only is not damage, and VerifyArchive repairs it (12.31).
func TestCopyOfDamagedArchiveKeepsOldCopy(t *testing.T) {
	cases := []struct {
		name      string
		damage    func(t *testing.T, e arcEnv) *kanban.Service // returns the service that copies
		indexOnly bool
	}{
		{"table and index differ", func(t *testing.T, e arcEnv) *kanban.Service {
			staleIndex(t, e.path)
			return e.open(t)
		}, false},
		{"search index blocks", func(t *testing.T, e arcEnv) *kanban.Service {
			junkFTS(t, e.path)
			return e.s
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newArcEnv(t)
			tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
			mustArchive(t, e.s, taskIDs(tasks)...)
			mustCopy(t, e.s)
			old := readFile(t, arcCopyFile(e.path))
			d := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "d"})
			mustArchive(t, e.s, d.ID)

			s := c.damage(t, e)
			ok, err := kanban.ForceCopy(t.Context(), s)
			if ok || err == nil {
				t.Fatalf("CopyArchive of a damaged archive = %v, %v, want false and an error", ok, err)
			}
			wantSameBytes(t, arcCopyFile(e.path), old, "copy of a damaged archive")
			wantNoTemp(t, e.path)
			v := e.open(t)
			e.clk.Advance(7 * time.Hour)
			if c.indexOnly {
				wantArcState(t, s, false, kanban.ArchiveOK)
				if rep := mustVerify(t, v); !rep.IndexRebuilt || !rep.IndexOK {
					t.Fatalf("VerifyArchive of a bad search index = %+v, want a rebuild", rep)
				}
				if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 4 {
					t.Fatalf("copy rows after the rebuild = %v, want 4", got)
				}
				return
			}
			wantArcState(t, s, false, kanban.ArchiveDamaged, "kanban archive recover")

			// VerifyArchive in another process does not refresh the copy either.
			if rep, err := v.VerifyArchive(t.Context()); err == nil && slices.Equal(rep.Integrity, []string{"ok"}) && rep.IndexOK {
				t.Fatalf("VerifyArchive of a damaged archive = %+v, want a failed check", rep)
			}
			wantSameBytes(t, arcCopyFile(e.path), old, "VerifyArchive of a damaged archive")
			wantNoTemp(t, e.path)
		})
	}
}

// 5.9 step 1: one process copies at a time. An expired lease is taken.
func TestCopyLease(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	b := e.open(t)
	var written int
	reached, release := pauseAt(t, e.s, "copy.checked")
	kanban.SetArchiveHook(b, countStage("copy.written", &written))
	first := make(chan error, 1)
	go func() {
		ok, err := kanban.ForceCopy(ctx, e.s)
		if err == nil && !ok {
			err = errors.New("CopyArchive = false")
		}
		first <- err
	}()
	waitFor(t, reached, "the first copy did not reach copy.checked")
	ok, err := kanban.ForceCopy(ctx, b)
	close(release)
	if ok || err != nil {
		t.Fatalf("CopyArchive while another process holds the lease = %v, %v, want false, nil", ok, err)
	}
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("first CopyArchive: %v", err)
		}
	case <-time.After(stepDeadline):
		t.Fatal("the first copy did not finish")
	}
	if written != 0 {
		t.Fatalf("the second process wrote %d copies, want 0", written)
	}
	if n := queryInt(t, kanban.DB(e.s), "SELECT count(*) FROM settings WHERE key = 'archive_copy_lease'"); n != 0 {
		t.Fatalf("lease rows after the copy = %d, want 0", n)
	}

	// A fresh lease of a third process blocks the copy. After 15 minutes it is expired.
	old := readFile(t, arcCopyFile(e.path))
	c := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "c"})
	mustArchive(t, e.s, c.ID)
	setLease(t, e.s, e.clk.Now())
	if ok, err := kanban.ForceCopy(ctx, b); ok || err != nil {
		t.Fatalf("CopyArchive with a fresh lease = %v, %v, want false, nil", ok, err)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "copy with a fresh lease of another process")
	e.clk.Advance(16 * time.Minute)
	if ok, err := kanban.ForceCopy(ctx, b); !ok || err != nil {
		t.Fatalf("CopyArchive with an expired lease = %v, %v, want true, nil", ok, err)
	}
	if written != 1 {
		t.Fatalf("copies of the second process = %d, want 1", written)
	}
}

// 12.4: the copy does not hold the live write lock.
func TestCopyDoesNotHoldLiveLock(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	reached, release := pauseAt(t, e.s, "copy.written")
	done := make(chan error, 1)
	go func() {
		_, err := kanban.ForceCopy(t.Context(), e.s)
		done <- err
	}()
	waitFor(t, reached, "the copy did not reach copy.written")
	other := e.open(t)
	created := make(chan error, 1)
	go func() {
		_, err := other.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "while the copy runs"})
		created <- err
	}()
	select {
	case err := <-created:
		close(release)
		if err != nil {
			t.Fatalf("CreateTask while the copy runs: %v", err)
		}
	case <-time.After(stepDeadline):
		close(release)
		t.Fatal("CreateTask waited for the copy")
	}
	if err := <-done; err != nil {
		t.Fatalf("CopyArchive: %v", err)
	}
}

// containsWord reports whether the file at path or its WAL holds word in raw bytes.
func containsWord(t *testing.T, path, word string) bool {
	t.Helper()
	for _, p := range []string{path, path + "-wal"} {
		if fileExists(t, p) && bytes.Contains(readFile(t, p), []byte(word)) {
			return true
		}
	}
	return false
}

// A deleted ticket is gone from archive.db and from the copy after the copy ran.
// With no StartArchive loop in the process, DeleteArchived copies inline.
func TestDeleteRemovesTicketFromCopy(t *testing.T) {
	e := newArcEnv(t)
	const word = "zyzzyvaword"
	gone := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "the " + word + " ticket", Description: "secret " + word})
	kept := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "kept"})
	mustArchive(t, e.s, gone.ID, kept.ID)
	mustCopy(t, e.s)
	if !containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("precondition: the copy does not hold the word")
	}

	e.clk.Advance(time.Minute)
	res, err := e.s.DeleteArchived(t.Context(), []int64{gone.ID})
	if err != nil {
		t.Fatalf("DeleteArchived: %v", err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(gone.ID))
	withRawArc(t, e.path, func(db *sql.DB) { checkpoint(t, db) })
	for _, path := range []string{arcFile(e.path), arcCopyFile(e.path)} {
		if containsWord(t, path, word) {
			t.Fatalf("%s holds the word of the deleted ticket", filepath.Base(path))
		}
	}
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 1 || !strings.HasPrefix(got[0], kept.Key[2:]+":") {
		t.Fatalf("copy rows = %v, want only %s", got, kept.Key)
	}
	wantNoTemp(t, e.path)
}

// 12.4: another process holds the lease at the delete. The delete does not fail, and the next run copies.
func TestDeleteCopyWaitsForLease(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	const word = "quokkaword"
	gone := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "the " + word + " ticket"})
	mustArchive(t, e.s, gone.ID)
	mustCopy(t, e.s)
	setLease(t, e.s, e.clk.Now())

	res, err := e.s.DeleteArchived(ctx, []int64{gone.ID})
	if err != nil {
		t.Fatalf("DeleteArchived while another process holds the lease: %v", err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(gone.ID))
	if !containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("the copy changed while another process held the lease")
	}
	if ok, err := e.s.CopyArchive(ctx); ok || err != nil {
		t.Fatalf("CopyArchive with a fresh lease = %v, %v, want false, nil", ok, err)
	}
	// The lease expires. The delete is still pending, so the copy runs, also within 6 hours of the last copy.
	e.clk.Advance(16 * time.Minute)
	if ok, err := e.s.CopyArchive(ctx); !ok || err != nil {
		t.Fatalf("CopyArchive after the lease expired = %v, %v, want true, nil", ok, err)
	}
	if containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("the copy still holds the deleted ticket")
	}
}

// A status that does not read gives an error, not state none or 0 tasks.
func TestArchiveStatusReadFailure(t *testing.T) {
	for _, archived := range []bool{false, true} {
		e := newArcEnv(t)
		if archived {
			mustArchive(t, e.s, taskIDs(mustCreateTitles(t, e.s, kanban.Done, "a"))...)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if st, err := e.s.ArchiveStatus(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("ArchiveStatus with a cancelled context, archived %t = %+v, %v, want context.Canceled", archived, st, err)
		}
	}
}

func TestArchiveStatus(t *testing.T) {
	e := newArcEnv(t)
	st := mustStatus(t, e.s)
	if st.State != kanban.ArchiveNone || st.Path != arcFile(e.path) || st.CopyPath != arcCopyFile(e.path) ||
		st.CopyAt != nil || st.Tasks != 0 || st.Conflicts == nil || len(st.Conflicts) != 0 || st.Message != "" {
		t.Fatalf("ArchiveStatus with no archive = %+v", st)
	}
	if fileExists(t, filepath.Dir(arcFile(e.path))) {
		t.Fatal("ArchiveStatus made the archive folder")
	}

	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
	mustArchive(t, e.s, taskIDs(tasks)...)
	copyAt := e.clk.Now()
	mustCopy(t, e.s)
	// c comes back from an old backup: a conflict.
	insertLiveCopy(t, e.s, tasks[2], "old", tasks[2].UpdatedAt.Add(-time.Hour))
	st = mustStatus(t, e.s)
	if st.State != kanban.ArchiveOK || st.Message != "" || st.Tasks != 3 || st.Bytes <= 0 ||
		st.CopyAt == nil || !st.CopyAt.Equal(copyAt) || !slices.Equal(st.Conflicts, keysOf(tasks[2].ID)) {
		t.Fatalf("ArchiveStatus = %+v, want ok, 3 tasks, copy at %v, conflict %s", st, copyAt, tasks[2].Key)
	}

	junkIndexPage(t, e.path)
	st = mustStatus(t, e.open(t))
	if st.State != kanban.ArchiveDamaged || !strings.Contains(st.Message, "kanban archive recover") {
		t.Fatalf("ArchiveStatus of a damaged archive = %+v", st)
	}
}

// 12.19: two board files in one directory. b takes the empty archive while a keeps its open handle.
// No write of a may change the archive of b.
func TestArchiveWriteChecksBinding(t *testing.T) {
	ops := map[string]func(a *kanban.Service, id int64) error{
		"SettleArchive": func(a *kanban.Service, _ int64) error { _, err := a.SettleArchive(t.Context()); return err },
		"ArchiveTasks": func(a *kanban.Service, id int64) error {
			res, err := a.ArchiveTasks(t.Context(), []int64{id})
			if err == nil && len(res.Keys) > 0 {
				err = errors.New("archived " + strings.Join(res.Keys, ","))
			}
			return err
		},
		"DeleteArchived": func(a *kanban.Service, id int64) error {
			res, err := a.DeleteArchived(t.Context(), []int64{id})
			if err == nil && len(res.Keys) > 0 {
				err = errors.New("deleted " + strings.Join(res.Keys, ","))
			}
			return err
		},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			clk := newClock()
			aPath, bPath := filepath.Join(dir, "a.db"), filepath.Join(dir, "b.db")
			a := openAt(t, aPath, kanban.WithClock(clk.Now))
			b := openAt(t, bPath, kanban.WithClock(clk.Now))
			if err := wantArcState(t, a, true, kanban.ArchiveOK); err != nil {
				t.Fatal(err)
			}
			if err := wantArcState(t, b, false, kanban.ArchiveOK); err != nil {
				t.Fatal(err)
			}
			// The same id, title and times in both boards, so only the binding tells them apart.
			x := mustCreate(t, a, kanban.CreateTaskInput{Title: "same"})
			y := mustCreate(t, b, kanban.CreateTaskInput{Title: "same", Description: "of b"})
			if x.ID != y.ID {
				t.Fatalf("precondition: ids %d and %d differ", x.ID, y.ID)
			}
			mustArchive(t, b, y.ID)
			row := wantArchived(t, bPath, y.ID, "same", "of b")

			err := op(a, x.ID)
			wantUnavailable(t, err)
			if again := wantArchived(t, bPath, y.ID, "same", "of b"); *again != *row {
				t.Fatalf("archive row of b = %+v, want %+v", again, row)
			}
			wantContent(t, a, x)
			wantArcState(t, a, false, kanban.ArchiveForeign)
			if err := wantArcState(t, b, false, kanban.ArchiveOK); err != nil {
				t.Fatalf("the owner board: %v", err)
			}
		})
	}
}

// damagedNames returns the database files that recover made from the damaged archive.db.
// Recover renames the -wal and -shm files with the same base name (5.10 step 3), so they are not listed.
func damagedNames(t *testing.T, livePath string) []string {
	t.Helper()
	return slices.DeleteFunc(globArc(t, livePath, "archive.db.damaged-*"), func(n string) bool {
		return strings.HasSuffix(n, "-wal") || strings.HasSuffix(n, "-shm")
	})
}

// 5.10: the rows of the copy, plus each row of the damaged file that the copy does not have and that reads clean.
func TestRecoverFromCopyAndSalvage(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	rich := seedRich(t, e.s, e.clk)
	plain := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "plain"})
	mustArchive(t, e.s, rich.task.ID, plain.ID)
	copyAt := e.clk.Now()
	mustCopy(t, e.s)

	e.clk.Advance(time.Hour)
	late := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late wombatword", Labels: []string{"bug"}})
	lateAtt := mustAttach(t, e.s, late.ID, "late.txt", attachedBytes)
	late = mustGet(t, e.s, late.ID)
	bad := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bad dodo"})
	mustArchive(t, e.s, late.ID, bad.ID)
	withRawArc(t, e.path, func(db *sql.DB) { rawExec(t, db, "UPDATE archived_tasks SET doc = x'00' WHERE id = ?", bad.ID) })

	// other holds a handle to the old file. It must open the new file after the recover.
	other := e.open(t)
	if err := wantArcState(t, other, false, kanban.ArchiveOK); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, e.path)
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	damaged := readFile(t, arcFile(e.path))
	// The live file came back from an old backup too, so only the archive knows the highest ids.
	if _, err := kanban.DB(s).ExecContext(ctx, "UPDATE sqlite_sequence SET seq = 0 WHERE name = 'tasks'"); err != nil {
		t.Fatal(err)
	}

	rep, err := s.RecoverArchive(ctx, false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if rep.FromCopy != 2 || !slices.Equal(rep.Salvaged, keysOf(late.ID)) || !slices.Equal(rep.Lost, keysOf(bad.ID)) {
		t.Fatalf("RecoverArchive = from copy %d, salvaged %v, lost %v, want 2, %v, %v", rep.FromCopy, rep.Salvaged, rep.Lost, keysOf(late.ID), keysOf(bad.ID))
	}
	// 12.21: the report says how old the copy is.
	if rep.CopyAt == nil || !rep.CopyAt.Equal(copyAt) {
		t.Fatalf("RecoverArchive copy_at = %v, want %v", rep.CopyAt, copyAt)
	}
	if names := damagedNames(t, e.path); len(names) != 1 || rep.MovedTo != names[0] {
		t.Fatalf("moved_to = %q, damaged files %v, want one file with that name", rep.MovedTo, names)
	}
	wantSameBytes(t, rep.MovedTo, damaged, "the kept damaged file")
	wantNoTemp(t, e.path)
	if err := wantArcState(t, s, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("state after recover: %v", err)
	}
	wantArchived(t, e.path, rich.task.ID, rich.task.Title, richDescription)
	wantArchived(t, e.path, plain.ID, "plain")
	wantArchived(t, e.path, late.ID, late.Title, "late.txt")
	if got := ftsHits(t, e.path, "wombatword"); !slices.Equal(got, []int64{late.ID}) {
		t.Fatalf("fts hits of the salvaged row = %v, want [%d]", got, late.ID)
	}
	if got := queryInt(t, rawArc(t, e.path), "SELECT seq FROM id_floor WHERE name = 'tasks'"); got < bad.ID {
		t.Fatalf("id_floor tasks = %d, want at least %d from the damaged file", got, bad.ID)
	}
	if next := mustCreate(t, s, kanban.CreateTaskInput{Title: "next"}); next.ID <= bad.ID {
		t.Fatalf("next task id = %d, want above %d", next.ID, bad.ID)
	}

	// The process with the old handle reads the new file.
	mustRestore(t, other, late.ID)
	wantContent(t, other, late)
	wantAttachment(t, other, lateAtt, attachedBytes)
	mustRestore(t, s, rich.task.ID)
	wantContent(t, s, rich.task)
	wantRichAttachments(t, s, rich)

	// Writes after the recover stay after all processes close.
	after := mustCreate(t, s, kanban.CreateTaskInput{Title: "after recover"})
	mustArchive(t, s, after.ID)
	for _, svc := range []*kanban.Service{s, other} {
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
	}
	fresh := e.open(t)
	if err := wantArcState(t, fresh, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("state after a new start: %v", err)
	}
	wantArchived(t, e.path, after.ID, "after recover")
	wantArchived(t, e.path, plain.ID, "plain")
	wantNotArchived(t, e.path, late.ID)
	wantContent(t, fresh, late)
}

func TestRecoverMissingArchive(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a", Description: "kept"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(arcFile(e.path) + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveMissing)
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if rep.MovedTo != "" || rep.FromCopy != 1 || len(rep.Salvaged) != 0 || len(rep.Lost) != 0 {
		t.Fatalf("RecoverArchive = %+v, want from copy 1 and nothing moved", rep)
	}
	wantArchived(t, e.path, a.ID, "a", "kept")
	mustRestore(t, s, a.ID)
	wantContent(t, s, a)
}

// 12.20: recover refuses when the archive needs no recover, so a good archive is never replaced.
func TestRecoverRefusesSoundArchive(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, e arcEnv) *kanban.Service
	}{
		{"none", func(t *testing.T, e arcEnv) *kanban.Service { return e.s }},
		{"ok", func(t *testing.T, e arcEnv) *kanban.Service {
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			return e.s
		}},
		{"too_new", func(t *testing.T, e arcEnv) *kanban.Service {
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			withRawArc(t, e.path, func(db *sql.DB) { rawExec(t, db, "PRAGMA user_version = 99") })
			return e.open(t)
		}},
		{"foreign", func(t *testing.T, e arcEnv) *kanban.Service {
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			return openAt(t, filepath.Join(filepath.Dir(e.path), "other.db"), kanban.WithClock(e.clk.Now))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newArcEnv(t)
			s := c.setup(t, e)
			var arcBytes, copyBytes []byte
			if fileExists(t, arcFile(e.path)) {
				withRawArc(t, e.path, func(db *sql.DB) { checkpoint(t, db) })
				arcBytes, copyBytes = readFile(t, arcFile(e.path)), readFile(t, arcCopyFile(e.path))
			}
			if _, err := s.RecoverArchive(t.Context(), false); err == nil {
				t.Fatal("RecoverArchive = nil error, want a refusal")
			}
			if _, err := s.RecoverArchive(t.Context(), true); err == nil {
				t.Fatal("RecoverArchive(empty) = nil error, want a refusal")
			}
			if arcBytes == nil {
				if fileExists(t, filepath.Dir(arcFile(e.path))) {
					t.Fatal("RecoverArchive with no archive made the archive folder")
				}
				return
			}
			wantSameBytes(t, arcFile(e.path), arcBytes, "refused recover")
			wantSameBytes(t, arcCopyFile(e.path), copyBytes, "refused recover")
			if names := damagedNames(t, e.path); len(names) != 0 {
				t.Fatalf("refused recover moved files: %v", names)
			}
			wantNoTemp(t, e.path)
		})
	}
}

// damagedEnv makes an archive with the rows a and b, a copy, then damages archive.db.
// It returns the env, a new service in state damaged, and the two tasks.
func damagedEnv(t *testing.T) (arcEnv, *kanban.Service, kanban.Task, kanban.Task) {
	t.Helper()
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b"})
	mustArchive(t, e.s, a.ID, b.ID)
	mustCopy(t, e.s)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, e.path)
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	return e, s, a, b
}

// 5.10 step 2: with no good copy, recover stops and moves nothing, unless the user asks for an empty archive.
func TestRecoverNeedsGoodCopy(t *testing.T) {
	copies := map[string]func(t *testing.T, path string){
		"missing": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
		"garbage": func(t *testing.T, path string) {
			if err := os.WriteFile(path, bytes.Repeat([]byte("not a database "), 600), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, spoil := range copies {
		t.Run(name, func(t *testing.T) {
			e, s, a, b := damagedEnv(t)
			spoil(t, arcCopyFile(e.path))
			damaged := readFile(t, arcFile(e.path))
			var copyBytes []byte
			if fileExists(t, arcCopyFile(e.path)) {
				copyBytes = readFile(t, arcCopyFile(e.path))
			}

			if _, err := s.RecoverArchive(t.Context(), false); err == nil {
				t.Fatal("RecoverArchive with no good copy = nil error")
			}
			wantSameBytes(t, arcFile(e.path), damaged, "recover with no good copy")
			if copyBytes != nil {
				wantSameBytes(t, arcCopyFile(e.path), copyBytes, "recover with no good copy")
			}
			if names := damagedNames(t, e.path); len(names) != 0 {
				t.Fatalf("recover with no good copy moved files: %v", names)
			}
			wantNoTemp(t, e.path)

			// --empty: a new archive, and the salvage still runs.
			rep, err := s.RecoverArchive(t.Context(), true)
			if err != nil {
				t.Fatalf("RecoverArchive(empty): %v", err)
			}
			if rep.FromCopy != 0 || !slices.Equal(rep.Salvaged, keysOf(a.ID, b.ID)) || len(rep.Lost) != 0 {
				t.Fatalf("RecoverArchive(empty) = %+v, want salvaged %v", rep, keysOf(a.ID, b.ID))
			}
			wantSameBytes(t, rep.MovedTo, damaged, "the kept damaged file")
			wantArchived(t, e.path, a.ID, "a")
			wantArchived(t, e.path, b.ID, "b")
		})
	}
}

// 12.20: a copy of another board is never used.
func TestRecoverRefusesForeignCopy(t *testing.T) {
	other := newArcEnv(t)
	x := mustCreate(t, other.s, kanban.CreateTaskInput{Title: "of the other board"})
	mustArchive(t, other.s, x.ID)
	mustCopy(t, other.s)

	e, s, _, _ := damagedEnv(t)
	if err := os.WriteFile(arcCopyFile(e.path), readFile(t, arcCopyFile(other.path)), 0o600); err != nil {
		t.Fatal(err)
	}
	damaged, copyBytes := readFile(t, arcFile(e.path)), readFile(t, arcCopyFile(e.path))
	if _, err := s.RecoverArchive(t.Context(), false); err == nil {
		t.Fatal("RecoverArchive with the copy of another board = nil error")
	}
	wantSameBytes(t, arcFile(e.path), damaged, "recover with a foreign copy")
	wantSameBytes(t, arcCopyFile(e.path), copyBytes, "recover with a foreign copy")
	if names := damagedNames(t, e.path); len(names) != 0 {
		t.Fatalf("recover with a foreign copy moved files: %v", names)
	}
}

// 12.20: the rows of a damaged file of another board never go into this archive. The id of x is
// not in the copy, so only the binding check keeps it out.
func TestRecoverSkipsForeignDamagedFile(t *testing.T) {
	other := newArcEnv(t)
	mustCreateTitles(t, other.s, kanban.Todo, "pad 1", "pad 2")
	x := mustCreate(t, other.s, kanban.CreateTaskInput{Title: "of the other board", Description: "foreignword"})
	mustArchive(t, other.s, x.ID)
	if err := other.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, other.path)
	foreign := readFile(t, arcFile(other.path))

	e, _, a, b := damagedEnv(t)
	if x.ID <= b.ID {
		t.Fatalf("precondition: id %d of the other board is in the copy", x.ID)
	}
	if err := os.WriteFile(arcFile(e.path), foreign, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(arcFile(e.path) + suffix)
	}
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	foreign = readFile(t, arcFile(e.path))

	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		wantSameBytes(t, arcFile(e.path), foreign, "refused recover")
		return
	}
	if len(rep.Salvaged) != 0 {
		t.Fatalf("salvaged %v from the file of another board", rep.Salvaged)
	}
	wantNotArchived(t, e.path, x.ID)
	wantArchived(t, e.path, a.ID, "a")
	if got := ftsHits(t, e.path, "foreignword"); len(got) != 0 {
		t.Fatalf("fts hits of a foreign row = %v", got)
	}
	wantSameBytes(t, rep.MovedTo, foreign, "the kept foreign file")
}

// 12.21: a copy from before a delete brings the deleted ticket back, and the report says how old the copy is.
func TestRecoverFromCopyOlderThanDelete(t *testing.T) {
	e := newArcEnv(t)
	gone := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "gone"})
	kept := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "kept"})
	mustArchive(t, e.s, gone.ID, kept.ID)
	copyAt := e.clk.Now()
	mustCopy(t, e.s)
	oldCopy := readFile(t, arcCopyFile(e.path))
	e.clk.Advance(time.Hour)
	if _, err := e.s.DeleteArchived(t.Context(), []int64{gone.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arcCopyFile(e.path), oldCopy, 0o600); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, e.path)

	s := e.open(t)
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if rep.FromCopy != 2 || rep.CopyAt == nil || !rep.CopyAt.Equal(copyAt) {
		t.Fatalf("RecoverArchive = from copy %d, copy_at %v, want 2, %v", rep.FromCopy, rep.CopyAt, copyAt)
	}
	wantArchived(t, e.path, gone.ID, "gone")
	wantArchived(t, e.path, kept.ID, "kept")
}

// R1: recover holds the live write lock. An archive in another process during recover loses nothing.
func TestArchiveDuringRecover(t *testing.T) {
	e, s, a, _ := damagedEnv(t)
	x := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Description: "kept"})
	b := e.open(t)
	reached, release := pauseAt(t, s, "recover.moved")
	done := make(chan error, 1)
	go func() {
		_, err := s.RecoverArchive(t.Context(), false)
		done <- err
	}()
	waitFor(t, reached, "recover did not reach recover.moved")
	ch := goBulk(func() (kanban.BulkResult, error) { return b.ArchiveTasks(t.Context(), []int64{x.ID}) })
	select {
	case out := <-ch:
		close(release)
		if out.err == nil {
			t.Fatalf("ArchiveTasks during recover = %+v, want a wait or an unavailable error", out.res)
		}
		wantCode(t, out.err, kanban.CodeUnavailable)
		ch = nil
	case <-time.After(blockWait):
		close(release)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RecoverArchive: %v", err)
		}
	case <-time.After(stepDeadline):
		t.Fatal("recover did not finish")
	}
	if ch != nil {
		out := recvBulk(t, ch, "ArchiveTasks did not finish")
		if out.err != nil {
			wantCode(t, out.err, kanban.CodeUnavailable)
		}
	}
	// x is live or in the new archive.db, never only in the damaged file.
	live := liveCount(t, s, x.ID) == 1
	arc := readArcRow(t, e.path, x.ID) != nil
	if live == arc {
		t.Fatalf("x live %v, in archive.db %v, want exactly one", live, arc)
	}
	if live {
		wantContent(t, s, x)
	}
	wantArchived(t, e.path, a.ID, "a")
}

// The child processes of TestRecoverWithOldHandleInOtherProcess read these.
const (
	holdModeEnv = "KANBAN_TEST_HOLD_MODE" // "hold" or "read"
	holdPathEnv = "KANBAN_TEST_HOLD_PATH"
	holdIDEnv   = "KANBAN_TEST_HOLD_ID"
)

// 12.35: another process holds a handle to archive.db over a recover and closes it after. The close
// must not remove the WAL file of the new archive.db, which holds commits that are not checkpointed.
// SQLite skips the checkpoint and the WAL delete at close when the file has moved.
func TestRecoverWithOldHandleInOtherProcess(t *testing.T) {
	switch os.Getenv(holdModeEnv) {
	case "hold":
		holdChild(t)
		return
	case "read":
		readChild(t)
		return
	}
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}

	child := exec.Command(os.Args[0], "-test.run=^TestRecoverWithOldHandleInOtherProcess$", "-test.count=1")
	child.Env = append(os.Environ(), holdModeEnv+"=hold", holdPathEnv+"="+e.path)
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { child.Process.Kill(); child.Wait() })
	out := bufio.NewScanner(stdout)
	if !out.Scan() || out.Text() != "ready" {
		t.Fatalf("child did not get ready: %q %v\n%s", out.Text(), out.Err(), stderr.String())
	}

	junkIndexPage(t, e.path)
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	if _, err := s.RecoverArchive(t.Context(), false); err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	// x is only in the WAL file of the new archive.db.
	x := mustCreate(t, s, kanban.CreateTaskInput{Title: "x only in the wal"})
	mustArchive(t, s, x.ID)
	wal, shm := arcFile(e.path)+"-wal", arcFile(e.path)+"-shm"
	if fileSize(t, wal) == 0 {
		t.Fatal("precondition: the WAL file of the new archive.db is empty")
	}
	walInfo, err := os.Stat(wal)
	if err != nil {
		t.Fatal(err)
	}
	shmInfo, err := os.Stat(shm)
	if err != nil {
		t.Fatal(err)
	}

	// The child closes its old handle and ends.
	if _, err := io.WriteString(stdin, "close\n"); err != nil {
		t.Fatal(err)
	}
	for out.Scan() {
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, stderr.String())
	}
	for _, f := range []struct {
		path string
		info os.FileInfo
	}{{wal, walInfo}, {shm, shmInfo}} {
		got, err := os.Stat(f.path)
		if err != nil || !os.SameFile(got, f.info) {
			t.Fatalf("%s after the old handle closed: %v, %v; want the same file", filepath.Base(f.path), got, err)
		}
	}

	// A third process reads x from the new archive.db while s still runs.
	reader := exec.Command(os.Args[0], "-test.run=^TestRecoverWithOldHandleInOtherProcess$", "-test.count=1", "-test.v")
	reader.Env = append(os.Environ(), holdModeEnv+"=read", holdPathEnv+"="+e.path, holdIDEnv+"="+strconv.FormatInt(x.ID, 10))
	got, err := reader.CombinedOutput()
	if err != nil || !strings.Contains(string(got), "rows of x: 1\n") {
		t.Fatalf("reader = %v, want rows of x: 1\n%s", err, got)
	}
	wantArchived(t, e.path, x.ID, x.Title)
	wantArchived(t, e.path, a.ID, "a")
}

// holdChild opens the archive, says ready, and closes the service when the parent writes a line.
func holdChild(t *testing.T) {
	s, err := kanban.Open(os.Getenv(holdPathEnv))
	if err != nil {
		t.Fatal(err)
	}
	if st, msg, err := kanban.OpenArchiveState(t.Context(), s, false); st != kanban.ArchiveOK {
		t.Fatalf("child archive state = %s, %s, %v", st, msg, err)
	}
	fmt.Println("ready")
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// readChild prints the number of archive rows of one id. It writes nothing.
func readChild(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+arcFile(os.Getenv(holdPathEnv))+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fmt.Printf("rows of x: %d\n", queryInt(t, db, "SELECT count(*) FROM archived_tasks WHERE id = ?", os.Getenv(holdIDEnv)))
}
