package kanban

import (
	"cmp"
	"context"
	"time"
)

// Defaults of the event prune.
const (
	DefaultEventRetention = 30 * 24 * time.Hour
	PruneInterval         = time.Hour
	defaultPruneBatch     = 5000
)

// PruneEvents deletes the events that are older than retention and returns the number of deleted rows.
// Each batch finds the highest seq with an older created_at and deletes the oldest rows at or below it,
// so the log stays a contiguous suffix. Each batch is one short write transaction.
// The prune stops after a batch that leaves no old row, so a row that becomes old during the run goes too.
// A retention of 0 deletes nothing. A negative retention gives an invalid error.
// The prune emits no event and does not use the actor of ctx.
func (s *Service) PruneEvents(ctx context.Context, retention time.Duration) (int64, error) {
	if retention < 0 {
		return 0, invalid("retention", "retention %v is negative", retention)
	}
	if retention == 0 {
		return 0, nil
	}
	batch := cmp.Or(s.pruneBatch, defaultPruneBatch)
	var total int64
	for {
		var n int64
		err := s.runTx(ctx, nil, func(tx *txn) error {
			res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE seq IN
				(SELECT seq FROM events WHERE seq <= (SELECT MAX(seq) FROM events WHERE created_at < ?)
				ORDER BY seq LIMIT ?)`, formatTime(s.now().Add(-retention)), batch)
			if err == nil {
				n, err = res.RowsAffected()
			}
			return err
		})
		total += n
		if s.pruneHook != nil {
			s.pruneHook()
		}
		if err != nil || n < int64(batch) {
			return total, err
		}
	}
}

// StartPrune runs PruneEvents once, then each PruneInterval in a new goroutine until ctx ends.
// It sends each error to onErr when onErr is not nil. A retention of 0 does nothing.
// stop ends the goroutine and waits for it.
func (s *Service) StartPrune(ctx context.Context, retention time.Duration, onErr func(error)) (stop func()) {
	if retention <= 0 {
		return func() {}
	}
	prune := func() {
		if _, err := s.PruneEvents(ctx, retention); err != nil && onErr != nil {
			onErr(err)
		}
	}
	prune()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(cmp.Or(s.pruneEvery, PruneInterval))
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				prune()
			}
		}
	}()
	return func() { cancel(); <-done }
}
