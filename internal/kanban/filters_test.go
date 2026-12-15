package kanban_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestListTasksViews(t *testing.T) {
	s, clk := newClockService(t)
	backlog := mustCreate(t, s, kanban.CreateTaskInput{Title: "backlog", Status: kanban.Backlog})
	todo := mustCreate(t, s, kanban.CreateTaskInput{Title: "todo"})
	prog := mustCreate(t, s, kanban.CreateTaskInput{Title: "prog", Status: kanban.InProgress})
	blocked := mustCreate(t, s, kanban.CreateTaskInput{Title: "blocked", Status: kanban.Blocked})
	review := mustCreate(t, s, kanban.CreateTaskInput{Title: "review", Status: kanban.InReview})
	oldDone := mustCreate(t, s, kanban.CreateTaskInput{Title: "old done"})
	newDone := mustCreate(t, s, kanban.CreateTaskInput{Title: "new done"})

	mustMove(t, s, oldDone.ID, kanban.MoveInput{Status: kanban.Done})
	clk.Advance(30 * 24 * time.Hour)
	mustMove(t, s, newDone.ID, kanban.MoveInput{Status: kanban.Done})
	clk.Advance(time.Hour)

	// The Active view shows Done tasks of any age. The auto-archive removes old ones.
	active := idsOf(todo, prog, blocked, review, newDone, oldDone)
	tests := []struct {
		view string
		want []int64
	}{
		{"", active},
		{"active", active},
		{"backlog", idsOf(backlog)},
		{"all", idsOf(backlog, todo, prog, blocked, review, newDone, oldDone)},
	}
	for _, tt := range tests {
		t.Run("view "+tt.view, func(t *testing.T) {
			got := mustList(t, s, kanban.TaskFilter{View: tt.view})
			wantIDs(t, "ListTasks", taskIDs(got), tt.want)
		})
	}

	_, err := s.ListTasks(t.Context(), kanban.TaskFilter{View: "bogus"})
	wantInvalidField(t, err, "view")
}

func TestListTasksSortsByStatusThenPosition(t *testing.T) {
	s := newService(t)
	done := mustCreate(t, s, kanban.CreateTaskInput{Title: "d", Status: kanban.Done})
	r := mustCreate(t, s, kanban.CreateTaskInput{Title: "r", Status: kanban.InReview})
	t2 := mustCreate(t, s, kanban.CreateTaskInput{Title: "t2"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Status: kanban.Backlog})
	t1 := mustCreate(t, s, kanban.CreateTaskInput{Title: "t1"})
	mustMove(t, s, t1.ID, kanban.MoveInput{BeforeID: &t2.ID})

	got := mustList(t, s, kanban.TaskFilter{View: "all"})
	wantIDs(t, "ListTasks", taskIDs(got), idsOf(b, t1, t2, r, done))
}

// filterFixture is a board for the filter tests.
type filterFixture struct {
	s                        *kanban.Service
	proj                     kanban.Project
	a, b, ab, none, blockedA kanban.Task
}

func newFilterFixture(t *testing.T) filterFixture {
	t.Helper()
	s := newService(t)
	proj := mustProject(t, s, "Kanban")
	mustProject(t, s, "Other")
	return filterFixture{
		s:        s,
		proj:     proj,
		a:        mustCreate(t, s, kanban.CreateTaskInput{Title: "only a", Project: "Kanban", Labels: []string{"a"}}),
		b:        mustCreate(t, s, kanban.CreateTaskInput{Title: "only b", Project: "Other", Labels: []string{"b"}}),
		ab:       mustCreate(t, s, kanban.CreateTaskInput{Title: "a and b", Project: "Kanban", Labels: []string{"a", "b"}, Assignee: kanban.AuthorAgent}),
		none:     mustCreate(t, s, kanban.CreateTaskInput{Title: "no project"}),
		blockedA: mustCreate(t, s, kanban.CreateTaskInput{Title: "blocked a", Status: kanban.Blocked, Labels: []string{"a"}, Assignee: kanban.AuthorAgent}),
	}
}

func TestListTasksFilters(t *testing.T) {
	f := newFilterFixture(t)
	labelA, err := f.s.FindLabel(t.Context(), "a")
	if err != nil {
		t.Fatalf("FindLabel: %v", err)
	}

	tests := []struct {
		name   string
		filter kanban.TaskFilter
		want   []int64
	}{
		{"status", kanban.TaskFilter{Status: []kanban.Status{kanban.Blocked}}, idsOf(f.blockedA)},
		{"two statuses", kanban.TaskFilter{Status: []kanban.Status{kanban.Todo, kanban.Blocked}}, idsOf(f.a, f.b, f.ab, f.none, f.blockedA)},
		{"status narrows view", kanban.TaskFilter{View: "active", Status: []kanban.Status{kanban.Backlog}}, nil},
		{"project name", kanban.TaskFilter{Project: "kanban"}, idsOf(f.a, f.ab)},
		{"project id", kanban.TaskFilter{Project: strconv.FormatInt(f.proj.ID, 10)}, idsOf(f.a, f.ab)},
		{"project 0", kanban.TaskFilter{Project: "0"}, idsOf(f.none, f.blockedA)},
		{"project none", kanban.TaskFilter{Project: "none"}, idsOf(f.none, f.blockedA)},
		{"one label", kanban.TaskFilter{Labels: []string{"a"}}, idsOf(f.a, f.ab, f.blockedA)},
		{"all of two labels", kanban.TaskFilter{Labels: []string{"a", "B"}}, idsOf(f.ab)},
		{"label id", kanban.TaskFilter{Labels: []string{strconv.FormatInt(labelA.ID, 10)}}, idsOf(f.a, f.ab, f.blockedA)},
		{"label and project", kanban.TaskFilter{Labels: []string{"a"}, Project: "0"}, idsOf(f.blockedA)},
		{"assignee agent", kanban.TaskFilter{Assignee: "agent"}, idsOf(f.ab, f.blockedA)},
		{"assignee user", kanban.TaskFilter{Assignee: "user"}, idsOf(f.a, f.b, f.none)},
		{"assignee and status", kanban.TaskFilter{Assignee: "agent", Status: []kanban.Status{kanban.Todo}}, idsOf(f.ab)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mustList(t, f.s, tt.filter)
			wantIDs(t, "ListTasks", taskIDs(got), tt.want)
		})
	}
}

func TestListTasksFilterErrors(t *testing.T) {
	f := newFilterFixture(t)
	tests := []struct {
		name   string
		filter kanban.TaskFilter
		code   string
		field  string // checked for an invalid error when not ""
	}{
		{"unknown project", kanban.TaskFilter{Project: "nope"}, kanban.CodeNotFound, ""},
		{"unknown project id", kanban.TaskFilter{Project: "999"}, kanban.CodeNotFound, ""},
		{"unknown label", kanban.TaskFilter{Labels: []string{"a", "nope"}}, kanban.CodeNotFound, ""},
		{"unknown status", kanban.TaskFilter{Status: []kanban.Status{"nope"}}, kanban.CodeInvalid, ""},
		{"unknown assignee", kanban.TaskFilter{Assignee: "bot"}, kanban.CodeInvalid, "assignee"},
		{"user with name", kanban.TaskFilter{Assignee: "user", AssigneeName: worker}, kanban.CodeInvalid, "assignee_name"},
		{"user with none", kanban.TaskFilter{Assignee: "user", AssigneeName: "none"}, kanban.CodeInvalid, "assignee_name"},
		{"name agent", kanban.TaskFilter{AssigneeName: "agent"}, kanban.CodeInvalid, "assignee_name"},
		{"name with prefix", kanban.TaskFilter{AssigneeName: "agent:w1"}, kanban.CodeInvalid, "assignee_name"},
		{"name with capital", kanban.TaskFilter{Assignee: "agent", AssigneeName: "Worker"}, kanban.CodeInvalid, "assignee_name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.s.ListTasks(t.Context(), tt.filter)
			wantCode(t, err, tt.code)
			if tt.field != "" {
				wantInvalidField(t, err, tt.field)
			}
		})
	}
	// A filter must not create a label.
	if _, err := f.s.FindLabel(t.Context(), "nope"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("FindLabel(nope) err = %v, want not_found", err)
	}
}

// assignee_name filters by worker. none gives the agent tasks with no name.
func TestListTasksAssigneeName(t *testing.T) {
	s := newService(t)
	user := mustCreateAssigned(t, s, kanban.Todo, toUser)
	agent := mustCreateAssigned(t, s, kanban.Todo, toAgent)
	w := mustCreateAssigned(t, s, kanban.Todo, toWorker)
	other := mustCreateAssigned(t, s, kanban.Todo, toOtherWorker)

	tests := []struct {
		name   string
		filter kanban.TaskFilter
		want   []int64
	}{
		{"no filter", kanban.TaskFilter{}, idsOf(user, agent, w, other)},
		{"agent", kanban.TaskFilter{Assignee: "agent"}, idsOf(agent, w, other)},
		{"user", kanban.TaskFilter{Assignee: "user"}, idsOf(user)},
		{"none", kanban.TaskFilter{AssigneeName: "none"}, idsOf(agent)},
		{"agent and none", kanban.TaskFilter{Assignee: "agent", AssigneeName: "none"}, idsOf(agent)},
		{"name", kanban.TaskFilter{AssigneeName: worker}, idsOf(w)},
		{"agent and name", kanban.TaskFilter{Assignee: "agent", AssigneeName: worker}, idsOf(w)},
		{"unused name", kanban.TaskFilter{AssigneeName: "worker-9"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantIDs(t, "ListTasks", taskIDs(mustList(t, s, tt.filter)), tt.want)
		})
	}
	for _, task := range mustList(t, s, kanban.TaskFilter{AssigneeName: worker}) {
		if task.AssigneeName != worker {
			t.Fatalf("ListTasks task %d assignee_name = %q, want %q", task.ID, task.AssigneeName, worker)
		}
	}
}

// The agent queue is the default view filtered to the agent, in board order.
func TestAgentQueueOrder(t *testing.T) {
	s := newService(t)
	agent := func(title string, st kanban.Status) kanban.Task {
		t.Helper()
		return mustCreate(t, s, kanban.CreateTaskInput{Title: title, Status: st, Assignee: kanban.AuthorAgent})
	}
	prog := agent("in progress", kanban.InProgress)
	q1 := agent("q1", kanban.Todo)
	mustCreate(t, s, kanban.CreateTaskInput{Title: "user todo"})
	q2 := agent("q2", kanban.Todo)
	q3 := agent("q3", kanban.Todo)
	agent("backlog", kanban.Backlog)
	mustCreate(t, s, kanban.CreateTaskInput{Title: "user in progress", Status: kanban.InProgress})
	mustMove(t, s, q3.ID, kanban.MoveInput{BeforeID: &q1.ID})

	got := mustList(t, s, kanban.TaskFilter{Assignee: "agent"})
	wantIDs(t, "agent queue", taskIDs(got), idsOf(q3, q1, q2, prog))
}

func TestListTasksQuery(t *testing.T) {
	s := newService(t)
	title := mustCreate(t, s, kanban.CreateTaskInput{Title: "Fix the Parser"})
	desc := mustCreate(t, s, kanban.CreateTaskInput{Title: "two", Description: "touches the PARSER code"})
	link := mustCreate(t, s, kanban.CreateTaskInput{Title: "three", Links: []string{"https://linear.app/acme/issue/PRO-1256/x"}})
	bare := mustCreate(t, s, kanban.CreateTaskInput{Title: "four", Links: []string{"PRO-1256", "https://github.com/acme/api/pull/238"}})
	pct := mustCreate(t, s, kanban.CreateTaskInput{Title: "100% done"})
	under := mustCreate(t, s, kanban.CreateTaskInput{Title: "snake_case"})

	tests := []struct {
		query string
		want  []int64
	}{
		{"parser", idsOf(title, desc)},
		{"pro-1256", idsOf(link, bare)},
		{"#238", idsOf(bare)},
		{"k-3", idsOf(link)},
		{"K-5", idsOf(pct)},
		{"%", idsOf(pct)},
		{"_", idsOf(under)},
		{"no match", nil},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			got := mustList(t, s, kanban.TaskFilter{View: "all", Query: tt.query})
			ids := taskIDs(got)
			slices.Sort(ids)
			wantIDs(t, "ListTasks", ids, tt.want)
		})
	}
}

// A query that is a task ref matches that key only, plus the text match.
func TestListTasksQueryKeyIsExact(t *testing.T) {
	s := newService(t)
	tasks := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l")
	mention := mustCreate(t, s, kanban.CreateTaskInput{Title: "follow up on K-1"})
	for _, q := range []string{"K-1", "k-1", "1"} {
		got := taskIDs(mustList(t, s, kanban.TaskFilter{View: "all", Query: q}))
		slices.Sort(got)
		wantIDs(t, "query "+q, got, idsOf(tasks[0], mention))
	}
}

// The default view adds its own args, so Query must still bind in order.
func TestListTasksQueryDefaultView(t *testing.T) {
	s := newService(t)
	match := mustCreate(t, s, kanban.CreateTaskInput{Title: "Fix the parser"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "other"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "parser in backlog", Status: kanban.Backlog})

	got := mustList(t, s, kanban.TaskFilter{Query: "parser"})
	wantIDs(t, "ListTasks", taskIDs(got), idsOf(match))
}
