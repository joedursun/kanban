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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		return nil, err
	}
	s := &Service{db: db, now: o.now, writeHook: o.writeHook}
	if err := s.migrate(context.Background(), fsys, path); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error { return s.db.Close() }

// migrate applies each migration in fsys above PRAGMA user_version in its own transaction.
// Before it changes a database that has a schema, it writes a backup next to path.
func (s *Service) migrate(ctx context.Context, fsys fs.FS, path string) error {
	files, err := fs.Glob(fsys, "migrations/*.sql")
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

	v, err := s.firstVersion(ctx)
	if err != nil {
		return err
	}
	bak := ""
	if v >= 1 && v < latest {
		if bak, err = s.backup(ctx, path, v); err != nil {
			return fmt.Errorf("backup before migration: %w", err)
		}
	}

	applied := false
	for _, name := range files {
		ran, err := s.migrateFile(ctx, fsys, name, numbers[name], latest)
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
func (s *Service) firstVersion(ctx context.Context) (int, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		var v int
		err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
		var se interface{ Code() int }
		if err == nil || !errors.As(err, &se) || se.Code()&0xff != sqliteBusy || time.Now().After(deadline) {
			return v, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sqliteBusy is the primary result code SQLITE_BUSY.
const sqliteBusy = 5

// migrateFile applies one file if user_version is below n, and reports whether it did.
// It uses one pinned connection with foreign keys off, so a file can rebuild a parent table
// with no cascade. The file fails if it adds a foreign key violation.
func (s *Service) migrateFile(ctx context.Context, fsys fs.FS, name string, n, latest int) (applied bool, err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	// PRAGMA foreign_keys has no effect in a transaction, so set it before BEGIN.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return false, err
	}
	defer func() {
		// In an open transaction the pragma does nothing, so read the value back.
		bg := context.Background()
		var fk int
		_, onErr := conn.ExecContext(bg, "PRAGMA foreign_keys = ON")
		if onErr == nil {
			onErr = conn.QueryRowContext(bg, "PRAGMA foreign_keys").Scan(&fk)
		}
		if onErr == nil && fk != 1 {
			onErr = errors.New("foreign keys stay off on the migration connection")
		}
		if onErr != nil {
			// ErrBadConn makes the pool discard the connection.
			conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, onErr)
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var v int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return false, err
	}
	if v > latest {
		return false, fmt.Errorf("database schema version %d is newer than this binary supports (%d), upgrade kanban", v, latest)
	}
	if v >= n {
		return false, nil
	}
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		return false, err
	}
	if err := applyMigration(ctx, tx, string(body), n); err != nil {
		return false, fmt.Errorf("migration %s: %w", name, err)
	}
	return true, tx.Commit()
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
// VACUUM INTO also copies the commits that are only in the WAL file.
func (s *Service) backup(ctx context.Context, path string, v int) (string, error) {
	bak := fmt.Sprintf("%s.v%d-%s-%d.bak", path, v, s.now().UTC().Format("20060102T150405Z"), os.Getpid())
	// O_EXCL keeps an existing file. VACUUM INTO accepts an empty file.
	f, err := os.OpenFile(bak, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	f.Close()
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", bak); err != nil {
		os.Remove(bak)
		return "", err
	}
	return bak, os.Chmod(bak, 0o600)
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
	a := ActorFrom(ctx)
	if err := a.Validate(); err != nil {
		return err
	}
	if s.writeHook != nil {
		s.writeHook(a)
	}
	return s.runTx(ctx, nil, fn)
}

// readTx runs fn in one read transaction. It is a deferred BEGIN, so it does not take the write lock.
func (s *Service) readTx(ctx context.Context, fn func(tx *txn) error) error {
	return s.runTx(ctx, &sql.TxOptions{ReadOnly: true}, fn)
}

// runTx runs fn in one transaction. When fn returns nil, it writes the events of fn and commits.
func (s *Service) runTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *txn) error) error {
	sqlTx, err := s.db.BeginTx(ctx, opts)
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
