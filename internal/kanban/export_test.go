package kanban

import (
	"context"
	"database/sql"
	"time"
)

// DB returns the database handle of s, so external tests can read rows.
func DB(s *Service) *sql.DB { return s.db }

// TestEvent is one event that Emit adds.
type TestEvent struct {
	Name          EventName
	TaskID        int64
	Title         string
	ProjectID     *int64
	PrevProjectID *int64
	Data          any
}

// Emit runs one write transaction that emits evs and then returns fail.
func Emit(ctx context.Context, s *Service, fail error, evs ...TestEvent) error {
	return s.inTx(ctx, func(tx *txn) error {
		for _, e := range evs {
			tx.emit(e.Name, eventRef{TaskID: e.TaskID, Title: e.Title, ProjectID: e.ProjectID, PrevProjectID: e.PrevProjectID}, e.Data)
		}
		return fail
	})
}

// SetPruneBatch sets the number of rows that one prune transaction deletes.
func SetPruneBatch(s *Service, n int) { s.pruneBatch = n }

// SetPruneInterval sets the time between two prunes of StartPrune.
func SetPruneInterval(s *Service, d time.Duration) { s.pruneEvery = d }

// SetPruneHook sets a func that runs after each prune batch.
func SetPruneHook(s *Service, fn func()) { s.pruneHook = fn }

// SetEventsHook sets a func that runs in Events after the head read and before the row read.
func SetEventsHook(s *Service, fn func()) { s.eventsHook = fn }
