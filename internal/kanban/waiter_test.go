package kanban_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

const testPoll = 10 * time.Millisecond

// newWaiterPair opens two Services on one file and a waiter on the first.
// The second Service stands in for another process.
func newWaiterPair(t *testing.T) (*kanban.Waiter, *kanban.Service) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k.db")
	w := kanban.NewWaiter(openAt(t, path), testPoll)
	t.Cleanup(w.Close)
	return w, openAt(t, path)
}

func mustRegister(t *testing.T, w *kanban.Waiter) *kanban.Registration {
	t.Helper()
	r, err := w.Register()
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(r.Unregister)
	return r
}

// wantWake waits for a wake-up on r.
func wantWake(t *testing.T, r *kanban.Registration) {
	t.Helper()
	select {
	case <-r.C():
	case <-r.Done():
		t.Fatal("waiter stopped before the wake-up")
	case <-time.After(watchDeadline):
		t.Fatal("no wake-up before the deadline")
	}
}

// wantNoWake fails if r holds a wake-up.
func wantNoWake(t *testing.T, r *kanban.Registration) {
	t.Helper()
	select {
	case <-r.C():
		t.Fatal("unexpected wake-up")
	default:
	}
}

func TestWaiterWakesOnWriteFromOtherService(t *testing.T) {
	w, other := newWaiterPair(t)
	r := mustRegister(t, w)

	mustCreate(t, other, kanban.CreateTaskInput{Title: "one"})
	wantWake(t, r)
	mustCreate(t, other, kanban.CreateTaskInput{Title: "two"})
	wantWake(t, r)
}

func TestWaiterWakesOnWriteFromSameService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	svc := openAt(t, path)
	w := kanban.NewWaiter(svc, testPoll)
	t.Cleanup(w.Close)
	r := mustRegister(t, w)

	mustCreate(t, svc, kanban.CreateTaskInput{Title: "one"})
	wantWake(t, r)
}

func TestWaiterSlowCallerDoesNotBlock(t *testing.T) {
	w, other := newWaiterPair(t)
	slow := mustRegister(t, w)
	fast := mustRegister(t, w)

	for i := range 3 {
		mustCreate(t, other, kanban.CreateTaskInput{Title: "t"})
		wantWake(t, fast)
		if got := w.Rev(); got < int64(i+1) {
			t.Fatalf("Rev = %d after %d writes", got, i+1)
		}
	}
	// The slow caller holds one coalesced wake-up.
	wantWake(t, slow)
	wantNoWake(t, slow)
}

func TestWaiterUnregister(t *testing.T) {
	w, other := newWaiterPair(t)
	gone := mustRegister(t, w)
	stay := mustRegister(t, w)
	gone.Unregister()
	gone.Unregister()

	mustCreate(t, other, kanban.CreateTaskInput{Title: "one"})
	wantWake(t, stay)
	wantNoWake(t, gone)
}

func TestWaiterCloseSignalsStop(t *testing.T) {
	w, _ := newWaiterPair(t)
	r := mustRegister(t, w)
	w.Close()
	w.Close()

	select {
	case <-r.Done():
	case <-time.After(watchDeadline):
		t.Fatal("Done did not close after Close")
	}
	wantNoWake(t, r)

	late, err := w.Register()
	if err != nil {
		t.Fatalf("Register after Close: %v", err)
	}
	select {
	case <-late.Done():
	default:
		t.Fatal("a registration after Close is not stopped")
	}
	late.Unregister()
}

func TestWaiterStartsAtFirstRegister(t *testing.T) {
	svc, err := kanban.Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc.Close()
	// NewWaiter does not touch the database. Register starts the watch.
	w := kanban.NewWaiter(svc, testPoll)
	defer w.Close()
	if _, err := w.Register(); err == nil {
		t.Fatal("Register on a closed Service: want an error")
	}
}
