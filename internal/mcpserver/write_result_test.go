package mcpserver_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// writeResultMax is the most characters in each copy of a write result.
const writeResultMax = 1500

// Markers of long text and of comment bodies. A write result must not contain one.
const (
	markSeedDesc    = "ZQMARK-SEED-DESC"
	markProjectDesc = "ZQMARK-PROJECT-DESC"
	markUserBody    = "ZQMARK-USER-BODY"
	markAgentBody   = "ZQMARK-AGENT-BODY"
	markItem        = "ZQMARK-ITEM"
	markCreateDesc  = "ZQMARK-CREATE-DESC"
	markUpdateDesc  = "ZQMARK-UPDATE-DESC"
	markAddBody     = "ZQMARK-ADD-BODY"
	markEditBody    = "ZQMARK-EDIT-BODY"
)

var allMarks = []string{markSeedDesc, markProjectDesc, markUserBody, markAgentBody, markItem,
	markCreateDesc, markUpdateDesc, markAddBody, markEditBody}

// fullTaskKeys are JSON keys of the full task that a write result does not have.
var fullTaskKeys = []string{`"description"`, `"comments"`, `"body"`, `"text"`, `"project_context"`}

// longText returns a text of 10,000 characters that starts with mark.
func longText(mark string) string {
	return mark + strings.Repeat("x", 10000-len(mark))
}

// itemTexts returns n item texts of about size characters. Each starts with markItem.
func itemTexts(n, size int) []string {
	out := make([]string, n)
	for i := range out {
		head := fmt.Sprintf("%s-%02d ", markItem, i)
		out[i] = head + strings.Repeat("y", max(size-len(head), 0))
	}
	return out
}

// itemInputs returns the item inputs of texts.
func itemInputs(texts []string) []kanban.ItemInput {
	out := make([]kanban.ItemInput, len(texts))
	for i, s := range texts {
		out[i] = kanban.ItemInput{Text: s}
	}
	return out
}

// resultCopies returns the text content and the structured content JSON of res.
func resultCopies(t *testing.T, res *mcp.CallToolResult) map[string]string {
	t.Helper()
	return map[string]string{"text": text(res), "structured": mustJSON(t, res.StructuredContent)}
}

// wantShort fails the test when a copy of res has limit or more characters, a marker, or a full task key.
func wantShort(t *testing.T, res *mcp.CallToolResult, limit int) {
	t.Helper()
	for name, data := range resultCopies(t, res) {
		if len(data) >= limit {
			t.Errorf("%s copy is %d characters, want less than %d: %.300s", name, len(data), limit, data)
		}
		for _, s := range slices.Concat(allMarks, fullTaskKeys) {
			if strings.Contains(data, s) {
				t.Errorf("%s copy contains %s", name, s)
			}
		}
	}
}

// wantNeighbors fails the test when the neighbors of a move result are not above and below. "" means an end of the column.
func wantNeighbors(t *testing.T, got mcpserver.MoveResult, above, below string) {
	t.Helper()
	key := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	if key(got.Above) != above || key(got.Below) != below {
		t.Fatalf("move_task %s neighbors = %q, %q, want %q, %q (\"\" is null)", got.Key, key(got.Above), key(got.Below), above, below)
	}
	if (above == "") != (got.Above == nil) || (below == "") != (got.Below == nil) {
		t.Fatalf("move_task %s neighbors = %v, %v, want null only at an end of the column", got.Key, got.Above, got.Below)
	}
}

// writeSeed is a board with task K-1 for the write result tests.
type writeSeed struct {
	task         kanban.Task
	checklist    kanban.Checklist
	userComment  int64
	agentComment int64 // a reply to userComment
}

// seedWriteBoard adds project Kanban and task K-1 with a long description, an ordered checklist of 3 items,
// a user comment and an agent reply.
func seedWriteBoard(t *testing.T, svc *kanban.Service) writeSeed {
	t.Helper()
	ctx := t.Context()
	if _, err := svc.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban", Description: new(markProjectDesc + " of the project")}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	task, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "Seed", Description: longText(markSeedDesc),
		Status: kanban.InProgress, Assignee: kanban.AuthorAgent, AssigneeName: worker, Project: "Kanban",
		Checklists: []kanban.ChecklistInput{{Title: "Steps", Ordered: true, Items: itemInputs(itemTexts(3, 20))}}})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	withUser, err := svc.AddComment(ctx, task.ID, kanban.CommentInput{Body: markUserBody + " from the user"})
	if err != nil {
		t.Fatalf("AddComment user: %v", err)
	}
	userComment := withUser.Comments[0].ID
	withAgent, err := svc.AddComment(kanban.WithActor(ctx, kanban.AgentActor("seed")), task.ID,
		kanban.CommentInput{Body: markAgentBody + " from the agent", ParentID: userComment})
	if err != nil {
		t.Fatalf("AddComment agent: %v", err)
	}
	return writeSeed{task: task, checklist: task.Checklists[0], userComment: userComment,
		agentComment: withAgent.Comments[0].Replies[0].ID}
}

func TestWriteResultsShort(t *testing.T) {
	tests := []struct {
		name  string
		tool  string
		args  func(s writeSeed) map[string]any
		check func(t *testing.T, s writeSeed, res *mcp.CallToolResult)
	}{
		{"create_task", "create_task",
			func(writeSeed) map[string]any {
				return map[string]any{"title": "New", "description": longText(markCreateDesc), "project": "Kanban",
					"checklists": []any{map[string]any{"title": "Plan", "ordered": true, "items": itemTexts(3, 20)}}}
			},
			func(t *testing.T, _ writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.CreateResult](t, res)
				if got.Key != "K-2" || len(got.Checklists) != 1 || len(got.Checklists[0].ItemIDs) != 3 {
					t.Fatalf("create_task = %+v, want K-2 with one checklist of 3 item ids", got)
				}
			}},
		{"update_task", "update_task",
			func(writeSeed) map[string]any {
				return map[string]any{"task": "K-1", "description": longText(markUpdateDesc)}
			},
			func(t *testing.T, _ writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.TaskBrief](t, res)
				if got.Key != "K-1" || got.ChecklistProgress.Total != 3 || got.CommentCount != 2 {
					t.Fatalf("update_task = %+v, want K-1 with 3 items and 2 comments", got)
				}
			}},
		{"move_task", "move_task",
			func(writeSeed) map[string]any { return map[string]any{"task": "K-1", "status": "in_review"} },
			func(t *testing.T, _ writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.MoveResult](t, res)
				if got.Status != kanban.InReview || got.Assignee != kanban.AuthorUser || got.AssigneeName != "" {
					t.Fatalf("move_task = %+v, want in_review, user, no name", got)
				}
				wantNeighbors(t, got, "", "")
			}},
		{"save_checklist create", "save_checklist",
			func(writeSeed) map[string]any {
				return map[string]any{"task": "K-1", "title": "More", "items": []any{map[string]any{"text": markItem + " new"}}}
			},
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.ChecklistResult](t, res)
				if len(got.Checklists) != 1 || got.Checklists[0].ID == s.checklist.ID || got.Checklists[0].Title != "More" ||
					len(got.Checklists[0].Items) != 1 {
					t.Fatalf("save_checklist create = %+v, want only the new checklist", got.Checklists)
				}
			}},
		{"save_checklist edit", "save_checklist",
			func(s writeSeed) map[string]any {
				return map[string]any{"checklist_id": s.checklist.ID, "title": "Renamed"}
			},
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.ChecklistResult](t, res)
				if len(got.Checklists) != 1 || got.Checklists[0].ID != s.checklist.ID || got.Checklists[0].Title != "Renamed" ||
					len(got.Checklists[0].Items) != 3 {
					t.Fatalf("save_checklist edit = %+v, want the edited checklist", got.Checklists)
				}
			}},
		{"delete_checklist", "delete_checklist",
			func(s writeSeed) map[string]any { return map[string]any{"checklist_id": s.checklist.ID} },
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.TaskDeleted](t, res)
				if want := fmt.Sprintf("checklist %d", s.checklist.ID); got.Deleted != want || got.ChecklistProgress.Total != 0 {
					t.Fatalf("delete_checklist = %+v, want %q and no items", got, want)
				}
			}},
		{"check_items", "check_items",
			func(s writeSeed) map[string]any { return map[string]any{"item_ids": []int64{s.checklist.Items[0].ID}} },
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.ChecklistResult](t, res)
				if len(got.Checklists) != 1 {
					t.Fatalf("check_items checklists = %+v, want one", got.Checklists)
				}
				cl := got.Checklists[0]
				if !cl.Items[0].Done || cl.NextItemID == nil || *cl.NextItemID != s.checklist.Items[1].ID {
					t.Fatalf("check_items checklist = %+v, want item 1 done and item 2 next", cl)
				}
			}},
		{"add_comment", "add_comment",
			func(s writeSeed) map[string]any {
				return map[string]any{"task": "K-1", "body": markAddBody + " reply", "reply_to": s.userComment}
			},
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.CommentResult](t, res)
				if got.ThreadID != s.userComment || got.CommentID == s.userComment || got.CommentCount != 3 {
					t.Fatalf("add_comment = %+v, want thread %d and count 3", got, s.userComment)
				}
			}},
		{"edit_comment", "edit_comment",
			func(s writeSeed) map[string]any {
				return map[string]any{"comment_id": s.agentComment, "body": markEditBody + " edited"}
			},
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.CommentResult](t, res)
				if got.CommentID != s.agentComment || got.ThreadID != s.userComment {
					t.Fatalf("edit_comment = %+v, want comment %d in thread %d", got, s.agentComment, s.userComment)
				}
			}},
		{"delete_comment", "delete_comment",
			func(s writeSeed) map[string]any { return map[string]any{"comment_id": s.agentComment} },
			func(t *testing.T, s writeSeed, res *mcp.CallToolResult) {
				got := structured[mcpserver.TaskDeleted](t, res)
				if want := fmt.Sprintf("comment %d", s.agentComment); got.Deleted != want || got.CommentCount != 1 {
					t.Fatalf("delete_comment = %+v, want %q and count 1", got, want)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, cs := newSession(t)
			s := seedWriteBoard(t, svc)
			res := callOK(t, cs, tt.tool, tt.args(s))
			wantShort(t, res, writeResultMax)
			tt.check(t, s, res)
		})
	}
}

// addChecklists adds n unordered checklists of 2 items to a new task and returns the task.
func addChecklists(t *testing.T, svc *kanban.Service, n int) kanban.Task {
	t.Helper()
	in := kanban.CreateTaskInput{Title: fmt.Sprintf("%d checklists", n)}
	for i := range n {
		in.Checklists = append(in.Checklists, kanban.ChecklistInput{Title: fmt.Sprintf("list %d", i), Items: itemInputs(itemTexts(2, 20))})
	}
	task, err := svc.CreateTask(t.Context(), in)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return task
}

// A checklist result has only the saved checklist and no item text.
func TestChecklistResultBounded(t *testing.T) {
	svc, cs := newSession(t)
	task := addChecklists(t, svc, 3)
	items := make([]any, 16)
	for i, s := range itemTexts(16, 50) {
		items[i] = map[string]any{"text": s}
	}

	res := callOK(t, cs, "save_checklist", map[string]any{"task": task.Key, "title": "Big", "ordered": true, "items": items})
	wantShort(t, res, writeResultMax)
	got := structured[mcpserver.ChecklistResult](t, res)
	if len(got.Checklists) != 1 {
		t.Fatalf("save_checklist checklists = %d, want 1", len(got.Checklists))
	}
	cl := got.Checklists[0]
	if cl.Title != "Big" || !cl.Ordered || len(cl.Items) != 16 {
		t.Fatalf("save_checklist checklist = %+v, want Big, ordered, 16 items", cl)
	}
	for i, it := range cl.Items {
		if it.Done || it.Blocked != (i > 0) {
			t.Fatalf("item %d = %+v, want not done and blocked %v", i, it, i > 0)
		}
	}
	if cl.NextItemID == nil || *cl.NextItemID != cl.Items[0].ID {
		t.Fatalf("next_item_id = %v, want %d", cl.NextItemID, cl.Items[0].ID)
	}

	// A delete result has no checklists, so it stays small on a task with many checklists.
	many := addChecklists(t, svc, 20)
	res = callOK(t, cs, "delete_checklist", map[string]any{"checklist_id": many.Checklists[0].ID})
	wantShort(t, res, 400)
	for name, data := range resultCopies(t, res) {
		if strings.Contains(data, `"checklists"`) {
			t.Fatalf("delete_checklist %s copy has a checklists key: %s", name, data)
		}
	}
}

// check_items returns each checklist that holds one of the items, and no other checklist.
func TestCheckItemsAcrossChecklists(t *testing.T) {
	svc, cs := newSession(t)
	task := addChecklists(t, svc, 3)
	a, b := task.Checklists[0], task.Checklists[1]

	res := callOK(t, cs, "check_items", map[string]any{"item_ids": []int64{a.Items[0].ID, b.Items[1].ID}})
	wantShort(t, res, writeResultMax)
	got := structured[mcpserver.ChecklistResult](t, res)
	ids := make([]int64, len(got.Checklists))
	done := map[int64]bool{}
	for i, cl := range got.Checklists {
		ids[i] = cl.ID
		for _, it := range cl.Items {
			done[it.ID] = it.Done
		}
	}
	slices.Sort(ids)
	if want := []int64{a.ID, b.ID}; !slices.Equal(ids, want) {
		t.Fatalf("check_items checklists = %v, want %v", ids, want)
	}
	if !done[a.Items[0].ID] || done[a.Items[1].ID] || done[b.Items[0].ID] || !done[b.Items[1].ID] {
		t.Fatalf("done flags = %v, want only items %d and %d", done, a.Items[0].ID, b.Items[1].ID)
	}
}

// tickClock returns a clock that is one second later at each call.
func tickClock() func() time.Time {
	var mu sync.Mutex
	now := time.Date(2026, 7, 24, 15, 4, 5, 0, time.UTC)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	}
}

// move_task returns the keys of the tasks above and below in board order.
func TestMoveTaskNeighbors(t *testing.T) {
	cs := connect(t, newService(t, kanban.WithClock(tickClock())))
	for _, title := range []string{"one", "two", "three", "four"} {
		callOK(t, cs, "create_task", map[string]any{"title": title})
	}
	move := func(args map[string]any) mcpserver.MoveResult {
		t.Helper()
		res := callOK(t, cs, "move_task", args)
		wantShort(t, res, writeResultMax)
		return structured[mcpserver.MoveResult](t, res)
	}

	wantNeighbors(t, move(map[string]any{"task": "K-3", "before": "K-1"}), "", "K-1")
	wantNeighbors(t, move(map[string]any{"task": "K-2", "status": "in_progress"}), "", "")
	// Done sorts by completion time, newest first.
	wantNeighbors(t, move(map[string]any{"task": "K-4", "status": "done"}), "", "")
	wantNeighbors(t, move(map[string]any{"task": "K-1", "status": "done"}), "", "K-4")
}
