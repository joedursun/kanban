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
