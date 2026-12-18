package kanban

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Service holds all task logic and all SQL. All methods are safe for concurrent use.
type Service struct {
	db        *sql.DB
	now       func() time.Time
	writeHook func(Actor)
	// pruneBatch and pruneEvery are 0 for defaultPruneBatch and PruneInterval. Tests set them.
	pruneBatch int
	pruneEvery time.Duration
	// pruneHook runs after each prune batch. eventsHook runs in Events between the head read and
	// the row read. Both are nil outside tests.
	pruneHook  func()
	eventsHook func()
	// watchHook gets each connection that Watch pins. It is nil outside tests.
	watchHook func(*sql.Conn)

	path string    // the live file
	arc  arcHandle // the archive; see archive.go
	// arcBatchBytes is 0 for archiveBatchBytes. Tests set it.
	arcBatchBytes int64
	// arcPragmas is added to the DSN of archive.db. Tests set it.
	arcPragmas string
	// archiveHook runs at each archive stage and syncHook gets PRAGMA synchronous in restore step 1.
	// Both are nil outside tests.
	archiveHook func(stage string) error
	syncHook    func(level int)
	// arcTick starts each later run of the StartArchive loop in place of the hourly ticker. Tests set it.
	arcTick <-chan time.Time
	// arcKick starts a run of the StartArchive loop now. It is nil when the loop does not run.
	arcKick atomic.Pointer[chan struct{}]
}

type options struct {
	now       func() time.Time
	writeHook func(Actor)
}

// Option configures Open.
type Option func(*options)

// WithClock sets the time source. The default is time.Now.
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// WithWriteHook sets a func that gets the actor of each write transaction before the transaction starts.
func WithWriteHook(fn func(Actor)) Option {
	return func(o *options) { o.writeHook = fn }
}

const pragmas = "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// Open creates the directory (0700) and the file (0600) if needed, sets pragmas, and migrates.
func Open(path string, opts ...Option) (*Service, error) { return openWith(path, migrations, opts...) }

// openWith is Open with the migration files from fsys.
func openWith(path string, fsys fs.FS, opts ...Option) (*Service, error) {
	o := options{now: time.Now}
	for _, opt := range opts {
		opt(&o)
	}
	if err := ensureFile(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		return nil, err
	}
	s := &Service{db: db, now: o.now, writeHook: o.writeHook, path: path}
	if err := migrate(context.Background(), db, s.now, fsys, "migrations/*.sql", path); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the live file and the archive.
func (s *Service) Close() error {
	s.arc.mu.Lock()
	defer s.arc.mu.Unlock()
	var arcErr error
	if s.arc.db != nil {
		arcErr, s.arc.db = s.arc.db.Close(), nil
	}
	return errors.Join(s.db.Close(), arcErr)
}

// ensureFile makes the directory (0700) and the file when they do not exist, and sets the file mode to 0600.
func ensureFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	return os.Chmod(path, 0o600)
}

// errSchemaTooNew is in the error of migrate when user_version is above the latest file.
var errSchemaTooNew = errors.New("upgrade kanban")

// migrate applies each migration in fsys that matches glob and is above PRAGMA user_version,
// each in its own transaction. Before it changes a database that has a schema, it writes a backup next to path.
func migrate(ctx context.Context, db *sql.DB, now func() time.Time, fsys fs.FS, glob, path string) error {
	files, err := fs.Glob(fsys, glob)
	if err != nil {
		return err
	}
	numbers := map[string]int{}
	seen := map[int]string{}
	latest := 0
	for _, name := range files {
		n, err := migrationNumber(name)
		if err != nil {
			return err
		}
		if prev, ok := seen[n]; ok {
			return fmt.Errorf("migrations %s and %s have the same number", prev, name)
		}
		numbers[name], seen[n] = n, name
		latest = max(latest, n)
	}
	slices.SortFunc(files, func(a, b string) int { return numbers[a] - numbers[b] })

	v, err := firstVersion(ctx, db)
	if err != nil {
		return err
	}
	bak := ""
	if v >= 1 && v < latest {
		if bak, err = backup(ctx, db, now, path, v); err != nil {
			return fmt.Errorf("backup before migration: %w", err)
		}
	}

	applied := false
	for _, name := range files {
		ran, err := migrateFile(ctx, db, fsys, name, numbers[name], latest)
		if err != nil {
			if bak != "" {
				err = fmt.Errorf("%w (the backup before migration is %s)", err, bak)
			}
			return err
		}
		applied = applied || ran
	}
	// Another process applied the files first, so this backup has no use.
	if bak != "" && !applied {
		os.Remove(bak)
	}
	return nil
}

// firstVersion reads user_version on the first connection. That connection switches a file
// that is not in WAL mode, such as a new file or a restored backup, to WAL. The switch does not
// wait for busy_timeout, so the read tries again while another process holds the lock.
func firstVersion(ctx context.Context, db *sql.DB) (int, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		var v int
		err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
		if sqliteCode(err) != sqliteBusy || time.Now().After(deadline) {
			return v, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// SQLite primary result codes.
const (
	sqliteBusy       = 5
	sqliteLocked     = 6
	sqliteCorrupt    = 11
	sqliteConstraint = 19
	sqliteNotADB     = 26
)

// sqliteCode returns the primary SQLite result code of err, or 0 when err has none.
func sqliteCode(err error) int {
	var se interface{ Code() int }
	if errors.As(err, &se) {
		return se.Code() & 0xff
	}
	return 0
}

// migrateFile applies one file if user_version is below n, and reports whether it did.
// It uses one pinned connection with foreign keys off, so a file can rebuild a parent table
// with no cascade. The file fails if it adds a foreign key violation.
func migrateFile(ctx context.Context, db *sql.DB, fsys fs.FS, name string, n, latest int) (applied bool, err error) {
	// PRAGMA foreign_keys has no effect in a transaction, so pinned sets it before BEGIN.
	err = pinned(ctx, db, "foreign_keys", 0, 1, func(conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var v int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
			return err
		}
		if v > latest {
			return fmt.Errorf("database schema version %d is newer than this binary supports (%d), %w", v, latest, errSchemaTooNew)
		}
		if v >= n {
			return nil
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		if err := applyMigration(ctx, tx, string(body), n); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		applied = true
		return tx.Commit()
	})
	return applied && err == nil, err
}

// pinned runs fn on one connection of db with PRAGMA pragma set to set, then sets it to reset.
// In an open transaction some pragmas do nothing, so it reads the value back. When the value
// is not reset, the pool discards the connection.
func pinned(ctx context.Context, db *sql.DB, pragma string, set, reset int, fn func(*sql.Conn) error) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer func() {
		bg := context.Background()
		var got int
		_, resetErr := conn.ExecContext(bg, fmt.Sprintf("PRAGMA %s = %d", pragma, reset))
		if resetErr == nil {
			resetErr = conn.QueryRowContext(bg, "PRAGMA "+pragma).Scan(&got)
		}
		if resetErr == nil && got != reset {
			resetErr = fmt.Errorf("PRAGMA %s stays %d on a pinned connection", pragma, got)
		}
		if resetErr != nil {
			// ErrBadConn makes the pool discard the connection.
			conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, resetErr)
		}
	}()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA %s = %d", pragma, set)); err != nil {
		return err
	}
	return fn(conn)
}

// applyMigration runs body, checks that it adds no foreign key violation, and sets user_version to n.
func applyMigration(ctx context.Context, tx *sql.Tx, body string, n int) error {
	before, err := fkViolations(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	after, err := fkViolations(ctx, tx)
	if err != nil {
		return err
	}
	for k, n := range after {
		if n > before[k] {
			return fmt.Errorf("foreign key violation: %d rows of %s refer to a missing %s row, %d before the migration", n, k.table, k.parent, before[k])
		}
	}
	_, err = tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(n))
	return err
}

// fkKey is a child table and the parent table of a foreign key.
type fkKey struct{ table, parent string }

// fkViolations counts the rows of PRAGMA foreign_key_check per child and parent table.
// It counts rows, because a table with no rowid gives the same row for each orphan.
func fkViolations(ctx context.Context, tx *sql.Tx) (map[fkKey]int, error) {
	out := map[fkKey]int{}
	err := eachRow(ctx, tx, "PRAGMA foreign_key_check", nil, func(rows *sql.Rows) error {
		var k fkKey
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&k.table, &rowid, &k.parent, &fkid); err != nil {
			return err
		}
		out[k]++
		return nil
	})
	return out, err
}

// backup writes a copy of the database at version v to a new file next to path and returns its path.
// The process id in the name keeps processes that start in the same second apart.
func backup(ctx context.Context, db *sql.DB, now func() time.Time, path string, v int) (string, error) {
	bak := fmt.Sprintf("%s.v%d-%s-%d.bak", path, v, now().UTC().Format("20060102T150405Z"), os.Getpid())
	return bak, vacuumInto(ctx, db, bak)
}

// vacuumInto writes a copy of db to the new file dst with mode 0600.
// VACUUM INTO also copies the commits that are only in the WAL file.
func vacuumInto(ctx context.Context, db *sql.DB, dst string) error {
	// O_EXCL keeps an existing file. VACUUM INTO accepts an empty file.
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		os.Remove(dst)
		return err
	}
	return os.Chmod(dst, 0o600)
}

// migrationNumber returns the NNNN prefix of a NNNN_name.sql file name.
func migrationNumber(name string) (int, error) {
	base := filepath.Base(name)
	num, _, ok := strings.Cut(base, "_")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n < 1 {
		return 0, fmt.Errorf("bad migration name %s, want NNNN_name.sql", base)
	}
	return n, nil
}

// inTx runs fn in one write transaction and commits when fn returns nil.
// It returns an invalid error before the transaction when the actor of ctx is not valid.
func (s *Service) inTx(ctx context.Context, fn func(tx *txn) error) error {
	if err := s.checkWrite(ctx); err != nil {
		return err
	}
	return s.runTx(ctx, nil, fn)
}

// checkWrite validates the actor of ctx and calls the write hook.
func (s *Service) checkWrite(ctx context.Context) error {
	a := ActorFrom(ctx)
	if err := a.Validate(); err != nil {
		return err
	}
	if s.writeHook != nil {
		s.writeHook(a)
	}
	return nil
}

// readTx runs fn in one read transaction. It is a deferred BEGIN, so it does not take the write lock.
func (s *Service) readTx(ctx context.Context, fn func(tx *txn) error) error {
	return s.runTx(ctx, &sql.TxOptions{ReadOnly: true}, fn)
}

// runTx runs fn in one transaction on s.db.
func (s *Service) runTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *txn) error) error {
	return s.runTxOn(ctx, s.db, opts, fn)
}

// beginner is a *sql.DB or a *sql.Conn.
type beginner interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

// runTxOn runs fn in one transaction of b. When fn returns nil, it writes the events of fn and commits.
func (s *Service) runTxOn(ctx context.Context, b beginner, opts *sql.TxOptions, fn func(tx *txn) error) error {
	sqlTx, err := b.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer sqlTx.Rollback()
	tx := &txn{Tx: sqlTx}
	if err := fn(tx); err != nil {
		return err
	}
	if err := s.flush(ctx, tx); err != nil {
		return err
	}
	return sqlTx.Commit()
}

// querier is the read part of *sql.Tx and *txn.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// taskTx runs fn in one transaction and returns the full task with the id that fn returns.
func (s *Service) taskTx(ctx context.Context, fn func(tx *txn) (int64, error)) (Task, error) {
	var task Task
	err := s.inTx(ctx, func(tx *txn) error {
		id, err := fn(tx)
		if err != nil {
			return err
		}
		task, err = loadTask(ctx, tx, id)
		return err
	})
	return task, err
}

// stamp returns the current time as stored text.
func (s *Service) stamp() string { return formatTime(s.now()) }

func formatTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

func parseTime(v string) (time.Time, error) { return time.Parse(time.RFC3339, v) }

// placeholders returns "?,?,..." with n entries.
func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
