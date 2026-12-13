package kanban_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

const day = 24 * time.Hour

// mustPrune runs one prune with a context that has no actor and returns the deleted count.
func mustPrune(t *testing.T, s *kanban.Service, retention time.Duration) int64 {
	t.Helper()
	n, err := s.PruneEvents(context.Background(), retention)
	if err != nil {
		t.Fatalf("PruneEvents(%v): %v", retention, err)
	}
	return n
}

// eventSeqs returns the seq of each event row in seq order.
func eventSeqs(t *testing.T, s *kanban.Service) []int64 {
	t.Helper()
	var out []int64
	for _, e := range eventsAfter(t, s, 0) {
		out = append(out, e.Seq)
	}
	return out
}

// The prune deletes the old rows in batches until no old row is left, and keeps the new rows.
func TestPruneEventsBatches(t *testing.T) {
	s, clk := newClockService(t)
	kanban.SetPruneBatch(s, 5)
	batches := 0
	kanban.SetPruneHook(s, func() { batches++ })
	start := eventHead(t, s)
	for range 4 {
		emitN(t, s, 7, 3)
	}
	clk.Advance(31 * day)
	emitN(t, s, 7, 3)

	if n := mustPrune(t, s, 30*day); n != 12 {
		t.Fatalf("deleted = %d, want 12", n)
	}
	if batches != 3 {
		t.Fatalf("batches = %d, want 3 of at most 5 rows", batches)
	}
	wantIDs(t, "event seqs", eventSeqs(t, s), seqRange(start+13, start+15))
	if n := mustPrune(t, s, 30*day); n != 0 {
		t.Fatalf("second prune deleted %d, want 0", n)
	}
}

// A row that becomes old while the prune runs goes in the same run.
func TestPruneEventsRowAgesDuringRun(t *testing.T) {
	s, clk := newClockService(t)
	kanban.SetPruneBatch(s, 5)
	start := eventHead(t, s)
	emitN(t, s, 7, 6)
	clk.Advance(10 * day)
	emitN(t, s, 7, 3)
	clk.Advance(21 * day)
	emitN(t, s, 7, 2)
	kanban.SetPruneHook(s, func() { clk.Advance(10 * day) })

	if n := mustPrune(t, s, 30*day); n != 9 {
		t.Fatalf("deleted = %d, want 9", n)
	}
	wantIDs(t, "event seqs", eventSeqs(t, s), seqRange(start+10, start+11))
}

// The prune deletes every row at or below the highest old seq, so the log stays a contiguous suffix.
// A row with a newer created_at below that seq goes too.
func TestPruneEventsContiguousSuffix(t *testing.T) {
	s, clk := newClockService(t)
	start := eventHead(t, s)
	emitN(t, s, 7, 1)
	clk.Advance(40 * day)
	emitN(t, s, 7, 1)
	clk.Advance(-40 * day)
	emitN(t, s, 7, 1)
	clk.Advance(40 * day)
	emitN(t, s, 7, 2)

	if n := mustPrune(t, s, 30*day); n != 3 {
		t.Fatalf("deleted = %d, want 3", n)
	}
	wantIDs(t, "event seqs", eventSeqs(t, s), seqRange(start+4, start+5))
}

// After a prune that deletes every row, the head keeps its value, a new event gets the next seq,
// and a cursor below the new floor gives truncated.
func TestPruneEventsAllKeepsHead(t *testing.T) {
	s, clk := newClockService(t)
	emitN(t, s, 7, 4)
	_, head, err := s.EventHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := cursorAt(t, s, head-2)
	clk.Advance(31 * day)

	if n := mustPrune(t, s, 30*day); n == 0 {
		t.Fatal("deleted = 0, want all rows")
	}
	if seqs := eventSeqs(t, s); len(seqs) != 0 {
		t.Fatalf("event seqs = %v, want none", seqs)
	}
	if _, got, err := s.EventHead(t.Context()); err != nil || got != head {
		t.Fatalf("head = %d, %v, want %d", got, err, head)
	}
	emitN(t, s, 7, 1)
	wantIDs(t, "event seqs", eventSeqs(t, s), []int64{head + 1})

	res := mustEvents(t, s, kanban.EventsInput{Cursor: old})
	if !res.Truncated {
		t.Fatal("truncated = false for a cursor below the floor")
	}
	wantSeqs(t, res, head+1)
}

// A retention of 0 turns the prune off. A negative retention is an error.
func TestPruneEventsRetentionOff(t *testing.T) {
	s, clk := newClockService(t)
	emitN(t, s, 7, 2)
	clk.Advance(365 * day)
	if n := mustPrune(t, s, 0); n != 0 || len(eventSeqs(t, s)) != 2 {
		t.Fatalf("retention 0 deleted %d rows, want 0", n)
	}
	_, err := s.PruneEvents(t.Context(), -time.Hour)
	wantInvalidField(t, err, "retention")
}

// StartPrune prunes at once, then on each tick, and stops when ctx ends or stop is called.
func TestStartPrune(t *testing.T) {
	s, clk := newClockService(t)
	kanban.SetPruneInterval(s, 5*time.Millisecond)
	emitN(t, s, 7, 2)
	clk.Advance(31 * day)

	ctx, cancel := context.WithCancel(t.Context())
	errs := make(chan error, 10)
	stop := s.StartPrune(ctx, 30*day, func(err error) { errs <- err })
	if seqs := eventSeqs(t, s); len(seqs) != 0 {
		t.Fatalf("event seqs after start = %v, want none", seqs)
	}

	emitN(t, s, 7, 1)
	clk.Advance(31 * day)
	deadline := time.Now().Add(5 * time.Second)
	for len(eventSeqs(t, s)) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the tick did not prune the old event")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not return after ctx ended")
	}
	stop()
	select {
	case err := <-errs:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prune error: %v", err)
		}
	default:
	}
}

// StartPrune with a retention of 0 does nothing and returns a stop func.
func TestStartPruneOff(t *testing.T) {
	s, clk := newClockService(t)
	emitN(t, s, 7, 2)
	clk.Advance(365 * day)
	s.StartPrune(t.Context(), 0, nil)()
	if len(eventSeqs(t, s)) != 2 {
		t.Fatal("retention 0 pruned rows")
	}
}
