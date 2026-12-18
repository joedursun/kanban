package kanban

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

//go:embed archive_migrations/*.sql
var archiveMigrations embed.FS

// arcPragmas is the DSN suffix of archive.db. secure_delete writes zeros over deleted content.
// journal_size_limit(0) truncates the WAL file at each reset.
const arcPragmas = "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=secure_delete(1)&_pragma=journal_size_limit(0)&_txlock=immediate"

// arcNewPragmas is arcPragmas for an empty file. auto_vacuum is first, so the file is INCREMENTAL
// before its first table. On a file with tables the pragma writes page 1 at each connection, so only an empty file gets it.
var arcNewPragmas = "?_pragma=auto_vacuum(2)&" + arcPragmas[1:]

// arcRetry is how long a bad archive state stays before the next call opens the file again.
const arcRetry = time.Minute

// errNoArchive is the error of an archive call in state none.
var errNoArchive = unavailable("this board has no archive yet")

// arcHandle is the open archive of a Service. mu guards all fields.
type arcHandle struct {
	mu    sync.Mutex
	db    *sql.DB
	fi    os.FileInfo // archive.db at open
	state ArchiveState
	msg   string
	at    time.Time // time of a bad state
	// checked is the time of the last full integrity check in this process.
	checked time.Time
	// bad is the file whose last full check failed, and badMsg is the reason. That file stays
	// damaged until a full check passes, also when quick_check passes (12.31).
	bad    os.FileInfo
	badMsg string
}

func (s *Service) arcPath() string {
	return filepath.Join(filepath.Dir(s.path), "archive", "archive.db")
}

func (s *Service) arcCopyPath() string {
	return filepath.Join(filepath.Dir(s.path), "archive", "archive-copy.db")
}

// archive returns the open archive. It opens the file again when the file on disk changed.
// With create, it makes archive.db when R4 allows it. Each state other than ok gives an unavailable error.
// A bad state stays for arcRetry. State none and a passing failure are not kept.
func (s *Service) archive(ctx context.Context, create bool) (*sql.DB, error) {
	a := &s.arc
	a.mu.Lock()
	defer a.mu.Unlock()
	path := s.arcPath()
	if a.db != nil && a.state == ArchiveOK {
		if fi, err := os.Stat(path); err == nil && os.SameFile(fi, a.fi) {
			return a.db, nil
		}
	}
	if a.state != ArchiveOK && a.state != ArchiveNone && a.state != "" && time.Since(a.at) < arcRetry {
		return nil, unavailable("%s", a.msg)
	}
	if a.db != nil {
		a.db.Close()
		a.db = nil
	}
	db, fi, state, msg, err := s.openArchive(ctx, path, create)
	if state == ArchiveOK && a.bad != nil && os.SameFile(fi, a.bad) {
		db.Close()
		db, state, msg = nil, ArchiveDamaged, a.badMsg
	}
	a.db, a.fi, a.state, a.msg, a.at = db, fi, state, msg, time.Now()
	switch {
	case err != nil:
		return nil, err
	case state == ArchiveOK:
		return db, nil
	case state == ArchiveNone:
		return nil, errNoArchive
	}
	return nil, unavailable("%s", msg)
}

// passingCodes are the SQLite codes of a failure that does not show damage (12.15, 12.32):
// PERM, BUSY, LOCKED, READONLY, IOERR, FULL and CANTOPEN.
var passingCodes = []int{3, sqliteBusy, sqliteLocked, 8, 10, 13, 14}

// passing reports whether err is a failure that does not show damage: a cancelled or expired
// context, or a code of passingCodes.
func passing(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		slices.Contains(passingCodes, sqliteCode(err)))
}

// openArchive opens, migrates, checks and binds archive.db. db is nil when state is not ok.
// A failure that is not about the archive file gives err and no state.
func (s *Service) openArchive(ctx context.Context, path string, create bool) (*sql.DB, os.FileInfo, ArchiveState, string, error) {
	plain := func(err error) (*sql.DB, os.FileInfo, ArchiveState, string, error) { return nil, nil, "", "", err }
	if sets, err := recoveringSets(path); err != nil {
		return plain(err)
	} else if len(sets) > 0 {
		return nil, nil, ArchiveDamaged, "a recover of archive.db did not finish. Run `kanban archive recover`.", nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		// R4: never make an empty archive in place of a lost one.
		_, marked, err := getSetting(ctx, s.db, "archive_created_at")
		if err != nil {
			return plain(err)
		}
		// A lone WAL file can hold rows too (12.42).
		_, copyErr := os.Stat(s.arcCopyPath())
		if _, walErr := os.Stat(path + "-wal"); marked || copyErr == nil || walErr == nil {
			return nil, nil, ArchiveMissing, "archive.db is missing but this board had an archive. Run `kanban archive recover`.", nil
		}
		if !create {
			return nil, nil, ArchiveNone, "", nil
		}
		if err := ensureFile(path); err != nil {
			return plain(err)
		}
	} else if err != nil {
		return plain(err)
	}
	pragmas := arcPragmas
	if fi, err := os.Stat(path); err != nil {
		return plain(err)
	} else if fi.Size() == 0 {
		pragmas = arcNewPragmas
	}
	db, err := sql.Open("sqlite", "file:"+path+pragmas+s.arcPragmas)
	if err != nil {
		return plain(err)
	}
	state, msg, err := s.checkArchive(ctx, db, path)
	if err != nil || state != ArchiveOK {
		db.Close()
		return nil, nil, state, msg, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		db.Close()
		return plain(err)
	}
	return db, fi, ArchiveOK, "", nil
}

// checkArchive migrates db, runs quick_check, and binds the archive to the live file (5.7 steps 3 and 4, 12.14).
// Only evidence of damage gives state damaged. Another failure gives err.
func (s *Service) checkArchive(ctx context.Context, db *sql.DB, path string) (ArchiveState, string, error) {
	if err := migrate(ctx, db, s.now, archiveMigrations, "archive_migrations/*.sql", path); errors.Is(err, errSchemaTooNew) {
		return ArchiveTooNew, "archive.db is from a newer kanban. Upgrade kanban.", nil
	} else if err != nil {
		return unread(ctx, err)
	}
	if damage, err := quickDamage(ctx, db); err != nil {
		return unread(ctx, err)
	} else if damage != "" {
		return ArchiveDamaged, damagedMsg(damage), nil
	}
	return s.bind(ctx, db)
}

// boardID returns the event log epoch and the base name of the live file. They bind the archive to the board (12.14).
func (s *Service) boardID(ctx context.Context) (epoch, file string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT epoch FROM event_log").Scan(&epoch)
	return epoch, filepath.Base(s.path), err
}

// arcMeta returns board_epoch and board_file of an archive.
func arcMeta(ctx context.Context, q querier) (map[string]string, error) {
	meta := map[string]string{}
	err := eachRow(ctx, q, "SELECT key, value FROM archive_meta WHERE key IN ('board_epoch', 'board_file')", nil,
		func(rows *sql.Rows) error {
			var k, v string
			err := rows.Scan(&k, &v)
			meta[k] = v
			return err
		})
	return meta, err
}

// boundTo returns nil when meta binds the archive to this board. Else it returns the foreign message.
func (s *Service) boundTo(ctx context.Context, meta map[string]string) (string, error) {
	epoch, file, err := s.boardID(ctx)
	if err != nil || meta["board_epoch"] == epoch && meta["board_file"] == file {
		return "", err
	}
	owner := "another board file"
	if meta["board_file"] != "" {
		owner += ", named " + meta["board_file"]
	}
	return "archive.db belongs to " + owner + ". Move the archive folder away to start a new archive.", nil
}

// bind binds the archive to this board. Only an archive that never held a ticket goes to the board
// that opens it. The take is one write transaction, so two boards cannot both take it (12.19).
func (s *Service) bind(ctx context.Context, db *sql.DB) (ArchiveState, string, error) {
	meta, err := arcMeta(ctx, db)
	if err != nil {
		return unread(ctx, err)
	}
	if msg, err := s.boundTo(ctx, meta); err != nil || msg == "" {
		return ArchiveOK, "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return unread(ctx, err)
	}
	defer tx.Rollback()
	if meta, err = arcMeta(ctx, tx); err != nil {
		return unread(ctx, err)
	}
	msg, err := s.boundTo(ctx, meta)
	if err != nil || msg == "" {
		return ArchiveOK, "", err
	}
	var used int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM id_floor").Scan(&used); err != nil {
		return unread(ctx, err)
	}
	if used > 0 {
		return ArchiveForeign, msg, nil
	}
	epoch, file, err := s.boardID(ctx)
	if err != nil {
		return "", "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO archive_meta (key, value) VALUES ('board_epoch', ?), ('board_file', ?)
  ON CONFLICT(key) DO UPDATE SET value = excluded.value`, epoch, file)
	if err == nil {
		err = tx.Commit()
	}
	if c := sqliteCode(err); c == sqliteCorrupt || c == sqliteNotADB {
		return ArchiveDamaged, damagedMsg(err.Error()), nil
	} else if err != nil {
		return "", "", err
	}
	return ArchiveOK, "", nil
}

// checkBound returns an unavailable error and sets state foreign when the archive in q is not bound to this board.
func (s *Service) checkBound(ctx context.Context, q querier) error {
	meta, err := arcMeta(ctx, q)
	if err != nil {
		return err
	}
	msg, err := s.boundTo(ctx, meta)
	if err != nil || msg == "" {
		return err
	}
	s.markBad(ArchiveForeign, msg)
	return unavailable("%s", msg)
}

// markBad sets a bad state on the open archive. The next call after arcRetry opens the file again.
func (s *Service) markBad(state ArchiveState, msg string) {
	a := &s.arc
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state, a.msg, a.at = state, msg, time.Now()
}

// markChecked keeps the result of a full check of the open archive (12.31). A failure keeps the
// file damaged until a full check passes.
func (s *Service) markChecked(damage string) {
	a := &s.arc
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checked = s.now()
	if damage == "" {
		a.bad, a.badMsg = nil, ""
		return
	}
	a.bad, a.badMsg = a.fi, damage
	a.state, a.msg, a.at = ArchiveDamaged, damage, time.Now()
}

// unread is the result of a schema that does not read. A passing failure gives err and no state.
func unread(ctx context.Context, err error) (ArchiveState, string, error) {
	if passing(ctx, err) {
		return "", "", err
	}
	return ArchiveDamaged, damagedMsg(err.Error()), nil
}

func damagedMsg(why string) string {
	return "archive.db is damaged: " + why + ". Run `kanban archive recover`."
}

// arcFail sets state damaged when err is a SQLite CORRUPT or NOTADB error and the archive fails
// quick_check. A sound archive means the damage is in the live file. A quick_check that does not
// finish, such as after a cancel, sets no state. It returns err.
func (s *Service) arcFail(ctx context.Context, err error) error {
	if c := sqliteCode(err); c != sqliteCorrupt && c != sqliteNotADB {
		return err
	}
	a := &s.arc
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.db == nil || a.state != ArchiveOK {
		return err
	}
	damage, qErr := quickDamage(ctx, a.db)
	if passing(ctx, qErr) {
		return err
	}
	if qErr != nil {
		damage = qErr.Error()
	}
	if damage != "" {
		a.state, a.msg, a.at = ArchiveDamaged, damagedMsg(damage), time.Now()
	}
	return err
}

// quickDamage runs quick_check on db and returns the first row that shows damage, or "".
// A row about the search index only is not damage (12.31).
func quickDamage(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := checkRows(ctx, db, "PRAGMA quick_check")
	if err != nil || clean(rows) || onlyIndex(rows) {
		return "", err
	}
	return rows[0], nil
}

// archivedHint returns a not_found error that names the archive when the archive has id. Else it returns err.
func (s *Service) archivedHint(ctx context.Context, id int64, err error) error {
	arc, arcErr := s.archive(ctx, false)
	if arcErr != nil {
		return err
	}
	var one int
	if arc.QueryRowContext(ctx, "SELECT 1 FROM archived_tasks WHERE id = ?", id).Scan(&one) != nil {
		return err
	}
	key := TaskKey(id)
	return notFound("task %s is archived; read it with get_archived_task or GET /api/archive/%s", key, key)
}

// archivedAttachment returns an attachment of an archived task and its bytes.
func (s *Service) archivedAttachment(ctx context.Context, id int64) (Attachment, []byte, error) {
	arc, err := s.archive(ctx, false)
	if err != nil {
		return Attachment{}, nil, err
	}
	a := Attachment{ID: id, URL: attachmentURL(id)}
	var data, sum []byte
	var created string
	if err := arc.QueryRowContext(ctx, "SELECT task_id, name, content_type, size, data, created_at, sha256 FROM archived_attachments WHERE id = ?", id).
		Scan(&a.TaskID, &a.Name, &a.ContentType, &a.Size, &data, &created, &sum); err != nil {
		return Attachment{}, nil, s.arcFail(ctx, err)
	}
	if h := sha256.Sum256(data); !bytes.Equal(h[:], sum) {
		return Attachment{}, nil, fmt.Errorf("archived attachment %d: %w", id, errBadDoc)
	}
	a.CreatedAt, err = parseTime(created)
	return a, data, err
}
