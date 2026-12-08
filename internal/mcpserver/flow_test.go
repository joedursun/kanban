package mcpserver_test

import (
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

func TestAgentFlow(t *testing.T) {
	svc, cs := newSession(t)
	callOK(t, cs, "save_project", map[string]any{"name": "Kanban"})

	created := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{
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

	// The user assigns the task to the agent, and it is then in the agent queue.
	if _, err := svc.UpdateTask(t.Context(), created.ID, kanban.UpdateTaskInput{Assignee: new(kanban.AuthorAgent)}); err != nil {
		t.Fatalf("UpdateTask(assignee agent): %v", err)
	}
	queue := structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"assignee": "agent"}))
	if len(queue.Tasks) != 1 || queue.Tasks[0].Key != ref || queue.Tasks[0].Assignee != kanban.AuthorAgent {
		t.Fatalf("agent queue = %+v, want %s", queue.Tasks, ref)
	}
	started := callAs[mcpserver.MoveResult](t, cs, "move_task", map[string]any{"task": ref, "status": "in_progress"})
	if started.Status != kanban.InProgress || started.Assignee != kanban.AuthorAgent {
		t.Fatalf("move_task in_progress: status, assignee = %q, %q, want in_progress, agent", started.Status, started.Assignee)
	}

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

	checked := callAs[mcpserver.ChecklistResult](t, cs, "check_items", map[string]any{"item_ids": []int64{cl.Items[0].ID}})
	next := checked.Checklists[0]
	if !next.Items[0].Done || next.Items[1].Blocked || !next.Items[2].Blocked ||
		next.NextItemID == nil || *next.NextItemID != cl.Items[1].ID {
		t.Fatalf("after check_items: %+v", next)
	}

	moved := callAs[mcpserver.MoveResult](t, cs, "move_task", map[string]any{"task": ref, "status": "in_review"})
	if moved.Status != kanban.InReview || moved.Assignee != kanban.AuthorUser || moved.AssigneeName != "" {
		t.Fatalf("move_task in_review: status, assignee, assignee_name = %q, %q, %q, want in_review, user, empty",
			moved.Status, moved.Assignee, moved.AssigneeName)
	}
	queue = structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"assignee": "agent"}))
	if len(queue.Tasks) != 0 {
		t.Fatalf("agent queue after in_review = %+v, want empty", queue.Tasks)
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

// A coordinator gives a task to a worker by name. The worker finds it in its own queue,
// and the hand-back clears the name.
func TestWorkerFlow(t *testing.T) {
	_, cs := newSession(t)
	ref := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "Split the parser", "actor": "coord"}).Key
	callNamed(t, cs, "update_task", map[string]any{"task": ref, "actor": "coord", "assignee": "agent", "assignee_name": worker}, "agent", worker)

	if got, want := listNamed(t, cs, map[string]any{"assignee_name": worker}), []string{ref + " " + worker}; !slices.Equal(got, want) {
		t.Fatalf("worker queue = %q, want %q", got, want)
	}
	if got := listNamed(t, cs, map[string]any{"assignee_name": "none"}); len(got) != 0 {
		t.Fatalf("coordinator queue = %q, want empty", got)
	}

	callNamed(t, cs, "move_task", map[string]any{"task": ref, "status": "in_progress", "actor": worker}, "agent", worker)
	callNamed(t, cs, "move_task", map[string]any{"task": ref, "status": "in_review", "actor": worker}, "user", "")
	callNamed(t, cs, "get_task", map[string]any{"task": ref}, "user", "")
	if got := listNamed(t, cs, map[string]any{"assignee_name": worker}); len(got) != 0 {
		t.Fatalf("worker queue after in_review = %q, want empty", got)
	}
}
