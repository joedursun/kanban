package kanban

import (
	"context"
	"database/sql"
	"strconv"
)

// rowQuerier is a *sql.DB, a *sql.Tx or a *txn.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// getSetting returns the value of key in the live settings table, and false when the key is absent.
func getSetting(ctx context.Context, q rowQuerier, key string) (string, bool, error) {
	var v string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return v, err == nil, err
}

// setSetting writes value to key. With keep, an existing value stays.
func setSetting(ctx context.Context, tx *txn, key, value string, keep bool) error {
	q := "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value"
	if keep {
		q = "INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)"
	}
	_, err := tx.ExecContext(ctx, q, key, value)
	return err
}

// autoArchiveDays returns the stored auto_archive_days. A missing or bad value gives the default.
func autoArchiveDays(ctx context.Context, q rowQuerier) (int, error) {
	v, ok, err := getSetting(ctx, q, "auto_archive_days")
	if err != nil || !ok {
		return DefaultAutoArchiveDays, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > AutoArchiveDaysMax {
		return DefaultAutoArchiveDays, nil
	}
	return n, nil
}

// GetSettings returns the board settings.
func (s *Service) GetSettings(ctx context.Context) (Settings, error) {
	days, err := autoArchiveDays(ctx, s.db)
	return Settings{AutoArchiveDays: days}, err
}

// SaveSettings changes the board settings and emits settings.updated. Only the user can change them.
func (s *Service) SaveSettings(ctx context.Context, in SettingsInput) (Settings, error) {
	if ActorFrom(ctx).Kind != AuthorUser {
		return Settings{}, forbidden("only the user can change settings")
	}
	if in.AutoArchiveDays == nil {
		return s.GetSettings(ctx)
	}
	to := *in.AutoArchiveDays
	if to < 0 || to > AutoArchiveDaysMax {
		return Settings{}, invalid("auto_archive_days", "auto_archive_days must be 0 to %d", AutoArchiveDaysMax)
	}
	err := s.inTx(ctx, func(tx *txn) error {
		from, err := autoArchiveDays(ctx, tx)
		if err != nil || from == to {
			return err
		}
		if err := setSetting(ctx, tx, "auto_archive_days", strconv.Itoa(to), false); err != nil {
			return err
		}
		tx.emit(EventSettingsUpdated, onBoard(), payload{"changes": payload{"auto_archive_days": payload{"from": from, "to": to}}})
		return nil
	})
	if err != nil {
		return Settings{}, err
	}
	return Settings{AutoArchiveDays: to}, nil
}
