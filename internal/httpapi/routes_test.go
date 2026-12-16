package httpapi_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// fixture holds the entities that newFixture creates through the service.
type fixture struct {
	*env
	project kanban.Project
	label   kanban.Label
	task    kanban.Task
	list    kanban.Checklist
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	e := newEnv(t)
	ctx := t.Context()
	p, err := e.svc.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban"})
	if err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	l, err := e.svc.SaveLabel(ctx, kanban.LabelInput{Name: "backend"})
	if err != nil {
		t.Fatalf("SaveLabel: %v", err)
	}
	task, err := e.svc.CreateTask(ctx, kanban.CreateTaskInput{
		Title:       "First",
		Description: "keep me",
		Project:     "Kanban",
		Labels:      []string{"backend"},
		Links:       []string{"PRO-1256"},
		Checklists: []kanban.ChecklistInput{{Title: "Rollout", Ordered: true, Items: []kanban.ItemInput{
			{Text: "one"}, {Text: "two"},
		}}},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if len(task.Checklists) != 1 {
		t.Fatalf("fixture task has %d checklists, want 1", len(task.Checklists))
	}
	return fixture{env: e, project: p, label: l, task: task, list: task.Checklists[0]}
}

// wantTaskList checks a {"tasks": [...]} body and returns the tasks.
func wantTaskList(t *testing.T, data []byte) []kanban.Task {
	t.Helper()
	m := object(t, data)
	wantKeys(t, m, "tasks")
	var raw struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Tasks == nil {
		t.Fatalf("tasks is null: %s", data)
	}
	out := make([]kanban.Task, len(raw.Tasks))
	for i, r := range raw.Tasks {
		out[i] = wantTask(t, r, false)
	}
	return out
}

// worker is a worker agent name for assignee_name.
const worker = "worker-k31"

// wantNamed checks the assignee and assignee_name of a task body.
func wantNamed(t *testing.T, data []byte, assignee, name string) {
	t.Helper()
	m := object(t, data)
	if m["assignee"] != assignee || m["assignee_name"] != name {
		t.Fatalf("assignee, assignee_name = %v, %v, want %q, %q", m["assignee"], m["assignee_name"], assignee, name)
	}
}

// wantListedNames checks a task list body. want has one "key name" entry for each task, in order.
func wantListedNames(t *testing.T, data []byte, want ...string) {
	t.Helper()
	wantTaskList(t, data)
	var got []string
	for _, v := range object(t, data)["tasks"].([]any) {
		m := v.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v", m["key"], m["assignee_name"]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tasks = %q, want %q", got, want)
	}
}

// wantInvalidField checks a 400 invalid error with the given field.
func wantInvalidField(t *testing.T, r response, field string) {
	t.Helper()
	if e := wantError(t, r, 400, kanban.CodeInvalid); e.Error.Field != field {
		t.Fatalf("field = %q, want %s", e.Error.Field, field)
	}
}

// commentKeys are the keys of a reply. A thread also has "replies".
var commentKeys = []string{"id", "author", "body", "created_at", "edited_at"}

// wantCommentKeys checks the keys of every thread and reply in a task body.
func wantCommentKeys(t *testing.T, data []byte) {
	t.Helper()
	threads, ok := object(t, data)["comments"].([]any)
	if !ok {
		t.Fatalf("comments is not an array: %s", data)
	}
	for _, v := range threads {
		th, _ := v.(map[string]any)
		wantKeys(t, th, append(append([]string{}, commentKeys...), "replies")...)
		replies, ok := th["replies"].([]any)
		if !ok {
			t.Fatalf("thread %v has no replies array", th)
		}
		for _, r := range replies {
			reply, _ := r.(map[string]any)
			wantKeys(t, reply, commentKeys...)
		}
	}
}

func TestRoutes(t *testing.T) {
	f := newFixture(t)
	tid := f.task.ID
	items := f.list.Items
	notes := fmt.Sprintf("/api/projects/%d/notes", f.project.ID)

	tests := []struct {
		name   string
		method string
		path   string
		body   any
		status int
		check  func(t *testing.T, r response)
	}{
		{"meta", "GET", "/api/meta", nil, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "version", "key_prefix", "statuses", "views", "palette", "limits")
			wantKeys(t, object(t, r.body)["limits"].(map[string]any), "project_description", "note_title", "note_body", "pinned_notes", "attachment",
				"bulk_ids", "archive_page", "role_name", "role_instructions")
			type limits struct {
				ProjectDescription int `json:"project_description"`
				NoteTitle          int `json:"note_title"`
				NoteBody           int `json:"note_body"`
				PinnedNotes        int `json:"pinned_notes"`
				Attachment         int `json:"attachment"`
				BulkIDs            int `json:"bulk_ids"`
				ArchivePage        int `json:"archive_page"`
				RoleName           int `json:"role_name"`
				RoleInstructions   int `json:"role_instructions"`
			}
			meta := decodeStrict[struct {
				Version   string              `json:"version"`
				KeyPrefix string              `json:"key_prefix"`
				Statuses  []kanban.StatusInfo `json:"statuses"`
				Views     []string            `json:"views"`
				Palette   []string            `json:"palette"`
				Limits    limits              `json:"limits"`
			}](t, r.body)
			want := limits{kanban.ProjectDescriptionMax, kanban.NoteTitleMax, kanban.NoteBodyMax, kanban.PinnedNotesMax, kanban.AttachmentMax,
				kanban.MaxBulkIDs, kanban.MaxArchivePage, kanban.RoleNameMax, kanban.RoleInstructionsMax}
			if meta.Version != kanban.Version || meta.KeyPrefix != "K" ||
				!slices.Equal(meta.Statuses, kanban.StatusList()) || !slices.Equal(meta.Views, kanban.Views) ||
				!slices.Equal(meta.Palette, kanban.Palette) || meta.Limits != want {
				t.Fatalf("meta = %+v", meta)
			}
		}},
		{"create project", "POST", "/api/projects", map[string]any{"name": "Second", "color": "#112233", "description": "scope"}, 201, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), projectKeys...)
			p := decodeStrict[kanban.Project](t, r.body)
			if p.Name != "Second" || p.Color != "#112233" || p.Description != "scope" || p.ID == 0 {
				t.Fatalf("project = %+v", p)
			}
		}},
		{"list projects", "GET", "/api/projects", nil, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "projects")
			got := decodeStrict[struct {
				Projects []kanban.Project `json:"projects"`
			}](t, r.body)
			if len(got.Projects) != 2 || got.Projects[0].Name != "Kanban" || got.Projects[0].OpenTasks != 1 || got.Projects[1].Description != "scope" {
				t.Fatalf("projects = %+v", got.Projects)
			}
			for _, p := range object(t, r.body)["projects"].([]any) {
				wantKeys(t, p.(map[string]any), projectKeys...)
			}
		}},
		{"patch project", "PATCH", fmt.Sprintf("/api/projects/%d", f.project.ID), map[string]any{"color": "#000000"}, 200, func(t *testing.T, r response) {
			p := decodeStrict[kanban.Project](t, r.body)
			if p.Name != "Kanban" || p.Color != "#000000" {
				t.Fatalf("project = %+v, want name kept and color changed", p)
			}
		}},
		{"patch project description", "PATCH", fmt.Sprintf("/api/projects/%d", f.project.ID), map[string]any{"description": "Why the board exists"}, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), projectKeys...)
			p := decodeStrict[kanban.Project](t, r.body)
			if p.Name != "Kanban" || p.Color != "#000000" || p.Description != "Why the board exists" {
				t.Fatalf("project = %+v, want only the description changed", p)
			}
		}},
		// The project_notes table is new, so the first note has id 1 and the second has id 2.
		{"create pinned note", "POST", notes, map[string]any{"title": "  Postgres 15 is the minimum  ", "body": "source https://example.com/db", "pinned": true}, 201, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), noteKeys...)
			n := decodeStrict[kanban.Note](t, r.body)
			if n.ID != 1 || n.ProjectID != f.project.ID || n.Title != "Postgres 15 is the minimum" || !n.Pinned || n.CreatedAt.IsZero() {
				t.Fatalf("note = %+v", n)
			}
		}},
		{"create note", "POST", notes, map[string]any{"title": "Deploy through the blue pipeline", "body": "postgres migrations run first"}, 201, func(t *testing.T, r response) {
			if n := decodeStrict[kanban.Note](t, r.body); n.ID != 2 || n.Pinned {
				t.Fatalf("note = %+v", n)
			}
		}},
		{"list notes", "GET", notes, nil, 200, func(t *testing.T, r response) {
			if got := wantNoteList(t, r.body); !slices.Equal(got, []int64{1, 2}) {
				t.Fatalf("notes = %v, want [1 2]", got)
			}
		}},
		{"list notes by query", "GET", notes + "?q=deploy+postgres", nil, 200, func(t *testing.T, r response) {
			if got := wantNoteList(t, r.body); !slices.Equal(got, []int64{2, 1}) {
				t.Fatalf("notes = %v, want [2 1]", got)
			}
		}},
		{"list notes by ids", "GET", notes + "?id=2&id=1", nil, 200, func(t *testing.T, r response) {
			if got := wantNoteList(t, r.body); !slices.Equal(got, []int64{1, 2}) {
				t.Fatalf("notes = %v, want [1 2]", got)
			}
		}},
		{"list notes no match", "GET", notes + "?q=kubernetes", nil, 200, func(t *testing.T, r response) {
			if got := wantNoteList(t, r.body); len(got) != 0 {
				t.Fatalf("notes = %v, want none", got)
			}
		}},
		{"patch note", "PATCH", "/api/notes/2", map[string]any{"title": "Deploy through the green pipeline"}, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), noteKeys...)
			n := decodeStrict[kanban.Note](t, r.body)
			if n.ID != 2 || n.Title != "Deploy through the green pipeline" || n.Body != "postgres migrations run first" || n.Pinned {
				t.Fatalf("note = %+v, want only the title changed", n)
			}
		}},
		{"create label", "POST", "/api/labels", map[string]any{"name": "frontend"}, 201, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "id", "name", "color")
			l := decodeStrict[kanban.Label](t, r.body)
			if l.Name != "frontend" || l.Color == "" {
				t.Fatalf("label = %+v", l)
			}
		}},
		{"list labels", "GET", "/api/labels", nil, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "labels")
			got := decodeStrict[struct {
				Labels []kanban.Label `json:"labels"`
			}](t, r.body)
			if len(got.Labels) != 2 || got.Labels[0].Name != "backend" {
				t.Fatalf("labels = %+v", got.Labels)
			}
		}},
		{"patch label", "PATCH", fmt.Sprintf("/api/labels/%d", f.label.ID), map[string]any{"name": "server"}, 200, func(t *testing.T, r response) {
			l := decodeStrict[kanban.Label](t, r.body)
			if l.Name != "server" || l.Color != f.label.Color {
				t.Fatalf("label = %+v, want name changed and color kept", l)
			}
		}},
		{"create task", "POST", "/api/tasks", map[string]any{
			"title": "Second", "status": "blocked", "project": "Kanban", "labels": []string{"server"},
			"links":      []string{"https://github.com/acme/api/pull/238"},
			"checklists": []any{map[string]any{"title": "c", "ordered": false, "items": []any{map[string]any{"text": "a"}}}},
		}, 201, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if task.Key != "K-2" || task.Status != kanban.Blocked || len(task.Checklists) != 1 || task.Links[0].Label != "#238" {
				t.Fatalf("task = %+v", task)
			}
		}},
		{"create task bad assignee", "POST", "/api/tasks", map[string]any{"title": "x", "assignee": "bot"}, 400, func(t *testing.T, r response) {
			wantInvalidField(t, r, "assignee")
		}},
		{"list tasks", "GET", "/api/tasks", nil, 200, func(t *testing.T, r response) {
			if got := wantTaskList(t, r.body); len(got) != 2 || got[0].ID != tid {
				t.Fatalf("tasks = %+v", got)
			}
		}},
		{"list tasks with filters", "GET", "/api/tasks?view=all&status=todo&status=in_review&project=Kanban&label=server&q=first", nil, 200, func(t *testing.T, r response) {
			if got := wantTaskList(t, r.body); len(got) != 1 || got[0].ID != tid {
				t.Fatalf("tasks = %+v, want only K-1", got)
			}
		}},
		{"list tasks no project", "GET", "/api/tasks?project=0", nil, 200, func(t *testing.T, r response) {
			if got := wantTaskList(t, r.body); len(got) != 0 {
				t.Fatalf("tasks = %+v, want none", got)
			}
		}},
		{"get task", "GET", fmt.Sprintf("/api/tasks/%d", tid), nil, 200, func(t *testing.T, r response) {
			task := wantTaskWithProject(t, r.body)
			if task.ID != tid || len(task.Checklists) != 1 || task.Project == nil || task.Project.Name != "Kanban" {
				t.Fatalf("task = %+v", task)
			}
			pc := task.ProjectContext
			if pc.Description != "Why the board exists" || len(pc.PinnedNotes) != 1 || pc.PinnedNotes[0].ID != 1 ||
				pc.PinnedNotes[0].Body != "source https://example.com/db" {
				t.Fatalf("project_context = %+v", pc)
			}
			if want := []kanban.NoteRef{{ID: 2, Title: "Deploy through the green pipeline"}}; !slices.Equal(pc.OtherNotes, want) {
				t.Fatalf("other_notes = %+v, want %+v", pc.OtherNotes, want)
			}
		}},
		{"patch task", "PATCH", fmt.Sprintf("/api/tasks/K-%d", tid), map[string]any{"title": "Renamed"}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if task.Title != "Renamed" || task.Description != "keep me" || task.Project == nil || len(task.Labels) != 1 || len(task.Links) != 1 {
				t.Fatalf("task = %+v, want only the title changed", task)
			}
		}},
		{"patch task clears project", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"project": "", "labels": []string{}}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if task.Project != nil || len(task.Labels) != 0 || task.Description != "keep me" {
				t.Fatalf("task = %+v", task)
			}
			if !json.Valid(r.body) || object(t, r.body)["project"] != nil {
				t.Fatalf("project is not null: %s", r.body)
			}
		}},
		{"patch task assignee", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"assignee": "agent"}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if task.Assignee != kanban.AuthorAgent || task.Status != kanban.Todo || task.Title != "Renamed" {
				t.Fatalf("task = %+v, want only the assignee changed", task)
			}
		}},
		{"list tasks by assignee", "GET", "/api/tasks?assignee=agent", nil, 200, func(t *testing.T, r response) {
			if got := wantTaskList(t, r.body); len(got) != 1 || got[0].ID != tid || got[0].Assignee != kanban.AuthorAgent {
				t.Fatalf("tasks = %+v, want only K-1", got)
			}
		}},
		{"list tasks bad assignee", "GET", "/api/tasks?assignee=bot", nil, 400, func(t *testing.T, r response) {
			wantInvalidField(t, r, "assignee")
		}},
		{"patch task bad assignee", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"assignee": "bot"}, 400, func(t *testing.T, r response) {
			wantInvalidField(t, r, "assignee")
		}},
		// K-1 is agent with no name and K-2 is user. K-3 is agent/worker-k31.
		{"create task assignee name", "POST", "/api/tasks", map[string]any{"title": "Named", "assignee": "agent", "assignee_name": worker}, 201, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); task.Key != "K-3" {
				t.Fatalf("key = %q, want K-3", task.Key)
			}
			wantNamed(t, r.body, "agent", worker)
		}},
		{"create task name without agent", "POST", "/api/tasks", map[string]any{"title": "x", "assignee_name": worker}, 400, func(t *testing.T, r response) {
			wantInvalidField(t, r, "assignee_name")
		}},
		{"list tasks by assignee name", "GET", "/api/tasks?assignee_name=" + worker, nil, 200, func(t *testing.T, r response) {
			wantListedNames(t, r.body, "K-3 "+worker)
		}},
		{"list tasks assignee name none", "GET", "/api/tasks?assignee_name=none", nil, 200, func(t *testing.T, r response) {
			wantListedNames(t, r.body, "K-1 ")
		}},
		{"list tasks bad assignee name", "GET", "/api/tasks?assignee_name=agent", nil, 400, func(t *testing.T, r response) {
			wantInvalidField(t, r, "assignee_name")
		}},
		{"patch task assignee name", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"assignee_name": worker}, 200, func(t *testing.T, r response) {
			wantTask(t, r.body, true)
			wantNamed(t, r.body, "agent", worker)
		}},
		{"patch task clear assignee name", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"assignee_name": ""}, 200, func(t *testing.T, r response) {
			wantTask(t, r.body, true)
			wantNamed(t, r.body, "agent", "")
		}},
		{"move task", "POST", fmt.Sprintf("/api/tasks/%d/move", tid), map[string]any{"status": "in_progress"}, 200, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); task.Status != kanban.InProgress || task.Assignee != kanban.AuthorAgent {
				t.Fatalf("status, assignee = %q, %q, want in_progress, agent", task.Status, task.Assignee)
			}
		}},
		{"move task with anchor", "POST", "/api/tasks/K-2/move", map[string]any{"status": "in_progress", "before_id": tid}, 200, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); task.Status != kanban.InProgress || task.Position != 0 {
				t.Fatalf("status, position = %q, %d", task.Status, task.Position)
			}
		}},
		{"move agent task to review", "POST", fmt.Sprintf("/api/tasks/%d/move", tid), map[string]any{"status": "in_review"}, 200, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); task.Status != kanban.InReview || task.Assignee != kanban.AuthorUser {
				t.Fatalf("status, assignee = %q, %q, want in_review, user", task.Status, task.Assignee)
			}
		}},
		{"set items done", "POST", "/api/checklist-items/done", map[string]any{"item_ids": []int64{items[0].ID}, "done": true}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if !task.Checklists[0].Items[0].Done || task.ChecklistProgress.Done != 1 {
				t.Fatalf("checklists = %+v", task.Checklists)
			}
		}},
		{"create checklist", "POST", fmt.Sprintf("/api/tasks/%d/checklists", tid), map[string]any{"title": "Extra", "items": []any{map[string]any{"text": "z"}}}, 201, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); len(task.Checklists) != 2 || task.Checklists[1].Title != "Extra" {
				t.Fatalf("checklists = %+v", task.Checklists)
			}
		}},
		{"save checklist", "PUT", fmt.Sprintf("/api/checklists/%d", f.list.ID), map[string]any{
			"title": "Rollout 2", "ordered": true,
			"items": []any{map[string]any{"id": items[1].ID, "text": "two"}, map[string]any{"id": items[0].ID, "text": "one"}},
		}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			cl := task.Checklists[0]
			if cl.Title != "Rollout 2" || cl.Items[0].ID != items[1].ID || !cl.Items[1].Done {
				t.Fatalf("checklist = %+v", cl)
			}
		}},
		{"delete checklist", "DELETE", fmt.Sprintf("/api/checklists/%d", f.list.ID), nil, 200, func(t *testing.T, r response) {
			if task := wantTask(t, r.body, true); len(task.Checklists) != 1 {
				t.Fatalf("checklists = %+v", task.Checklists)
			}
		}},
		// The comments table is new, so the first comment has id 1 and its reply has id 2.
		{"create comment", "POST", fmt.Sprintf("/api/tasks/%d/comments", tid), map[string]any{"body": "  first note  "}, 201, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			wantCommentKeys(t, r.body)
			if len(task.Comments) != 1 || task.CommentCount != 1 {
				t.Fatalf("comments, count = %+v, %d", task.Comments, task.CommentCount)
			}
			c := task.Comments[0]
			if c.ID != 1 || c.Body != "first note" || c.Author != kanban.AuthorUser || c.EditedAt != nil || c.Replies == nil {
				t.Fatalf("comment = %+v", c)
			}
		}},
		{"reply to comment", "POST", fmt.Sprintf("/api/tasks/K-%d/comments", tid), map[string]any{"body": "a reply", "parent_id": 1}, 201, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			wantCommentKeys(t, r.body)
			if len(task.Comments) != 1 || len(task.Comments[0].Replies) != 1 || task.CommentCount != 2 {
				t.Fatalf("comments, count = %+v, %d", task.Comments, task.CommentCount)
			}
			if reply := task.Comments[0].Replies[0]; reply.ID != 2 || reply.Body != "a reply" || reply.Author != kanban.AuthorUser {
				t.Fatalf("reply = %+v", reply)
			}
		}},
		{"patch comment", "PATCH", "/api/comments/2", map[string]any{"body": "edited reply"}, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			wantCommentKeys(t, r.body)
			if reply := task.Comments[0].Replies[0]; reply.Body != "edited reply" || reply.EditedAt == nil {
				t.Fatalf("reply = %+v", reply)
			}
		}},
		{"delete comment", "DELETE", "/api/comments/1", nil, 200, func(t *testing.T, r response) {
			task := wantTask(t, r.body, true)
			if len(task.Comments) != 0 || task.CommentCount != 0 {
				t.Fatalf("comments, count = %+v, %d, want none", task.Comments, task.CommentCount)
			}
		}},
		{"delete note", "DELETE", "/api/notes/2", nil, 204, nil},
		{"delete task", "DELETE", "/api/tasks/K-2", nil, 204, nil},
		{"delete project", "DELETE", fmt.Sprintf("/api/projects/%d", f.project.ID), nil, 204, nil},
		{"delete label", "DELETE", fmt.Sprintf("/api/labels/%d", f.label.ID), nil, 204, nil},
	}
	for _, tt := range tests {
		// Cases share state, so a failure stops the rest.
		ok := t.Run(tt.name, func(t *testing.T) {
			r := f.do(tt.method, tt.path, tt.body).want(t, tt.status)
			if tt.check != nil {
				tt.check(t, r)
			}
		})
		if !ok {
			t.FailNow()
		}
	}

	// The deletes took effect.
	wantError(t, f.do("GET", "/api/tasks/K-2", nil), 404, kanban.CodeNotFound)
	wantError(t, f.do("PATCH", "/api/notes/2", map[string]any{"title": "x"}), 404, kanban.CodeNotFound)
	if _, err := f.svc.FindProject(t.Context(), "Kanban"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("project still exists: %v", err)
	}
	if _, err := f.svc.FindLabel(t.Context(), "server"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("label still exists: %v", err)
	}
}

// wantRoleOf checks the role of a task body. GET of one task has the instructions; other bodies have only the id and name.
func wantRoleOf(t *testing.T, data []byte, want *kanban.RoleRef) {
	t.Helper()
	got := object(t, data)["role"]
	if want == nil {
		if got != nil {
			t.Fatalf("role = %v, want null", got)
		}
		return
	}
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("role = %v, want an object", got)
	}
	if want.Instructions == "" {
		wantKeys(t, m, "id", "name")
	} else {
		wantKeys(t, m, roleKeys...)
	}
	if r := wantTaskKeys(t, data, "checklists", "comments").Role; *r != *want {
		t.Fatalf("role = %+v, want %+v", r, want)
	}
}

func TestRoleRoutes(t *testing.T) {
	e := newEnv(t)
	task, err := e.svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "First"})
	if err != nil {
		t.Fatal(err)
	}
	tp := fmt.Sprintf("/api/tasks/%d", task.ID)

	r := e.do("POST", "/api/roles", map[string]any{"name": " QA ", "instructions": "Test it."}).want(t, 201)
	wantKeys(t, object(t, r.body), roleKeys...)
	qa := decodeStrict[kanban.Role](t, r.body)
	if qa.ID == 0 || qa.Name != "QA" || qa.Instructions != "Test it." {
		t.Fatalf("role = %+v", qa)
	}
	wantError(t, e.do("POST", "/api/roles", map[string]any{"name": "qa"}), 409, kanban.CodeConflict)
	wantInvalidField(t, e.do("POST", "/api/roles", map[string]any{"name": "x", "instructions": strings.Repeat("a", kanban.RoleInstructionsMax+1)}), "instructions")
	wantInvalidField(t, e.do("POST", "/api/roles", map[string]any{"name": "none"}), "name")

	r = e.do("PATCH", fmt.Sprintf("/api/roles/%d", qa.ID), map[string]any{"instructions": "Test the error states."}).want(t, 200)
	qa = decodeStrict[kanban.Role](t, r.body)
	if qa.Name != "QA" || qa.Instructions != "Test the error states." {
		t.Fatalf("role = %+v, want the name kept and the instructions changed", qa)
	}
	wantError(t, e.do("PATCH", "/api/roles/999", map[string]any{"name": "x"}), 404, kanban.CodeNotFound)

	r = e.do("GET", "/api/roles", nil).want(t, 200)
	wantKeys(t, object(t, r.body), "roles")
	for _, v := range object(t, r.body)["roles"].([]any) {
		wantKeys(t, v.(map[string]any), roleKeys...)
	}
	if got := decodeStrict[struct {
		Roles []kanban.Role `json:"roles"`
	}](t, r.body).Roles; len(got) != 1 || got[0] != qa {
		t.Fatalf("roles = %+v, want only %+v", got, qa)
	}

	full := &kanban.RoleRef{ID: qa.ID, Name: "QA", Instructions: qa.Instructions}
	short := &kanban.RoleRef{ID: qa.ID, Name: "QA"}
	r = e.do("POST", "/api/tasks", map[string]any{"title": "Second", "role": "qa"}).want(t, 201)
	wantRoleOf(t, r.body, short)
	second := wantTask(t, r.body, true).ID
	wantRoleOf(t, e.do("GET", fmt.Sprintf("/api/tasks/%d", second), nil).want(t, 200).body, full)
	wantRoleOf(t, e.do("PATCH", tp, map[string]any{"role": fmt.Sprint(qa.ID)}).want(t, 200).body, short)
	lr := e.do("GET", "/api/tasks", nil).want(t, 200)
	for _, v := range object(t, lr.body)["tasks"].([]any) {
		wantKeys(t, v.(map[string]any)["role"].(map[string]any), "id", "name")
	}
	wantTaskList(t, lr.body)
	wantRoleOf(t, e.do("PATCH", tp, map[string]any{"title": "Renamed"}).want(t, 200).body, short)
	wantRoleOf(t, e.do("PATCH", tp, map[string]any{"role": ""}).want(t, 200).body, nil)
	wantRoleOf(t, e.do("GET", tp, nil).want(t, 200).body, nil)

	wantError(t, e.do("PATCH", tp, map[string]any{"role": "Ghost"}), 404, kanban.CodeNotFound)
	wantError(t, e.do("POST", "/api/tasks", map[string]any{"title": "x", "role": "Ghost"}), 404, kanban.CodeNotFound)
	if got := wantTaskList(t, e.do("GET", "/api/tasks", nil).want(t, 200).body); len(got) != 2 {
		t.Fatalf("tasks = %+v, want 2", got)
	}

	e.do("DELETE", fmt.Sprintf("/api/roles/%d", qa.ID), nil).want(t, 204)
	wantError(t, e.do("DELETE", fmt.Sprintf("/api/roles/%d", qa.ID), nil), 404, kanban.CodeNotFound)
	wantRoleOf(t, e.do("GET", fmt.Sprintf("/api/tasks/%d", second), nil).want(t, 200).body, nil)
	if got := object(t, e.do("GET", "/api/roles", nil).want(t, 200).body)["roles"].([]any); len(got) != 0 {
		t.Fatalf("roles = %v, want none", got)
	}
}

func TestTaskRefForms(t *testing.T) {
	f := newFixture(t)
	want := f.do("GET", "/api/tasks/1", nil).want(t, 200)
	for _, ref := range []string{"K-1", "k-1"} {
		got := f.do("GET", "/api/tasks/"+ref, nil).want(t, 200)
		if string(got.body) != string(want.body) {
			t.Fatalf("/api/tasks/%s = %s, want %s", ref, got.body, want.body)
		}
	}
}

func TestPatchAbsentKeysDoNotChange(t *testing.T) {
	f := newFixture(t)
	before := wantTaskWithProject(t, f.do("GET", "/api/tasks/K-1", nil).want(t, 200).body)
	after := wantTask(t, f.do("PATCH", "/api/tasks/K-1", map[string]any{"description": "new"}).want(t, 200).body, true)
	if after.Description != "new" {
		t.Fatalf("description = %q", after.Description)
	}
	// Only GET has the project block.
	after.Description, after.UpdatedAt, after.ProjectContext = before.Description, before.UpdatedAt, before.ProjectContext
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	if string(a) != string(b) {
		t.Fatalf("PATCH changed absent fields:\nbefore %s\nafter  %s", a, b)
	}

	// A project patch with only a color keeps the description.
	path := fmt.Sprintf("/api/projects/%d", f.project.ID)
	f.do("PATCH", path, map[string]any{"description": "scope"}).want(t, 200)
	p := decodeStrict[kanban.Project](t, f.do("PATCH", path, map[string]any{"color": "#000000"}).want(t, 200).body)
	if p.Name != "Kanban" || p.Color != "#000000" || p.Description != "scope" {
		t.Fatalf("project = %+v, want description kept", p)
	}
}

// PUT /api/checklists/{id} keeps the fields that the body leaves out.
func TestSaveChecklistKeepsOmittedFields(t *testing.T) {
	f := newFixture(t)
	path := fmt.Sprintf("/api/checklists/%d", f.list.ID)
	items := []map[string]any{{"id": f.list.Items[1].ID, "text": "two"}, {"id": f.list.Items[0].ID, "text": "one"}}
	cl := wantTask(t, f.do("PUT", path, map[string]any{"items": items}).want(t, 200).body, true).Checklists[0]
	if cl.Title != "Rollout" || !cl.Ordered || cl.Items[0].ID != f.list.Items[1].ID {
		t.Fatalf("checklist = %+v, want title and ordered kept and items reordered", cl)
	}
	cl = wantTask(t, f.do("PUT", path, map[string]any{"ordered": false, "items": nil}).want(t, 200).body, true).Checklists[0]
	if cl.Ordered || len(cl.Items) != 2 {
		t.Fatalf("checklist = %+v, want not ordered with two items", cl)
	}
}
