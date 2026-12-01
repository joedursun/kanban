package httpapi_test

import (
	"encoding/json"
	"fmt"
	"slices"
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

	tests := []struct {
		name   string
		method string
		path   string
		body   any
		status int
		check  func(t *testing.T, r response)
	}{
		{"meta", "GET", "/api/meta", nil, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "version", "key_prefix", "statuses", "views", "palette")
			meta := decodeStrict[struct {
				Version   string              `json:"version"`
				KeyPrefix string              `json:"key_prefix"`
				Statuses  []kanban.StatusInfo `json:"statuses"`
				Views     []string            `json:"views"`
				Palette   []string            `json:"palette"`
			}](t, r.body)
			if meta.Version != kanban.Version || meta.KeyPrefix != "K" ||
				!slices.Equal(meta.Statuses, kanban.StatusList()) || !slices.Equal(meta.Views, kanban.Views) ||
				!slices.Equal(meta.Palette, kanban.Palette) {
				t.Fatalf("meta = %+v", meta)
			}
		}},
		{"create project", "POST", "/api/projects", map[string]any{"name": "Second", "color": "#112233"}, 201, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "id", "name", "color", "open_tasks")
			p := decodeStrict[kanban.Project](t, r.body)
			if p.Name != "Second" || p.Color != "#112233" || p.ID == 0 {
				t.Fatalf("project = %+v", p)
			}
		}},
		{"list projects", "GET", "/api/projects", nil, 200, func(t *testing.T, r response) {
			wantKeys(t, object(t, r.body), "projects")
			got := decodeStrict[struct {
				Projects []kanban.Project `json:"projects"`
			}](t, r.body)
			if len(got.Projects) != 2 || got.Projects[0].Name != "Kanban" || got.Projects[0].OpenTasks != 1 {
				t.Fatalf("projects = %+v", got.Projects)
			}
		}},
		{"patch project", "PATCH", fmt.Sprintf("/api/projects/%d", f.project.ID), map[string]any{"color": "#000000"}, 200, func(t *testing.T, r response) {
			p := decodeStrict[kanban.Project](t, r.body)
			if p.Name != "Kanban" || p.Color != "#000000" {
				t.Fatalf("project = %+v, want name kept and color changed", p)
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
			if e := wantError(t, r, 400, kanban.CodeInvalid); e.Error.Field != "assignee" {
				t.Fatalf("field = %q, want assignee", e.Error.Field)
			}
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
			task := wantTask(t, r.body, true)
			if task.ID != tid || len(task.Checklists) != 1 || task.Project == nil || task.Project.Name != "Kanban" {
				t.Fatalf("task = %+v", task)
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
			if e := wantError(t, r, 400, kanban.CodeInvalid); e.Error.Field != "assignee" {
				t.Fatalf("field = %q, want assignee", e.Error.Field)
			}
		}},
		{"patch task bad assignee", "PATCH", fmt.Sprintf("/api/tasks/%d", tid), map[string]any{"assignee": "bot"}, 400, func(t *testing.T, r response) {
			if e := wantError(t, r, 400, kanban.CodeInvalid); e.Error.Field != "assignee" {
				t.Fatalf("field = %q, want assignee", e.Error.Field)
			}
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
	if _, err := f.svc.FindProject(t.Context(), "Kanban"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("project still exists: %v", err)
	}
	if _, err := f.svc.FindLabel(t.Context(), "server"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("label still exists: %v", err)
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
	before := wantTask(t, f.do("GET", "/api/tasks/K-1", nil).want(t, 200).body, true)
	after := wantTask(t, f.do("PATCH", "/api/tasks/K-1", map[string]any{"description": "new"}).want(t, 200).body, true)
	if after.Description != "new" {
		t.Fatalf("description = %q", after.Description)
	}
	after.Description, after.UpdatedAt = before.Description, before.UpdatedAt
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	if string(a) != string(b) {
		t.Fatalf("PATCH changed absent fields:\nbefore %s\nafter  %s", a, b)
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
