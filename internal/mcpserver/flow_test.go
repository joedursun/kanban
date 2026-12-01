package mcpserver_test

import (
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

func TestAgentFlow(t *testing.T) {
	svc, cs := newSession(t)
	callOK(t, cs, "save_project", map[string]any{"name": "Kanban"})

	created := callTask(t, cs, "create_task", map[string]any{
		"title":   "Roll out the API",
		"status":  "todo",
		"project": "Kanban",
		"labels":  []string{"backend"},
		"links":   []string{"https://linear.app/acme/issue/PRO-1256/rollout", "https://github.com/acme/api/pull/238"},
		"checklists": []any{map[string]any{
			"title": "Rollout", "ordered": true, "items": []string{"Merge PR #238", "Merge PR #240", "Deploy"},
		}},
	})
	ref := created.Key

	got := callTask(t, cs, "get_task", map[string]any{"task": ref})
	if len(got.Checklists) != 1 {
		t.Fatalf("get_task checklists = %+v", got.Checklists)
	}
	cl := got.Checklists[0]
	if !cl.Ordered || cl.NextItemID == nil || *cl.NextItemID != cl.Items[0].ID {
		t.Fatalf("checklist = %+v, want ordered with next item %d", cl, cl.Items[0].ID)
	}
	if cl.Items[0].Blocked || !cl.Items[1].Blocked || !cl.Items[2].Blocked {
		t.Fatalf("blocked flags = %+v, want false, true, true", cl.Items)
	}

	checked := callTask(t, cs, "check_items", map[string]any{"item_ids": []int64{cl.Items[0].ID}})
	next := checked.Checklists[0]
	if !next.Items[0].Done || next.Items[1].Blocked || !next.Items[2].Blocked ||
		next.NextItemID == nil || *next.NextItemID != cl.Items[1].ID {
		t.Fatalf("after check_items: %+v", next)
	}

	moved := callTask(t, cs, "move_task", map[string]any{"task": ref, "status": "in_review"})
	if moved.Status != kanban.InReview {
		t.Fatalf("move_task status = %q", moved.Status)
	}

	list := structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"query": "pro-1256"}))
	if len(list.Tasks) != 1 || list.Tasks[0].Key != ref {
		t.Fatalf("list_tasks query = %+v, want %s", list.Tasks, ref)
	}

	// The MCP view and the service view of the task are the same.
	viaMCP := callTask(t, cs, "get_task", map[string]any{"task": ref})
	viaSvc, err := svc.GetTask(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if a, b := mustJSON(t, viaMCP), mustJSON(t, viaSvc); a != b {
		t.Fatalf("MCP task differs from service task:\nmcp     %s\nservice %s", a, b)
	}
	if a, b := mustJSON(t, list.Tasks[0].Links), mustJSON(t, viaSvc.Links); a != b {
		t.Fatalf("list_tasks links %s, service links %s", a, b)
	}
}
