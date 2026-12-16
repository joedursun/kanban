package kanban_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// wantRole checks the role of a task. A nil want means no role.
func wantRole(t *testing.T, what string, got *kanban.RoleRef, want *kanban.RoleRef) {
	t.Helper()
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Fatalf("%s role = %+v, want %+v", what, got, want)
	}
}

// fullRef is the role as GetTask shows it, with the instructions.
func fullRef(r kanban.Role) *kanban.RoleRef {
	return &kanban.RoleRef{ID: r.ID, Name: r.Name, Instructions: r.Instructions}
}

// listRef is the role as a list read shows it, with no instructions.
func listRef(r kanban.Role) *kanban.RoleRef { return &kanban.RoleRef{ID: r.ID, Name: r.Name} }

func mustRoles(t *testing.T, s *kanban.Service) []kanban.Role {
	t.Helper()
	roles, err := s.ListRoles(t.Context())
	if err != nil {
		t.Fatalf("ListRoles: %v", err)
	}
	if roles == nil {
		t.Fatal("ListRoles returned nil, want a non-nil slice")
	}
	return roles
}

func TestSaveRole(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "  QA  ", "  Reproduce the bug first.\n")
	if r.ID == 0 || r.Name != "QA" || r.Instructions != "Reproduce the bug first." {
		t.Fatalf("created %+v, want QA with trimmed instructions", r)
	}
	bare, err := s.SaveRole(t.Context(), kanban.RoleInput{Name: "Planner"})
	if err != nil || bare.Instructions != "" {
		t.Fatalf("SaveRole with nil instructions = %+v, %v, want empty instructions", bare, err)
	}

	// A nil Instructions keeps the stored value. An empty name keeps the name.
	renamed, err := s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID, Name: "Tester"})
	if err != nil || renamed != (kanban.Role{ID: r.ID, Name: "Tester", Instructions: r.Instructions}) {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}
	edited, err := s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID, Instructions: ptr("")})
	if err != nil || edited != (kanban.Role{ID: r.ID, Name: "Tester"}) {
		t.Fatalf("clear instructions = %+v, %v", edited, err)
	}

	_, err = s.SaveRole(t.Context(), kanban.RoleInput{ID: 999, Name: "x"})
	wantCode(t, err, kanban.CodeNotFound)
	wantCode(t, s.DeleteRole(t.Context(), 999), kanban.CodeNotFound)
}

func TestRoleNameRules(t *testing.T) {
	s := newService(t)
	mustRole(t, s, "QA", "")
	tests := []struct {
		name string
		code string
	}{
		{"", kanban.CodeInvalid},
		{"   ", kanban.CodeInvalid},
		{"12", kanban.CodeInvalid},
		{"none", kanban.CodeInvalid},
		{"None", kanban.CodeInvalid},
		{"qa", kanban.CodeConflict},
		{strings.Repeat("é", kanban.RoleNameMax+1), kanban.CodeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.SaveRole(t.Context(), kanban.RoleInput{Name: tt.name})
			if tt.code == kanban.CodeInvalid {
				wantInvalidField(t, err, "name")
			} else {
				wantCode(t, err, tt.code)
			}
		})
	}
	if kanban.RoleNameMax != 40 {
		t.Fatalf("RoleNameMax = %d, want 40", kanban.RoleNameMax)
	}
	mustRole(t, s, strings.Repeat("é", kanban.RoleNameMax), "")
	if n := len(mustRoles(t, s)); n != 2 {
		t.Fatalf("ListRoles has %d roles, want 2", n)
	}
}

func TestRoleInstructionsLimit(t *testing.T) {
	s := newService(t)
	if kanban.RoleInstructionsMax != 4000 {
		t.Fatalf("RoleInstructionsMax = %d, want 4000", kanban.RoleInstructionsMax)
	}
	r := mustRole(t, s, "QA", strings.Repeat("é", kanban.RoleInstructionsMax))
	long := strings.Repeat("é", kanban.RoleInstructionsMax+1)
	for _, in := range []kanban.RoleInput{{Name: "Other", Instructions: &long}, {ID: r.ID, Instructions: &long}} {
		_, err := s.SaveRole(t.Context(), in)
		wantInvalidField(t, err, "instructions")
		wantMessage(t, err, "repo file or a skill")
	}
	if got := mustRoles(t, s); len(got) != 1 || got[0] != r {
		t.Fatalf("ListRoles = %+v, want only %+v", got, r)
	}
}

// Only the user can create, edit or delete a role. A refused write emits nothing.
func TestRoleWritesNeedUser(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "QA", "keep")
	start := eventHead(t, s)
	agent := kanban.WithActor(t.Context(), kanban.AgentActor(worker))

	_, err := s.SaveRole(agent, kanban.RoleInput{Name: "Planner"})
	wantCode(t, err, kanban.CodeForbidden)
	_, err = s.SaveRole(agent, kanban.RoleInput{ID: r.ID, Instructions: ptr("changed")})
	wantCode(t, err, kanban.CodeForbidden)
	wantCode(t, s.DeleteRole(agent, r.ID), kanban.CodeForbidden)

	if got := mustRoles(t, s); len(got) != 1 || got[0] != r {
		t.Fatalf("ListRoles = %+v, want only %+v", got, r)
	}
	wantEventNames(t, eventsAfter(t, s, start))
}

func TestListRolesSortedNeverNil(t *testing.T) {
	s := newService(t)
	if got := mustRoles(t, s); len(got) != 0 {
		t.Fatalf("new database has roles %+v", got)
	}
	z := mustRole(t, s, "Zeta", "z")
	a := mustRole(t, s, "alpha", "a")
	m := mustRole(t, s, "Mid", "m")
	got := mustRoles(t, s)
	if len(got) != 3 || got[0] != a || got[1] != m || got[2] != z {
		t.Fatalf("ListRoles = %+v, want alpha, Mid, Zeta with instructions", got)
	}
}

func TestFindRole(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "QA", "Test it.")
	for _, ref := range []string{"QA", "qa", " QA ", fmt.Sprint(r.ID)} {
		got, err := s.FindRole(t.Context(), ref)
		if err != nil || got != r {
			t.Fatalf("FindRole(%q) = %+v, %v, want %+v", ref, got, err, r)
		}
	}
	_, err := s.FindRole(t.Context(), "Reviewer")
	wantCode(t, err, kanban.CodeNotFound)
}

// GetTask shows the full role. Writes and list reads show the id and the name only.
func TestTaskRole(t *testing.T) {
	s := newService(t)
	qa := mustRole(t, s, "QA", "Test the error states.")
	rev := mustRole(t, s, "Reviewer", "Read the diff.")

	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Role: "qa"})
	wantRole(t, "CreateTask", task.Role, listRef(qa))
	wantRole(t, "GetTask", mustGet(t, s, task.ID).Role, fullRef(qa))
	listed := mustList(t, s, kanban.TaskFilter{View: "all"})
	wantRole(t, "ListTasks", listed[0].Role, listRef(qa))
	b, err := json.Marshal(listed[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`"role":{"id":%d,"name":"QA"}`, qa.ID); !strings.Contains(string(b), want) {
		t.Fatalf("ListTasks JSON = %s, want %s", b, want)
	}
	for _, ref := range []string{"", "0", "none"} {
		bare := mustCreate(t, s, kanban.CreateTaskInput{Title: "bare", Role: ref})
		wantRole(t, fmt.Sprintf("CreateTask role %q", ref), bare.Role, nil)
		if b, _ := json.Marshal(mustGet(t, s, bare.ID)); !strings.Contains(string(b), `"role":null`) {
			t.Fatalf("GetTask JSON of a task with no role = %s, want role null", b)
		}
	}

	tests := []struct {
		name string
		role *string
		want *kanban.RoleRef
	}{
		{"nil keeps", nil, fullRef(qa)},
		{"id", ptr(fmt.Sprint(rev.ID)), fullRef(rev)},
		{"name", ptr("QA"), fullRef(qa)},
		{"empty clears", ptr(""), nil},
		{"set again", ptr("Reviewer"), fullRef(rev)},
		{"0 clears", ptr("0"), nil},
		{"set once more", ptr("qa"), fullRef(qa)},
		{"none clears", ptr("none"), nil},
	}
	for _, tt := range tests {
		got := mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Role: tt.role})
		if tt.want == nil {
			wantRole(t, tt.name+" UpdateTask", got.Role, nil)
		} else {
			wantRole(t, tt.name+" UpdateTask", got.Role, &kanban.RoleRef{ID: tt.want.ID, Name: tt.want.Name})
		}
		wantRole(t, tt.name+" GetTask", mustGet(t, s, task.ID).Role, tt.want)
	}
}

// An unknown role fails the write for every actor. No role, task or event is created.
func TestUnknownRoleIsNotCreated(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t"})
	start := eventHead(t, s)
	for _, actor := range []kanban.Actor{kanban.UserActor(), kanban.AgentActor(worker)} {
		c := kanban.WithActor(t.Context(), actor)
		_, err := s.CreateTask(c, kanban.CreateTaskInput{Title: "new", Role: "Ghost"})
		wantCode(t, err, kanban.CodeNotFound)
		wantMessage(t, err, `role "Ghost" not found`, "only the user can create a role")
		_, err = s.UpdateTask(c, task.ID, kanban.UpdateTaskInput{Title: ptr("changed"), Role: ptr("Ghost")})
		wantCode(t, err, kanban.CodeNotFound)
		_, err = s.UpdateTask(c, task.ID, kanban.UpdateTaskInput{Role: ptr("999")})
		wantCode(t, err, kanban.CodeNotFound)
	}
	wantIDs(t, "tasks", taskIDs(mustList(t, s, kanban.TaskFilter{View: "all"})), idsOf(task))
	if got := mustGet(t, s, task.ID); got.Title != "t" || got.Role != nil {
		t.Fatalf("task = %q with role %+v, want t with no role", got.Title, got.Role)
	}
	if got := mustRoles(t, s); len(got) != 0 {
		t.Fatalf("ListRoles = %+v, want none", got)
	}
	wantEventNames(t, eventsAfter(t, s, start))
}

// The role stays when the status, the position or the assignee changes.
func TestRoleStaysOnMoveAndAssign(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "QA", "Test it.")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Role: "QA", Assignee: kanban.AuthorAgent, AssigneeName: worker})
	other := mustCreateTitles(t, s, kanban.InProgress, "other")[0]
	steps := []func() kanban.Task{
		func() kanban.Task { return mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InProgress}) },
		func() kanban.Task { return mustMove(t, s, task.ID, kanban.MoveInput{BeforeID: &other.ID}) },
		func() kanban.Task { return mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InReview}) },
		func() kanban.Task {
			return mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)})
		},
		func() kanban.Task { return mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.Done}) },
		func() kanban.Task { return mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.Todo}) },
	}
	for i, step := range steps {
		got := step()
		wantRole(t, fmt.Sprintf("step %d result", i), got.Role, listRef(r))
		wantRole(t, fmt.Sprintf("step %d GetTask", i), mustGet(t, s, task.ID).Role, fullRef(r))
	}
}

// A role delete clears the role from each task that had it, and changes no updated_at.
func TestDeleteRoleClearsTasks(t *testing.T) {
	s, clk := newClockService(t)
	r := mustRole(t, s, "QA", "")
	other := mustRole(t, s, "Other", "")
	a := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Role: "QA"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Role: "Other"})
	clk.Advance(time.Minute)
	if err := s.DeleteRole(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	got := mustGet(t, s, a.ID)
	wantRole(t, "a", got.Role, nil)
	if !got.UpdatedAt.Equal(a.UpdatedAt) {
		t.Fatalf("updated_at = %v, want %v", got.UpdatedAt, a.UpdatedAt)
	}
	wantRole(t, "b", mustGet(t, s, b.ID).Role, listRef(other))
	if roles := mustRoles(t, s); len(roles) != 1 || roles[0] != other {
		t.Fatalf("ListRoles = %+v, want only Other", roles)
	}
	_, err := s.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "c", Role: "QA"})
	wantCode(t, err, kanban.CodeNotFound)
}

// A role edit shows on each task that has the role at once.
func TestRoleEditShowsOnTasks(t *testing.T) {
	s := newService(t)
	r := mustRole(t, s, "QA", "old")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "t", Role: "QA"})
	edited, err := s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID, Name: "Tester", Instructions: ptr("new")})
	if err != nil {
		t.Fatal(err)
	}
	wantRole(t, "GetTask", mustGet(t, s, task.ID).Role, fullRef(edited))
	wantRole(t, "ListTasks", mustList(t, s, kanban.TaskFilter{View: "all"})[0].Role, listRef(edited))
}
