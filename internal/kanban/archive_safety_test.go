package kanban_test

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the tests of plan decisions 28 to 35: recover order, salvage, checks under the
// live lock, one meaning of damaged, errors that are not damage, and the pending-delete mark.

// recoverStages are the hook stages of recover, in order. The swap starts after "recover.built".
var recoverStages = []string{"recover.built", "recover.linked", "recover.unlinked", "recover.moved", "recover.renamed"}

// rawFile opens the SQLite file at path with one connection, checkpoints it, and closes it after fn.
func rawFile(t *testing.T, path string, fn func(db *sql.DB)) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if queryText(t, db, "PRAGMA journal_mode") == "wal" {
		checkpoint(t, db)
	}
	fn(db)
}

// junkPage writes junk over page n of the SQLite file at path.
func junkPage(t *testing.T, path string, n, size int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(slices.Repeat([]byte{0xa5}, int(size)), (n-1)*size); err != nil {
		t.Fatal(err)
	}
}

// junkRoot writes junk over the root page of the table or index name in the SQLite file at path.
func junkRoot(t *testing.T, path, name string) {
	t.Helper()
	var root, size int64
	rawFile(t, path, func(db *sql.DB) {
		root = queryInt(t, db, "SELECT rootpage FROM sqlite_master WHERE name = ?", name)
		size = queryInt(t, db, "PRAGMA page_size")
	})
	junkPage(t, path, root, size)
}

// tableLeaves returns the child pages of the root page of a rowid table, in rowid order, and the page size.
func tableLeaves(t *testing.T, path, table string) ([]int64, int64) {
	t.Helper()
	var root, size int64
	rawFile(t, path, func(db *sql.DB) {
		root = queryInt(t, db, "SELECT rootpage FROM sqlite_master WHERE name = ?", table)
		size = queryInt(t, db, "PRAGMA page_size")
	})
	page := readFile(t, path)[(root-1)*size : root*size]
	if page[0] != 0x05 {
		t.Fatalf("root page of %s has type %#x, want an interior page", table, page[0])
	}
	cells := int(binary.BigEndian.Uint16(page[3:5]))
	var out []int64
	for i := range cells {
		off := binary.BigEndian.Uint16(page[12+2*i:])
		out = append(out, int64(binary.BigEndian.Uint32(page[off:])))
	}
	return append(out, int64(binary.BigEndian.Uint32(page[8:12]))), size
}

// lateEnv archives a and b, makes the copy, then archives late with an attachment. It damages
// archive.db and returns a new service in state damaged.
func lateEnv(t *testing.T) (e arcEnv, s *kanban.Service, early []kanban.Task, late kanban.Task) {
	t.Helper()
	e = newArcEnv(t)
	early = mustCreateTitles(t, e.s, kanban.Done, "a", "b")
	mustArchive(t, e.s, taskIDs(early)...)
	mustCopy(t, e.s)
	e.clk.Advance(time.Hour)
	late = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late", Description: "after the copy"})
	mustAttach(t, e.s, late.ID, "late.txt", attachedBytes)
	mustArchive(t, e.s, late.ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, e.path)
	s = e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)
	return e, s, early, late
}

// wantRecovered checks the end of a recover: a new process finds state ok, each task is in
// archive.db, and no temp file and no recovering file stays.
func wantRecovered(t *testing.T, e arcEnv, tasks ...kanban.Task) {
	t.Helper()
	if err := wantArcState(t, e.open(t), false, kanban.ArchiveOK); err != nil {
		t.Fatalf("state after recover: %v", err)
	}
	for _, task := range tasks {
		wantArchived(t, e.path, task.ID, task.Title)
	}
	wantNoTemp(t, e.path)
	if got := globArc(t, e.path, "archive.db.recovering-*"); len(got) != 0 {
		t.Fatalf("recovering files left: %v", got)
	}
}

// recoverAgain runs recover in a new process. A refusal is allowed when the first recover finished the swap.
func recoverAgain(t *testing.T, e arcEnv) {
	t.Helper()
	if _, err := e.open(t).RecoverArchive(t.Context(), false); err != nil && kanban.CodeOf(err) != kanban.CodeConflict {
		t.Fatalf("second RecoverArchive: %v", err)
	}
}

// recoverEnvs are the starts of the recover step tests: a damaged archive.db, and a WAL file with no archive.db (12.42).
var recoverEnvs = map[string]func(t *testing.T) (arcEnv, *kanban.Service, []kanban.Task, kanban.Task){
	"damaged": lateEnv, "lone WAL": loneWALEnv,
}

// 12.28: an error or a cancel at any step of recover loses no row. Before the swap nothing changes on disk.
// A second recover finishes the work. A cancel after the swap does not stop recover (12.46).
func TestRecoverFailureAtEachStep(t *testing.T) {
	for env, start := range recoverEnvs {
		for _, stage := range recoverStages {
			for _, mode := range []string{"error", "cancel"} {
				t.Run(env+"/"+stage+"/"+mode, func(t *testing.T) {
					recoverFailure(t, start, stage, mode)
				})
			}
		}
	}
}

// recoverFailure runs one case of TestRecoverFailureAtEachStep.
func recoverFailure(t *testing.T, start func(t *testing.T) (arcEnv, *kanban.Service, []kanban.Task, kanban.Task), stage, mode string) {
	e, s, early, late := start(t)
	keyFile := arcFile(e.path)
	if !fileExists(t, keyFile) {
		keyFile += "-wal"
	}
	damaged := readFile(t, keyFile)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fired := false
	kanban.SetArchiveHook(s, func(got string) error {
		if got != stage {
			return nil
		}
		fired = true
		if mode == "cancel" {
			cancel()
			return nil
		}
		return errHook
	})
	rep, err := s.RecoverArchive(ctx, false)
	if !fired {
		t.Fatalf("the hook at %s did not run (err %v)", stage, err)
	}
	if mode == "error" && !errors.Is(err, errHook) {
		t.Fatalf("RecoverArchive with an error at %s = %v, want the hook error", stage, err)
	}
	if mode == "cancel" && stage != "recover.built" && (err != nil || !slices.Contains(rep.Salvaged, late.Key)) {
		t.Fatalf("RecoverArchive with a cancel at %s = salvaged %v, %v, want %s and no error", stage, rep.Salvaged, err, late.Key)
	}
	if stage == "recover.built" {
		wantSameBytes(t, keyFile, damaged, mode+" before the swap")
		if got := append(damagedNames(t, e.path), globArc(t, e.path, "archive.db.recovering-*")...); len(got) != 0 {
			t.Fatalf("%s before the swap made files: %v", mode, got)
		}
		wantNoTemp(t, e.path)
	}
	recoverAgain(t, e)
	wantRecovered(t, e, append(early, late)...)
	wantArchived(t, e.path, late.ID, late.Title, "after the copy", "late.txt")
}

const (
	recoverStageEnv = "KANBAN_TEST_RECOVER_STAGE"
	recoverPathEnv  = "KANBAN_TEST_RECOVER_PATH"
)

// 12.28: a process that ends at any step of recover loses no row. The next recover finishes the work.
func TestRecoverCrashInSubprocess(t *testing.T) {
	if stage := os.Getenv(recoverStageEnv); stage != "" {
		s, err := kanban.Open(os.Getenv(recoverPathEnv))
		if err != nil {
			t.Fatal(err)
		}
		kanban.SetArchiveHook(s, func(got string) error {
			if got == stage {
				os.Exit(crashExit)
			}
			return nil
		})
		_, err = s.RecoverArchive(t.Context(), false)
		t.Fatalf("RecoverArchive returned %v before stage %s", err, stage)
	}
	for env, start := range recoverEnvs {
		for _, stage := range recoverStages {
			t.Run(env+"/"+stage, func(t *testing.T) {
				e, s, early, late := start(t)
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestRecoverCrashInSubprocess$", "-test.count=1")
				cmd.Env = append(os.Environ(), recoverStageEnv+"="+stage, recoverPathEnv+"="+e.path)
				out, err := cmd.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
					t.Fatalf("child = %v, want exit code %d\n%s", err, crashExit, out)
				}
				recoverAgain(t, e)
				wantRecovered(t, e, append(early, late)...)
				wantArchived(t, e.path, late.ID, late.Title, "after the copy", "late.txt")
			})
		}
	}
}

// 12.29: archive_meta of the damaged file does not read. Its rows still come back, and the report says why.
func TestRecoverUnreadableMeta(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	late := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late"})
	mustArchive(t, e.s, late.ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkRoot(t, arcFile(e.path), "archive_meta")
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)

	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if !slices.Equal(rep.Salvaged, keysOf(late.ID)) || !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, "archive_meta") }) {
		t.Fatalf("RecoverArchive = salvaged %v, notes %q, want %v and a note about archive_meta", rep.Salvaged, rep.Notes, keysOf(late.ID))
	}
	wantRecovered(t, e, a, late)
}

// 12.29: a bad page ends the id list early. Recover probes each id after it, so the rows of the
// other pages come back, and each id of the bad page is lost.
func TestRecoverProbesAfterBadPage(t *testing.T) {
	e := newArcEnv(t)
	first := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "first"})
	mustArchive(t, e.s, first.ID)
	mustCopy(t, e.s)
	titles := make([]string, 60)
	for i := range titles {
		titles[i] = fmt.Sprintf("task %02d", i)
	}
	tasks := mustCreateTitles(t, e.s, kanban.Done, titles...)
	mustArchive(t, e.s, taskIDs(tasks)...)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	leaves, size := tableLeaves(t, arcFile(e.path), "archived_tasks")
	if len(leaves) < 3 {
		t.Fatalf("precondition: archived_tasks has %d leaf pages, want 3 or more", len(leaves))
	}
	junkPage(t, arcFile(e.path), leaves[1], size)
	s := e.open(t)
	wantArcState(t, s, false, kanban.ArchiveDamaged)

	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	last := tasks[len(tasks)-1]
	if !slices.Contains(rep.Salvaged, last.Key) || len(rep.Lost) == 0 || len(rep.Notes) == 0 {
		t.Fatalf("RecoverArchive = salvaged %v, lost %v, notes %q, want %s salvaged, lost keys and a note", rep.Salvaged, rep.Lost, rep.Notes, last.Key)
	}
	for _, task := range tasks {
		if slices.Contains(rep.Salvaged, task.Key) == slices.Contains(rep.Lost, task.Key) {
			t.Fatalf("%s: salvaged %v, lost %v, want it in exactly one", task.Key, rep.Salvaged, rep.Lost)
		}
	}
	wantArchived(t, e.path, last.ID, last.Title)
	wantArchived(t, e.path, first.ID, "first")
}

// 12.30: a task that leaves Done or gets a new period between the select and the live lock stays on the board.
func TestAutoArchiveChecksUnderLock(t *testing.T) {
	moves := map[string][]kanban.Status{
		"moved out":          {kanban.InProgress},
		"moved out and back": {kanban.InProgress, kanban.Done},
	}
	for name, steps := range moves {
		t.Run(name, func(t *testing.T) {
			e := newArcEnv(t)
			task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done})
			e.clk.Advance(15 * day)
			fired := false
			kanban.SetArchiveHook(e.s, func(stage string) error {
				if stage == "auto.selected" && !fired {
					fired = true
					for _, st := range steps {
						mustMove(t, e.s, task.ID, kanban.MoveInput{Status: st})
					}
				}
				return nil
			})
			n, err := e.s.AutoArchive(t.Context())
			if err != nil || n != 0 || !fired {
				t.Fatalf("AutoArchive = %d, %v, hook ran %v, want 0, nil, true", n, err, fired)
			}
			if got := mustGet(t, e.s, task.ID); got.Status != steps[len(steps)-1] {
				t.Fatalf("status = %s, want %s", got.Status, steps[len(steps)-1])
			}
			wantNotArchived(t, e.path, task.ID)
		})
	}
}

// 12.30: ArchiveTasks with only skips a task whose status is not in only.
func TestArchiveTasksOnly(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "moved", "stays done")
	mustMove(t, e.s, tasks[0].ID, kanban.MoveInput{Status: kanban.InProgress})
	res, err := e.s.ArchiveTasks(t.Context(), taskIDs(tasks), kanban.Done)
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "ArchiveTasks", res, keysOf(tasks[1].ID), tasks[0].Key+" conflict")
	if got := mustGet(t, e.s, tasks[0].ID); got.Status != kanban.InProgress {
		t.Fatalf("status of the moved task = %s, want in_progress", got.Status)
	}
	wantNotArchived(t, e.path, tasks[0].ID)
}

// staleEnv archives a and b, makes the copy, archives c, then breaks an index so that quick_check
// passes and integrity_check fails.
func staleEnv(t *testing.T) (arcEnv, []kanban.Task) {
	t.Helper()
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
	mustArchive(t, e.s, tasks[0].ID, tasks[1].ID)
	mustCopy(t, e.s)
	e.clk.Advance(time.Hour)
	mustArchive(t, e.s, tasks[2].ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	staleIndex(t, e.path)
	return e, tasks
}

// 12.31: copy, status, verify and recover agree about an archive that only integrity_check finds
// damaged. The state does not go back to ok after the retry time.
func TestIntegrityDamageAgrees(t *testing.T) {
	e, tasks := staleEnv(t)
	s := e.open(t)
	old := readFile(t, arcCopyFile(e.path))
	if ok, err := kanban.ForceCopy(t.Context(), s); ok || err == nil {
		t.Fatalf("CopyArchive = %v, %v, want false and an error", ok, err)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "copy of a damaged archive")
	wantStatus := func(what string) {
		t.Helper()
		if st := mustStatus(t, s); st.State != kanban.ArchiveDamaged || !strings.Contains(st.Message, "kanban archive recover") {
			t.Fatalf("ArchiveStatus %s = %s, %q, want damaged", what, st.State, st.Message)
		}
	}
	wantStatus("after the copy")
	kanban.ExpireArchiveState(s)
	wantStatus("after the retry time")
	if rep, _ := s.VerifyArchive(t.Context()); rep.Status.State != kanban.ArchiveDamaged {
		t.Fatalf("VerifyArchive status = %+v, want damaged", rep.Status)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "verify of a damaged archive")
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	if !slices.Equal(rep.Salvaged, keysOf(tasks[2].ID)) {
		t.Fatalf("RecoverArchive salvaged %v, want %v", rep.Salvaged, keysOf(tasks[2].ID))
	}
	wantRecovered(t, e, tasks...)
	if v := mustVerify(t, e.open(t)); !slices.Equal(v.Integrity, []string{"ok"}) || !v.IndexOK || len(v.BadRows) != 0 {
		t.Fatalf("VerifyArchive after recover = %+v", v)
	}
}

// 12.31: recover in a process that found the archive ok runs the full check, and goes on when it fails.
func TestRecoverRunsFullCheck(t *testing.T) {
	e, tasks := staleEnv(t)
	s := e.open(t)
	if err := wantArcState(t, s, false, kanban.ArchiveOK); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoverArchive(t.Context(), false); err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	wantRecovered(t, e, tasks...)
}

// 12.31: random bytes in one doc. The copy keeps the good version, and recover brings it back.
func TestBadDocKeepsGoodCopy(t *testing.T) {
	e := newArcEnv(t)
	x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: "the good version"})
	mustArchive(t, e.s, x.ID)
	mustCopy(t, e.s)
	old := readFile(t, arcCopyFile(e.path))
	withRawArc(t, e.path, func(db *sql.DB) {
		rawExec(t, db, "UPDATE archived_tasks SET doc = randomblob(length(doc)) WHERE id = ?", x.ID)
	})
	if ok, err := kanban.ForceCopy(t.Context(), e.s); ok || err == nil {
		t.Fatalf("CopyArchive with a bad doc = %v, %v, want false and an error", ok, err)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "copy with a bad doc")
	if _, err := e.s.RecoverArchive(t.Context(), false); err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	wantArchived(t, e.path, x.ID, "x", "the good version")
	mustRestore(t, e.s, x.ID)
	wantContent(t, e.s, x)
}

// wantPlainError checks that err is an error that does not name recover, and that the state is not damaged.
// The status read can fail for the same cause. Then its error must not name recover.
func wantPlainError(t *testing.T, s *kanban.Service, err error, what string) {
	t.Helper()
	if err == nil || strings.Contains(err.Error(), "recover") {
		t.Fatalf("%s = %v, want an error that does not name recover", what, err)
	}
	st, stErr := s.ArchiveStatus(t.Context())
	if stErr != nil && strings.Contains(stErr.Error(), "recover") {
		t.Fatalf("%s: ArchiveStatus error = %v, want an error that does not name recover", what, stErr)
	}
	if st.State == kanban.ArchiveDamaged || strings.Contains(st.Message, "recover") {
		t.Fatalf("%s: status %s, %q, want not damaged", what, st.State, st.Message)
	}
}

// 12.32: a WAL file that the process cannot write is not damage.
func TestReadOnlyWALIsNotDamage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	wal := arcFile(e.path) + "-wal"
	if fileSize(t, wal) == 0 {
		t.Fatal("precondition: the WAL file is empty")
	}
	if err := os.Chmod(wal, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(wal, 0o600) })
	s := e.open(t)
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b"})
	_, err := s.ArchiveTasks(t.Context(), []int64{b.ID})
	wantPlainError(t, s, err, "ArchiveTasks with a read-only WAL file")
	wantContent(t, s, b)
}

// 12.32: a full disk is not damage, also when it stops the first migration.
func TestFullDiskIsNotDamage(t *testing.T) {
	t.Run("new archive", func(t *testing.T) {
		e := newArcEnv(t)
		a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
		kanban.SetArchivePragmas(e.s, "&_pragma=max_page_count(2)")
		_, err := e.s.ArchiveTasks(t.Context(), []int64{a.ID})
		wantPlainError(t, e.s, err, "ArchiveTasks on a full disk")
		wantContent(t, e.s, a)
		kanban.SetArchivePragmas(e.s, "")
		kanban.ExpireArchiveState(e.s)
		mustArchive(t, e.s, a.ID)
	})
	t.Run("existing archive", func(t *testing.T) {
		e := newArcEnv(t)
		a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
		mustArchive(t, e.s, a.ID)
		s := e.open(t)
		kanban.SetArchivePragmas(s, "&_pragma=max_page_count(1)")
		big := mustCreate(t, s, kanban.CreateTaskInput{Title: "big"})
		mustAttach(t, s, big.ID, "big.bin", slices.Repeat([]byte("0123456789abcdef"), 1<<14))
		big = mustGet(t, s, big.ID)
		_, err := s.ArchiveTasks(t.Context(), []int64{big.ID})
		wantPlainError(t, s, err, "ArchiveTasks on a full disk")
		wantContent(t, s, big)
		wantArchived(t, e.path, a.ID, "a")
	})
}

// 12.33: a failed compaction after a committed delete does not fail the delete.
func TestDeleteCompactionFailure(t *testing.T) {
	e := newArcEnv(t)
	x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, x.ID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fired := false
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage == "delete.committed" {
			fired = true
			cancel()
		}
		return nil
	})
	res, err := e.s.DeleteArchived(ctx, []int64{x.ID})
	if err != nil || !fired {
		t.Fatalf("DeleteArchived with a cancel after the commit = %v, hook ran %v, want nil, true", err, fired)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(x.ID))
	wantNotArchived(t, e.path, x.ID)
}

// 12.33: the pending-delete mark does not depend on the clock. A delete after the clock went back still makes the next copy run.
func TestDeleteMarkAfterClockJump(t *testing.T) {
	e := newArcEnv(t)
	const word = "axolotlword"
	gone := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "the " + word + " ticket"})
	kept := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "kept"})
	mustArchive(t, e.s, gone.ID, kept.ID)
	mustCopy(t, e.s)
	e.clk.Advance(-2 * time.Hour)
	setLease(t, e.s, e.clk.Now()) // the delete cannot copy at once
	if _, err := e.s.DeleteArchived(t.Context(), []int64{gone.ID}); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(16 * time.Minute)
	if ok, err := e.s.CopyArchive(t.Context()); !ok || err != nil {
		t.Fatalf("CopyArchive after a delete = %v, %v, want true, nil", ok, err)
	}
	if containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("the copy still holds the deleted ticket")
	}
	if ok, err := e.s.CopyArchive(t.Context()); ok || err != nil {
		t.Fatalf("CopyArchive after the copy of the delete = %v, %v, want false, nil", ok, err)
	}
}

// 12.33: a delete while a copy runs keeps its mark, so the next copy runs too.
func TestDeleteDuringCopyKeepsMark(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
	mustArchive(t, e.s, taskIDs(tasks)...)
	mustCopy(t, e.s)
	// A third process holds the lease, so the first delete stays pending.
	setLease(t, e.s, e.clk.Now())
	other := e.open(t)
	if _, err := other.DeleteArchived(t.Context(), []int64{tasks[0].ID}); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(16 * time.Minute)
	// The copy starts with the mark of the first delete. The second delete comes while it runs.
	reached, release := pauseAt(t, e.s, "copy.written")
	done := make(chan error, 1)
	go func() {
		_, err := e.s.CopyArchive(t.Context())
		done <- err
	}()
	waitFor(t, reached, "the copy did not reach copy.written")
	if _, err := other.DeleteArchived(t.Context(), []int64{tasks[1].ID}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("CopyArchive: %v", err)
	}
	kanban.SetArchiveHook(e.s, nil)
	if ok, err := e.s.CopyArchive(t.Context()); !ok || err != nil {
		t.Fatalf("CopyArchive after a delete during the copy = %v, %v, want true, nil", ok, err)
	}
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 1 {
		t.Fatalf("copy rows = %v, want only %s", got, tasks[2].Key)
	}
}

// salvageEnv archives a, makes the copy, and runs change on archive.db and on the service before
// the damage. It returns the report of the recover.
func salvageEnv(t *testing.T, change func(e arcEnv)) (arcEnv, *kanban.Service, kanban.RecoverReport) {
	t.Helper()
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	mustCopy(t, e.s)
	e.clk.Advance(time.Hour)
	change(e)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	junkIndexPage(t, e.path)
	s := e.open(t)
	rep, err := s.RecoverArchive(t.Context(), false)
	if err != nil {
		t.Fatalf("RecoverArchive: %v", err)
	}
	wantArchived(t, e.path, a.ID, "a")
	return e, s, rep
}

// Salvage replaces an older copy row of the same ticket with the newer row of the damaged file.
func TestRecoverTakesNewerRow(t *testing.T) {
	var x kanban.Task
	e, _, rep := salvageEnv(t, func(e arcEnv) {
		x = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: "old text"})
		mustArchive(t, e.s, x.ID)
		mustCopy(t, e.s)
		e.clk.Advance(time.Hour)
		mustRestore(t, e.s, x.ID)
		if _, err := e.s.UpdateTask(t.Context(), x.ID, kanban.UpdateTaskInput{Description: ptr("new text")}); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(time.Hour)
		mustArchive(t, e.s, x.ID)
	})
	if !slices.Equal(rep.Salvaged, keysOf(x.ID)) {
		t.Fatalf("salvaged = %v, want %v", rep.Salvaged, keysOf(x.ID))
	}
	wantArchived(t, e.path, x.ID, "x", "new text")
}

// 12.13: a row of the damaged file whose id the copy holds for a different ticket is lost, and the copy row stays.
func TestRecoverLostOtherTicket(t *testing.T) {
	var x kanban.Task
	e, _, rep := salvageEnv(t, func(e arcEnv) {
		x = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: "in the copy"})
		mustArchive(t, e.s, x.ID)
		mustCopy(t, e.s)
		withRawArc(t, e.path, func(db *sql.DB) {
			rawExec(t, db, "UPDATE archived_tasks SET created_at = '2001-01-01T00:00:00Z' WHERE id = ?", x.ID)
		})
	})
	if !slices.Equal(rep.Lost, keysOf(x.ID)) || len(rep.Salvaged) != 0 {
		t.Fatalf("lost = %v, salvaged %v, want %v, []", rep.Lost, rep.Salvaged, keysOf(x.ID))
	}
	if row := wantArchived(t, e.path, x.ID, "x", "in the copy"); !strings.Contains(row.JSON, stampOf(x.CreatedAt)) {
		t.Fatalf("archive row of %s is not the copy row: %s", x.Key, row.JSON)
	}
}

// Salvage loses a row whose doc is the doc of another id, and a row whose attachment bytes changed.
func TestRecoverDropsBadSalvageRows(t *testing.T) {
	t.Run("doc of another id", func(t *testing.T) {
		var y, z kanban.Task
		e, _, rep := salvageEnv(t, func(e arcEnv) {
			y = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "y"})
			z = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "z"})
			mustArchive(t, e.s, y.ID, z.ID)
			withRawArc(t, e.path, func(db *sql.DB) {
				rawExec(t, db, `UPDATE archived_tasks SET doc = (SELECT doc FROM archived_tasks WHERE id = ?1),
					sha256 = (SELECT sha256 FROM archived_tasks WHERE id = ?1) WHERE id = ?2`, z.ID, y.ID)
			})
		})
		if !slices.Equal(rep.Lost, keysOf(y.ID)) || !slices.Equal(rep.Salvaged, keysOf(z.ID)) {
			t.Fatalf("lost = %v, salvaged %v, want %v, %v", rep.Lost, rep.Salvaged, keysOf(y.ID), keysOf(z.ID))
		}
		wantNotArchived(t, e.path, y.ID)
	})
	t.Run("attachment bytes", func(t *testing.T) {
		var y kanban.Task
		e, _, rep := salvageEnv(t, func(e arcEnv) {
			y = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "y"})
			mustAttach(t, e.s, y.ID, "y.txt", attachedBytes)
			mustArchive(t, e.s, y.ID)
			withRawArc(t, e.path, func(db *sql.DB) {
				rawExec(t, db, "UPDATE archived_attachments SET data = x'00' WHERE task_id = ?", y.ID)
			})
		})
		if !slices.Equal(rep.Lost, keysOf(y.ID)) || len(rep.Salvaged) != 0 {
			t.Fatalf("lost = %v, salvaged %v, want %v, []", rep.Lost, rep.Salvaged, keysOf(y.ID))
		}
		wantNotArchived(t, e.path, y.ID)
	})
}

// 12.28: recover runs the cleanup. A ticket that is live and newer than its copy row leaves the archive.
func TestRecoverSettles(t *testing.T) {
	var x kanban.Task
	e, s, _ := salvageEnv(t, func(e arcEnv) {
		x = mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
		mustArchive(t, e.s, x.ID)
		mustCopy(t, e.s)
		e.clk.Advance(time.Hour)
		mustRestore(t, e.s, x.ID)
	})
	wantNotArchived(t, e.path, x.ID)
	wantContent(t, s, x)
}

// 12.31: the copy runs the index check. A lost index row stops the copy, and it is not damage.
func TestCopyChecksIndex(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b")
	mustArchive(t, e.s, tasks[0].ID)
	mustCopy(t, e.s)
	old := readFile(t, arcCopyFile(e.path))
	mustArchive(t, e.s, tasks[1].ID)
	withRawArc(t, e.path, func(db *sql.DB) { rawExec(t, db, "DELETE FROM archive_fts WHERE rowid = ?", tasks[1].ID) })
	ok, err := kanban.ForceCopy(t.Context(), e.s)
	wantPlainError(t, e.s, err, "CopyArchive with a lost index row")
	if ok {
		t.Fatal("CopyArchive with a lost index row = true")
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "copy with a lost index row")
	wantMessage(t, err, "kanban archive verify")
}

// Temp files of an earlier copy or recover go.
func TestLeftoverTempsGo(t *testing.T) {
	t.Run("copy", func(t *testing.T) {
		e := newArcEnv(t)
		a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
		mustArchive(t, e.s, a.ID)
		if err := os.WriteFile(arcCopyFile(e.path)+".tmp-999999", []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustCopy(t, e.s)
		wantNoTemp(t, e.path)
	})
	t.Run("recover", func(t *testing.T) {
		e, s, _, _ := damagedEnv(t)
		if err := os.WriteFile(arcFile(e.path)+".tmp-999999", []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecoverArchive(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		wantNoTemp(t, e.path)
	})
}

// A cancel during the copy frees the lease.
func TestCopyCancelFreesLease(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage == "copy.written" {
			cancel()
		}
		return nil
	})
	if ok, err := kanban.ForceCopy(ctx, e.s); ok || err == nil {
		t.Fatalf("CopyArchive with a cancel = %v, %v, want false and an error", ok, err)
	}
	if n := queryInt(t, kanban.DB(e.s), "SELECT count(*) FROM settings WHERE key = 'archive_copy_lease'"); n != 0 {
		t.Fatalf("lease rows after a cancelled copy = %d, want 0", n)
	}
	wantNoTemp(t, e.path)
}

// The new copy file must pass quick_check before it replaces the old copy.
func TestCopyChecksTemp(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b")
	mustArchive(t, e.s, taskIDs(tasks)...)
	mustCopy(t, e.s)
	old := readFile(t, arcCopyFile(e.path))
	kanban.SetArchiveHook(e.s, func(stage string) error {
		if stage == "copy.written" {
			for _, tmp := range globArc(t, e.path, "archive-copy.db.tmp-*") {
				junkRoot(t, tmp, "archived_labels_name")
			}
		}
		return nil
	})
	if ok, err := kanban.ForceCopy(t.Context(), e.s); ok || err == nil {
		t.Fatalf("CopyArchive with a damaged temp file = %v, %v, want false and an error", ok, err)
	}
	wantSameBytes(t, arcCopyFile(e.path), old, "damaged temp file")
	wantNoTemp(t, e.path)
}

// 12.4: a manual archive of 20 or more tasks starts a copy in the loop of this process.
func TestBulkArchiveSignalsLoopCopy(t *testing.T) {
	e := newArcEnv(t)
	renamed := make(chan struct{}, 8)
	l := startArcLoop(t, e.s, func(stage string) error {
		if stage == "copy.renamed" {
			renamed <- struct{}{}
		}
		return nil
	})
	l.wait(t)
	titles := make([]string, 20)
	for i := range titles {
		titles[i] = fmt.Sprintf("bulk %d", i)
	}
	mustArchive(t, e.s, taskIDs(mustCreateTitles(t, e.s, kanban.Todo, titles...))...)
	select {
	case <-renamed:
	case <-time.After(stepDeadline):
		t.Fatal("the loop did not copy after a bulk archive of 20 tasks")
	}
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 20 {
		t.Fatalf("copy rows = %d, want 20", len(got))
	}
}

// 12.15: SQLITE_BUSY while the archive opens is a plain error and sets no state.
func TestArchiveOpenBusyIsNotDamage(t *testing.T) {
	e := newArcEnv(t)
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
	mustArchive(t, e.s, a.ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := sql.Open("sqlite", "file:"+arcFile(e.path))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	lock.SetMaxOpenConns(1)
	rawExec(t, lock, "PRAGMA locking_mode = EXCLUSIVE")
	rawExec(t, lock, "BEGIN EXCLUSIVE")
	s := e.open(t)
	kanban.SetArchivePragmas(s, "&_pragma=busy_timeout(50)")
	state, msg, err := kanban.OpenArchiveState(t.Context(), s, false)
	if err == nil || state == kanban.ArchiveDamaged || strings.Contains(err.Error()+msg, "recover") {
		t.Fatalf("open of a locked archive = state %q, message %q, err %v, want a plain error", state, msg, err)
	}
	rawExec(t, lock, "COMMIT")
	lock.Close()
	if err := wantArcState(t, s, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("open after the lock: %v", err)
	}
}

// 12.19: restore step 1 checks the binding at its end, so a board never takes a row of the archive of another board.
func TestRestoreChecksBinding(t *testing.T) {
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
	x := mustCreate(t, a, kanban.CreateTaskInput{Title: "same"})
	y := mustCreate(t, b, kanban.CreateTaskInput{Title: "same", Description: "of b"})
	if x.ID != y.ID {
		t.Fatalf("precondition: ids %d and %d differ", x.ID, y.ID)
	}
	mustArchive(t, b, y.ID)
	if err := a.DeleteTask(t.Context(), x.ID); err != nil {
		t.Fatal(err)
	}
	_, err := a.RestoreTasks(t.Context(), []int64{x.ID})
	wantUnavailable(t, err)
	if n := liveCount(t, a, x.ID); n != 0 {
		t.Fatalf("board a has %d rows of %s from the archive of board b, want 0", n, x.Key)
	}
	wantArchived(t, bPath, y.ID, "same", "of b")
}

// A process with no archive loop, such as the CLI, copies after a bulk archive of 20 tasks.
func TestBulkArchiveCopiesWithNoLoop(t *testing.T) {
	e := newArcEnv(t)
	titles := make([]string, 20)
	for i := range titles {
		titles[i] = fmt.Sprintf("bulk %d", i)
	}
	mustArchive(t, e.s, taskIDs(mustCreateTitles(t, e.s, kanban.Todo, titles...))...)
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 20 {
		t.Fatalf("copy rows = %d, want 20", len(got))
	}
}
