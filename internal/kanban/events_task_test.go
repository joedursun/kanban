package kanban_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// wantEventRef checks the task, project_id and prev_project_id of an event. A nil pointer means null.
func wantEventRef(t *testing.T, e eventRow, taskID int64, title string, project, prev *int64) {
	t.Helper()
	if e.TaskID == nil || *e.TaskID != taskID {
		t.Errorf("event %d %s task_id = %v, want %d", e.Seq, e.Name, e.TaskID, taskID)
	}
	if e.TaskTitle == nil || *e.TaskTitle != title {
		t.Errorf("event %d %s task_title = %v, want %q", e.Seq, e.Name, e.TaskTitle, title)
	}
	wantIDPtr(t, e, "project_id", e.ProjectID, project)
	wantIDPtr(t, e, "prev_project_id", e.PrevProjectID, prev)
}

func wantIDPtr(t *testing.T, e eventRow, what string, got, want *int64) {
	t.Helper()
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Errorf("event %d %s %s = %v, want %v", e.Seq, e.Name, what, fmtID(got), fmtID(want))
	}
}

func fmtID(p *int64) any {
	if p == nil {
		return "null"
	}
	return *p
}

func mustUpdate(t *testing.T, s *kanban.Service, id int64, in kanban.UpdateTaskInput) kanban.Task {
	t.Helper()
	task, err := s.UpdateTask(t.Context(), id, in)
	if err != nil {
		t.Fatalf("UpdateTask(%d, %+v): %v", id, in, err)
	}
	return task
}

// task.created carries a full snapshot and no child events.
func TestTaskCreatedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Kanban")
	mustLabel(t, s, "bug")
	mustLabel(t, s, "api")
	r := mustRole(t, s, "QA", "Test it.")
	mustCreate(t, s, kanban.CreateTaskInput{Title: "first"})
	start := eventHead(t, s)

	task := mustCreate(t, s, kanban.CreateTaskInput{
		Title: "Add events", Description: "Emit the events.", Assignee: kanban.AuthorAgent, Project: "Kanban", Role: "qa",
		Labels:     []string{"bug", "api"},
		Links:      []string{"PRO-12", "https://github.com/o/r/pull/7"},
		Checklists: []kanban.ChecklistInput{{Title: "Steps", Ordered: true, Items: []kanban.ItemInput{{Text: "one"}, {Text: "two"}}}},
	})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskCreated)
	wantEventRef(t, evs[0], task.ID, "Add events", &p.ID, nil)
	cl := task.Checklists[0]
	wantEventData(t, evs[0], map[string]any{
		"status": "todo", "position": 1, "assignee": "agent", "assignee_name": "", "description": "Emit the events.",
		"role":   map[string]any{"id": r.ID, "name": "QA"},
		"labels": []string{"api", "bug"},
		"links": []map[string]any{
			{"kind": "ticket", "label": "PRO-12", "url": ""},
			{"kind": "pr", "label": "#7", "url": "https://github.com/o/r/pull/7"},
		},
		"checklists": []map[string]any{{
			"id": cl.ID, "title": "Steps", "ordered": true,
			"items": []map[string]any{{"id": cl.Items[0].ID, "text": "one"}, {"id": cl.Items[1].ID, "text": "two"}},
		}},
	})
}

// A task with nothing but a title gives empty lists in the snapshot.
func TestTaskCreatedEventEmptyLists(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "bare", Status: kanban.Backlog})
	evs := eventsAfter(t, s, 0)
	wantEventNames(t, evs, kanban.EventTaskCreated)
	wantEventRef(t, evs[0], task.ID, "bare", nil, nil)
	wantEventData(t, evs[0], map[string]any{
		"status": "backlog", "position": 0, "assignee": "user", "assignee_name": "", "description": "", "role": nil,
		"labels": []string{}, "links": []any{}, "checklists": []any{},
	})
}

// task.updated lists each changed field. A project change sets prev_project_id.
func TestTaskUpdatedEvent(t *testing.T) {
	s := newService(t)
	p1 := mustProject(t, s, "One")
	p2 := mustProject(t, s, "Two")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "old", Description: "d1", Project: "One"})
	start := eventHead(t, s)

	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Title: ptr("new"), Description: ptr("d2"), Project: ptr("Two")})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskUpdated)
	wantEventRef(t, evs[0], task.ID, "new", &p2.ID, &p1.ID)
	wantEventData(t, evs[0], map[string]any{"changes": map[string]any{
		"title":       map[string]any{"from": "old", "to": "new"},
		"description": map[string]any{"from": "d1", "to": "d2"},
		"project":     map[string]any{"from": map[string]any{"id": p1.ID, "name": "One"}, "to": map[string]any{"id": p2.ID, "name": "Two"}},
	}})

	// A project removal gives null, and only the changed field is in changes.
	start = eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Title: ptr("new"), Project: ptr("none")})
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskUpdated)
	wantEventRef(t, evs[0], task.ID, "new", nil, &p2.ID)
	wantEventData(t, evs[0], map[string]any{"changes": map[string]any{
		"project": map[string]any{"from": map[string]any{"id": p2.ID, "name": "Two"}, "to": nil},
	}})
}

// A long description is cut in the payload.
func TestTaskUpdatedEventCutsDescription(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t"})
	start := eventHead(t, s)
	long := strings.Repeat("é", 1001)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Description: &long})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskUpdated)
	wantEventData(t, evs[0], map[string]any{"changes": map[string]any{
		"description": map[string]any{"from": "", "to": long[:2000], "to_truncated": true},
	}})
}

// A role change goes into the changes of task.updated with the id and name. Other fields join it.
func TestTaskUpdatedRoleEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "One")
	qa := mustRole(t, s, "QA", "Test it.")
	rev := mustRole(t, s, "Reviewer", "Read it.")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Project: "One"})
	ref := func(r kanban.Role) map[string]any { return map[string]any{"id": r.ID, "name": r.Name} }
	tests := []struct {
		name string
		in   kanban.UpdateTaskInput
		want map[string]any
	}{
		{"set", kanban.UpdateTaskInput{Role: ptr("QA")}, map[string]any{"from": nil, "to": ref(qa)}},
		{"change with title", kanban.UpdateTaskInput{Title: ptr("u"), Role: ptr(fmt.Sprint(rev.ID))}, map[string]any{"from": ref(qa), "to": ref(rev)}},
		{"clear", kanban.UpdateTaskInput{Role: ptr("none")}, map[string]any{"from": ref(rev), "to": nil}},
	}
	for _, tt := range tests {
		start := eventHead(t, s)
		task = mustUpdate(t, s, task.ID, tt.in)
		evs := eventsAfter(t, s, start)
		wantEventNames(t, evs, kanban.EventTaskUpdated)
		wantEventRef(t, evs[0], task.ID, task.Title, &p.ID, nil)
		changes := map[string]any{"role": tt.want}
		if tt.in.Title != nil {
			changes["title"] = map[string]any{"from": "t", "to": "u"}
		}
		wantEventData(t, evs[0], map[string]any{"changes": changes})
	}

	// An update to the same role, or a clear of no role, emits nothing.
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr("QA")})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr("qa")})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr(fmt.Sprint(qa.ID))})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr("")})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr("0")})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskUpdated)
	wantEventData(t, evs[0], map[string]any{"changes": map[string]any{"role": map[string]any{"from": ref(qa), "to": nil}}})
}

// An update that sets the stored values emits nothing.
func TestTaskUpdateNoChangeEmitsNothing(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "One")
	r := mustRole(t, s, "QA", "")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "same", Description: "d", Project: "One", Role: "QA",
		Labels: []string{"bug"}, Links: []string{"PRO-1"}})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Title: ptr("same")})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Title: ptr(" same "), Description: ptr("d"), Project: ptr("One"),
		Assignee: ptr(kanban.AuthorUser), Labels: &[]string{"bug"}, Links: &[]string{"PRO-1"}, Role: ptr("qa")})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: ptr(fmt.Sprint(r.ID))})
	if evs := eventsAfter(t, s, start); len(evs) != 0 {
		wantEventNames(t, evs)
	}
}

// update_task with a new assignee gives task.assigned with reason set.
func TestTaskAssignedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "One")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Project: "One"})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent)})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskAssigned)
	wantEventRef(t, evs[0], task.ID, "t", &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{"from": "user", "to": "agent", "from_name": "", "to_name": "", "reason": "set"})
}

// A change of the assignee or of assignee_name gives one task.assigned with both names.
func TestTaskAssignedEventNames(t *testing.T) {
	tests := []struct {
		name  string
		start assignment
		in    kanban.UpdateTaskInput
		want  map[string]any
	}{
		{"user to worker", toUser, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)},
			map[string]any{"from": "user", "to": "agent", "from_name": "", "to_name": worker, "reason": "set"}},
		{"agent to worker", toAgent, kanban.UpdateTaskInput{AssigneeName: ptr(worker)},
			map[string]any{"from": "agent", "to": "agent", "from_name": "", "to_name": worker, "reason": "set"}},
		{"worker to other worker", toWorker, kanban.UpdateTaskInput{AssigneeName: ptr(toOtherWorker.name)},
			map[string]any{"from": "agent", "to": "agent", "from_name": worker, "to_name": toOtherWorker.name, "reason": "set"}},
		{"worker cleared", toWorker, kanban.UpdateTaskInput{AssigneeName: ptr("")},
			map[string]any{"from": "agent", "to": "agent", "from_name": worker, "to_name": "", "reason": "set"}},
		{"worker to user", toWorker, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorUser)},
			map[string]any{"from": "agent", "to": "user", "from_name": worker, "to_name": "", "reason": "set"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newService(t)
			task := mustCreateAssigned(t, s, kanban.Todo, tt.start)
			start := eventHead(t, s)
			mustUpdate(t, s, task.ID, tt.in)
			evs := eventsAfter(t, s, start)
			wantEventNames(t, evs, kanban.EventTaskAssigned)
			wantEventRef(t, evs[0], task.ID, "t", nil, nil)
			wantEventData(t, evs[0], tt.want)
		})
	}
}

// An update that keeps the assignee and assignee_name emits nothing.
func TestTaskAssignedEventNoChange(t *testing.T) {
	s := newService(t)
	task := mustCreateAssigned(t, s, kanban.Todo, toWorker)
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent)})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{AssigneeName: ptr(worker)})
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)})
	if evs := eventsAfter(t, s, start); len(evs) != 0 {
		wantEventNames(t, evs)
	}
}

// task.created carries assignee_name. CreateTask emits no task.assigned.
func TestTaskCreatedEventAssigneeName(t *testing.T) {
	s := newService(t)
	task := mustCreateAssigned(t, s, kanban.Todo, toWorker)
	evs := eventsAfter(t, s, 0)
	wantEventNames(t, evs, kanban.EventTaskCreated)
	wantEventRef(t, evs[0], task.ID, "t", nil, nil)
	wantEventData(t, evs[0], map[string]any{
		"status": "todo", "position": 0, "assignee": "agent", "assignee_name": worker, "description": "", "role": nil,
		"labels": []string{}, "links": []any{}, "checklists": []any{},
	})
}

// A move that is no hand-back keeps the name and emits no task.assigned.
// The hand-back of a worker task gives task.assigned with from_name.
func TestTaskMovedEventWithHandBackName(t *testing.T) {
	s := newService(t)
	task := mustCreateAssigned(t, s, kanban.Todo, toWorker)
	start := eventHead(t, s)
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InProgress})
	wantEventNames(t, eventsAfter(t, s, start), kanban.EventTaskMoved)

	start = eventHead(t, s)
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InReview})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskMoved, kanban.EventTaskAssigned)
	wantEventData(t, evs[1], map[string]any{"from": "agent", "to": "user", "from_name": worker, "to_name": "", "reason": "hand_back"})
}

// A status change gives task.moved. A hand-back adds task.assigned in the same transaction.
// The tasks that shift in both columns get no event.
func TestTaskMovedEventWithHandBack(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "One")
	mustCreateTitles(t, s, kanban.InReview, "r0", "r1", "r2")
	mustCreateTitles(t, s, kanban.InProgress, "a")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Status: kanban.InProgress, Assignee: kanban.AuthorAgent, Project: "One"})
	mustCreateTitles(t, s, kanban.InProgress, "below")
	start := eventHead(t, s)

	r := column(t, s, kanban.InReview)
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InReview, BeforeID: &r[1].ID})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskMoved, kanban.EventTaskAssigned)
	for _, e := range evs {
		wantEventRef(t, e, task.ID, "t", &p.ID, nil)
		if e.TxSeq != evs[0].Seq {
			t.Errorf("event %d tx_seq = %d, want %d", e.Seq, e.TxSeq, evs[0].Seq)
		}
	}
	wantEventData(t, evs[0], map[string]any{
		"from": map[string]any{"status": "in_progress", "position": 1},
		"to":   map[string]any{"status": "in_review", "position": 1},
	})
	wantEventData(t, evs[1], map[string]any{"from": "agent", "to": "user", "from_name": "", "to_name": "", "reason": "hand_back"})
}

// A move to done has position 0. A task that is already the user's gets no task.assigned.
func TestTaskMovedEventToDone(t *testing.T) {
	s := newService(t)
	mustCreateTitles(t, s, kanban.Todo, "a")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t"})
	start := eventHead(t, s)
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.Done})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskMoved)
	wantEventRef(t, evs[0], task.ID, "t", nil, nil)
	wantEventData(t, evs[0], map[string]any{
		"from": map[string]any{"status": "todo", "position": 1},
		"to":   map[string]any{"status": "done", "position": 0},
	})
}

// A move in the own column gives task.reordered for that task only. A move to the same place emits nothing.
func TestTaskReorderedEvent(t *testing.T) {
	s := newService(t)
	tasks := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	start := eventHead(t, s)
	mustMove(t, s, tasks[2].ID, kanban.MoveInput{BeforeID: &tasks[0].ID})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskReordered)
	wantEventRef(t, evs[0], tasks[2].ID, "c", nil, nil)
	wantEventData(t, evs[0], map[string]any{"status": "todo", "from_position": 2, "to_position": 0})

	start = eventHead(t, s)
	mustMove(t, s, tasks[2].ID, kanban.MoveInput{BeforeID: &tasks[0].ID})
	mustMove(t, s, tasks[1].ID, kanban.MoveInput{})
	if evs := eventsAfter(t, s, start); len(evs) != 0 {
		wantEventNames(t, evs)
	}
}

// task.deleted carries a snapshot with cascade counts and emits no child events.
func TestTaskDeletedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "One")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "gone", Status: kanban.InProgress, Assignee: kanban.AuthorAgent, AssigneeName: worker,
		Project: "One", Labels: []string{"b", "a"},
		Checklists: []kanban.ChecklistInput{{Title: "x", Items: []kanban.ItemInput{{Text: "1"}, {Text: "2"}}}, {Title: "y"}}})
	mustCreateTitles(t, s, kanban.InProgress, "below")
	withComment, err := s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "hi"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if _, err := s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "re", ParentID: withComment.Comments[0].ID}); err != nil {
		t.Fatalf("AddComment reply: %v", err)
	}
	mustAttach(t, s, task.ID, "shot.png", pngData)
	start := eventHead(t, s)

	if err := s.DeleteTask(t.Context(), task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskDeleted)
	wantEventRef(t, evs[0], task.ID, "gone", &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{
		"status": "in_progress", "assignee": "agent", "assignee_name": worker, "labels": []string{"a", "b"},
		"counts": map[string]any{"comments": 2, "checklists": 2, "items": 2, "attachments": 1},
	})
}

// task.labels_changed lists the added and removed names.
func TestTaskLabelsChangedEvent(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "One")
	mustLabel(t, s, "c")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Project: "One", Labels: []string{"a", "b"}})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Labels: &[]string{"c", "b"}})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskLabelsChanged)
	wantEventRef(t, evs[0], task.ID, "t", &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{"added": []string{"c"}, "removed": []string{"a"}})
}

// task.links_changed carries the old and the new list.
func TestTaskLinksChangedEvent(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Links: []string{"PRO-1"}})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Links: &[]string{"PRO-1", "https://example.com/x"}})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskLinksChanged)
	wantEventRef(t, evs[0], task.ID, "t", nil, nil)
	wantEventData(t, evs[0], map[string]any{
		"from": []map[string]any{{"kind": "ticket", "label": "PRO-1", "url": ""}},
		"to": []map[string]any{
			{"kind": "ticket", "label": "PRO-1", "url": ""},
			{"kind": "url", "label": "example.com", "url": "https://example.com/x"},
		},
	})
}

// One update that changes several groups emits one event per group in a fixed order.
func TestTaskUpdateEventOrder(t *testing.T) {
	s := newService(t)
	mustLabel(t, s, "x")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t"})
	start := eventHead(t, s)
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Title: ptr("u"), Assignee: ptr(kanban.AuthorAgent),
		Labels: &[]string{"x"}, Links: &[]string{"PRO-2"}})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventTaskUpdated, kanban.EventTaskAssigned, kanban.EventTaskLabelsChanged, kanban.EventTaskLinksChanged)
}
