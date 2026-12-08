package kanban_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// Two services on one file write at the same time with no error, and columns stay dense.
func TestTwoServicesWriteAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	services := []*kanban.Service{openAt(t, path), openAt(t, path)}
	const perService = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*perService)
	for i := range perService {
		for _, s := range services {
			wg.Go(func() {
				task, err := s.CreateTask(t.Context(), kanban.CreateTaskInput{Title: fmt.Sprintf("t%d", i)})
				if err == nil && i%2 == 0 {
					_, err = s.MoveTask(t.Context(), task.ID, kanban.MoveInput{Status: kanban.InProgress})
				}
				errs <- err
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent write: %v", err)
		}
	}
	for _, st := range []kanban.Status{kanban.Todo, kanban.InProgress} {
		col := column(t, services[0], st)
		if len(col) != perService {
			t.Fatalf("column %s has %d tasks, want %d", st, len(col), perService)
		}
		for i, task := range col {
			if task.Position != i {
				t.Fatalf("column %s: task %d has position %d, want %d", st, task.ID, task.Position, i)
			}
		}
	}
}

// Reads do not wait while another connection holds the write lock.
func TestReadsDoNotTakeWriteLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	s := openAt(t, path)
	mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban", Labels: []string{"backend"}})

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer conn.ExecContext(t.Context(), "ROLLBACK")

	ctx := t.Context()
	reads := map[string]func() error{
		"ListTasks": func() error {
			_, err := s.ListTasks(ctx, kanban.TaskFilter{Project: "Kanban", Labels: []string{"backend"}})
			return err
		},
		"GetTask":      func() error { _, err := s.GetTask(ctx, task.ID); return err },
		"FindProject":  func() error { _, err := s.FindProject(ctx, "Kanban"); return err },
		"FindLabel":    func() error { _, err := s.FindLabel(ctx, "backend"); return err },
		"ListProjects": func() error { _, err := s.ListProjects(ctx); return err },
		"ListLabels":   func() error { _, err := s.ListLabels(ctx); return err },
	}
	for name, read := range reads {
		start := time.Now()
		if err := read(); err != nil {
			t.Fatalf("%s while the write lock is held: %v", name, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("%s took %v while the write lock is held", name, d)
		}
	}
}

// Two services on one file emit at the same time. A reader never sees a gap in seq,
// and each transaction keeps its events together under one tx_seq.
func TestTwoServicesEmitWithNoGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	services := []*kanban.Service{openAt(t, path), openAt(t, path)}
	reader := openAt(t, path)
	const perService = 30
	ev := kanban.TestEvent{Name: kanban.EventLabelCreated}

	done := make(chan struct{})
	readErr := make(chan error, 1)
	go func() {
		defer close(readErr)
		for {
			select {
			case <-done:
				return
			default:
			}
			if err := checkSeqDense(t, reader); err != nil {
				readErr <- err
				return
			}
		}
	}()

	var wg sync.WaitGroup
	errs := make(chan error, 2*perService)
	for range perService {
		for _, s := range services {
			wg.Go(func() { errs <- kanban.Emit(t.Context(), s, nil, ev, ev) })
		}
	}
	wg.Wait()
	close(done)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent emit: %v", err)
		}
	}
	if err := <-readErr; err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, reader, 0)
	if len(evs) != 2*2*perService {
		t.Fatalf("got %d events, want %d", len(evs), 2*2*perService)
	}
	for i := 0; i < len(evs); i += 2 {
		if evs[i].TxSeq != evs[i].Seq || evs[i+1].TxSeq != evs[i].Seq {
			t.Fatalf("events %d and %d have tx_seq %d and %d, want %d", evs[i].Seq, evs[i+1].Seq, evs[i].TxSeq, evs[i+1].TxSeq, evs[i].Seq)
		}
	}
	if err := checkSeqDense(t, reader); err != nil {
		t.Fatal(err)
	}
}

// checkSeqDense reads all seq values in one query and returns an error if they are not 1..n.
func checkSeqDense(t *testing.T, s *kanban.Service) error {
	rows, err := kanban.DB(s).QueryContext(t.Context(), "SELECT seq FROM events ORDER BY seq")
	if err != nil {
		return err
	}
	defer rows.Close()
	var want int64 = 1
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			return err
		}
		if seq != want {
			return fmt.Errorf("reader sees seq %d before seq %d", seq, want)
		}
		want++
	}
	return rows.Err()
}
