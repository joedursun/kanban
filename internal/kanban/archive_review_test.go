package kanban_test

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the tests of plan decisions 42 to 46: a WAL file with no archive.db, one snapshot for
// the row check, leftover recovering files, and the lost list.

// orphanWAL closes e.s, removes archive.db and its WAL and shm files, and puts back the WAL file
// that the archive had before the close. It returns the bytes of that WAL file.
func orphanWAL(t *testing.T, e arcEnv) []byte {
	t.Helper()
	wal := readFile(t, arcFile(e.path)+"-wal")
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(arcFile(e.path) + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(arcFile(e.path)+"-wal", wal, 0o600); err != nil {
		t.Fatal(err)
	}
	return wal
}

// loneWALEnv archives a and makes the copy. Then it archives b, c and late with an attachment, so
// these rows are only in the WAL file, and it removes archive.db. It returns a new service in state missing.
func loneWALEnv(t *testing.T) (e arcEnv, s *kanban.Service, early []kanban.Task, late kanban.Task) {
	t.Helper()
	e = newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	// The close moves the schema pages to archive.db, so the WAL file of the next run does not have them.
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	e.s = e.open(t)
	e.clk.Advance(time.Hour)
	more := mustCreateTitles(t, e.s, kanban.Done, "b", "c")
	late = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late", Description: "after the copy"})
	mustAttach(t, e.s, late.ID, "late.txt", attachedBytes)
	mustArchive(t, e.s, append(taskIDs(more), late.ID)...)
	orphanWAL(t, e)
	s = e.open(t)
	wantArcState(t, s, false, kanban.ArchiveMissing)
	return e, s, append([]kanban.Task{a}, more...), late
}

// wantKeptWAL checks that recover kept the WAL file with the bytes want under a damaged name, and that a note names it.
func wantKeptWAL(t *testing.T, e arcEnv, rep kanban.RecoverReport, want []byte) {
	t.Helper()
	kept := globArc(t, e.path, "archive.db.damaged-*-wal")
	if len(kept) != 1 {
		t.Fatalf("kept WAL files = %v, want one", kept)
	}
	wantSameBytes(t, kept[0], want, "the kept WAL file")
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, kept[0]) && strings.Contains(n, "after the last copy") }) {
		t.Fatalf("notes %q do not name %s", rep.Notes, kept[0])
	}
}

// 12.42: recover takes the rows of a WAL file with no archive.db and keeps the file.
func TestRecoverKeepsLoneWAL(t *testing.T) {
	e, s, early, late := loneWALEnv(t)
	wal := readFile(t, arcFile(e.path)+"-wal")
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if want := keysOf(early[1].ID, early[2].ID, late.ID); rep.FromCopy != 1 || !slices.Equal(rep.Salvaged, want) || len(rep.Lost) != 0 {
		t.Fatalf("RecoverArchive = from copy %d, salvaged %v, lost %v, want 1, %v, []", rep.FromCopy, rep.Salvaged, rep.Lost, want)
	}
	wantKeptWAL(t, e, rep, wal)
	wantRecovered(t, e, append(early, late)...)
	wantArchived(t, e.path, late.ID, late.Title, "after the copy", "late.txt")
}

// 12.42: a WAL file whose header does not match its frames gives no row. Recover keeps it and says why.
func TestRecoverUnreadableLoneWAL(t *testing.T) {
	e, s, early, _ := loneWALEnv(t)
	path := arcFile(e.path) + "-wal"
	wal := readFile(t, path)
	wal[16] ^= 0xff // salt 1 of the header
	if err := os.WriteFile(path, wal, 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if rep.FromCopy != 1 || len(rep.Salvaged) != 0 {
		t.Fatalf("RecoverArchive = from copy %d, salvaged %v, want 1, []", rep.FromCopy, rep.Salvaged)
	}
	wantKeptWAL(t, e, rep, wal)
	wantRecovered(t, e, early[0])
}

// 12.42: with no copy, a lone WAL file gives state missing, also with no live marker. Recover refuses,
// and --empty takes the rows of the WAL file.
func TestRecoverEmptyWithLoneWAL(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
	mustArchive(t, e.s, taskIDs(tasks)...)
	if fileExists(t, arcCopyFile(e.path)) {
		t.Fatal("precondition: a copy exists")
	}
	wal := orphanWAL(t, e)
	s := e.open(t)
	rawExec(t, kanban.DB(s), "DELETE FROM settings WHERE key = 'archive_created_at'")
	wantArcState(t, s, false, kanban.ArchiveMissing)

	if _, err := s.RecoverArchive(t.Context(), false); err == nil {
		t.Fatal("RecoverArchive with no copy = nil error")
	}
	wantSameBytes(t, arcFile(e.path)+"-wal", wal, "recover with no copy")
	rep, err := s.RecoverArchive(t.Context(), true)
	if err != nil {
		t.Fatalf("RecoverArchive(empty): %v", err)
	}
	if !slices.Equal(rep.Salvaged, keysOf(taskIDs(tasks)...)) {
		t.Fatalf("RecoverArchive(empty) salvaged %v, want %v", rep.Salvaged, keysOf(taskIDs(tasks)...))
	}
	wantKeptWAL(t, e, rep, wal)
	wantRecovered(t, e, tasks...)
}

// 12.44: a leftover shm file of a recovering set does not block the archive. A leftover WAL file is a
// recovering set, and one recover clears it.
func TestLeftoverRecoveringFiles(t *testing.T) {
	for _, suffix := range []string{"-shm", "-wal"} {
		t.Run(suffix, func(t *testing.T) {
			e := newArcEnv(t)
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			if err := os.WriteFile(arcFile(e.path)+".recovering-20260101T000000Z"+suffix, []byte("junk"), 0o600); err != nil {
				t.Fatal(err)
			}
			s := e.open(t)
			if suffix == "-shm" {
				if err := wantArcState(t, s, false, kanban.ArchiveOK); err != nil {
					t.Fatal(err)
				}
				return
			}
			wantArcState(t, s, false, kanban.ArchiveDamaged)
			if _, err := s.RecoverArchive(t.Context(), false); err != nil {
				t.Fatalf("RecoverArchive: %v", err)
			}
			wantRecovered(t, e, a)
			sets := globArc(t, e.path, "archive.db.damaged-*")
			if _, err := s.RecoverArchive(t.Context(), false); kanban.CodeOf(err) != kanban.CodeConflict {
				t.Fatalf("second RecoverArchive = %v, want a refusal", err)
			}
			if got := globArc(t, e.path, "archive.db.damaged-*"); !slices.Equal(got, sets) {
				t.Fatalf("damaged files after a refused recover = %v, want %v", got, sets)
			}
		})
	}
}

// 12.45: with an archive.db that is not a database, the lost list has no live ticket and no ticket of the copy.
func TestRecoverLostSkipsKnownTickets(t *testing.T) {
	e := newArcEnv(t)
	live := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "live"})
	copied := mustCreateTitles(t, e.s, kanban.Done, "a", "b")
	mustArchive(t, e.s, taskIDs(copied)...)
	mustCopy(t, e.s)
	late := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late"})
	mustArchive(t, e.s, late.ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arcFile(e.path), []byte(strings.Repeat("not a database ", 600)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(arcFile(e.path) + suffix)
	}
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if rep.FromCopy != 2 || !slices.Equal(rep.Lost, keysOf(late.ID)) {
		t.Fatalf("RecoverArchive = from copy %d, lost %v, want 2, %v", rep.FromCopy, rep.Lost, keysOf(late.ID))
	}
	wantContent(t, s, live)
}

// 12.43: the row check reads one snapshot. A delete in another process during the check is not damage.
func TestVerifyReadsOneSnapshot(t *testing.T) {
	e := newArcEnv(t)
	x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustAttach(t, e.s, x.ID, "x.txt", attachedBytes)
	mustArchive(t, e.s, x.ID)
	other := e.open(t)
	fired := false
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage == "check.row" && !fired {
			fired = true
			if _, err := other.DeleteArchived(t.Context(), []int64{x.ID}); err != nil {
				t.Errorf("DeleteArchived during the check: %v", err)
			}
		}
		return nil
	})
	rep := mustVerify(t, e.s)
	if !fired || len(rep.BadRows) != 0 || rep.Status.State != kanban.ArchiveOK {
		t.Fatalf("VerifyArchive = hook ran %v, bad rows %v, state %s, want true, [], ok", fired, rep.BadRows, rep.Status.State)
	}
}

// 12.43: a file that failed the full check is checked again by VerifyArchive and by the archive loop.
// The state goes back to ok when the check passes.
func TestCheckAgainClearsDamage(t *testing.T) {
	for _, via := range []string{"verify", "loop"} {
		t.Run(via, func(t *testing.T) {
			e := newArcEnv(t)
			x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: strings.Repeat("text ", 40)})
			mustArchive(t, e.s, x.ID)
			var doc []byte
			withRawArc(t, e.path, func(db *sql.DB) {
				if err := db.QueryRowContext(t.Context(), "SELECT doc FROM archived_tasks WHERE id = ?", x.ID).Scan(&doc); err != nil {
					t.Fatal(err)
				}
				bad := slices.Clone(doc)
				bad[len(bad)/2] ^= 0xff
				rawExec(t, db, "UPDATE archived_tasks SET doc = ? WHERE id = ?", bad, x.ID)
			})
			if rep := mustVerify(t, e.s); !slices.Equal(rep.BadRows, keysOf(x.ID)) {
				t.Fatalf("VerifyArchive bad rows = %v, want %v", rep.BadRows, keysOf(x.ID))
			}
			wantArcState(t, e.s, false, kanban.ArchiveDamaged)
			withRawArc(t, e.path, func(db *sql.DB) { rawExec(t, db, "UPDATE archived_tasks SET doc = ? WHERE id = ?", doc, x.ID) })

			if via == "verify" {
				if rep := mustVerify(t, e.s); len(rep.BadRows) != 0 || rep.Status.State != kanban.ArchiveOK {
					t.Fatalf("VerifyArchive after the fix = bad rows %v, state %s, want [], ok", rep.BadRows, rep.Status.State)
				}
				return
			}
			startArcLoop(t, e.s, nil).wait(t)
			if st := e.s.ArchiveStatus(t.Context()); st.State != kanban.ArchiveOK {
				t.Fatalf("state after a loop run = %s (%s), want ok", st.State, st.Message)
			}
		})
	}
}

// 12.30: auto-archive checks the status under the lock. A task restored long ago and moved out of
// Done passes the clock check, so only the status check keeps it on the board.
func TestAutoArchiveChecksStatus(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done})
	mustArchive(t, e.s, task.ID)
	mustRestore(t, e.s, task.ID)
	e.clk.Advance(15 * day)
	fired := false
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage == "auto.selected" && !fired {
			fired = true
			mustMove(t, e.s, task.ID, kanban.MoveInput{Status: kanban.InProgress})
		}
		return nil
	})
	if n, err := e.s.AutoArchive(t.Context()); err != nil || n != 0 || !fired {
		t.Fatalf("AutoArchive = %d, %v, hook ran %v, want 0, nil, true", n, err, fired)
	}
	if got := mustGet(t, e.s, task.ID); got.Status != kanban.InProgress {
		t.Fatalf("status = %s, want in_progress", got.Status)
	}
	wantNotArchived(t, e.path, task.ID)
}

// 12.48: a query has at most 500 characters.
func TestSearchQueryLength(t *testing.T) {
	e := newArcEnv(t)
	mustSearch(t, e.s, kanban.ArchiveFilter{Query: strings.Repeat("é", 500)})
	_, err := e.s.SearchArchive(t.Context(), kanban.ArchiveFilter{Query: strings.Repeat("é", 501)})
	wantInvalidField(t, err, "q")
	wantMessage(t, err, "query")
}

// 12.48: the index ignores accents, and so does the snippet.
func TestSearchMatchAccents(t *testing.T) {
	e := newArcEnv(t)
	x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: "Lunch at the Café Müller.\nSee the CAFÉ menu."})
	mustArchive(t, e.s, x.ID)
	for q, hit := range map[string]string{"cafe": "Café", "müller": "Müller", "MULLER": "Müller", "CAFÉ": "Café"} {
		p := mustSearch(t, e.s, kanban.ArchiveFilter{Query: q})
		if len(p.Tasks) != 1 || p.Tasks[0].Match == nil || p.Tasks[0].Match.Hit != hit {
			t.Fatalf("search %q = %+v, want one row with the hit %q", q, p.Tasks, hit)
		}
	}
}
