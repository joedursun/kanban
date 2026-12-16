package kanban_test

import (
	"errors"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// The catalogue has the names of the design, and no other name.
func TestEventCatalogue(t *testing.T) {
	names := []string{
		"task.created", "task.updated", "task.assigned", "task.moved", "task.reordered", "task.deleted",
		"task.labels_changed", "task.links_changed",
		"comment.added", "comment.edited", "comment.deleted",
		"checklist.added", "checklist.updated", "checklist.deleted", "checklist.item_added",
		"checklist.item_removed", "checklist.item_text_changed", "checklist.item_order_changed",
		"checklist.item_checked", "checklist.item_unchecked",
		"project.created", "project.updated", "project.deleted",
		"note.created", "note.updated", "note.deleted",
		"attachment.added",
		"label.created", "label.updated", "label.deleted",
		"role.created", "role.updated", "role.deleted",
	}
	for _, n := range names {
		if !kanban.IsEventName(n) {
			t.Errorf("IsEventName(%q) = false, want true", n)
		}
	}
	for _, n := range []string{"", "task", "task.bogus", "Task.created", "task.*"} {
		if kanban.IsEventName(n) {
			t.Errorf("IsEventName(%q) = true, want false", n)
		}
	}
}

// Two events of one transaction get the same tx_seq, the first seq, and the actor of the context.
func TestFlushWritesEventsOfOneTransaction(t *testing.T) {
	s, _ := newClockService(t)
	p := mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "Write the flush", Project: "Kanban"})
	start := eventHead(t, s)
	ctx := kanban.WithActor(t.Context(), kanban.AgentActor("worker-1"))

	err := kanban.Emit(ctx, s, nil,
		kanban.TestEvent{Name: kanban.EventTaskMoved, TaskID: task.ID, Data: map[string]any{"n": 1}},
		kanban.TestEvent{Name: kanban.EventTaskAssigned, TaskID: task.ID, Data: map[string]any{"n": 2}},
	)
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskMoved, kanban.EventTaskAssigned)
	if evs[1].Seq != evs[0].Seq+1 {
		t.Fatalf("seqs = %d, %d, want consecutive", evs[0].Seq, evs[1].Seq)
	}
	for i, e := range evs {
		if e.TxSeq != evs[0].Seq {
			t.Errorf("event %d tx_seq = %d, want %d", e.Seq, e.TxSeq, evs[0].Seq)
		}
		if e.Actor != kanban.AgentActor("worker-1") {
			t.Errorf("event %d actor = %+v, want agent worker-1", e.Seq, e.Actor)
		}
		if e.TaskID == nil || *e.TaskID != task.ID {
			t.Errorf("event %d task_id = %v, want %d", e.Seq, e.TaskID, task.ID)
		}
		if e.TaskTitle == nil || *e.TaskTitle != task.Title {
			t.Errorf("event %d task_title = %v, want %q", e.Seq, e.TaskTitle, task.Title)
		}
		if e.ProjectID == nil || *e.ProjectID != p.ID {
			t.Errorf("event %d project_id = %v, want %d", e.Seq, e.ProjectID, p.ID)
		}
		if e.PrevProjectID != nil {
			t.Errorf("event %d prev_project_id = %d, want null", e.Seq, *e.PrevProjectID)
		}
		wantEventData(t, e, map[string]any{"n": i + 1})
	}

	// The next transaction starts a new group.
	if err := kanban.Emit(ctx, s, nil, kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: task.ID}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	next := eventsAfter(t, s, evs[1].Seq)
	if len(next) != 1 || next[0].TxSeq != next[0].Seq {
		t.Fatalf("next events = %+v, want one with tx_seq = seq", next)
	}
}

// The created_at of an event is the clock time in the stored format.
func TestFlushStampsCreatedAt(t *testing.T) {
	s, _ := newClockService(t)
	if err := kanban.Emit(t.Context(), s, nil, kanban.TestEvent{Name: kanban.EventLabelCreated}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	var at string
	if err := kanban.DB(s).QueryRowContext(t.Context(), "SELECT created_at FROM events").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := t0.Format("2006-01-02T15:04:05Z"); at != want {
		t.Fatalf("created_at = %q, want %q", at, want)
	}
}

// A context with no actor gives the user actor. Nil data is an empty object.
func TestFlushDefaults(t *testing.T) {
	s := newService(t)
	if err := kanban.Emit(t.Context(), s, nil, kanban.TestEvent{Name: kanban.EventLabelCreated}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	evs := eventsAfter(t, s, 0)
	wantEventNames(t, evs, kanban.EventLabelCreated)
	e := evs[0]
	if e.Actor != kanban.UserActor() {
		t.Fatalf("actor = %+v, want user", e.Actor)
	}
	if e.TaskID != nil || e.TaskTitle != nil || e.ProjectID != nil || e.PrevProjectID != nil {
		t.Fatalf("board event has task or project columns: %+v", e)
	}
	wantEventData(t, e, map[string]any{})
}

// A task with no row at flush keeps the title and project that the caller gives.
// A task with a row gets its title and project from the row.
func TestFlushTaskReference(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Kanban")
	q := mustProject(t, s, "Other")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "Live"})
	start := eventHead(t, s)
	const gone = int64(999)
	err := kanban.Emit(t.Context(), s, nil,
		kanban.TestEvent{Name: kanban.EventTaskDeleted, TaskID: gone, Title: "Old title", ProjectID: ptr(p.ID)},
		kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: task.ID, Title: "ignored", ProjectID: ptr(q.ID), PrevProjectID: ptr(p.ID)},
		kanban.TestEvent{Name: kanban.EventProjectUpdated, ProjectID: ptr(q.ID)},
	)
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskDeleted, kanban.EventTaskUpdated, kanban.EventProjectUpdated)

	if d := evs[0]; *d.TaskID != gone || *d.TaskTitle != "Old title" || *d.ProjectID != p.ID {
		t.Fatalf("deleted task event = %+v, want task %d, title Old title, project %d", d, gone, p.ID)
	}
	if u := evs[1]; *u.TaskTitle != "Live" || u.ProjectID != nil || *u.PrevProjectID != p.ID {
		t.Fatalf("live task event = %+v, want title Live, no project, prev project %d", u, p.ID)
	}
	if b := evs[2]; b.TaskID != nil || *b.ProjectID != q.ID {
		t.Fatalf("project event = %+v, want no task, project %d", b, q.ID)
	}
}

// A failed transaction and a transaction with no emit write no event row.
func TestFlushWritesNothingOnFailureOrNoEvents(t *testing.T) {
	s := newService(t)
	boom := errors.New("boom")
	err := kanban.Emit(t.Context(), s, boom, kanban.TestEvent{Name: kanban.EventLabelCreated})
	if !errors.Is(err, boom) {
		t.Fatalf("Emit with a failure = %v, want boom", err)
	}
	if err := kanban.Emit(t.Context(), s, nil); err != nil {
		t.Fatalf("Emit with no events: %v", err)
	}
	if evs := eventsAfter(t, s, 0); len(evs) != 0 {
		t.Fatalf("events = %+v, want none", evs)
	}
}

// A name that is not in the catalogue fails the transaction.
func TestFlushRejectsUnknownName(t *testing.T) {
	s := newService(t)
	err := kanban.Emit(t.Context(), s, nil,
		kanban.TestEvent{Name: kanban.EventLabelCreated},
		kanban.TestEvent{Name: "task.bogus"},
	)
	if err == nil {
		t.Fatal("Emit with an unknown name succeeded")
	}
	if evs := eventsAfter(t, s, 0); len(evs) != 0 {
		t.Fatalf("events = %+v, want none", evs)
	}
}

// Data that does not marshal fails the transaction.
func TestFlushRejectsBadData(t *testing.T) {
	s := newService(t)
	err := kanban.Emit(t.Context(), s, nil, kanban.TestEvent{Name: kanban.EventLabelCreated, Data: map[string]any{"f": func() {}}})
	if err == nil {
		t.Fatal("Emit with data that does not marshal succeeded")
	}
	if evs := eventsAfter(t, s, 0); len(evs) != 0 {
		t.Fatalf("events = %+v, want none", evs)
	}
}
