package kanban_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// newItems returns item inputs with no ids.
func newItems(texts ...string) []kanban.ItemInput {
	out := make([]kanban.ItemInput, len(texts))
	for i, text := range texts {
		out[i] = kanban.ItemInput{Text: text}
	}
	return out
}

// withChecklist creates a task with one checklist and returns the task id and the checklist.
func withChecklist(t *testing.T, s *kanban.Service, ordered bool, texts ...string) (int64, kanban.Checklist) {
	t.Helper()
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task"})
	got, err := s.CreateChecklist(t.Context(), task.ID, kanban.ChecklistInput{Title: "list", Ordered: ordered, Items: newItems(texts...)})
	if err != nil {
		t.Fatalf("CreateChecklist: %v", err)
	}
	if len(got.Checklists) != 1 {
		t.Fatalf("task has %d checklists, want 1", len(got.Checklists))
	}
	return task.ID, got.Checklists[0]
}

// checklistOf returns the checklist with the given id from a task.
func checklistOf(t *testing.T, task kanban.Task, id int64) kanban.Checklist {
	t.Helper()
	for _, cl := range task.Checklists {
		if cl.ID == id {
			return cl
		}
	}
	t.Fatalf("task %d has no checklist %d: %+v", task.ID, id, task.Checklists)
	return kanban.Checklist{}
}

// current reads a checklist again through GetTask.
func current(t *testing.T, s *kanban.Service, taskID, checklistID int64) kanban.Checklist {
	t.Helper()
	return checklistOf(t, mustGet(t, s, taskID), checklistID)
}

func itemIDs(cl kanban.Checklist) []int64 {
	out := make([]int64, len(cl.Items))
	for i, it := range cl.Items {
		out[i] = it.ID
	}
	return out
}

func itemTexts(cl kanban.Checklist) []string {
	out := make([]string, len(cl.Items))
	for i, it := range cl.Items {
		out[i] = it.Text
	}
	return out
}

// wantState checks the done and blocked flags of each item, written as "d" (done),
// "b" (blocked), or "-" (neither), and the next item id.
func wantState(t *testing.T, cl kanban.Checklist, next *int64, flags ...string) {
	t.Helper()
	if len(cl.Items) != len(flags) {
		t.Fatalf("checklist has %d items, want %d", len(cl.Items), len(flags))
	}
	for i, it := range cl.Items {
		want := flags[i]
		got := "-"
		switch {
		case it.Done && it.Blocked:
			got = "db"
		case it.Done:
			got = "d"
		case it.Blocked:
			got = "b"
		}
		if got != want {
			t.Fatalf("item %d %q state = %q, want %q (items %+v)", it.ID, it.Text, got, want, cl.Items)
		}
	}
	switch {
	case next == nil && cl.NextItemID != nil:
		t.Fatalf("next_item_id = %d, want nil", *cl.NextItemID)
	case next != nil && (cl.NextItemID == nil || *cl.NextItemID != *next):
		t.Fatalf("next_item_id = %v, want %d", cl.NextItemID, *next)
	}
}

func mustSetDone(t *testing.T, s *kanban.Service, done bool, ids ...int64) kanban.Task {
	t.Helper()
	task, err := s.SetItemsDone(t.Context(), ids, done)
	if err != nil {
		t.Fatalf("SetItemsDone(%v, %v): %v", ids, done, err)
	}
	return task
}

func mustSave(t *testing.T, s *kanban.Service, id int64, in kanban.ChecklistUpdate) kanban.Checklist {
	t.Helper()
	task, err := s.SaveChecklist(t.Context(), id, in)
	if err != nil {
		t.Fatalf("SaveChecklist(%d, %+v): %v", id, in, err)
	}
	return checklistOf(t, task, id)
}

func TestCreateChecklist(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "one", "two", "three")
	if cl.Title != "list" || cl.Ordered {
		t.Fatalf("title, ordered = %q, %v", cl.Title, cl.Ordered)
	}
	if got := itemTexts(cl); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("items = %v", got)
	}
	wantState(t, cl, &cl.Items[0].ID, "-", "-", "-")
	if got := current(t, s, taskID, cl.ID); !slices.Equal(itemTexts(got), itemTexts(cl)) {
		t.Fatalf("GetTask items = %v, want %v", itemTexts(got), itemTexts(cl))
	}

	// A second checklist shows after the first.
	task, err := s.CreateChecklist(t.Context(), taskID, kanban.ChecklistInput{Title: "second"})
	if err != nil {
		t.Fatalf("CreateChecklist: %v", err)
	}
	if len(task.Checklists) != 2 || task.Checklists[0].ID != cl.ID || task.Checklists[1].Title != "second" {
		t.Fatalf("checklists = %+v, want [list second]", task.Checklists)
	}
	if task.Checklists[1].Items == nil {
		t.Fatal("empty checklist items must be [] and not nil")
	}

	_, err = s.CreateChecklist(t.Context(), 99, kanban.ChecklistInput{Items: newItems("x")})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.CreateChecklist(t.Context(), taskID, kanban.ChecklistInput{Items: newItems("ok", "  ")})
	wantInvalidField(t, err, "items")
	if n := len(mustGet(t, s, taskID).Checklists); n != 2 {
		t.Fatalf("failed create left %d checklists, want 2", n)
	}
}

func TestCreateTaskWithChecklists(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Checklists: []kanban.ChecklistInput{
		{Title: "a", Ordered: true, Items: newItems("1", "2")},
		{Title: "b", Items: newItems("3")},
	}})
	if len(task.Checklists) != 2 {
		t.Fatalf("checklists = %+v", task.Checklists)
	}
	a, b := task.Checklists[0], task.Checklists[1]
	if a.Title != "a" || !a.Ordered || b.Title != "b" || b.Ordered {
		t.Fatalf("checklists = %+v", task.Checklists)
	}
	wantState(t, a, &a.Items[0].ID, "-", "b")
	if task.ChecklistProgress != (kanban.Progress{Done: 0, Total: 3}) {
		t.Fatalf("progress = %+v, want 0/3", task.ChecklistProgress)
	}
}

func TestSaveChecklist(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "A", "B", "C", "D")
	ids := itemIDs(cl)
	mustSetDone(t, s, true, ids[1])

	got := mustSave(t, s, cl.ID, kanban.ChecklistUpdate{
		Title:   ptr("renamed"),
		Ordered: ptr(false),
		Items: &[]kanban.ItemInput{
			{ID: ids[3], Text: "D2"},
			{ID: ids[1], Text: "B"},
			{Text: "E"},
		},
	})
	if got.Title != "renamed" {
		t.Fatalf("title = %q", got.Title)
	}
	if texts := itemTexts(got); !slices.Equal(texts, []string{"D2", "B", "E"}) {
		t.Fatalf("items = %v, want [D2 B E]", texts)
	}
	if got.Items[0].ID != ids[3] || got.Items[1].ID != ids[1] {
		t.Fatalf("kept items changed ids: %+v", got.Items)
	}
	wantState(t, got, &ids[3], "-", "d", "-")
	if again := current(t, s, taskID, cl.ID); !slices.Equal(itemTexts(again), itemTexts(got)) {
		t.Fatalf("GetTask items = %v, want %v", itemTexts(again), itemTexts(got))
	}

	// Deleted items are gone.
	_, err := s.SetItemsDone(t.Context(), []int64{ids[0]}, true)
	wantCode(t, err, kanban.CodeNotFound)

	// An empty list is allowed.
	empty := mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("empty"), Items: &[]kanban.ItemInput{}})
	if empty.Items == nil || len(empty.Items) != 0 || empty.NextItemID != nil {
		t.Fatalf("empty checklist = %+v, want [] items and no next item", empty)
	}

	_, err = s.SaveChecklist(t.Context(), 99, kanban.ChecklistUpdate{})
	wantCode(t, err, kanban.CodeNotFound)
}

func TestSaveChecklistInvalid(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "A", "B")
	_, other := withChecklist(t, s, false, "X")
	ids := itemIDs(cl)

	tests := []struct {
		name  string
		items []kanban.ItemInput
	}{
		{"item of other checklist", []kanban.ItemInput{{ID: ids[0], Text: "A"}, {ID: other.Items[0].ID, Text: "X"}}},
		{"duplicate id", []kanban.ItemInput{{ID: ids[0], Text: "A"}, {ID: ids[0], Text: "A"}}},
		{"empty text", []kanban.ItemInput{{ID: ids[0], Text: ""}}},
		{"blank new text", []kanban.ItemInput{{Text: "  "}}},
		{"unknown id", []kanban.ItemInput{{ID: 999, Text: "?"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.SaveChecklist(t.Context(), cl.ID, kanban.ChecklistUpdate{Title: ptr("changed"), Items: &tt.items})
			wantCode(t, err, kanban.CodeInvalid)
			got := current(t, s, taskID, cl.ID)
			if got.Title != "list" || !slices.Equal(itemIDs(got), ids) {
				t.Fatalf("failed save changed the checklist: %+v", got)
			}
		})
	}
	_, err := s.SaveChecklist(t.Context(), cl.ID, kanban.ChecklistUpdate{Items: &[]kanban.ItemInput{{Text: ""}}})
	wantInvalidField(t, err, "items")
}

func TestSaveChecklistKeepsOmittedFields(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, true, "A", "B")
	ids := itemIDs(cl)

	// Items only: the title and the ordered flag stay.
	got := mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Items: &[]kanban.ItemInput{{ID: ids[1], Text: "B"}, {ID: ids[0], Text: "A"}}})
	if got.Title != "list" || !got.Ordered {
		t.Fatalf("title, ordered = %q, %v, want list, true", got.Title, got.Ordered)
	}
	wantIDs(t, "items", itemIDs(got), []int64{ids[1], ids[0]})

	// No items: the items stay.
	got = mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Ordered: ptr(false)})
	if got.Ordered || got.Title != "list" {
		t.Fatalf("title, ordered = %q, %v, want list, false", got.Title, got.Ordered)
	}
	wantIDs(t, "items", itemIDs(got), []int64{ids[1], ids[0]})
	got = mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("")})
	if got.Title != "" || len(got.Items) != 2 {
		t.Fatalf("checklist = %+v, want empty title and two items", got)
	}

	// An explicit empty list removes all items.
	got = mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Items: &[]kanban.ItemInput{}})
	if len(got.Items) != 0 {
		t.Fatalf("items = %+v, want none", got.Items)
	}
}

func TestOrderedChecklistBlocked(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, true, "A", "B", "C")
	if !cl.Ordered {
		t.Fatal("ordered = false, want true")
	}
	a := cl.Items[0].ID
	wantState(t, cl, &a, "-", "b", "b")
}

func TestSetItemsDoneBlockedItem(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, true, "Merge PR #238", "B", "C")
	a, b := cl.Items[0].ID, cl.Items[1].ID

	_, err := s.SetItemsDone(t.Context(), []int64{b}, true)
	wantCode(t, err, kanban.CodeConflict)
	want := fmt.Sprintf("item %d is blocked by item %d %q", b, a, "Merge PR #238")
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	wantState(t, current(t, s, taskID, cl.ID), &a, "-", "b", "b")
}

func TestSetItemsDoneOrder(t *testing.T) {
	s := newService(t)

	taskID, cl := withChecklist(t, s, true, "A", "B", "C")
	a, b, c := cl.Items[0].ID, cl.Items[1].ID, cl.Items[2].ID
	task := mustSetDone(t, s, true, a, b)
	wantState(t, checklistOf(t, task, cl.ID), &c, "d", "d", "-")
	wantState(t, current(t, s, taskID, cl.ID), &c, "d", "d", "-")

	taskID, cl = withChecklist(t, s, true, "A", "B", "C")
	a, b = cl.Items[0].ID, cl.Items[1].ID
	_, err := s.SetItemsDone(t.Context(), []int64{b, a}, true)
	wantCode(t, err, kanban.CodeConflict)
	wantState(t, current(t, s, taskID, cl.ID), &a, "-", "b", "b")
}

func TestUncheckKeepsLaterItemsDone(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, true, "A", "B", "C")
	a, b := cl.Items[0].ID, cl.Items[1].ID
	mustSetDone(t, s, true, a, b)

	task := mustSetDone(t, s, false, a)
	wantState(t, checklistOf(t, task, cl.ID), &a, "-", "d", "b")

	// Setting done on an item that is already done changes nothing, so it does not fail.
	task = mustSetDone(t, s, true, b)
	wantState(t, checklistOf(t, task, cl.ID), &a, "-", "d", "b")
}

func TestUnorderedChecklistNeverBlocks(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, false, "A", "B", "C")
	a, c := cl.Items[0].ID, cl.Items[2].ID
	task := mustSetDone(t, s, true, c)
	wantState(t, checklistOf(t, task, cl.ID), &a, "-", "-", "d")
	task = mustSetDone(t, s, true, a, cl.Items[1].ID)
	wantState(t, checklistOf(t, task, cl.ID), nil, "d", "d", "d")
}

func TestChangeOrderedAndReorder(t *testing.T) {
	s := newService(t)
	_, cl := withChecklist(t, s, true, "A", "B", "C")
	a, b, c := cl.Items[0].ID, cl.Items[1].ID, cl.Items[2].ID
	keep := func(ids ...int64) []kanban.ItemInput {
		texts := map[int64]string{a: "A", b: "B", c: "C"}
		out := make([]kanban.ItemInput, len(ids))
		for i, id := range ids {
			out[i] = kanban.ItemInput{ID: id, Text: texts[id]}
		}
		return out
	}

	got := mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("list"), Ordered: ptr(false), Items: ptr(keep(a, b, c))})
	wantState(t, got, &a, "-", "-", "-")

	got = mustSave(t, s, cl.ID, kanban.ChecklistUpdate{Title: ptr("list"), Ordered: ptr(true), Items: ptr(keep(c, a, b))})
	if !slices.Equal(itemIDs(got), []int64{c, a, b}) {
		t.Fatalf("order = %v, want %v", itemIDs(got), []int64{c, a, b})
	}
	wantState(t, got, &c, "-", "b", "b")
	mustSetDone(t, s, true, c)
}

func TestChecklistProgress(t *testing.T) {
	s := newService(t)
	taskID, first := withChecklist(t, s, false, "A", "B", "C")
	task, err := s.CreateChecklist(t.Context(), taskID, kanban.ChecklistInput{Items: newItems("D", "E")})
	if err != nil {
		t.Fatalf("CreateChecklist: %v", err)
	}
	second := task.Checklists[1]
	task = mustSetDone(t, s, true, first.Items[0].ID, second.Items[1].ID)

	want := kanban.Progress{Done: 2, Total: 5}
	if task.ChecklistProgress != want {
		t.Fatalf("SetItemsDone progress = %+v, want %+v", task.ChecklistProgress, want)
	}
	if got := mustGet(t, s, taskID).ChecklistProgress; got != want {
		t.Fatalf("GetTask progress = %+v, want %+v", got, want)
	}
	list := mustList(t, s, kanban.TaskFilter{})
	if len(list) != 1 || list[0].ChecklistProgress != want {
		t.Fatalf("ListTasks progress = %+v, want %+v", list, want)
	}
}

func TestSetItemsDoneErrors(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "A")
	_, other := withChecklist(t, s, false, "X")

	tests := []struct {
		name string
		ids  []int64
		code string
	}{
		{"empty list", nil, kanban.CodeInvalid},
		{"unknown id", []int64{999}, kanban.CodeNotFound},
		{"two tasks", []int64{cl.Items[0].ID, other.Items[0].ID}, kanban.CodeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.SetItemsDone(t.Context(), tt.ids, true)
			wantCode(t, err, tt.code)
			wantState(t, current(t, s, taskID, cl.ID), &cl.Items[0].ID, "-")
		})
	}
}

func TestDeleteChecklist(t *testing.T) {
	s := newService(t)
	taskID, cl := withChecklist(t, s, false, "A", "B")
	task, err := s.DeleteChecklist(t.Context(), cl.ID)
	if err != nil {
		t.Fatalf("DeleteChecklist: %v", err)
	}
	if task.ID != taskID || task.Checklists == nil || len(task.Checklists) != 0 {
		t.Fatalf("task after delete = %+v, want no checklists", task)
	}
	if task.ChecklistProgress != (kanban.Progress{}) {
		t.Fatalf("progress = %+v, want 0/0", task.ChecklistProgress)
	}
	_, err = s.SetItemsDone(t.Context(), []int64{cl.Items[0].ID}, true)
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.DeleteChecklist(t.Context(), cl.ID)
	wantCode(t, err, kanban.CodeNotFound)
}
