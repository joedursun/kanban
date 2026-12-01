package kanban

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Service holds all task logic and all SQL. All methods are safe for concurrent use.
type Service struct {
	db  *sql.DB
	now func() time.Time
}

type options struct {
	now func() time.Time
}

// Option configures Open.
type Option func(*options)

// WithClock sets the time source. The default is time.Now.
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

const pragmas = "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// Open creates the directory (0700) and the file (0600) if needed, sets pragmas, and migrates.
func Open(path string, opts ...Option) (*Service, error) {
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
	s := &Service{db: db, now: o.now}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error { return s.db.Close() }

// migrate applies each embedded migration above PRAGMA user_version in its own transaction.
func (s *Service) migrate(ctx context.Context) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	latest := 0
	for _, name := range files {
		n, err := migrationNumber(name)
		if err != nil {
			return err
		}
		latest = max(latest, n)
	}
	for _, name := range files {
		n, _ := migrationNumber(name)
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			var v int
			if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
				return err
			}
			if v > latest {
				return fmt.Errorf("database schema version %d is newer than this binary supports (%d), upgrade kanban", v, latest)
			}
			if v >= n {
				return nil
			}
			body, err := migrations.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(body)); err != nil {
				return fmt.Errorf("migration %s: %w", name, err)
			}
			_, err = tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(n))
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func migrationNumber(name string) (int, error) {
	base := filepath.Base(name)
	n, err := strconv.Atoi(base[:strings.IndexByte(base, '_')])
	if err != nil {
		return 0, fmt.Errorf("bad migration name %s", base)
	}
	return n, nil
}

// inTx runs fn in one write transaction and commits when fn returns nil.
func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return s.runTx(ctx, nil, fn)
}

// readTx runs fn in one read transaction. It is a deferred BEGIN, so it does not take the write lock.
func (s *Service) readTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return s.runTx(ctx, &sql.TxOptions{ReadOnly: true}, fn)
}

func (s *Service) runTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// taskTx runs fn in one transaction and returns the full task with the id that fn returns.
func (s *Service) taskTx(ctx context.Context, fn func(tx *sql.Tx) (int64, error)) (Task, error) {
	var task Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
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
