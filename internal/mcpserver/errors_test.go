package mcpserver_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckBlockedItem(t *testing.T) {
	svc, cs := newSession(t)
	task := callTask(t, cs, "create_task", map[string]any{
		"title":      "x",
		"checklists": []any{map[string]any{"ordered": true, "items": []string{"Merge PR #240", "Deploy"}}},
	})
	items := task.Checklists[0].Items

	msg := callErr(t, cs, "check_items", map[string]any{"item_ids": []int64{items[1].ID}})
	want := fmt.Sprintf("item %d is blocked by item %d %q", items[1].ID, items[0].ID, "Merge PR #240")
	if !strings.Contains(msg, want) {
		t.Fatalf("error text = %q, want it to contain %q", msg, want)
	}

	// Nothing changed.
	got, err := svc.GetTask(t.Context(), task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.ChecklistProgress.Done != 0 {
		t.Fatalf("progress = %+v, want nothing done", got.ChecklistProgress)
	}
}

func TestToolErrors(t *testing.T) {
	_, cs := newSession(t)
	task := callTask(t, cs, "create_task", map[string]any{"title": "x", "checklists": []any{map[string]any{"items": []string{"a"}}}})
	clID := task.Checklists[0].ID

	tests := []struct {
		name string
		tool string
		args map[string]any
		want string // a substring of the error text
	}{
		{"save_checklist with task and checklist_id", "save_checklist",
			map[string]any{"task": "K-1", "checklist_id": clID, "items": []any{}}, ""},
		{"save_checklist with neither", "save_checklist",
			map[string]any{"items": []any{}}, ""},
		{"create_task unknown status", "create_task",
			map[string]any{"title": "y", "status": "doing"}, validStatuses},
		{"move_task unknown status", "move_task",
			map[string]any{"task": "K-1", "status": "doing"}, validStatuses},
		{"list_tasks unknown status", "list_tasks",
			map[string]any{"status": []string{"doing"}}, validStatuses},
		{"update_task unknown assignee", "update_task",
			map[string]any{"task": "K-1", "assignee": "bot"}, "user, agent"},
		{"get_task unknown task", "get_task",
			map[string]any{"task": "K-999"}, ""},
		{"get_task bad ref", "get_task",
			map[string]any{"task": "X-1"}, ""},
		{"move_task bad anchor", "move_task",
			map[string]any{"task": "K-1", "before": "nope"}, ""},
		{"create_task unknown project", "create_task",
			map[string]any{"title": "y", "project": "nope"}, ""},
		{"add_comment empty body", "add_comment",
			map[string]any{"task": "K-1", "body": "  "}, ""},
		{"add_comment unknown task", "add_comment",
			map[string]any{"task": "K-999", "body": "x"}, ""},
		{"add_comment unknown reply_to", "add_comment",
			map[string]any{"task": "K-1", "body": "x", "reply_to": 999}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := callErr(t, cs, tt.tool, tt.args)
			if msg == "" {
				t.Fatal("error text is empty")
			}
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("error text = %q, want it to contain %q", msg, tt.want)
			}
		})
	}
}
