package kanban_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestCreateTaskDefaults(t *testing.T) {
	s, clk := newClockService(t)

	first := mustCreate(t, s, kanban.CreateTaskInput{Title: "First", Description: "desc"})
	if first.ID != 1 || first.Key != "K-1" {
		t.Fatalf("first task id, key = %d, %q, want 1, K-1", first.ID, first.Key)
	}
	if first.Status != kanban.Todo {
		t.Fatalf("status = %q, want todo", first.Status)
	}
	if first.Title != "First" || first.Description != "desc" {
		t.Fatalf("title, description = %q, %q", first.Title, first.Description)
	}
	if first.Position != 0 {
		t.Fatalf("position = %d, want 0", first.Position)
	}
	if first.Assignee != kanban.AuthorUser {
		t.Fatalf("assignee = %q, want user", first.Assignee)
	}
	if !first.CreatedAt.Equal(clk.Now()) || !first.UpdatedAt.Equal(clk.Now()) {
		t.Fatalf("created_at, updated_at = %v, %v, want %v", first.CreatedAt, first.UpdatedAt, clk.Now())
	}
	if first.CompletedAt != nil || first.Project != nil {
		t.Fatalf("completed_at, project = %v, %v, want nil, nil", first.CompletedAt, first.Project)
	}
	if first.Labels == nil || first.Links == nil || first.Checklists == nil {
		t.Fatalf("labels, links, checklists must be non-nil: %#v", first)
	}

	second := mustCreate(t, s, kanban.CreateTaskInput{Title: "Second"})
	if second.Key != "K-2" || second.Position != 1 {
		t.Fatalf("second key, position = %q, %d, want K-2, 1", second.Key, second.Position)
	}
	other := mustCreate(t, s, kanban.CreateTaskInput{Title: "Other", Status: kanban.Blocked})
	if other.Status != kanban.Blocked || other.Position != 0 {
		t.Fatalf("other status, position = %q, %d, want blocked, 0", other.Status, other.Position)
	}
}

func TestCreateTaskDoneSetsCompletedAt(t *testing.T) {
	s, clk := newClockService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "Done", Status: kanban.Done})
	if task.CompletedAt == nil || !task.CompletedAt.Equal(clk.Now()) {
		t.Fatalf("completed_at = %v, want %v", task.CompletedAt, clk.Now())
	}
}

func TestCreateTaskInvalid(t *testing.T) {
	s := newService(t)
	tests := []struct {
		name  string
		in    kanban.CreateTaskInput
		field string
	}{
		{"empty title", kanban.CreateTaskInput{Title: ""}, "title"},
		{"blank title", kanban.CreateTaskInput{Title: " \t\n"}, "title"},
		{"unknown status", kanban.CreateTaskInput{Title: "x", Status: "nope"}, "status"},
		{"bad link", kanban.CreateTaskInput{Title: "x", Links: []string{"not a link"}}, "links"},
		{"empty checklist item", kanban.CreateTaskInput{Title: "x", Checklists: []kanban.ChecklistInput{{Items: []kanban.ItemInput{{Text: " "}}}}}, "items"},
		{"unknown assignee", kanban.CreateTaskInput{Title: "x", Assignee: "bot"}, "assignee"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.CreateTask(t.Context(), tt.in)
			wantInvalidField(t, err, tt.field)
		})
	}
	if tasks := mustList(t, s, kanban.TaskFilter{View: "all"}); len(tasks) != 0 {
		t.Fatalf("failed creates left %d tasks", len(tasks))
	}
}

func TestCreateTaskAssignee(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Assignee: kanban.AuthorAgent})
	if task.Assignee != kanban.AuthorAgent {
		t.Fatalf("assignee = %q, want agent", task.Assignee)
	}
	if got := mustGet(t, s, task.ID); got.Assignee != kanban.AuthorAgent || got.Status != kanban.Todo {
		t.Fatalf("GetTask assignee, status = %q, %q, want agent, todo", got.Assignee, got.Status)
	}
	_, err := s.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "y", Assignee: "bot"})
	wantInvalidField(t, err, "assignee")
	if !strings.Contains(err.Error(), "user, agent") {
		t.Fatalf("error %q does not list the valid values user, agent", err)
	}
}

// CreateTask stores assignee_name as given. A name needs assignee agent.
func TestCreateTaskAssigneeName(t *testing.T) {
	tests := []struct {
		name  string
		in    kanban.CreateTaskInput
		field string // the field of the invalid error, or "" for success
		want  assignment
	}{
		{"agent with name", kanban.CreateTaskInput{Assignee: kanban.AuthorAgent, AssigneeName: worker}, "", toWorker},
		{"agent with no name", kanban.CreateTaskInput{Assignee: kanban.AuthorAgent}, "", toAgent},
		{"user with no name", kanban.CreateTaskInput{Assignee: kanban.AuthorUser}, "", toUser},
		// CreateTask does no hand-back.
		{"blocked keeps name", kanban.CreateTaskInput{Status: kanban.Blocked, Assignee: kanban.AuthorAgent, AssigneeName: worker}, "", toWorker},
		{"name with no assignee", kanban.CreateTaskInput{AssigneeName: worker}, "assignee_name", assignment{}},
		{"name with user", kanban.CreateTaskInput{Assignee: kanban.AuthorUser, AssigneeName: worker}, "assignee_name", assignment{}},
		{"none with agent", kanban.CreateTaskInput{Assignee: kanban.AuthorAgent, AssigneeName: "none"}, "assignee_name", assignment{}},
		{"name with unknown assignee", kanban.CreateTaskInput{Assignee: "bot", AssigneeName: worker}, "assignee", assignment{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newService(t)
			tt.in.Title = "t"
			task, err := s.CreateTask(t.Context(), tt.in)
			if tt.field != "" {
				wantInvalidField(t, err, tt.field)
				if tasks := mustList(t, s, kanban.TaskFilter{View: "all"}); len(tasks) != 0 {
					t.Fatalf("failed create left %d tasks", len(tasks))
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateTask(%+v): %v", tt.in, err)
			}
			wantAssignment(t, s, task, tt.want)
			if tt.in.Status != "" && task.Status != tt.in.Status {
				t.Fatalf("status = %q, want %q", task.Status, tt.in.Status)
			}
		})
	}
}

func TestUnknownStatusMessage(t *testing.T) {
	s := newService(t)
	_, err := s.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "x", Status: "x"})
	wantCode(t, err, kanban.CodeInvalid)
	want := `unknown status "x", valid statuses: backlog, todo, in_progress, blocked, in_review, done`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

func TestStatusNames(t *testing.T) {
	if got, want := kanban.StatusNames(), "backlog, todo, in_progress, blocked, in_review, done"; got != want {
		t.Fatalf("StatusNames() = %q, want %q", got, want)
	}
}

func TestErrorReturnsMessageOnly(t *testing.T) {
	err := &kanban.Error{Code: kanban.CodeConflict, Message: "boom", Field: "f"}
	if err.Error() != "boom" {
		t.Fatalf("Error() = %q, want %q", err.Error(), "boom")
	}
	if kanban.CodeOf(nil) != "" || kanban.CodeOf(err) != kanban.CodeConflict || kanban.CodeOf(errBoom{}) != "internal" {
		t.Fatal("CodeOf does not map nil, *Error, and other errors")
	}
}

type errBoom struct{}

func (errBoom) Error() string { return "boom" }

func TestDeletedTaskNumberIsNotReused(t *testing.T) {
	s := newService(t)
	mustCreateTitles(t, s, kanban.Todo, "a", "b")
	if err := s.DeleteTask(t.Context(), 2); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	_, err := s.GetTask(t.Context(), 2)
	wantCode(t, err, kanban.CodeNotFound)

	next := mustCreate(t, s, kanban.CreateTaskInput{Title: "c"})
	if next.ID != 3 || next.Key != "K-3" {
		t.Fatalf("next id, key = %d, %q, want 3, K-3", next.ID, next.Key)
	}
	wantCode(t, s.DeleteTask(t.Context(), 99), kanban.CodeNotFound)
}

func TestDeleteTaskClosesGap(t *testing.T) {
	s := newService(t)
	tasks := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	if err := s.DeleteTask(t.Context(), tasks[0].ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	wantColumn(t, s, kanban.Todo, tasks[1].ID, tasks[2].ID)
}

func TestUpdateTask(t *testing.T) {
	s, clk := newClockService(t)
	proj := mustProject(t, s, "Kanban")
	orig := mustCreate(t, s, kanban.CreateTaskInput{
		Title:       "Title",
		Description: "Desc",
		Project:     "Kanban",
		Labels:      []string{"backend", "api"},
		Links:       []string{"PRO-1", "https://github.com/acme/api/pull/7"},
	})
	clk.Advance(time.Minute)

	update := func(in kanban.UpdateTaskInput) kanban.Task {
		t.Helper()
		task, err := s.UpdateTask(t.Context(), orig.ID, in)
		if err != nil {
			t.Fatalf("UpdateTask(%+v): %v", in, err)
		}
		// Only GetTask has the project block.
		got := mustGet(t, s, orig.ID)
		got.ProjectContext = nil
		if !sameTask(got, task) {
			t.Fatalf("UpdateTask returned %+v, GetTask returns %+v", task, got)
		}
		return task
	}

	got := update(kanban.UpdateTaskInput{Title: ptr("New title")})
	if got.Title != "New title" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.Description != "Desc" || got.Project == nil || got.Project.ID != proj.ID ||
		!slices.Equal(labelNames(got), []string{"api", "backend"}) || len(got.Links) != 2 {
		t.Fatalf("nil fields changed: %+v", got)
	}
	if !got.UpdatedAt.Equal(clk.Now()) || !got.CreatedAt.Equal(orig.CreatedAt) {
		t.Fatalf("created_at, updated_at = %v, %v, want %v, %v", got.CreatedAt, got.UpdatedAt, orig.CreatedAt, clk.Now())
	}

	got = update(kanban.UpdateTaskInput{Description: ptr("")})
	if got.Description != "" || got.Title != "New title" {
		t.Fatalf("description, title = %q, %q", got.Description, got.Title)
	}

	got = update(kanban.UpdateTaskInput{Labels: &[]string{"frontend"}})
	if !slices.Equal(labelNames(got), []string{"frontend"}) {
		t.Fatalf("labels = %v, want [frontend]", labelNames(got))
	}

	got = update(kanban.UpdateTaskInput{Links: &[]string{"https://example.com/x"}})
	if len(got.Links) != 1 || got.Links[0].Label != "example.com" {
		t.Fatalf("links = %+v, want one example.com link", got.Links)
	}

	got = update(kanban.UpdateTaskInput{Labels: &[]string{}, Links: &[]string{}})
	if len(got.Labels) != 0 || len(got.Links) != 0 || got.Labels == nil || got.Links == nil {
		t.Fatalf("labels, links = %#v, %#v, want empty and non-nil", got.Labels, got.Links)
	}

	got = update(kanban.UpdateTaskInput{Project: ptr("")})
	if got.Project != nil {
		t.Fatalf("project = %+v, want nil", got.Project)
	}

	got = update(kanban.UpdateTaskInput{Project: ptr(strconvID(proj.ID))})
	if got.Project == nil || got.Project.Name != "Kanban" {
		t.Fatalf("project by id = %+v", got.Project)
	}

	// Assigning changes only the assignee and updated_at.
	before := got
	clk.Advance(time.Minute)
	got = update(kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent)})
	if got.Assignee != kanban.AuthorAgent || !got.UpdatedAt.Equal(clk.Now()) {
		t.Fatalf("assignee, updated_at = %q, %v, want agent, %v", got.Assignee, got.UpdatedAt, clk.Now())
	}
	if got.Title != before.Title || got.Description != before.Description || got.Status != before.Status ||
		got.Position != before.Position || got.Project == nil || got.Project.ID != proj.ID {
		t.Fatalf("assign changed other fields: %+v, was %+v", got, before)
	}
	got = update(kanban.UpdateTaskInput{Title: ptr("Kept agent")})
	if got.Assignee != kanban.AuthorAgent {
		t.Fatalf("nil assignee changed it to %q, want agent", got.Assignee)
	}
	for _, bad := range []kanban.Author{"bot", ""} {
		_, err := s.UpdateTask(t.Context(), orig.ID, kanban.UpdateTaskInput{Assignee: ptr(bad)})
		wantInvalidField(t, err, "assignee")
	}
	if got := mustGet(t, s, orig.ID); got.Assignee != kanban.AuthorAgent {
		t.Fatalf("failed update changed the assignee to %q", got.Assignee)
	}
}

// UpdateTask computes the resulting assignee and assignee_name from the input and the stored pair.
func TestUpdateTaskAssigneeName(t *testing.T) {
	tests := []struct {
		name  string
		start assignment
		in    kanban.UpdateTaskInput
		field string // the field of the invalid error, or "" for success
		want  assignment
	}{
		{"name on user task", toUser, kanban.UpdateTaskInput{AssigneeName: ptr(worker)}, "assignee_name", toUser},
		{"clear on user task", toUser, kanban.UpdateTaskInput{AssigneeName: ptr("")}, "", toUser},
		{"user to worker", toUser, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)}, "", toWorker},
		{"agent to worker", toAgent, kanban.UpdateTaskInput{AssigneeName: ptr(worker)}, "", toWorker},
		{"worker to other worker", toWorker, kanban.UpdateTaskInput{AssigneeName: ptr(toOtherWorker.name)}, "", toOtherWorker},
		{"worker assigned to agent keeps name", toWorker, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent)}, "", toWorker},
		{"worker title change keeps name", toWorker, kanban.UpdateTaskInput{Title: ptr("u")}, "", toWorker},
		{"worker cleared", toWorker, kanban.UpdateTaskInput{AssigneeName: ptr("")}, "", toAgent},
		{"worker to user clears name", toWorker, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorUser)}, "", toUser},
		{"worker to user with name", toWorker, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorUser), AssigneeName: ptr(worker)}, "assignee_name", toWorker},
		{"unknown assignee with name", toWorker, kanban.UpdateTaskInput{Assignee: ptr(kanban.Author("bot")), AssigneeName: ptr(worker)}, "assignee", toWorker},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newService(t)
			task := mustCreateAssigned(t, s, kanban.Todo, tt.start)
			got, err := s.UpdateTask(t.Context(), task.ID, tt.in)
			if tt.field != "" {
				wantInvalidField(t, err, tt.field)
				got = task
			} else if err != nil {
				t.Fatalf("UpdateTask(%+v): %v", tt.in, err)
			}
			wantAssignment(t, s, got, tt.want)
		})
	}
}

// A name must match the actor name rules. user, agent and none are not names.
func TestUpdateTaskAssigneeNameInvalid(t *testing.T) {
	s := newService(t)
	task := mustCreateAssigned(t, s, kanban.Todo, toAgent)
	for _, name := range []string{"agent", "user", "none", "agent:w1", "Worker"} {
		t.Run(name, func(t *testing.T) {
			_, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{AssigneeName: &name})
			wantInvalidField(t, err, "assignee_name")
			wantAssignment(t, s, task, toAgent)
		})
	}
}

// "none" and "0" mean no project in filters and in updates.
func TestNoProjectRefs(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})
	for _, ref := range []string{"none", "None", "0"} {
		got, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Project: ptr(ref)})
		if err != nil || got.Project != nil {
			t.Fatalf("UpdateTask(project %q) = %+v, %v, want no project", ref, got.Project, err)
		}
		wantIDs(t, "filter "+ref, taskIDs(mustList(t, s, kanban.TaskFilter{Project: ref})), idsOf(task))
		if _, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Project: ptr("Kanban")}); err != nil {
			t.Fatalf("UpdateTask(project Kanban): %v", err)
		}
	}
	created := mustCreate(t, s, kanban.CreateTaskInput{Title: "y", Project: "none"})
	if created.Project != nil {
		t.Fatalf("CreateTask(project none) project = %+v, want nil", created.Project)
	}
}

func TestUpdateTaskErrors(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	tests := []struct {
		name string
		id   int64
		in   kanban.UpdateTaskInput
		code string
	}{
		{"unknown task", 99, kanban.UpdateTaskInput{Title: ptr("y")}, kanban.CodeNotFound},
		{"blank title", task.ID, kanban.UpdateTaskInput{Title: ptr("  ")}, kanban.CodeInvalid},
		{"unknown project", task.ID, kanban.UpdateTaskInput{Project: ptr("nope")}, kanban.CodeNotFound},
		{"bad link", task.ID, kanban.UpdateTaskInput{Links: &[]string{"nope"}}, kanban.CodeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.UpdateTask(t.Context(), tt.id, tt.in)
			wantCode(t, err, tt.code)
		})
	}
	if got := mustGet(t, s, task.ID); got.Title != "x" {
		t.Fatalf("failed updates changed the title to %q", got.Title)
	}
}

func TestLabelsAndProjectsOnCreate(t *testing.T) {
	s := newService(t)
	existing := mustLabel(t, s, "backend")
	proj := mustProject(t, s, "Kanban")

	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Labels: []string{"BACKEND", "zeta", "alpha"}, Project: "kanban"})
	if got := labelNames(task); !slices.Equal(got, []string{"alpha", "backend", "zeta"}) {
		t.Fatalf("labels = %v, want [alpha backend zeta]", got)
	}
	if task.Project == nil || task.Project.ID != proj.ID || task.Project.Color != proj.Color {
		t.Fatalf("project = %+v, want %+v", task.Project, proj)
	}

	labels, err := s.ListLabels(t.Context())
	if err != nil {
		t.Fatalf("ListLabels: %v", err)
	}
	if len(labels) != 3 {
		t.Fatalf("labels = %+v, want 3 (backend reused, two created)", labels)
	}
	for _, l := range labels {
		if l.ID == existing.ID {
			continue
		}
		if !slices.Contains(kanban.Palette, l.Color) {
			t.Fatalf("created label %q has color %q, not in the palette", l.Name, l.Color)
		}
	}

	byID := mustCreate(t, s, kanban.CreateTaskInput{Title: "y", Project: strconvID(proj.ID)})
	if byID.Project == nil || byID.Project.ID != proj.ID {
		t.Fatalf("project by id = %+v", byID.Project)
	}

	_, err = s.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "z", Project: "Typo"})
	wantCode(t, err, kanban.CodeNotFound)
	projects, err := s.ListProjects(t.Context())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(projects) != 1 {
		t.Fatalf("unknown project name created a project: %+v", projects)
	}
	if n := len(mustList(t, s, kanban.TaskFilter{View: "all"})); n != 2 {
		t.Fatalf("task count = %d, want 2", n)
	}
}

func TestDeleteTaskRemovesChildren(t *testing.T) {
	s := newService(t)
	proj := mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{
		Title:      "x",
		Project:    "Kanban",
		Labels:     []string{"backend"},
		Links:      []string{"PRO-9"},
		Checklists: []kanban.ChecklistInput{{Title: "c", Items: []kanban.ItemInput{{Text: "a"}, {Text: "b"}}}},
	})
	if len(task.Checklists) != 1 || len(task.Checklists[0].Items) != 2 {
		t.Fatalf("checklists = %+v, want one with two items", task.Checklists)
	}
	cl := task.Checklists[0]

	if err := s.DeleteTask(t.Context(), task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	_, err := s.GetTask(t.Context(), task.ID)
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.SetItemsDone(t.Context(), []int64{cl.Items[0].ID}, true)
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.SaveChecklist(t.Context(), cl.ID, kanban.ChecklistUpdate{})
	wantCode(t, err, kanban.CodeNotFound)
	if got := mustList(t, s, kanban.TaskFilter{View: "all", Query: "PRO-9"}); len(got) != 0 {
		t.Fatalf("query on deleted link returned %d tasks", len(got))
	}

	// The label and project stay. They have no tasks.
	if _, err := s.FindLabel(t.Context(), "backend"); err != nil {
		t.Fatalf("FindLabel after delete: %v", err)
	}
	p, err := s.FindProject(t.Context(), "Kanban")
	if err != nil {
		t.Fatalf("FindProject after delete: %v", err)
	}
	if p.ID != proj.ID || p.OpenTasks != 0 {
		t.Fatalf("project = %+v, want id %d with 0 open tasks", p, proj.ID)
	}
}

func TestChecklistsJSONOnlyInDetail(t *testing.T) {
	s := newService(t)
	created := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})

	keys := func(v any) map[string]any {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	for name, task := range map[string]kanban.Task{"CreateTask": created, "GetTask": mustGet(t, s, created.ID)} {
		m := keys(task)
		cl, ok := m["checklists"]
		if !ok {
			t.Fatalf("%s JSON has no checklists key", name)
		}
		if arr, ok := cl.([]any); !ok || len(arr) != 0 {
			t.Fatalf("%s JSON checklists = %#v, want []", name, cl)
		}
		if m["project"] != nil {
			t.Fatalf("%s JSON project = %#v, want null", name, m["project"])
		}
	}

	list := mustList(t, s, kanban.TaskFilter{})
	if len(list) != 1 {
		t.Fatalf("ListTasks returned %d tasks, want 1", len(list))
	}
	if list[0].Checklists != nil {
		t.Fatalf("ListTasks checklists = %#v, want nil", list[0].Checklists)
	}
	if _, ok := keys(list[0])["checklists"]; ok {
		t.Fatal("ListTasks JSON has a checklists key")
	}

	// Only GetTask of a task with a project has the project block.
	mustProject(t, s, "Kanban")
	withProject := mustCreate(t, s, kanban.CreateTaskInput{Title: "y", Project: "Kanban"})
	updated, err := s.UpdateTask(t.Context(), withProject.ID, kanban.UpdateTaskInput{Title: ptr("z")})
	if err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	for name, task := range map[string]kanban.Task{"CreateTask": withProject, "UpdateTask": updated, "GetTask with no project": mustGet(t, s, created.ID)} {
		if _, ok := keys(task)["project_context"]; ok || task.ProjectContext != nil {
			t.Fatalf("%s has a project block: %+v", name, task.ProjectContext)
		}
	}
	if _, ok := keys(mustGet(t, s, withProject.ID))["project_context"]; !ok {
		t.Fatal("GetTask JSON of a task with a project has no project_context key")
	}
	for _, task := range mustList(t, s, kanban.TaskFilter{}) {
		if _, ok := keys(task)["project_context"]; ok {
			t.Fatalf("ListTasks JSON of task %d has a project_context key", task.ID)
		}
	}
}

func strconvID(id int64) string { return strconv.FormatInt(id, 10) }

// sameTask compares two tasks by their JSON.
func sameTask(a, b kanban.Task) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}
