package kanban_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestNewTasksGoToBottom(t *testing.T) {
	s := newService(t)
	tasks := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	for i, task := range tasks {
		if task.Position != i {
			t.Fatalf("task %q position = %d, want %d", task.Title, task.Position, i)
		}
	}
	wantColumn(t, s, kanban.Todo, idsOf(tasks...)...)
}

func TestMoveInSameColumn(t *testing.T) {
	s := newService(t)
	ts := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c", "d")
	a, b, c, d := ts[0].ID, ts[1].ID, ts[2].ID, ts[3].ID

	got := mustMove(t, s, d, kanban.MoveInput{Status: kanban.Todo, BeforeID: &b})
	if got.Status != kanban.Todo || got.Position != 1 {
		t.Fatalf("moved task status, position = %q, %d, want todo, 1", got.Status, got.Position)
	}
	wantColumn(t, s, kanban.Todo, a, d, b, c)

	mustMove(t, s, a, kanban.MoveInput{Status: kanban.Todo, AfterID: &c})
	wantColumn(t, s, kanban.Todo, d, b, c, a)

	// An empty status keeps the status.
	mustMove(t, s, c, kanban.MoveInput{BeforeID: &d})
	wantColumn(t, s, kanban.Todo, c, d, b, a)

	// No anchor moves the task to the bottom.
	mustMove(t, s, c, kanban.MoveInput{})
	wantColumn(t, s, kanban.Todo, d, b, a, c)
}

func TestMoveToOtherColumn(t *testing.T) {
	s := newService(t)
	todo := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	prog := mustCreateTitles(t, s, kanban.InProgress, "x", "y")
	a, b, c := todo[0].ID, todo[1].ID, todo[2].ID
	x, y := prog[0].ID, prog[1].ID

	got := mustMove(t, s, b, kanban.MoveInput{Status: kanban.InProgress})
	if got.Status != kanban.InProgress || got.Position != 2 {
		t.Fatalf("moved task status, position = %q, %d, want in_progress, 2", got.Status, got.Position)
	}
	wantColumn(t, s, kanban.Todo, a, c)
	wantColumn(t, s, kanban.InProgress, x, y, b)

	mustMove(t, s, a, kanban.MoveInput{Status: kanban.InProgress, BeforeID: &x})
	wantColumn(t, s, kanban.Todo, c)
	wantColumn(t, s, kanban.InProgress, a, x, y, b)

	mustMove(t, s, c, kanban.MoveInput{Status: kanban.InProgress, AfterID: &x})
	wantColumn(t, s, kanban.Todo)
	wantColumn(t, s, kanban.InProgress, a, x, c, y, b)
}

func TestMoveInvalid(t *testing.T) {
	s := newService(t)
	todo := mustCreateTitles(t, s, kanban.Todo, "a", "b")
	prog := mustCreateTitles(t, s, kanban.InProgress, "x")
	a, b, x := todo[0].ID, todo[1].ID, prog[0].ID
	missing := int64(99)

	tests := []struct {
		name string
		id   int64
		in   kanban.MoveInput
		code string
	}{
		{"two anchors", a, kanban.MoveInput{Status: kanban.Todo, BeforeID: &b, AfterID: &b}, kanban.CodeInvalid},
		{"anchor is the task", a, kanban.MoveInput{Status: kanban.Todo, BeforeID: &a}, kanban.CodeInvalid},
		{"after anchor is the task", a, kanban.MoveInput{Status: kanban.Todo, AfterID: &a}, kanban.CodeInvalid},
		{"anchor in other status", a, kanban.MoveInput{Status: kanban.Todo, BeforeID: &x}, kanban.CodeInvalid},
		{"anchor not in target status", a, kanban.MoveInput{Status: kanban.InProgress, AfterID: &b}, kanban.CodeInvalid},
		{"anchor does not exist", a, kanban.MoveInput{Status: kanban.Todo, BeforeID: &missing}, kanban.CodeInvalid},
		{"unknown status", a, kanban.MoveInput{Status: "nope"}, kanban.CodeInvalid},
		{"unknown task", missing, kanban.MoveInput{Status: kanban.Todo}, kanban.CodeNotFound},
		{"two anchors into done", a, kanban.MoveInput{Status: kanban.Done, BeforeID: &b, AfterID: &x}, kanban.CodeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.MoveTask(t.Context(), tt.id, tt.in)
			wantCode(t, err, tt.code)
			wantColumn(t, s, kanban.Todo, a, b)
			wantColumn(t, s, kanban.InProgress, x)
			wantColumn(t, s, kanban.Done)
		})
	}
}

func TestMoveDone(t *testing.T) {
	s, clk := newClockService(t)
	ts := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	a, b, c := ts[0].ID, ts[1].ID, ts[2].ID

	first := clk.Now()
	got := mustMove(t, s, a, kanban.MoveInput{Status: kanban.Done})
	if got.CompletedAt == nil || !got.CompletedAt.Equal(first) || got.Position != 0 {
		t.Fatalf("into done: completed_at, position = %v, %d, want %v, 0", got.CompletedAt, got.Position, first)
	}
	wantColumn(t, s, kanban.Todo, b, c)

	// Done has no manual order, so an anchor is invalid and changes nothing.
	for _, in := range []kanban.MoveInput{{Status: kanban.Done, AfterID: &c}, {Status: kanban.Done, BeforeID: &a}} {
		_, err := s.MoveTask(t.Context(), b, in)
		wantCode(t, err, kanban.CodeInvalid)
		if !strings.Contains(err.Error(), "done has no manual order") {
			t.Fatalf("error %q does not say that done has no manual order", err)
		}
	}
	wantColumn(t, s, kanban.Todo, b, c)

	clk.Advance(time.Second)
	got = mustMove(t, s, b, kanban.MoveInput{Status: kanban.Done})
	if got.Position != 0 {
		t.Fatalf("done position = %d, want 0", got.Position)
	}
	clk.Advance(time.Second)
	mustMove(t, s, c, kanban.MoveInput{Status: kanban.Done})
	wantColumn(t, s, kanban.Done, c, b, a)
	for _, task := range column(t, s, kanban.Done) {
		if task.Position != 0 {
			t.Fatalf("done task %d position = %d, want 0", task.ID, task.Position)
		}
	}

	// A move from done to done keeps completed_at.
	clk.Advance(time.Second)
	got = mustMove(t, s, a, kanban.MoveInput{Status: kanban.Done})
	if got.CompletedAt == nil || !got.CompletedAt.Equal(first) {
		t.Fatalf("done to done: completed_at = %v, want %v", got.CompletedAt, first)
	}
	wantColumn(t, s, kanban.Done, c, b, a)

	// A move out of done clears completed_at and goes to the bottom.
	other := mustCreate(t, s, kanban.CreateTaskInput{Title: "d"})
	got = mustMove(t, s, b, kanban.MoveInput{Status: kanban.Todo})
	if got.CompletedAt != nil {
		t.Fatalf("out of done: completed_at = %v, want nil", got.CompletedAt)
	}
	wantColumn(t, s, kanban.Todo, other.ID, b)
	wantColumn(t, s, kanban.Done, c, a)
	if got := mustGet(t, s, b); got.CompletedAt != nil {
		t.Fatalf("GetTask completed_at = %v, want nil", got.CompletedAt)
	}
}

// A status change into blocked, in_review or done assigns the task to the user.
func TestMoveHandsBack(t *testing.T) {
	tests := []struct {
		name     string
		from     kanban.Status
		assignee kanban.Author
		to       kanban.Status
		reorder  bool // move before another task in the target column
		want     kanban.Author
	}{
		{"agent to in_review", kanban.Todo, kanban.AuthorAgent, kanban.InReview, false, kanban.AuthorUser},
		{"agent to blocked", kanban.Todo, kanban.AuthorAgent, kanban.Blocked, false, kanban.AuthorUser},
		{"agent to done", kanban.Todo, kanban.AuthorAgent, kanban.Done, false, kanban.AuthorUser},
		{"agent to in_progress", kanban.Todo, kanban.AuthorAgent, kanban.InProgress, false, kanban.AuthorAgent},
		{"agent reorder in todo", kanban.Todo, kanban.AuthorAgent, kanban.Todo, true, kanban.AuthorAgent},
		{"agent reorder in in_review", kanban.InReview, kanban.AuthorAgent, kanban.InReview, true, kanban.AuthorAgent},
		{"agent reorder in blocked", kanban.Blocked, kanban.AuthorAgent, kanban.Blocked, true, kanban.AuthorAgent},
		{"user to in_progress", kanban.Todo, kanban.AuthorUser, kanban.InProgress, false, kanban.AuthorUser},
		{"user to in_review", kanban.Todo, kanban.AuthorUser, kanban.InReview, false, kanban.AuthorUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newService(t)
			other := mustCreate(t, s, kanban.CreateTaskInput{Title: "other", Status: tt.to})
			task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task", Status: tt.from})
			// The assignment happens in the start column, after the task is there.
			if _, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Assignee: &tt.assignee}); err != nil {
				t.Fatalf("UpdateTask(assignee %s): %v", tt.assignee, err)
			}
			in := kanban.MoveInput{Status: tt.to}
			if tt.reorder {
				in.BeforeID = &other.ID
			}
			got := mustMove(t, s, task.ID, in)
			if got.Assignee != tt.want || got.Status != tt.to {
				t.Fatalf("after move: assignee, status = %q, %q, want %q, %q", got.Assignee, got.Status, tt.want, tt.to)
			}
			if stored := mustGet(t, s, task.ID); stored.Assignee != tt.want {
				t.Fatalf("GetTask assignee = %q, want %q", stored.Assignee, tt.want)
			}
		})
	}
}

// The hand-back also clears assignee_name. Each other move keeps it.
func TestMoveAssigneeName(t *testing.T) {
	tests := []struct {
		name    string
		to      kanban.Status
		reorder bool // move before another task in todo
		want    assignment
	}{
		{"to in_progress", kanban.InProgress, false, toWorker},
		{"reorder in todo", kanban.Todo, true, toWorker},
		{"to in_review", kanban.InReview, false, toUser},
		{"to blocked", kanban.Blocked, false, toUser},
		{"to done", kanban.Done, false, toUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newService(t)
			other := mustCreate(t, s, kanban.CreateTaskInput{Title: "other"})
			task := mustCreateAssigned(t, s, kanban.Todo, toWorker)
			in := kanban.MoveInput{Status: tt.to}
			if tt.reorder {
				in.BeforeID = &other.ID
			}
			wantAssignment(t, s, mustMove(t, s, task.ID, in), tt.want)
		})
	}
}

// A move that fails keeps the assignee, and a move from done to done is no status change.
func TestMoveHandBackOnlyOnSuccess(t *testing.T) {
	s := newService(t)
	other := mustCreate(t, s, kanban.CreateTaskInput{Title: "other"})
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "task", Assignee: kanban.AuthorAgent})
	for _, st := range []kanban.Status{kanban.InReview, kanban.Done} {
		_, err := s.MoveTask(t.Context(), task.ID, kanban.MoveInput{Status: st, BeforeID: &other.ID})
		wantCode(t, err, kanban.CodeInvalid)
		if got := mustGet(t, s, task.ID); got.Assignee != kanban.AuthorAgent || got.Status != kanban.Todo {
			t.Fatalf("failed move to %s: assignee, status = %q, %q, want agent, todo", st, got.Assignee, got.Status)
		}
	}

	done := mustCreate(t, s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done, Assignee: kanban.AuthorAgent})
	if got := mustMove(t, s, done.ID, kanban.MoveInput{Status: kanban.Done}); got.Assignee != kanban.AuthorAgent {
		t.Fatalf("done to done: assignee = %q, want agent", got.Assignee)
	}
}

// An assignment after a hand-back stays until the next status change.
func TestAssignAfterHandBackStays(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Assignee: kanban.AuthorAgent})
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.InReview})
	got, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent)})
	if err != nil || got.Assignee != kanban.AuthorAgent || got.Status != kanban.InReview || got.Position != 0 {
		t.Fatalf("assign in in_review = %+v, %v, want agent, in_review, position 0", got, err)
	}
	if got := mustMove(t, s, task.ID, kanban.MoveInput{}); got.Assignee != kanban.AuthorAgent {
		t.Fatalf("move with no status change: assignee = %q, want agent", got.Assignee)
	}
	if got := mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.Blocked}); got.Assignee != kanban.AuthorUser {
		t.Fatalf("next status change: assignee = %q, want user", got.Assignee)
	}
}

// boardModel is the expected order of every column.
type boardModel map[kanban.Status][]int64

func (m boardModel) move(id int64, to kanban.Status, before, after *int64) {
	var from kanban.Status
	for st, ids := range m {
		if i := slices.Index(ids, id); i >= 0 {
			from = st
			if from == kanban.Done && to == kanban.Done {
				return // completed_at does not change, so the order does not change
			}
			m[st] = slices.Delete(ids, i, i+1)
		}
	}
	ids := m[to]
	switch {
	case to == kanban.Done:
		m[to] = slices.Insert(ids, 0, id) // newest first
	case before != nil:
		m[to] = slices.Insert(ids, slices.Index(ids, *before), id)
	case after != nil:
		m[to] = slices.Insert(ids, slices.Index(ids, *after)+1, id)
	default:
		m[to] = append(ids, id)
	}
}

func TestRandomMovesKeepColumnsDense(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			s, clk := newClockService(t)
			rng := rand.New(rand.NewPCG(seed, 42))
			model := boardModel{}
			var all []int64
			for i := range 12 {
				st := kanban.Statuses[i%(len(kanban.Statuses)-1)] // no done at create
				task := mustCreate(t, s, kanban.CreateTaskInput{Title: fmt.Sprintf("t%d", i), Status: st})
				model.move(task.ID, st, nil, nil)
				all = append(all, task.ID)
			}

			for step := range 200 {
				clk.Advance(time.Second)
				id := all[rng.IntN(len(all))]
				to := kanban.Statuses[rng.IntN(len(kanban.Statuses))]
				in := kanban.MoveInput{Status: to}
				if to != kanban.Done {
					var others []int64
					for _, o := range model[to] {
						if o != id {
							others = append(others, o)
						}
					}
					if len(others) > 0 {
						anchor := others[rng.IntN(len(others))]
						switch rng.IntN(3) {
						case 0:
							in.BeforeID = &anchor
						case 1:
							in.AfterID = &anchor
						}
					}
				}
				if _, err := s.MoveTask(t.Context(), id, in); err != nil {
					t.Fatalf("step %d: MoveTask(%d, %+v): %v", step, id, in, err)
				}
				model.move(id, to, in.BeforeID, in.AfterID)

				total := 0
				for _, st := range kanban.Statuses {
					col := column(t, s, st)
					total += len(col)
					if got := taskIDs(col); !slices.Equal(got, model[st]) {
						t.Fatalf("step %d: column %s = %v, want %v", step, st, got, model[st])
					}
					if st == kanban.Done {
						continue
					}
					for i, task := range col {
						if task.Position != i {
							t.Fatalf("step %d: column %s task %d position %d, want %d", step, st, task.ID, task.Position, i)
						}
					}
				}
				if total != len(all) {
					t.Fatalf("step %d: board has %d tasks, want %d", step, total, len(all))
				}
			}
		})
	}
}

// wantNeighbors fails the test when the neighbors of id are not above and below. "" means an end of the column.
func wantNeighbors(t *testing.T, s *kanban.Service, id int64, above, below string) {
	t.Helper()
	a, b, err := s.Neighbors(t.Context(), id)
	if err != nil {
		t.Fatalf("Neighbors(%d): %v", id, err)
	}
	for _, n := range []struct {
		name string
		got  *string
		want string
	}{{"above", a, above}, {"below", b, below}} {
		if (n.got == nil) != (n.want == "") || (n.got != nil && *n.got != n.want) {
			t.Fatalf("Neighbors(%d) %s = %v, want %q (\"\" is nil)", id, n.name, n.got, n.want)
		}
	}
}

func TestNeighbors(t *testing.T) {
	s, clk := newClockService(t)
	ts := mustCreateTitles(t, s, kanban.Todo, "a", "b", "c")
	a, b, c := ts[0].ID, ts[1].ID, ts[2].ID
	x := mustCreateTitles(t, s, kanban.InProgress, "x")[0].ID

	wantNeighbors(t, s, a, "", kanban.TaskKey(b))
	wantNeighbors(t, s, b, kanban.TaskKey(a), kanban.TaskKey(c))
	wantNeighbors(t, s, c, kanban.TaskKey(b), "")
	wantNeighbors(t, s, x, "", "")

	// Done sorts by completion time, newest first.
	mustMove(t, s, a, kanban.MoveInput{Status: kanban.Done})
	clk.Advance(time.Second)
	mustMove(t, s, c, kanban.MoveInput{Status: kanban.Done})
	wantNeighbors(t, s, c, "", kanban.TaskKey(a))
	wantNeighbors(t, s, a, kanban.TaskKey(c), "")
	wantNeighbors(t, s, b, "", "")

	_, _, err := s.Neighbors(t.Context(), 99)
	wantCode(t, err, kanban.CodeNotFound)
}
