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

// SetArchiveHook sets a func that runs at each archive stage. "archive.committed" runs after the
// archive transaction of one batch. "restore.committed" runs after the commit of restore step 1.
// The rolling copy has "copy.checked" (after the integrity check), "copy.written" (after VACUUM INTO
// the temp file), "copy.synced" (after the check and the sync of the temp file, before the rename)
// and "copy.renamed" (after the rename and the directory sync). Recover has "recover.built" (the new
// file is ready, before the swap), "recover.linked" (after the hard links to the recovering names),
// "recover.unlinked" (after the delete of the old WAL and shm files), "recover.moved" (after the rename
// of the new file to archive.db) and "recover.renamed" (after the rename of the recovering files to
// damaged names). "delete.committed" runs after the delete batches, before the compaction.
// "check.row" runs in the row check of the full check, after the read of each doc.
// "auto.selected" runs after the select of each auto-archive batch, before the live lock.
// "auto.done" runs at the end of each run of the StartArchive loop.
// An error from fn stops the call and the call returns it.
func SetArchiveHook(s *Service, fn func(stage string) error) { s.archiveHook = fn }

// SetSyncHook sets a func that gets PRAGMA synchronous inside the transaction of restore step 1.
func SetSyncHook(s *Service, fn func(level int)) { s.syncHook = fn }

// OpenArchiveState opens the archive as an archive call does. It returns the state, the message and the error of the open.
func OpenArchiveState(ctx context.Context, s *Service, create bool) (ArchiveState, string, error) {
	_, err := s.archive(ctx, create)
	s.arc.mu.Lock()
	defer s.arc.mu.Unlock()
	return s.arc.state, s.arc.msg, err
}

// ArchiveDB returns the open archive handle of s, or nil.
func ArchiveDB(s *Service) *sql.DB {
	s.arc.mu.Lock()
	defer s.arc.mu.Unlock()
	return s.arc.db
}

// SetArchiveBatchBytes sets the attachment bytes of one archive batch.
func SetArchiveBatchBytes(s *Service, n int64) { s.arcBatchBytes = n }

// SetArchiveTick sets the channel that starts each later run of the StartArchive loop, in place of the hourly ticker.
func SetArchiveTick(s *Service, tick <-chan time.Time) { s.arcTick = tick }

// SetArchivePragmas adds DSN text such as "&_pragma=max_page_count(8)" to each later open of archive.db.
func SetArchivePragmas(s *Service, dsn string) { s.arcPragmas = dsn }

// ExpireArchiveState makes the kept bad state of the archive old, so the next archive call opens the file again.
func ExpireArchiveState(s *Service) {
	s.arc.mu.Lock()
	defer s.arc.mu.Unlock()
	s.arc.at = time.Time{}
}

// ForceCopy refreshes archive-copy.db also when no copy is due.
func ForceCopy(ctx context.Context, s *Service) (bool, error) { return s.copyArchive(ctx, true, true) }
