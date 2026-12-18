package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Periods of the rolling copy.
const (
	copyEvery = 6 * time.Hour    // the shortest time between two copies of a changed archive
	copyLease = 15 * time.Minute // a lease older than this is free
)

// pidText is the process id in temp file names and in the copy lease.
var pidText = strconv.Itoa(os.Getpid())

// checkRows returns the rows of a check pragma, such as PRAGMA integrity_check.
func checkRows(ctx context.Context, db *sql.DB, pragma string) ([]string, error) {
	var out []string
	err := eachRow(ctx, db, pragma, nil, func(rows *sql.Rows) error {
		var r string
		err := rows.Scan(&r)
		out = append(out, r)
		return err
	})
	return out, err
}

func clean(rows []string) bool { return slices.Equal(rows, []string{"ok"}) }

// onlyIndex reports whether each row of a failed integrity check is about the search index.
func onlyIndex(rows []string) bool {
	return !clean(rows) && !slices.ContainsFunc(rows, func(r string) bool { return !strings.Contains(r, `"archive_fts"`) })
}

// indexOK reports whether the search index passes the FTS5 integrity-check and holds exactly the
// ids of archived_tasks (12.24). The FTS5 check alone does not find a lost row of a contentless table.
func indexOK(ctx context.Context, arc *sql.DB) (bool, error) {
	_, err := arc.ExecContext(ctx, "INSERT INTO archive_fts (archive_fts, rank) VALUES ('integrity-check', 0)")
	if err == nil {
		var diff int
		if err = arc.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM (SELECT rowid FROM archive_fts EXCEPT SELECT id FROM archived_tasks)) +
  (SELECT count(*) FROM (SELECT id FROM archived_tasks EXCEPT SELECT rowid FROM archive_fts))`).Scan(&diff); err == nil {
			return diff == 0, nil
		}
	}
	if sqliteCode(err) == sqliteCorrupt {
		return false, nil
	}
	return false, err
}

// arcCheck is the result of the full check of an archive file: integrity_check, the index check
// and the row check (12.31).
type arcCheck struct {
	integrity []string
	indexOK   bool
	bad       []string // keys whose doc or attachments fail the check; never nil
}

// damage returns the reason when the file is damaged, else "". A problem of the search index only is not damage.
func (c arcCheck) damage() string {
	if !clean(c.integrity) && !onlyIndex(c.integrity) {
		return damagedMsg(c.integrity[0])
	}
	if len(c.bad) > 0 {
		return damagedMsg("the rows " + strings.Join(c.bad, ", ") + " fail their checksum")
	}
	return ""
}

func (c arcCheck) ok() bool { return clean(c.integrity) && c.indexOK && len(c.bad) == 0 }

// errIndex is the error of a copy when only the search index does not match the rows.
var errIndex = unavailable("the search index of archive.db does not match the rows. Run `kanban archive verify`.")

// checkFile runs the full check on db. It skips the index and row checks when integrity_check finds damage.
func (s *Service) checkFile(ctx context.Context, db *sql.DB) (arcCheck, error) {
	c := arcCheck{bad: []string{}}
	var err error
	if c.integrity, err = checkRows(ctx, db, "PRAGMA integrity_check"); err != nil || c.damage() != "" {
		return c, err
	}
	if clean(c.integrity) {
		if c.indexOK, err = indexOK(ctx, db); err != nil {
			return c, err
		}
	}
	c.bad, err = s.badRows(ctx, db)
	return c, err
}

// fullCheck runs the full check on the open archive and keeps the result (12.31).
func (s *Service) fullCheck(ctx context.Context, arc *sql.DB) (arcCheck, error) {
	c, err := s.checkFile(ctx, arc)
	if err != nil {
		return c, s.arcFail(ctx, err)
	}
	s.markChecked(c.damage())
	return c, nil
}

// badRows returns the keys of the rows whose doc or attachments fail the check. It reads one snapshot,
// so a write of another process during the check does not look like damage (12.43).
func (s *Service) badRows(ctx context.Context, db *sql.DB) ([]string, error) {
	arc, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer arc.Rollback()
	ids, err := queryIDs(ctx, arc, "SELECT id FROM archived_tasks ORDER BY id")
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, id := range ids {
		var sum, doc []byte
		if err := arc.QueryRowContext(ctx, "SELECT sha256, doc FROM archived_tasks WHERE id = ?", id).Scan(&sum, &doc); err != nil {
			return nil, err
		}
		d, err := decodeDoc(doc, sum)
		if hErr := s.hook("check.row"); hErr != nil {
			return nil, hErr
		}
		if err == nil {
			var atts []arcAttachment
			if atts, err = readArcAttachments(ctx, arc, id); err != nil {
				return nil, err
			}
			err = checkAttachments(d.Attachments, atts)
		}
		if err != nil {
			out = append(out, TaskKey(id))
		}
	}
	return out, nil
}

// reindexArchive builds the search index again from the rows in one archive transaction.
// A row whose doc does not decode gets its title only. It returns the number of rows.
func (s *Service) reindexArchive(ctx context.Context, arc *sql.DB) (int, error) {
	n := 0
	err := s.arcTx(ctx, arc, func(atx *sql.Tx) error {
		n = 0
		if _, err := atx.ExecContext(ctx, "INSERT INTO archive_fts (archive_fts) VALUES ('delete-all')"); err != nil {
			return err
		}
		ids, err := queryIDs(ctx, atx, "SELECT id FROM archived_tasks ORDER BY id")
		if err != nil {
			return err
		}
		for _, id := range ids {
			var title string
			var sum, doc []byte
			if err := atx.QueryRowContext(ctx, "SELECT title, sha256, doc FROM archived_tasks WHERE id = ?", id).Scan(&title, &sum, &doc); err != nil {
				return err
			}
			body := ""
			if d, err := decodeDoc(doc, sum); err == nil {
				body = ftsBody(d)
			}
			if _, err := atx.ExecContext(ctx, "INSERT INTO archive_fts (rowid, title, body) VALUES (?, ?, ?)", id, title, body); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// VerifyArchive runs the full check of the archive (12.2, 12.31). It rebuilds a search index that does not
// match the rows, runs the cleanup and the id reservation, and refreshes the rolling copy after a clean check.
// Damage sets state damaged. The report has the result, and the error is nil.
func (s *Service) VerifyArchive(ctx context.Context) (VerifyReport, error) {
	if ActorFrom(ctx).Kind != AuthorUser {
		return VerifyReport{}, forbidden("only the user can verify the archive")
	}
	rep := VerifyReport{Integrity: []string{}, BadRows: []string{}, Settle: SettleReport{Removed: []string{}, Conflicts: []string{}}}
	// fail returns err with the status in the report. It drops a failure of the status read, because err is the cause.
	fail := func(err error) (VerifyReport, error) {
		rep.Status, _ = s.ArchiveStatus(ctx)
		return rep, err
	}
	if err := s.recheck(ctx); err != nil {
		return fail(err)
	}
	arc, err := s.archive(ctx, false)
	if err == errNoArchive {
		rep.Integrity, rep.IndexOK = []string{"ok"}, true
		rep.Status, err = s.ArchiveStatus(ctx)
		return rep, err
	}
	if err != nil {
		return fail(err)
	}
	c, err := s.fullCheck(ctx, arc)
	if err == nil && c.damage() == "" && !c.indexOK {
		if _, err = s.reindexArchive(ctx, arc); err == nil {
			rep.IndexRebuilt = true
			c, err = s.fullCheck(ctx, arc)
		}
	}
	if c.integrity != nil && c.bad != nil {
		rep.Integrity, rep.IndexOK, rep.BadRows = c.integrity, c.indexOK, c.bad
	}
	if err != nil {
		return rep, s.arcFail(ctx, err)
	}
	if c.ok() {
		if rep.Settle, err = s.SettleArchive(ctx); err != nil {
			return rep, err
		}
		// The check above is the check of the copy, so the copy does not run it again.
		if _, err := s.copyArchive(ctx, true, false); err != nil {
			return rep, err
		}
	}
	rep.Status, err = s.ArchiveStatus(ctx)
	return rep, err
}

// recheck runs the full check again on a file that failed it, and clears state damaged when the check passes (12.43).
func (s *Service) recheck(ctx context.Context) error {
	a := &s.arc
	a.mu.Lock()
	bad := a.bad
	a.mu.Unlock()
	if bad == nil {
		return nil
	}
	db, fi, state, _, err := s.openArchive(ctx, s.arcPath(), false)
	if err != nil || state != ArchiveOK {
		return err
	}
	defer db.Close()
	if !os.SameFile(fi, bad) {
		return nil
	}
	if c, err := s.checkFile(ctx, db); err != nil || c.damage() != "" {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bad != nil && os.SameFile(a.bad, bad) {
		a.bad, a.badMsg, a.state = nil, "", ""
	}
	return nil
}

// CopyArchive refreshes archive-copy.db when a copy is due (5.9). It returns false when another process
// holds the lease or when the copy is new enough. A failed check of the archive keeps the old copy.
func (s *Service) CopyArchive(ctx context.Context) (bool, error) {
	return s.copyArchive(ctx, false, true)
}

// copyArchive is CopyArchive. With force, a copy is due. Without check, the caller ran the full check just before.
// It never holds the live write lock during the check or the copy (12.4).
func (s *Service) copyArchive(ctx context.Context, force, check bool) (bool, error) {
	arc, err := s.archive(ctx, false)
	if err == errNoArchive {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	start := s.now()
	lease, mark, err := s.takeLease(ctx, start, force)
	if err != nil || lease == "" {
		return false, err
	}
	copied := false
	defer func() {
		if !copied {
			s.endLease(ctx, lease, "", "")
		}
	}()
	if check {
		c, err := s.fullCheck(ctx, arc)
		if err != nil {
			return false, err
		}
		if msg := c.damage(); msg != "" {
			return false, unavailable("%s", msg)
		}
		if !c.ok() {
			return false, errIndex
		}
	}
	if err := s.hook("copy.checked"); err != nil {
		return false, err
	}

	dst := s.arcCopyPath()
	tmp := dst + ".tmp-" + pidText
	removeTemps(dst + ".tmp-")
	defer removeTemps(tmp)
	if err := vacuumInto(ctx, arc, tmp); err != nil {
		return false, s.arcFail(ctx, err)
	}
	if err := s.hook("copy.written"); err != nil {
		return false, err
	}
	if err := stampCopy(ctx, tmp, start); err != nil {
		return false, fmt.Errorf("check of the new copy: %w", err)
	}
	if err := s.hook("copy.synced"); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, err
	}
	if err := syncDir(filepath.Dir(dst)); err != nil {
		return false, err
	}
	if err := s.hook("copy.renamed"); err != nil {
		return false, err
	}
	copied = true
	return true, s.endLease(ctx, lease, formatTime(start), mark)
}

// stampCopy writes the start time of the snapshot into the new copy at path, runs quick_check and syncs the file.
func stampCopy(ctx context.Context, path string, at time.Time) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO archive_meta (key, value) VALUES ('copy_at', ?)
  ON CONFLICT(key) DO UPDATE SET value = excluded.value`, formatTime(at))
	var check string
	if err == nil {
		err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check)
	}
	if err == nil && check != "ok" {
		err = errors.New(check)
	}
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	return syncFile(path)
}

// takeLease takes the copy lease in one live transaction (5.9 steps 1 and 2). It returns "" when another
// process holds a lease that is not expired or, without force, when no copy is due. mark is the
// pending-delete mark at the start of the copy.
func (s *Service) takeLease(ctx context.Context, now time.Time, force bool) (lease, mark string, err error) {
	err = s.runTx(ctx, nil, func(tx *txn) error {
		lease = ""
		if v, ok, err := getSetting(ctx, tx, "archive_copy_lease"); err != nil {
			return err
		} else if at, perr := parseTime(strings.SplitN(v, "|", 2)[0]); ok && perr == nil && now.Sub(at).Abs() < copyLease {
			return nil
		}
		var err error
		if mark, _, err = getSetting(ctx, tx, "archive_delete_at"); err != nil {
			return err
		}
		if !force && mark == "" {
			due, err := s.copyDue(ctx, tx, now)
			if err != nil || !due {
				return err
			}
		}
		lease = formatTime(now) + "|" + pidText
		return setSetting(ctx, tx, "archive_copy_lease", lease, false)
	})
	return lease, mark, err
}

// copyDue reports whether a copy is due: no copy yet, or a change since the copy and the copy is
// copyEvery old (5.9 step 2). A pending delete makes the copy due too (12.27).
func (s *Service) copyDue(ctx context.Context, tx *txn, now time.Time) (bool, error) {
	copyText, _, err := getSetting(ctx, tx, "archive_copy_at")
	if err != nil {
		return false, err
	}
	changed, _, err := getSetting(ctx, tx, "archive_changed_at")
	if err != nil {
		return false, err
	}
	copyAt, err := parseTime(copyText)
	if _, statErr := os.Stat(s.arcCopyPath()); err != nil || statErr != nil {
		return true, nil
	}
	return changed >= copyText && now.Sub(copyAt) >= copyEvery, nil
}

// endLease deletes the lease when it is still ours. With copyAt, it also stores the time of the new copy,
// and it deletes the pending-delete mark when it is still mark, so a delete during the copy stays pending (12.33).
// It runs after a cancel too, so a lease does not stay for copyLease.
func (s *Service) endLease(ctx context.Context, lease, copyAt, mark string) error {
	ctx = context.WithoutCancel(ctx)
	return s.runTx(ctx, nil, func(tx *txn) error {
		if copyAt != "" {
			if err := setSetting(ctx, tx, "archive_copy_at", copyAt, false); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = 'archive_delete_at' AND value = ?", mark); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = 'archive_copy_lease' AND value = ?", lease)
		return err
	})
}

// filesWithPrefix returns the files whose path starts with prefix. A missing directory gives no files.
// It does not read prefix as a pattern, so a path with a character such as [ is safe.
func filesWithPrefix(prefix string) ([]string, error) {
	dir, base := filepath.Dir(prefix), filepath.Base(prefix)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base) {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	return names, err
}

// removeTemps removes the files whose path starts with prefix.
func removeTemps(prefix string) {
	// A failure leaves a temp file that the next run removes.
	names, _ := filesWithPrefix(prefix)
	for _, n := range names {
		os.Remove(n)
	}
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// syncDir makes a rename in dir durable.
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// ArchiveStatus returns the state of the archive. It never makes the archive. A state other than ok
// is a result and no error. The error is a failure to read the state, the tasks or the conflicts.
func (s *Service) ArchiveStatus(ctx context.Context) (ArchiveStatus, error) {
	st := ArchiveStatus{Path: s.arcPath(), CopyPath: s.arcCopyPath(), Conflicts: []string{}}
	arc, err := s.archive(ctx, false)
	s.arc.mu.Lock()
	known := s.arc.state != ""
	st.State, st.Message = cmpState(s.arc.state), s.arc.msg
	if !s.arc.checked.IsZero() {
		at := s.arc.checked
		st.CheckedAt = &at
	}
	s.arc.mu.Unlock()
	if st.State == ArchiveOK || st.State == ArchiveNone {
		st.Message = ""
	}
	if v, ok, err := getSetting(ctx, s.db, "archive_copy_at"); ok && err == nil {
		if at, err := parseTime(v); err == nil {
			st.CopyAt = &at
		}
	}
	for _, p := range []string{st.Path, st.Path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			st.Bytes += fi.Size()
		}
	}
	if arc == nil {
		// A failure with a state is in State and Message.
		if err != nil && !known {
			return st, err
		}
		return st, nil
	}
	if err := arc.QueryRowContext(ctx, "SELECT count(*) FROM archived_tasks").Scan(&st.Tasks); err != nil {
		return st, s.arcFail(ctx, err)
	}
	err = s.readTx(ctx, func(tx *txn) error {
		ids, err := queryIDs(ctx, tx, "SELECT id FROM tasks ORDER BY id")
		if err == nil {
			_, st.Conflicts, err = classify(ctx, tx, arc, ids)
		}
		return err
	})
	if st.Conflicts == nil {
		st.Conflicts = []string{}
	}
	return st, err
}

// cmpState returns none for the empty state of a handle that never opened.
func cmpState(st ArchiveState) ArchiveState {
	if st == "" {
		return ArchiveNone
	}
	return st
}

// reopenArchive drops the open handle and the kept state, then opens archive.db again.
func (s *Service) reopenArchive(ctx context.Context) (*sql.DB, ArchiveState, error) {
	s.dropArchive()
	a := &s.arc
	a.mu.Lock()
	a.state = ""
	a.mu.Unlock()
	arc, err := s.archive(ctx, false)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == "" && err != nil {
		return nil, "", err
	}
	return arc, cmpState(a.state), nil
}

// dropArchive closes the open handle and keeps the state.
func (s *Service) dropArchive() {
	a := &s.arc
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.db != nil {
		a.db.Close()
		a.db = nil
	}
}

// fileSuffixes are the suffixes of the files of one SQLite database.
var fileSuffixes = []string{"", "-wal", "-shm"}

// setFile returns the main file of the database at base, or its WAL file when only the WAL file
// is there (12.42), or "".
func setFile(base string) string {
	for _, p := range []string{base, base + "-wal"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// recoveringSets returns the base names of the recovering sets of path. A set is there when its
// main file or its WAL file is there (12.44).
func recoveringSets(path string) ([]string, error) {
	names, err := filesWithPrefix(path + ".recovering-")
	if err != nil {
		return nil, err
	}
	var sets []string
	for _, n := range names {
		base := strings.TrimSuffix(strings.TrimSuffix(n, "-wal"), "-shm")
		if !slices.Contains(sets, base) && setFile(base) != "" {
			sets = append(sets, base)
		}
	}
	return sets, nil
}

// RecoverArchive replaces a damaged or missing archive.db with a new file (5.10, 12.28). It first
// builds the new file at a temp path: the rows of the rolling copy, or no rows with empty and no good
// copy, then each clean row of the damaged files that the copy does not have or has older. Only then
// it swaps the files. An error or a cancel before the swap changes nothing on disk, and the swap
// ignores a cancel. A cancel after the swap does not stop the rest (12.46). A retry also salvages each
// archive.db.recovering-* set of an earlier run.
// Recover holds the live write lock for its full run. It refuses with conflict in state none, too_new
// and foreign, in state ok when the full check passes, and when the copy is missing, damaged or of
// another board and empty is false.
func (s *Service) RecoverArchive(ctx context.Context, empty bool) (RecoverReport, error) {
	if ActorFrom(ctx).Kind != AuthorUser {
		return RecoverReport{}, forbidden("only the user can recover the archive")
	}
	var rep RecoverReport
	// The live transaction ignores a cancel, so the steps after the swap can finish.
	post := context.WithoutCancel(ctx)
	err := s.inTx(post, func(tx *txn) error {
		rep = RecoverReport{Salvaged: []string{}, Lost: []string{}, Notes: []string{}}
		arc, state, err := s.reopenArchive(ctx)
		if err != nil {
			return err
		}
		if state == ArchiveOK {
			c, err := s.fullCheck(ctx, arc)
			if err != nil {
				return err
			}
			if c.ok() {
				return conflict("archive.db passed the full check, so there is nothing to recover")
			}
		} else if state != ArchiveDamaged && state != ArchiveMissing {
			return conflict("archive.db is %s, so there is nothing to recover", state)
		}
		s.dropArchive()
		path := s.arcPath()
		tmp := path + ".tmp-" + pidText
		removeTemps(path + ".tmp-")
		defer removeTemps(tmp)
		sets, err := s.buildArchive(ctx, tx, tmp, empty, &rep)
		if err == nil {
			err = s.hook("recover.built")
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = s.swapArchive(tmp, sets, &rep)
		}
		if err != nil {
			return err
		}
		// The next start repeats the cleanup and the id reservation when they fail here.
		arc, state, err = s.reopenArchive(post)
		if err == nil && state != ArchiveOK {
			err = fmt.Errorf("the new archive.db is %s", state)
		}
		if err != nil {
			return err
		}
		ids, err := queryIDs(post, tx, "SELECT id FROM tasks ORDER BY id")
		if err != nil {
			return err
		}
		if _, err := s.settle(post, tx, arc, ids); err != nil {
			return err
		}
		return reserveIDs(post, tx, arc)
	})
	return rep, err
}

// buildArchive writes the new archive at tmp: the rows of the copy, or an empty archive, then the rows
// that salvage takes from the damaged files (12.28). It checks the new file, closes it with no WAL file,
// and syncs it. It returns the recovering sets of an earlier run.
func (s *Service) buildArchive(ctx context.Context, tx *txn, tmp string, empty bool, rep *RecoverReport) ([]string, error) {
	path := s.arcPath()
	copyAt, copyErr := s.checkCopy(ctx)
	if copyErr != nil && !empty {
		return nil, copyErr
	}
	pragmas := arcNewPragmas
	if copyErr == nil {
		rep.CopyAt, pragmas = copyAt, arcPragmas
		if err := copyFile(s.arcCopyPath(), tmp); err != nil {
			return nil, err
		}
	} else if err := ensureFile(tmp); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+tmp+pragmas+s.arcPragmas)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if state, msg, err := s.checkArchive(ctx, db, tmp); err != nil {
		return nil, err
	} else if state != ArchiveOK {
		return nil, fmt.Errorf("the new archive is %s: %s", state, msg)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM archived_tasks").Scan(&rep.FromCopy); err != nil {
		return nil, err
	}
	k := known{live: map[int64]string{}}
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name = 'tasks'").Scan(&k.top); err != nil {
		return nil, err
	}
	if err := eachRow(ctx, tx, "SELECT id, created_at FROM tasks", nil, func(rows *sql.Rows) error {
		var id int64
		var created string
		err := rows.Scan(&id, &created)
		k.live[id] = created
		return err
	}); err != nil {
		return nil, err
	}
	sets, err := recoveringSets(path)
	if err != nil {
		return nil, err
	}
	sources := slices.Clone(sets)
	if setFile(path) != "" && sameSetIn(path, sets) == "" {
		sources = append(sources, path)
	}
	for _, src := range sources {
		if err := s.salvageSet(ctx, db, src, tmp+"-lone", k, rep); err != nil {
			return nil, fmt.Errorf("salvage from %s: %w", filepath.Base(src), err)
		}
	}
	// 12.45: a key that one file lost and another file gave back is not lost.
	seen := map[string]bool{}
	rep.Lost = slices.DeleteFunc(rep.Lost, func(key string) bool {
		drop := seen[key] || slices.Contains(rep.Salvaged, key)
		seen[key] = true
		return drop
	})
	c, err := s.checkFile(ctx, db)
	if err == nil && !c.ok() {
		err = fmt.Errorf("the new archive fails its check: %s", cmp.Or(c.damage(), errIndex.Message))
	}
	if err == nil {
		_, err = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	}
	if err = errors.Join(err, db.Close()); err != nil {
		return nil, err
	}
	if _, err := os.Stat(tmp + "-wal"); err == nil {
		return nil, errors.New("the new archive keeps a WAL file after close")
	}
	return sets, syncFile(tmp)
}

// sameSetIn returns the set in sets whose main file, or lone WAL file, is that of base, or "".
func sameSetIn(base string, sets []string) string {
	fi, err := os.Stat(setFile(base))
	if err != nil {
		return ""
	}
	for _, n := range sets {
		if ni, err := os.Stat(setFile(n)); err == nil && os.SameFile(ni, fi) {
			return n
		}
	}
	return ""
}

// swapArchive puts the new file at tmp in place of archive.db (12.28). It hard links the damaged files
// to a recovering name, removes the old WAL and shm files, renames tmp over archive.db, and then renames
// each recovering set to a damaged name. It does not use a context, so a cancel does not stop it.
func (s *Service) swapArchive(tmp string, sets []string, rep *RecoverReport) error {
	path := s.arcPath()
	dir := filepath.Dir(path)
	name := ""
	if setFile(path) != "" {
		if name = sameSetIn(path, sets); name == "" {
			name = s.recoveringName(path)
			sets = append(sets, name)
		}
		for _, suffix := range fileSuffixes {
			if err := os.Link(path+suffix, name+suffix); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := s.hook("recover.linked"); err != nil {
		return err
	}
	// A WAL file must not go with the new file.
	for _, suffix := range fileSuffixes[1:] {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := s.hook("recover.unlinked"); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := s.hook("recover.moved"); err != nil {
		return err
	}
	for _, set := range sets {
		damaged := strings.Replace(set, ".recovering-", ".damaged-", 1)
		lone := setFile(set) == set+"-wal"
		// The main file goes last, so a stop here never leaves a WAL file that looks like a lone WAL (12.44).
		for _, suffix := range []string{"-wal", "-shm", ""} {
			if err := os.Rename(set+suffix, damaged+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if lone {
			rep.Notes = append(rep.Notes, damaged+"-wal is a WAL file with no archive.db. Recover keeps it. Tickets archived after the last copy can be in it.")
		} else if set == name {
			rep.MovedTo = damaged
		}
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	return s.hook("recover.renamed")
}

// recoveringName returns a new recovering name for path whose damaged name is free too.
func (s *Service) recoveringName(path string) string {
	stamp := s.now().UTC().Format("20060102T150405Z")
	for i := 0; ; i++ {
		suffix := stamp
		if i > 0 {
			suffix += "-" + pidText + "-" + strconv.Itoa(i)
		}
		_, recErr := os.Lstat(path + ".recovering-" + suffix)
		_, dmgErr := os.Lstat(path + ".damaged-" + suffix)
		if errors.Is(recErr, os.ErrNotExist) && errors.Is(dmgErr, os.ErrNotExist) {
			return path + ".recovering-" + suffix
		}
	}
}

// checkCopy checks that archive-copy.db is clean and belongs to this board. It returns the time of its snapshot.
func (s *Service) checkCopy(ctx context.Context) (*time.Time, error) {
	path := s.arcCopyPath()
	if _, err := os.Stat(path); err != nil {
		return nil, conflict("archive-copy.db is missing. Run `kanban archive recover --empty` to start an empty archive and keep the readable rows")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	bad := func(why string) error {
		return conflict("archive-copy.db is damaged: %s. Run `kanban archive recover --empty` to start an empty archive and keep the readable rows", why)
	}
	rows, err := checkRows(ctx, db, "PRAGMA integrity_check")
	if err != nil {
		return nil, bad(err.Error())
	}
	if !clean(rows) {
		return nil, bad(rows[0])
	}
	meta, err := arcMeta(ctx, db)
	if err != nil {
		return nil, bad(err.Error())
	}
	if msg, err := s.boundTo(ctx, meta); err != nil {
		return nil, err
	} else if msg != "" {
		return nil, conflict("archive-copy.db belongs to another board file, so recover does not use it")
	}
	var v string
	if err := db.QueryRowContext(ctx, "SELECT value FROM archive_meta WHERE key = 'copy_at'").Scan(&v); err != nil {
		return nil, nil
	}
	at, err := parseTime(v)
	if err != nil {
		return nil, nil
	}
	return &at, nil
}

// copyFile copies src to the new file dst with mode 0600 and syncs it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// known is what recover reads in the live file: the highest task id and the created_at of each live task.
type known struct {
	top  int64
	live map[int64]string
}

// salvageSet salvages the set at base. A lone WAL file is read next to a new empty archive at
// lone, so the files of the set do not change (12.42). The WAL file has only the pages that changed since
// the last checkpoint. The migrations always give a table the same root page, so the new archive has the
// schema pages that the WAL file does not have. The checksums reject a row that does not read in full.
func (s *Service) salvageSet(ctx context.Context, dst *sql.DB, base, lone string, k known, rep *RecoverReport) error {
	if setFile(base) == base {
		return s.salvage(ctx, dst, base, filepath.Base(base), k, rep)
	}
	defer removeTemps(lone)
	if err := ensureFile(lone); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:"+lone+arcNewPragmas)
	if err != nil {
		return err
	}
	_, _, err = s.checkArchive(ctx, db, lone)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	if err := copyFile(base+"-wal", lone+"-wal"); err != nil {
		return err
	}
	return s.salvage(ctx, dst, lone, filepath.Base(base)+"-wal", k, rep)
}

// salvage copies each clean row of the damaged file at path into dst when dst does not have it or has
// an older copy of the same ticket (5.10 steps 5 and 6, 12.13, 12.29). It takes no row when the binding
// of the file reads and names another board. A row that does not read goes to Lost, and each other part
// that does not read gets a note. A failure that is not damage, such as a cancel, stops the salvage.
// When the id list ends early, it probes each id up to k.top or the id floor of the file. Lost has no
// ticket that is live or in dst (12.45). name is the name of the file in the notes.
func (s *Service) salvage(ctx context.Context, dst *sql.DB, path, name string, k known, rep *RecoverReport) error {
	old, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer old.Close()
	note := func(format string, args ...any) {
		rep.Notes = append(rep.Notes, name+": "+fmt.Sprintf(format, args...))
	}
	var tables int
	if err := old.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name = 'archived_tasks'").Scan(&tables); passing(ctx, err) {
		return err
	} else if err == nil && tables == 0 {
		note("the file has no archived_tasks table, so recover takes no row of it")
		return nil
	}
	meta, err := arcMeta(ctx, old)
	if passing(ctx, err) {
		return err
	} else if err != nil {
		// The file is at the archive path of this board, so its rows are rows of this board.
		note("archive_meta does not read (%v), so recover takes the rows as rows of this board", err)
	} else if msg, err := s.boundTo(ctx, meta); err != nil {
		return err
	} else if msg != "" {
		note("the file belongs to another board, so recover takes no row of it")
		return nil
	}
	type ident struct{ created, updated string }
	have := map[int64]ident{}
	if err := eachRow(ctx, dst, "SELECT id, created_at, updated_at FROM archived_tasks", nil, func(rows *sql.Rows) error {
		var id int64
		var r ident
		err := rows.Scan(&id, &r.created, &r.updated)
		have[id] = r
		return err
	}); err != nil {
		return err
	}
	floors := map[string]int64{}
	if err := eachRow(ctx, old, "SELECT name, seq FROM id_floor", nil, func(rows *sql.Rows) error {
		var name string
		var seq int64
		err := rows.Scan(&name, &seq)
		floors[name] = seq
		return err
	}); passing(ctx, err) {
		return err
	} else if err != nil {
		note("id_floor does not read (%v), so the new file keeps the id floors of the copy and of the salvaged rows", err)
	}
	var ids []int64
	if err := eachRow(ctx, old, "SELECT id FROM archived_tasks ORDER BY id", nil, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		ids = append(ids, id)
		return err
	}); passing(ctx, err) {
		return err
	} else if err != nil {
		// A bad page ends the list early. A probe by id can read the rows on the other pages.
		from, to := int64(1), max(k.top, floors["tasks"])
		if len(ids) > 0 {
			from = ids[len(ids)-1] + 1
		}
		note("the id list ends early (%v), so recover probes the ids %d to %d", err, from, to)
		for id := from; id <= to; id++ {
			ids = append(ids, id)
		}
	}

	type salvaged struct {
		sn         arcSnap
		archivedAt string
	}
	var take []salvaged
	for _, id := range ids {
		var created, updated, archivedAt string
		var sn arcSnap
		err := old.QueryRowContext(ctx, "SELECT created_at, updated_at, archived_at, sha256, doc FROM archived_tasks WHERE id = ?", id).
			Scan(&created, &updated, &archivedAt, &sn.sum, &sn.zdoc)
		if err == sql.ErrNoRows {
			continue
		}
		// lose puts id in Lost unless the ticket is in dst or live. When the row does not read, the id decides.
		read := err == nil
		lose := func() {
			if r, ok := have[id]; ok && (!read || r.created == created) {
				return
			}
			if c, ok := k.live[id]; ok && (!read || c == created) {
				return
			}
			rep.Lost = append(rep.Lost, TaskKey(id))
		}
		if r, ok := have[id]; err == nil && ok && (r.created != created || r.updated >= updated) {
			if r.created != created {
				lose() // a different ticket holds the id in the copy
			}
			continue
		}
		if err == nil {
			sn.doc, err = decodeDoc(sn.zdoc, sn.sum)
		}
		if err == nil && sn.doc.Task.ID != id {
			err = errBadDoc
		}
		if err == nil {
			sn.atts, err = readArcAttachments(ctx, old, id)
		}
		if err == nil {
			err = checkAttachments(sn.doc.Attachments, sn.atts)
		}
		if err != nil && passing(ctx, err) {
			return err
		}
		if err != nil {
			lose()
			continue
		}
		take = append(take, salvaged{sn, archivedAt})
	}
	for batch := range slices.Chunk(take, archiveBatch) {
		if err := s.arcTx(ctx, dst, func(atx *sql.Tx) error {
			for _, t := range batch {
				if err := insertArcRow(ctx, atx, t.sn, t.archivedAt); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, t := range batch {
			rep.Salvaged = append(rep.Salvaged, TaskKey(t.sn.doc.Task.ID))
		}
	}
	// The id floors of the damaged file only raise the floors of the new file.
	return s.arcTx(ctx, dst, func(atx *sql.Tx) error {
		for name, seq := range floors {
			if _, err := atx.ExecContext(ctx, `INSERT INTO id_floor (name, seq) VALUES (?, ?)
  ON CONFLICT(name) DO UPDATE SET seq = max(seq, excluded.seq)`, name, seq); err != nil {
				return err
			}
		}
		return nil
	})
}
