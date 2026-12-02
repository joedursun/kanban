package mcpserver_test

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// wantNoProjectContext fails the test when the structured task has a project_context key.
func wantNoProjectContext(t *testing.T, name string, res *mcp.CallToolResult) {
	t.Helper()
	if _, ok := structured[map[string]any](t, res)["project_context"]; ok {
		t.Fatalf("%s output has a project_context key", name)
	}
}

func listNotes(t *testing.T, cs *mcp.ClientSession, args map[string]any) []int64 {
	t.Helper()
	list := structured[mcpserver.NoteList](t, callOK(t, cs, "list_project_notes", args))
	if list.Notes == nil {
		t.Fatalf("list_project_notes(%v) notes = nil, want a list", args)
	}
	ids := make([]int64, len(list.Notes))
	for i, n := range list.Notes {
		ids[i] = n.ID
	}
	return ids
}

func TestProjectNotes(t *testing.T) {
	svc, cs := newSession(t)
	const desc = "Why the board exists"

	proj := structured[kanban.Project](t, callOK(t, cs, "save_project", map[string]any{"name": "Kanban", "description": desc}))
	if proj.Description != desc {
		t.Fatalf("save_project description = %q, want %q", proj.Description, desc)
	}
	proj = structured[kanban.Project](t, callOK(t, cs, "save_project", map[string]any{"id": proj.ID, "color": "#000000"}))
	if proj.Description != desc || proj.Name != "Kanban" {
		t.Fatalf("save_project with no description = %+v, want description kept", proj)
	}
	cat := structured[mcpserver.Catalog](t, callOK(t, cs, "list_projects_and_labels", map[string]any{}))
	if len(cat.Projects) != 1 || cat.Projects[0].Description != desc {
		t.Fatalf("list_projects_and_labels projects = %+v", cat.Projects)
	}

	pinned := structured[kanban.Note](t, callOK(t, cs, "save_project_note", map[string]any{
		"project": "Kanban", "title": "Postgres 15 is the minimum", "body": "source https://example.com/db", "pinned": true,
	}))
	other := structured[kanban.Note](t, callOK(t, cs, "save_project_note", map[string]any{
		"project": "kanban", "title": "Deploy through the blue pipeline", "body": "postgres migrations run first",
	}))
	if !pinned.Pinned || pinned.ProjectID != proj.ID || other.Pinned || other.ProjectID != proj.ID || other.ID == pinned.ID {
		t.Fatalf("save_project_note = %+v and %+v", pinned, other)
	}

	res := callOK(t, cs, "create_task", map[string]any{"title": "x", "project": "Kanban"})
	wantNoProjectContext(t, "create_task", res)
	key := structured[kanban.Task](t, res).Key

	pc := callTask(t, cs, "get_task", map[string]any{"task": key}).ProjectContext
	if pc == nil || pc.Description != desc {
		t.Fatalf("get_task project_context = %+v, want description %q", pc, desc)
	}
	if len(pc.PinnedNotes) != 1 || pc.PinnedNotes[0].ID != pinned.ID || pc.PinnedNotes[0].Body != pinned.Body {
		t.Fatalf("pinned_notes = %+v, want %+v in full", pc.PinnedNotes, pinned)
	}
	if want := []kanban.NoteRef{{ID: other.ID, Title: other.Title}}; !slices.Equal(pc.OtherNotes, want) {
		t.Fatalf("other_notes = %+v, want %+v", pc.OtherNotes, want)
	}

	// get_project returns the same block with no task.
	block := structured[kanban.ProjectContext](t, callOK(t, cs, "get_project", map[string]any{"project": "kanban"}))
	if a, b := fmt.Sprint(block), fmt.Sprint(*pc); a != b {
		t.Fatalf("get_project = %s, get_task block = %s", a, b)
	}

	// By ids and by query, the result has full notes in rank order. No query and no ids gives all notes.
	byIDs := structured[mcpserver.NoteList](t, callOK(t, cs, "list_project_notes", map[string]any{"project": "Kanban", "ids": []int64{other.ID}}))
	if len(byIDs.Notes) != 1 || byIDs.Notes[0].Body != other.Body {
		t.Fatalf("list_project_notes ids = %+v, want the full note %d", byIDs.Notes, other.ID)
	}
	wantIDs := func(what string, got, want []int64) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
	wantIDs("query", listNotes(t, cs, map[string]any{"project": "Kanban", "query": "postgres deploy"}), []int64{other.ID, pinned.ID})
	wantIDs("all", listNotes(t, cs, map[string]any{"project": strconv.FormatInt(proj.ID, 10)}), []int64{pinned.ID, other.ID})
	wantIDs("no match", listNotes(t, cs, map[string]any{"project": "Kanban", "query": "kubernetes"}), []int64{})

	// An edit by note_id keeps the fields it omits.
	edited := structured[kanban.Note](t, callOK(t, cs, "save_project_note", map[string]any{"note_id": other.ID, "title": "Deploy through the green pipeline"}))
	if edited.ID != other.ID || edited.Title != "Deploy through the green pipeline" || edited.Body != other.Body || edited.Pinned {
		t.Fatalf("save_project_note edit = %+v, want body and pinned kept", edited)
	}
	edited = structured[kanban.Note](t, callOK(t, cs, "save_project_note", map[string]any{"note_id": other.ID, "pinned": true}))
	if !edited.Pinned || edited.Title != "Deploy through the green pipeline" {
		t.Fatalf("save_project_note pin = %+v", edited)
	}

	del := structured[mcpserver.Deleted](t, callOK(t, cs, "delete_project_note", map[string]any{"note_id": other.ID}))
	if want := fmt.Sprintf("note %d", other.ID); del.Deleted != want {
		t.Fatalf("delete_project_note = %+v, want %q", del, want)
	}
	notes, err := svc.ListNotes(t.Context(), "Kanban", kanban.NoteFilter{})
	if err != nil || len(notes) != 1 || notes[0].ID != pinned.ID {
		t.Fatalf("notes after delete = %+v, %v", notes, err)
	}

	// A task list carries no project block.
	list := structured[map[string][]map[string]any](t, callOK(t, cs, "list_tasks", map[string]any{}))
	if len(list["tasks"]) != 1 {
		t.Fatalf("list_tasks = %v", list)
	}
	if _, ok := list["tasks"][0]["project_context"]; ok {
		t.Fatal("list_tasks task has a project_context key")
	}
}
