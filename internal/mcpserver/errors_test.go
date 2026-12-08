package mcpserver_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

func TestCheckBlockedItem(t *testing.T) {
	svc, cs := newSession(t)
	task := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{
		"title":      "x",
		"checklists": []any{map[string]any{"ordered": true, "items": []string{"Merge PR #240", "Deploy"}}},
	})
	items := task.Checklists[0].ItemIDs

	msg := callErr(t, cs, "check_items", map[string]any{"item_ids": []int64{items[1]}})
	want := fmt.Sprintf("item %d is blocked by item %d %q", items[1], items[0], "Merge PR #240")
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
	svc, cs := newSession(t)
	task := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "x", "checklists": []any{map[string]any{"items": []string{"a"}}}})
	clID := task.Checklists[0].ID
	withComment, err := svc.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "by the user"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	userComment := withComment.Comments[0].ID
	agentComment := callAs[mcpserver.CommentResult](t, cs, "add_comment", map[string]any{"task": task.Key, "body": "by the agent"}).CommentID
	// Kanban has the most pinned notes it can have.
	if _, err := svc.SaveProject(t.Context(), kanban.ProjectInput{Name: "Kanban"}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	var noteID int64
	for i := range kanban.PinnedNotesMax {
		n, err := svc.CreateNote(t.Context(), "Kanban", kanban.NoteInput{Title: new(fmt.Sprintf("pinned %d", i)), Pinned: new(true)})
		if err != nil {
			t.Fatalf("CreateNote: %v", err)
		}
		noteID = n.ID
	}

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
		{"edit_comment unknown comment_id", "edit_comment",
			map[string]any{"comment_id": 999, "body": "x"}, "comment 999 not found"},
		{"edit_comment empty body", "edit_comment",
			map[string]any{"comment_id": agentComment, "body": " "}, "body is empty"},
		{"edit_comment user comment", "edit_comment",
			map[string]any{"comment_id": userComment, "body": "x"}, "only its own comments"},
		{"delete_comment unknown comment_id", "delete_comment",
			map[string]any{"comment_id": 999}, "comment 999 not found"},
		{"delete_comment user comment", "delete_comment",
			map[string]any{"comment_id": userComment}, "only its own comments"},
		{"save_project description over limit", "save_project",
			map[string]any{"name": "Long", "description": strings.Repeat("x", kanban.ProjectDescriptionMax+1)}, strconv.Itoa(kanban.ProjectDescriptionMax + 1)},
		{"save_project_note with project and note_id", "save_project_note",
			map[string]any{"project": "Kanban", "note_id": noteID, "title": "x"}, "give exactly one of project and note_id"},
		{"save_project_note with neither", "save_project_note",
			map[string]any{"title": "x"}, "give exactly one of project and note_id"},
		{"save_project_note title over limit", "save_project_note",
			map[string]any{"project": "Kanban", "title": strings.Repeat("x", kanban.NoteTitleMax+1)}, "the limit is 80"},
		{"save_project_note pin over limit", "save_project_note",
			map[string]any{"project": "Kanban", "title": "x", "pinned": true}, "unpin or merge"},
		{"save_project_note unknown project", "save_project_note",
			map[string]any{"project": "nope", "title": "x"}, ""},
		{"save_project_note unknown note_id", "save_project_note",
			map[string]any{"note_id": 999, "title": "x"}, "note 999 not found"},
		{"list_project_notes with query and ids", "list_project_notes",
			map[string]any{"project": "Kanban", "query": "x", "ids": []int64{noteID}}, "give query or ids, not both"},
		{"list_project_notes unknown project", "list_project_notes",
			map[string]any{"project": "nope"}, ""},
		{"list_project_notes id of no note", "list_project_notes",
			map[string]any{"project": "Kanban", "ids": []int64{999}}, "note 999 not found"},
		{"get_project unknown project", "get_project",
			map[string]any{"project": "nope"}, `project "nope" not found`},
		{"get_project empty project", "get_project",
			map[string]any{"project": ""}, "project is empty"},
		{"delete_project_note unknown note_id", "delete_project_note",
			map[string]any{"note_id": 999}, "note 999 not found"},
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
