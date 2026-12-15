package kanban

import (
	"context"
	"database/sql"
	"time"
)

// AutoArchive archives each Done task whose clock is older than auto_archive_days (5.12). The clock is
// the later of completed_at and restored_at. It reads the setting on each call, and 0 archives nothing.
// It pages by (completed_at, id), so skipped tasks do not stop the tasks after them (12.5). A skip is no error (12.22).
// It returns the number of archived tasks.
func (s *Service) AutoArchive(ctx context.Context) (int, error) {
	days, err := autoArchiveDays(ctx, s.db)
	if err != nil || days == 0 {
		return 0, err
	}
	ctx = WithActor(ctx, UserActor())
	cutoff := formatTime(s.now().Add(-time.Duration(days) * 24 * time.Hour))
	n := 0
	lastAt, lastID := "", int64(0)
	for {
		var ids []int64
		err := eachRow(ctx, s.db, `SELECT id, completed_at FROM tasks WHERE status = ?
  AND max(completed_at, coalesce(restored_at, '')) < ? AND (completed_at, id) > (?, ?)
  ORDER BY completed_at, id LIMIT ?`, []any{Done, cutoff, lastAt, lastID, archiveBatch}, func(rows *sql.Rows) error {
			var id int64
			err := rows.Scan(&id, &lastAt)
			ids, lastID = append(ids, id), id
			return err
		})
		if err != nil || len(ids) == 0 {
			return n, err
		}
		if err := s.hook("auto.selected"); err != nil {
			return n, err
		}
		// A task can change before the live lock, so the archive checks status and clock again (12.30).
		res, err := s.archiveTasks(ctx, ids, archiveOpts{auto: true, only: []Status{Done}, before: cutoff})
		n += len(res.Keys)
		if err != nil || len(ids) < archiveBatch {
			return n, err
		}
	}
}

// StartArchive runs the archive loop in a new goroutine until ctx ends, so a large archive does not
// delay the start (5.12). The first run settles the archive. Each run, at start and each
// ArchiveCheckInterval, checks again a file that failed the full check, archives old Done tasks and
// refreshes the rolling copy when it is due. A delete
// or a large archive in this process starts a run at once (12.4). Each run sends at most one error per
// cause to onErr (12.27). stop ends the goroutine and waits for it.
func (s *Service) StartArchive(ctx context.Context, onErr func(error)) (stop func()) {
	kick := make(chan struct{}, 1)
	kick <- struct{}{} // the first run
	s.arcKick.Store(&kick)
	first := true
	run := func(ctx context.Context) {
		sent := map[string]bool{}
		report := func(err error) {
			if err != nil && ctx.Err() == nil && onErr != nil && !sent[err.Error()] {
				sent[err.Error()] = true
				onErr(err)
			}
		}
		report(s.recheck(ctx))
		if first {
			_, err := s.SettleArchive(ctx)
			report(err)
			first = false
		}
		_, err := s.AutoArchive(ctx)
		report(err)
		_, err = s.CopyArchive(ctx)
		report(err)
		report(s.hook("auto.done"))
	}
	stopLoop := startLoop(ctx, ArchiveCheckInterval, s.arcTick, kick, run)
	return func() {
		s.arcKick.CompareAndSwap(&kick, nil)
		stopLoop()
	}
}

// kickArchive starts a run of the StartArchive loop and reports whether the loop runs in this process.
func (s *Service) kickArchive() bool {
	kick := s.arcKick.Load()
	if kick == nil {
		return false
	}
	select {
	case *kick <- struct{}{}:
	default: // a run is already due
	}
	return true
}
