package kanban_test

import (
	"fmt"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// wantNoTask checks that e has task null and the given project_id.
func wantNoTask(t *testing.T, e eventRow, project *int64) {
	t.Helper()
	if e.TaskID != nil || e.TaskTitle != nil {
		t.Errorf("event %d %s task = %v %v, want null", e.Seq, e.Name, fmtID(e.TaskID), e.TaskTitle)
	}
	wantIDPtr(t, e, "project_id", e.ProjectID, project)
	wantIDPtr(t, e, "prev_project_id", e.PrevProjectID, nil)
}

// wantOneTx checks that all events have the tx_seq of the first event.
func wantOneTx(t *testing.T, evs []eventRow) {
	t.Helper()
	for _, e := range evs {
		if e.TxSeq != evs[0].Seq {
			t.Errorf("event %d %s tx = %d, want %d", e.Seq, e.Name, e.TxSeq, evs[0].Seq)
		}
	}
}

func TestProjectCreatedEvent(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	p, err := s.SaveProject(t.Context(), kanban.ProjectInput{Name: "Spike", Color: "#527bde", Description: ptr("Try the idea.")})
	if err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventProjectCreated)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"name": "Spike", "color": "#527bde", "description": "Try the idea."})
}

func TestProjectUpdatedEvent(t *testing.T) {
	s := newService(t)
	p, err := s.SaveProject(t.Context(), kanban.ProjectInput{Name: "Spike", Color: "#527bde", Description: ptr("old")})
	if err != nil {
		t.Fatal(err)
	}
	start := eventHead(t, s)
	if _, err := s.SaveProject(t.Context(), kanban.ProjectInput{ID: p.ID, Name: "Spike 2", Description: ptr("new")}); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventProjectUpdated)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"changes": map[string]any{
		"name":        map[string]any{"from": "Spike", "to": "Spike 2"},
		"description": map[string]any{"from": "old", "to": "new"},
	}})

	start = eventHead(t, s)
	if _, err := s.SaveProject(t.Context(), kanban.ProjectInput{ID: p.ID, Name: "Spike 2", Color: "#527bde", Description: ptr("new")}); err != nil {
		t.Fatal(err)
	}
	wantEventNames(t, eventsAfter(t, s, start))
}

// A project delete gives project.deleted, then task.updated per task in ascending id, all in one tx.
func TestProjectDeletedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Spike")
	mustCreate(t, s, kanban.CreateTaskInput{Title: "other"})
	a := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Project: "Spike"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Project: "Spike", Status: kanban.Done})
	mustNote(t, s, "Spike", kanban.NoteInput{Title: ptr("one")})
	mustNote(t, s, "Spike", kanban.NoteInput{Title: ptr("two")})
	start := eventHead(t, s)

	if err := s.DeleteProject(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventProjectDeleted, kanban.EventTaskUpdated, kanban.EventTaskUpdated)
	wantOneTx(t, evs)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"name": "Spike", "task_ids": []int64{a.ID, b.ID}, "note_count": 2})
	for i, task := range []kanban.Task{a, b} {
		wantEventRef(t, evs[i+1], task.ID, task.Title, nil, &p.ID)
		wantEventData(t, evs[i+1], map[string]any{"changes": map[string]any{
			"project": map[string]any{"from": map[string]any{"id": p.ID, "name": "Spike"}, "to": nil},
		}})
	}
}

func TestProjectDeletedEventTruncatesTaskIDs(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Big")
	for i := range 201 {
		mustCreate(t, s, kanban.CreateTaskInput{Title: fmt.Sprint(i), Project: "Big"})
	}
	start := eventHead(t, s)
	if err := s.DeleteProject(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	if len(evs) != 202 {
		t.Fatalf("got %d events, want 202", len(evs))
	}
	if ids := evs[0].Data["task_ids"].([]any); len(ids) != 200 || evs[0].Data["task_ids_truncated"] != true {
		t.Fatalf("task_ids has %d entries, truncated %v; want 200, true", len(ids), evs[0].Data["task_ids_truncated"])
	}
}

func TestNoteEvents(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Spike")

	start := eventHead(t, s)
	n := mustNote(t, s, "Spike", kanban.NoteInput{Title: ptr("Use SQLite"), Body: ptr("See the ADR."), Pinned: ptr(true)})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventNoteCreated)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"note_id": n.ID, "title": "Use SQLite", "pinned": true, "body": "See the ADR."})

	start = eventHead(t, s)
	if _, err := s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Title: ptr("Use SQLite 3"), Pinned: ptr(false), Body: ptr("See the ADR.")}); err != nil {
		t.Fatal(err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventNoteUpdated)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"note_id": n.ID, "changes": map[string]any{
		"title":  map[string]any{"from": "Use SQLite", "to": "Use SQLite 3"},
		"pinned": map[string]any{"from": true, "to": false},
	}})

	start = eventHead(t, s)
	if _, err := s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Title: ptr("Use SQLite 3")}); err != nil {
		t.Fatal(err)
	}
	wantEventNames(t, eventsAfter(t, s, start))

	start = eventHead(t, s)
	if err := s.DeleteNote(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventNoteDeleted)
	wantNoTask(t, evs[0], &p.ID)
	wantEventData(t, evs[0], map[string]any{"note_id": n.ID, "title": "Use SQLite 3", "pinned": false, "body": "See the ADR."})
}

func TestAttachmentAddedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Spike")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Project: "Spike"})
	start := eventHead(t, s)
	a, err := s.AddAttachment(t.Context(), task.ID, "notes.txt", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventAttachmentAdded)
	wantEventRef(t, evs[0], task.ID, "a", &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{
		"attachment_id": a.ID, "name": "notes.txt", "content_type": a.ContentType, "size": 5, "url": a.URL,
	})
}

func TestLabelCreatedAndUpdatedEvents(t *testing.T) {
	s := newService(t)
	mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Labels: []string{"other"}})

	start := eventHead(t, s)
	l, err := s.SaveLabel(t.Context(), kanban.LabelInput{Name: "needs-design", Color: "#527bde"})
	if err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventLabelCreated)
	wantNoTask(t, evs[0], nil)
	wantEventData(t, evs[0], map[string]any{"label_id": l.ID, "name": "needs-design", "color": "#527bde"})

	// A rename changes no task, so it gives only label.updated.
	mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Labels: []string{"needs-design"}})
	start = eventHead(t, s)
	if _, err := s.SaveLabel(t.Context(), kanban.LabelInput{ID: l.ID, Name: "design", Color: "#000000"}); err != nil {
		t.Fatal(err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventLabelUpdated)
	wantNoTask(t, evs[0], nil)
	wantEventData(t, evs[0], map[string]any{"label_id": l.ID, "changes": map[string]any{
		"name":  map[string]any{"from": "needs-design", "to": "design"},
		"color": map[string]any{"from": "#527bde", "to": "#000000"},
	}})

	start = eventHead(t, s)
	if _, err := s.SaveLabel(t.Context(), kanban.LabelInput{ID: l.ID, Name: "design"}); err != nil {
		t.Fatal(err)
	}
	wantEventNames(t, eventsAfter(t, s, start))
}

// A label delete gives label.deleted, then task.labels_changed per task in ascending id, all in one tx.
func TestLabelDeletedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Spike")
	l := mustLabel(t, s, "bug")
	a := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Labels: []string{"bug", "api"}, Project: "Spike"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "no label"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Labels: []string{"bug"}})
	start := eventHead(t, s)

	if err := s.DeleteLabel(t.Context(), l.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventLabelDeleted, kanban.EventTaskLabelsChanged, kanban.EventTaskLabelsChanged)
	wantOneTx(t, evs)
	wantNoTask(t, evs[0], nil)
	wantEventData(t, evs[0], map[string]any{"label_id": l.ID, "name": "bug", "task_ids": []int64{a.ID, b.ID}})
	wantEventRef(t, evs[1], a.ID, "a", &p.ID, nil)
	wantEventRef(t, evs[2], b.ID, "b", nil, nil)
	for _, e := range evs[1:] {
		wantEventData(t, e, map[string]any{"added": []string{}, "removed": []string{"bug"}})
	}
}

func TestLabelDeletedEventTruncatesTaskIDs(t *testing.T) {
	s := newService(t)
	l := mustLabel(t, s, "bug")
	for i := range 201 {
		mustCreate(t, s, kanban.CreateTaskInput{Title: fmt.Sprint(i), Labels: []string{"bug"}})
	}
	start := eventHead(t, s)
	if err := s.DeleteLabel(t.Context(), l.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	if len(evs) != 202 {
		t.Fatalf("got %d events, want 202", len(evs))
	}
	if ids := evs[0].Data["task_ids"].([]any); len(ids) != 200 || evs[0].Data["task_ids_truncated"] != true {
		t.Fatalf("task_ids has %d entries, truncated %v; want 200, true", len(ids), evs[0].Data["task_ids_truncated"])
	}
}

// A task write that names a new label gives label.created in the tx of the task event.
func TestLabelCreatedByTaskWrite(t *testing.T) {
	s := newService(t)
	mustLabel(t, s, "old")

	start := eventHead(t, s)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Labels: []string{"old", "fresh"}})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventLabelCreated, kanban.EventTaskCreated)
	wantOneTx(t, evs)
	wantNoTask(t, evs[0], nil)
	fresh := labelNamed(t, task, "fresh")
	wantEventData(t, evs[0], map[string]any{"label_id": fresh.ID, "name": "fresh", "color": fresh.Color})

	start = eventHead(t, s)
	task = mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Labels: &[]string{"fresh", "newer"}})
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventLabelCreated, kanban.EventTaskLabelsChanged)
	wantOneTx(t, evs)
	newer := labelNamed(t, task, "newer")
	wantEventData(t, evs[0], map[string]any{"label_id": newer.ID, "name": "newer", "color": newer.Color})
}

func labelNamed(t *testing.T, task kanban.Task, name string) kanban.Label {
	t.Helper()
	for _, l := range task.Labels {
		if l.Name == name {
			return l
		}
	}
	t.Fatalf("task %d has no label %q", task.ID, name)
	return kanban.Label{}
}

func TestRoleCreatedEvent(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	r := mustRole(t, s, "QA", "Test the error states.")
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventRoleCreated)
	wantNoTask(t, evs[0], nil)
	wantEventData(t, evs[0], map[string]any{"role_id": r.ID, "name": "QA", "instructions": "Test the error states."})
}

// role.updated lists only the changed fields. A save with no change emits nothing.
func TestRoleUpdatedEvent(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "QA", "old")
	mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Role: "QA"})
	tests := []struct {
		name string
		in   kanban.RoleInput
		want map[string]any
	}{
		{"both", kanban.RoleInput{ID: r.ID, Name: "Tester", Instructions: ptr("new")}, map[string]any{
			"name":         map[string]any{"from": "QA", "to": "Tester"},
			"instructions": map[string]any{"from": "old", "to": "new"},
		}},
		{"instructions", kanban.RoleInput{ID: r.ID, Instructions: ptr("newer")}, map[string]any{
			"instructions": map[string]any{"from": "new", "to": "newer"},
		}},
		{"name", kanban.RoleInput{ID: r.ID, Name: "QA"}, map[string]any{
			"name": map[string]any{"from": "Tester", "to": "QA"},
		}},
	}
	for _, tt := range tests {
		start := eventHead(t, s)
		if _, err := s.SaveRole(t.Context(), tt.in); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		evs := eventsAfter(t, s, start)
		wantEventNames(t, evs, kanban.EventRoleUpdated)
		wantNoTask(t, evs[0], nil)
		wantEventData(t, evs[0], map[string]any{"role_id": r.ID, "changes": tt.want})
	}

	start := eventHead(t, s)
	if _, err := s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID, Name: "QA", Instructions: ptr("newer")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID}); err != nil {
		t.Fatal(err)
	}
	wantEventNames(t, eventsAfter(t, s, start))
}

// A role delete gives role.deleted, then task.updated per task in ascending id, all in one tx.
func TestRoleDeletedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Spike")
	r := mustRole(t, s, "QA", "Test it.")
	mustRole(t, s, "Other", "")
	a := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Role: "QA", Project: "Spike"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "no role"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "other role", Role: "Other"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Role: "QA", Status: kanban.Done})
	start := eventHead(t, s)

	if err := s.DeleteRole(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventRoleDeleted, kanban.EventTaskUpdated, kanban.EventTaskUpdated)
	wantOneTx(t, evs)
	wantNoTask(t, evs[0], nil)
	wantEventData(t, evs[0], map[string]any{"role_id": r.ID, "name": "QA", "task_ids": []int64{a.ID, b.ID}})
	wantEventRef(t, evs[1], a.ID, "a", &p.ID, nil)
	wantEventRef(t, evs[2], b.ID, "b", nil, nil)
	for _, e := range evs[1:] {
		wantEventData(t, e, map[string]any{"changes": map[string]any{
			"role": map[string]any{"from": map[string]any{"id": r.ID, "name": "QA"}, "to": nil},
		}})
	}
}
