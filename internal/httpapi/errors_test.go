package httpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestErrorCodes(t *testing.T) {
	f := newFixture(t)
	blocked := f.list.Items[1].ID
	other, err := f.svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "Other"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	commented, err := f.svc.AddComment(t.Context(), f.task.ID, kanban.CommentInput{Body: "note"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	cid := commented.Comments[0].ID
	// The fixture project has the most pinned notes it can have.
	var nid int64
	for i := range kanban.PinnedNotesMax {
		n, err := f.svc.CreateNote(t.Context(), "Kanban", kanban.NoteInput{Title: new(fmt.Sprintf("pinned %d", i)), Pinned: new(true)})
		if err != nil {
			t.Fatalf("CreateNote: %v", err)
		}
		nid = n.ID
	}
	notes := fmt.Sprintf("/api/projects/%d/notes", f.project.ID)
	note := fmt.Sprintf("/api/notes/%d", nid)

	tests := []struct {
		name   string
		method string
		path   string
		body   any
		status int
		code   string
		field  string
	}{
		{"invalid title", "POST", "/api/tasks", map[string]any{"title": " "}, 400, kanban.CodeInvalid, "title"},
		{"invalid task ref", "GET", "/api/tasks/X-1", nil, 400, kanban.CodeInvalid, ""},
		{"invalid two anchors", "POST", "/api/tasks/1/move", map[string]any{"before_id": 1, "after_id": 1}, 400, kanban.CodeInvalid, ""},
		{"invalid comment body", "POST", "/api/tasks/1/comments", map[string]any{"body": " "}, 400, kanban.CodeInvalid, "body"},
		{"invalid edited comment body", "PATCH", fmt.Sprintf("/api/comments/%d", cid), map[string]any{"body": ""}, 400, kanban.CodeInvalid, "body"},
		{"invalid parent on other task", "POST", fmt.Sprintf("/api/tasks/%d/comments", other.ID), map[string]any{"body": "x", "parent_id": cid}, 400, kanban.CodeInvalid, "parent_id"},
		{"invalid note title", "POST", notes, map[string]any{"title": strings.Repeat("x", kanban.NoteTitleMax+1)}, 400, kanban.CodeInvalid, "title"},
		{"invalid note body", "POST", notes, map[string]any{"title": "x", "body": strings.Repeat("x", kanban.NoteBodyMax+1)}, 400, kanban.CodeInvalid, "body"},
		{"invalid patched note title", "PATCH", note, map[string]any{"title": ""}, 400, kanban.CodeInvalid, "title"},
		{"invalid notes query and ids", "GET", notes + "?q=x&id=1", nil, 400, kanban.CodeInvalid, "query"},
		{"invalid notes id parameter", "GET", notes + "?id=abc", nil, 400, kanban.CodeInvalid, ""},
		{"invalid project description", "PATCH", fmt.Sprintf("/api/projects/%d", f.project.ID),
			map[string]any{"description": strings.Repeat("x", kanban.ProjectDescriptionMax+1)}, 400, kanban.CodeInvalid, "description"},
		{"not found task", "GET", "/api/tasks/K-999", nil, 404, kanban.CodeNotFound, ""},
		{"not found notes project", "GET", "/api/projects/999/notes", nil, 404, kanban.CodeNotFound, ""},
		{"not found create note project", "POST", "/api/projects/999/notes", map[string]any{"title": "x"}, 404, kanban.CodeNotFound, ""},
		{"not found note id in list", "GET", notes + "?id=999", nil, 404, kanban.CodeNotFound, ""},
		{"not found patch note", "PATCH", "/api/notes/999", map[string]any{"title": "x"}, 404, kanban.CodeNotFound, ""},
		{"not found delete note", "DELETE", "/api/notes/999", nil, 404, kanban.CodeNotFound, ""},
		{"not found comment task", "POST", "/api/tasks/K-999/comments", map[string]any{"body": "x"}, 404, kanban.CodeNotFound, ""},
		{"not found comment parent", "POST", "/api/tasks/1/comments", map[string]any{"body": "x", "parent_id": 999}, 404, kanban.CodeNotFound, ""},
		{"not found patch comment", "PATCH", "/api/comments/999", map[string]any{"body": "x"}, 404, kanban.CodeNotFound, ""},
		{"not found delete comment", "DELETE", "/api/comments/999", nil, 404, kanban.CodeNotFound, ""},
		{"not found checklist", "PUT", "/api/checklists/999", map[string]any{"items": []any{}}, 404, kanban.CodeNotFound, ""},
		{"not found project", "DELETE", "/api/projects/999", nil, 404, kanban.CodeNotFound, ""},
		{"not found api path", "GET", "/api/nope", nil, 404, kanban.CodeNotFound, ""},
		{"conflict blocked item", "POST", "/api/checklist-items/done", map[string]any{"item_ids": []int64{blocked}, "done": true}, 409, kanban.CodeConflict, ""},
		{"conflict duplicate project", "POST", "/api/projects", map[string]any{"name": "kanban"}, 409, kanban.CodeConflict, ""},
		{"conflict duplicate label", "POST", "/api/labels", map[string]any{"name": "BACKEND"}, 409, kanban.CodeConflict, ""},
		{"conflict pinned limit", "POST", notes, map[string]any{"title": "x", "pinned": true}, 409, kanban.CodeConflict, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := wantError(t, f.do(tt.method, tt.path, tt.body), tt.status, tt.code)
			if tt.field != "" && e.Error.Field != tt.field {
				t.Fatalf("field = %q, want %q", e.Error.Field, tt.field)
			}
		})
	}

	// The conflict message names the blocking item.
	e := wantError(t, f.do("POST", "/api/checklist-items/done", map[string]any{"item_ids": []int64{blocked}, "done": true}), 409, kanban.CodeConflict)
	want := fmt.Sprintf("item %d is blocked by item %d %q", blocked, f.list.Items[0].ID, "one")
	if e.Error.Message != want {
		t.Fatalf("message = %q, want %q", e.Error.Message, want)
	}
}

func TestRequestBodyErrors(t *testing.T) {
	f := newFixture(t)
	jsonCT := map[string]string{"Content-Type": "application/json"}
	big := `{"title": "` + strings.Repeat("x", 1<<20) + `"}`

	tests := []struct {
		name    string
		method  string
		path    string
		body    string
		headers map[string]string
		status  int
	}{
		{"malformed JSON", "POST", "/api/tasks", `{"title": `, jsonCT, 400},
		{"unknown field", "POST", "/api/tasks", `{"titel": "x"}`, jsonCT, 400},
		{"two JSON values", "POST", "/api/tasks", `{"title": "x"}{"title": "y"}`, jsonCT, 400},
		{"id in project body", "PATCH", "/api/projects/1", `{"id": 2, "name": "x"}`, jsonCT, 400},
		{"body over 1 MB", "POST", "/api/tasks", big, jsonCT, 413},
		{"no content type", "POST", "/api/tasks", `{"title": "x"}`, nil, 400},
		{"text content type", "POST", "/api/tasks", `{"title": "x"}`, map[string]string{"Content-Type": "text/plain"}, 400},
		{"form content type on PATCH", "PATCH", "/api/tasks/1", `{"title": "x"}`, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 400},
		{"no content type on PUT", "PUT", fmt.Sprintf("/api/checklists/%d", f.list.ID), `{"items": []}`, nil, 400},
		// The server sets the author, so the body cannot.
		{"author in comment body", "POST", "/api/tasks/1/comments", `{"body": "x", "author": "agent"}`, jsonCT, 400},
		{"unknown field in note body", "POST", "/api/projects/1/notes", `{"title": "x", "project_id": 2}`, jsonCT, 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantError(t, f.request(tt.method, tt.path, tt.body, tt.headers), tt.status, kanban.CodeInvalid)
		})
	}

	// None of the bad requests changed anything.
	got := wantTaskList(t, f.do("GET", "/api/tasks?view=all", nil).want(t, 200).body)
	if len(got) != 1 || got[0].Title != "First" || got[0].ChecklistProgress.Total != 2 || got[0].CommentCount != 0 {
		t.Fatalf("tasks = %+v, want only the fixture task", got)
	}
	if got := wantNoteList(t, f.do("GET", "/api/projects/1/notes", nil).want(t, 200).body); len(got) != 0 {
		t.Fatalf("notes = %v, want none", got)
	}

	// A JSON content type with a charset passes. DELETE needs no content type.
	f.request("POST", "/api/tasks", `{"title": "ok"}`, map[string]string{"Content-Type": "application/json; charset=utf-8"}).want(t, 201)
	f.request("DELETE", "/api/tasks/K-2", nil, nil).want(t, 204)
}
