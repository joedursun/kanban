package kanban_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// t0 is the start time of every fake clock.
var t0 = time.Date(2026, 7, 24, 15, 4, 5, 0, time.UTC)

// fakeClock is a settable clock that is safe for concurrent use.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock { return &fakeClock{now: t0} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newService opens a new database in t.TempDir().
func newService(t *testing.T, opts ...kanban.Option) *kanban.Service {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "k.db"), opts...)
}

// openAt opens the database at path and closes it at the end of the test.
func openAt(t *testing.T, path string, opts ...kanban.Option) *kanban.Service {
	t.Helper()
	s, err := kanban.Open(path, opts...)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// newClockService opens a new database with a fake clock.
func newClockService(t *testing.T) (*kanban.Service, *fakeClock) {
	t.Helper()
	clk := newClock()
	return newService(t, kanban.WithClock(clk.Now)), clk
}

func ptr[T any](v T) *T { return &v }

func mustCreate(t *testing.T, s *kanban.Service, in kanban.CreateTaskInput) kanban.Task {
	t.Helper()
	task, err := s.CreateTask(t.Context(), in)
	if err != nil {
		t.Fatalf("CreateTask(%+v): %v", in, err)
	}
	return task
}

// mustCreateTitles creates one task per title with status st and returns them in order.
func mustCreateTitles(t *testing.T, s *kanban.Service, st kanban.Status, titles ...string) []kanban.Task {
	t.Helper()
	out := make([]kanban.Task, len(titles))
	for i, title := range titles {
		out[i] = mustCreate(t, s, kanban.CreateTaskInput{Title: title, Status: st})
	}
	return out
}

func mustGet(t *testing.T, s *kanban.Service, id int64) kanban.Task {
	t.Helper()
	task, err := s.GetTask(t.Context(), id)
	if err != nil {
		t.Fatalf("GetTask(%d): %v", id, err)
	}
	return task
}

func mustMove(t *testing.T, s *kanban.Service, id int64, in kanban.MoveInput) kanban.Task {
	t.Helper()
	task, err := s.MoveTask(t.Context(), id, in)
	if err != nil {
		t.Fatalf("MoveTask(%d, %+v): %v", id, in, err)
	}
	return task
}

func mustList(t *testing.T, s *kanban.Service, f kanban.TaskFilter) []kanban.Task {
	t.Helper()
	tasks, err := s.ListTasks(t.Context(), f)
	if err != nil {
		t.Fatalf("ListTasks(%+v): %v", f, err)
	}
	return tasks
}

func mustProject(t *testing.T, s *kanban.Service, name string) kanban.Project {
	t.Helper()
	p, err := s.SaveProject(t.Context(), kanban.ProjectInput{Name: name})
	if err != nil {
		t.Fatalf("SaveProject(%q): %v", name, err)
	}
	return p
}

func mustLabel(t *testing.T, s *kanban.Service, name string) kanban.Label {
	t.Helper()
	l, err := s.SaveLabel(t.Context(), kanban.LabelInput{Name: name})
	if err != nil {
		t.Fatalf("SaveLabel(%q): %v", name, err)
	}
	return l
}

func mustNote(t *testing.T, s *kanban.Service, project string, in kanban.NoteInput) kanban.Note {
	t.Helper()
	n, err := s.CreateNote(t.Context(), project, in)
	if err != nil {
		t.Fatalf("CreateNote(%q, %+v): %v", project, in, err)
	}
	return n
}

func mustNotes(t *testing.T, s *kanban.Service, project string, f kanban.NoteFilter) []kanban.Note {
	t.Helper()
	notes, err := s.ListNotes(t.Context(), project, f)
	if err != nil {
		t.Fatalf("ListNotes(%q, %+v): %v", project, f, err)
	}
	if notes == nil {
		t.Fatalf("ListNotes(%q, %+v) returned nil, want a non-nil slice", project, f)
	}
	return notes
}

func noteIDs(notes []kanban.Note) []int64 {
	out := make([]int64, len(notes))
	for i, n := range notes {
		out[i] = n.ID
	}
	return out
}

// wantCode fails the test when err does not have the given code.
func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if got := kanban.CodeOf(err); got != code {
		t.Fatalf("error code = %q (err %v), want %q", got, err, code)
	}
}

// wantInvalidField fails the test when err is not invalid with the given field.
func wantInvalidField(t *testing.T, err error, field string) {
	t.Helper()
	wantCode(t, err, kanban.CodeInvalid)
	var e *kanban.Error
	if errors.As(err, &e); e.Field != field {
		t.Fatalf("error field = %q, want %q", e.Field, field)
	}
}

// wantMessage fails the test when the message of err does not contain each part.
func wantMessage(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want a message with %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Fatalf("error %q does not contain %q", err, p)
		}
	}
}

func taskIDs(tasks []kanban.Task) []int64 {
	out := make([]int64, len(tasks))
	for i, task := range tasks {
		out[i] = task.ID
	}
	return out
}

func idsOf(tasks ...kanban.Task) []int64 { return taskIDs(tasks) }

// column returns the tasks in one status, in board order.
func column(t *testing.T, s *kanban.Service, st kanban.Status) []kanban.Task {
	t.Helper()
	return mustList(t, s, kanban.TaskFilter{View: "all", Status: []kanban.Status{st}})
}

func wantIDs(t *testing.T, what string, got, want []int64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// wantColumn checks the order of a column and that its positions are 0..n-1.
func wantColumn(t *testing.T, s *kanban.Service, st kanban.Status, want ...int64) {
	t.Helper()
	col := column(t, s, st)
	wantIDs(t, "column "+string(st), taskIDs(col), want)
	if st == kanban.Done {
		return
	}
	for i, task := range col {
		if task.Position != i {
			t.Fatalf("column %s: task %d has position %d, want %d", st, task.ID, task.Position, i)
		}
	}
}

// labelNames returns the names of the labels of a task.
func labelNames(task kanban.Task) []string {
	out := make([]string, len(task.Labels))
	for i, l := range task.Labels {
		out[i] = l.Name
	}
	return out
}
