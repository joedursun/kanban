package kanban_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// keepItems returns item inputs that keep the items of cl at the given indexes, in that order.
func keepItems(cl kanban.Checklist, idx ...int) []kanban.ItemInput {
	out := make([]kanban.ItemInput, len(idx))
	for i, j := range idx {
		out[i] = kanban.ItemInput{ID: cl.Items[j].ID, Text: cl.Items[j].Text}
	}
	return out
}

// saveEvents runs SaveChecklist and returns the events that it emits.
func saveEvents(t *testing.T, s *kanban.Service, id int64, in kanban.ChecklistUpdate) []eventRow {
	t.Helper()
	start := eventHead(t, s)
	mustSave(t, s, id, in)
	return eventsAfter(t, s, start)
}

// wantNoChecklistEvents fails the test when evs has a checklist event.
func wantNoChecklistEvents(t *testing.T, evs []eventRow) {
	t.Helper()
	for _, e := range evs {
		if strings.HasPrefix(string(e.Name), "checklist.") {
			t.Fatalf("got event %s, want no checklist event", e.Name)
		}
	}
}

func TestChecklistAddedEvent(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task"})
	start := eventHead(t, s)
	got, err := s.CreateChecklist(t.Context(), task.ID, kanban.ChecklistInput{Title: "list", Ordered: true, Items: newItems("one", "two")})
	if err != nil {
		t.Fatalf("CreateChecklist: %v", err)
	}
	cl := got.Checklists[0]
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventChecklistAdded)
	if evs[0].TaskID == nil || *evs[0].TaskID != task.ID {
		t.Fatalf("task id = %v, want %d", evs[0].TaskID, task.ID)
	}
	wantEventData(t, evs[0], map[string]any{
		"checklist_id": cl.ID, "title": "list", "ordered": true,
		"items": []map[string]any{{"id": cl.Items[0].ID, "text": "one"}, {"id": cl.Items[1].ID, "text": "two"}},
	})
}

func TestTaskCreateAndDeleteEmitNoChecklistEvents(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task", Checklists: []kanban.ChecklistInput{
		{Title: "a", Items: newItems("one", "two")}, {Title: "b", Ordered: true, Items: newItems("x")},
	}})
	wantNoChecklistEvents(t, eventsAfter(t, s, start))

	start = eventHead(t, s)
	if err := s.DeleteTask(t.Context(), task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	wantNoChecklistEvents(t, eventsAfter(t, s, start))
}

func TestChecklistUpdatedEvent(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "one")
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("new"), Ordered: ptr(true)})
	wantEventNames(t, evs, kanban.EventChecklistUpdated)
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "changes": map[string]any{
		"title":   map[string]any{"from": "list", "to": "new"},
		"ordered": map[string]any{"from": false, "to": true},
	}})

	evs = saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Ordered: ptr(false)})
	wantEventNames(t, evs, kanban.EventChecklistUpdated)
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "changes": map[string]any{
		"ordered": map[string]any{"from": true, "to": false},
	}})
}

func TestSaveChecklistNoChangeEmitsNothing(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, true, "one", "two")
	items := keepItems(cl, 0, 1)
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("list"), Ordered: ptr(true), Items: &items})
	wantEventNames(t, evs)
}

func TestChecklistDeletedEvent(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "one", "two")
	mustSetDone(t, s, true, cl.Items[1].ID)
	start := eventHead(t, s)
	if _, err := s.DeleteChecklist(t.Context(), cl.ID); err != nil {
		t.Fatalf("DeleteChecklist: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventChecklistDeleted)
	if evs[0].TaskID == nil || *evs[0].TaskID != taskID {
		t.Fatalf("task id = %v, want %d", evs[0].TaskID, taskID)
	}
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "title": "list", "items": []map[string]any{
		{"id": cl.Items[0].ID, "text": "one", "done": false},
		{"id": cl.Items[1].ID, "text": "two", "done": true},
	}})
}

func TestChecklistItemAddedEvent(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "one", "two")
	items := append(keepItems(cl, 0), kanban.ItemInput{Text: " new "})
	items = append(items, keepItems(cl, 1)...)
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Items: &items})
	wantEventNames(t, evs, kanban.EventChecklistItemAdded)
	added := current(t, s, taskID, cl.ID).Items[1]
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "item_id": added.ID, "text": "new", "position": 1})
}

func TestChecklistItemRemovedEventsInOldOrder(t *testing.T) {
	for range 10 {
		s := newService(t)
		_, cl := withChecklist(t, s, false, "a", "b", "c", "d", "e")
		mustSetDone(t, s, true, cl.Items[3].ID)
		items := keepItems(cl, 2)
		evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Items: &items})
		r := kanban.EventChecklistItemRemoved
		wantEventNames(t, evs, r, r, r, r)
		for i, j := range []int{0, 1, 3, 4} {
			it := cl.Items[j]
			wantEventData(t, evs[i], map[string]any{"checklist_id": cl.ID, "item_id": it.ID, "text": it.Text, "done": j == 3})
		}
	}
}

func TestChecklistItemTextChangedEvent(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "one", "two")
	items := keepItems(cl, 0, 1)
	items[1].Text = "TWO"
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Items: &items})
	wantEventNames(t, evs, kanban.EventChecklistItemTextChanged)
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[1].ID, "from": "two", "to": "TWO"})
}

func TestChecklistItemOrderChangedEvent(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "a", "b", "c", "d")
	items := keepItems(cl, 3, 0, 2)
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Items: &items})
	wantEventNames(t, evs, kanban.EventChecklistItemRemoved, kanban.EventChecklistItemOrderChanged)
	id := func(i int) int64 { return cl.Items[i].ID }
	wantEventData(t, evs[1], map[string]any{"checklist_id": cl.ID,
		"from": []int64{id(0), id(2), id(3)}, "to": []int64{id(3), id(0), id(2)}})
}

func TestChecklistShiftIsNoOrderChange(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "a", "b", "c")
	items := append([]kanban.ItemInput{{Text: "new"}}, keepItems(cl, 0, 2)...)
	evs := saveEvents(t, s, cl.ID, kanban.ChecklistUpdate{Items: &items})
	wantEventNames(t, evs, kanban.EventChecklistItemRemoved, kanban.EventChecklistItemAdded)
}

func TestChecklistItemCheckedEvents(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "a", "b", "c", "d")
	mustSetDone(t, s, true, cl.Items[1].ID)
	start := eventHead(t, s)
	mustSetDone(t, s, true, cl.Items[0].ID, cl.Items[1].ID, cl.Items[2].ID)
	evs := eventsAfter(t, s, start)
	c := kanban.EventChecklistItemChecked
	wantEventNames(t, evs, c, c)
	if evs[0].TxSeq != evs[1].TxSeq {
		t.Fatalf("tx_seq = %d and %d, want one tx", evs[0].TxSeq, evs[1].TxSeq)
	}
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[0].ID, "text": "a", "checklist_done": false, "remaining": 2})
	wantEventData(t, evs[1], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[2].ID, "text": "c", "checklist_done": false, "remaining": 1})

	start = eventHead(t, s)
	mustSetDone(t, s, true, cl.Items[3].ID)
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, c)
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[3].ID, "text": "d", "checklist_done": true, "remaining": 0})

	start = eventHead(t, s)
	mustSetDone(t, s, true, cl.Items[3].ID)
	wantEventNames(t, eventsAfter(t, s, start))
}

func TestChecklistItemUncheckedEvent(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "a", "b")
	mustSetDone(t, s, true, cl.Items[0].ID, cl.Items[1].ID)
	start := eventHead(t, s)
	mustSetDone(t, s, false, cl.Items[1].ID, cl.Items[0].ID)
	evs := eventsAfter(t, s, start)
	u := kanban.EventChecklistItemUnchecked
	wantEventNames(t, evs, u, u)
	wantEventData(t, evs[0], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[1].ID, "text": "b", "checklist_done": false, "remaining": 1})
	wantEventData(t, evs[1], map[string]any{"checklist_id": cl.ID, "item_id": cl.Items[0].ID, "text": "a", "checklist_done": false, "remaining": 2})
}

// Each checklist event has the task, its title and its project.
func TestChecklistEventsEnvelope(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task", Project: "Kanban"})
	start := eventHead(t, s)
	got, err := s.CreateChecklist(t.Context(), task.ID, kanban.ChecklistInput{Title: "list", Items: newItems("a", "b", "c")})
	if err != nil {
		t.Fatalf("CreateChecklist: %v", err)
	}
	cl := got.Checklists[0]
	mustSetDone(t, s, true, cl.Items[0].ID)
	mustSetDone(t, s, false, cl.Items[0].ID)
	items := append(keepItems(cl, 2, 0), kanban.ItemInput{Text: "d"})
	items[0].Text = "C"
	mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("new"), Items: &items})
	if _, err := s.DeleteChecklist(t.Context(), cl.ID); err != nil {
		t.Fatalf("DeleteChecklist: %v", err)
	}
	evs := eventsAfter(t, s, start)
	seen := map[kanban.EventName]bool{}
	for _, e := range evs {
		seen[e.Name] = true
		wantEventRef(t, e, task.ID, "task", &p.ID, nil)
	}
	for _, n := range []kanban.EventName{
		kanban.EventChecklistAdded, kanban.EventChecklistUpdated, kanban.EventChecklistDeleted,
		kanban.EventChecklistItemAdded, kanban.EventChecklistItemRemoved, kanban.EventChecklistItemTextChanged,
		kanban.EventChecklistItemOrderChanged, kanban.EventChecklistItemChecked, kanban.EventChecklistItemUnchecked,
	} {
		if !seen[n] {
			t.Errorf("no %s event", n)
		}
	}
}

// The delete of a checklist with 201 items lists 200 items and sets items_truncated.
func TestChecklistDeletedEventTruncatesItems(t *testing.T) {
	s := newService(t)
	texts := make([]string, 201)
	for i := range texts {
		texts[i] = fmt.Sprint(i)
	}
	_, cl := withChecklist(t, s, false, texts...)
	start := eventHead(t, s)
	if _, err := s.DeleteChecklist(t.Context(), cl.ID); err != nil {
		t.Fatalf("DeleteChecklist: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventChecklistDeleted)
	if items := evs[0].Data["items"].([]any); len(items) != 200 || evs[0].Data["items_truncated"] != true {
		t.Fatalf("items has %d entries, truncated %v; want 200, true", len(items), evs[0].Data["items_truncated"])
	}
}
