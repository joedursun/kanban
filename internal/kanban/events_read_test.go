package kanban_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// epochOf returns the epoch of the event log of s.
func epochOf(t *testing.T, s *kanban.Service) string {
	t.Helper()
	var epoch string
	if err := kanban.DB(s).QueryRowContext(t.Context(), "SELECT epoch FROM event_log").Scan(&epoch); err != nil {
		t.Fatalf("read epoch: %v", err)
	}
	return epoch
}

// cursorAt returns the cursor of seq in the event log of s.
func cursorAt(t *testing.T, s *kanban.Service, seq int64) string {
	t.Helper()
	return fmt.Sprintf("%s.%d", epochOf(t, s), seq)
}

// mustEmit runs one write transaction that emits evs as actor a.
func mustEmit(t *testing.T, s *kanban.Service, a kanban.Actor, evs ...kanban.TestEvent) {
	t.Helper()
	if err := kanban.Emit(kanban.WithActor(t.Context(), a), s, nil, evs...); err != nil {
		t.Fatalf("Emit: %v", err)
	}
}

// emitN emits n task.updated events of task id in one transaction.
func emitN(t *testing.T, s *kanban.Service, id int64, n int) {
	t.Helper()
	evs := make([]kanban.TestEvent, n)
	for i := range evs {
		evs[i] = kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: id, Title: "t"}
	}
	mustEmit(t, s, kanban.UserActor(), evs...)
}

// pruneThrough deletes the event rows at or below seq.
func pruneThrough(t *testing.T, s *kanban.Service, seq int64) {
	t.Helper()
	if _, err := kanban.DB(s).ExecContext(t.Context(), "DELETE FROM events WHERE seq <= ?", seq); err != nil {
		t.Fatalf("prune: %v", err)
	}
}

func mustEvents(t *testing.T, s *kanban.Service, in kanban.EventsInput) kanban.EventsResult {
	t.Helper()
	res, err := s.Events(t.Context(), in)
	if err != nil {
		t.Fatalf("Events(%+v): %v", in, err)
	}
	return res
}

func seqsOf(evs []kanban.Event) []int64 {
	out := make([]int64, len(evs))
	for i, e := range evs {
		out[i] = e.Seq
	}
	return out
}

// seqRange returns from, from+1, ..., to.
func seqRange(from, to int64) []int64 {
	var out []int64
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func wantSeqs(t *testing.T, res kanban.EventsResult, want ...int64) {
	t.Helper()
	if got := seqsOf(res.Events); !slices.Equal(got, want) {
		t.Fatalf("event seqs = %v, want %v", got, want)
	}
}

// No cursor starts at the head and returns no event. The JSON has the tool field names and events [].
func TestEventsNoCursorStartsAtHead(t *testing.T) {
	s := newService(t)
	emitN(t, s, 7, 3)
	head := eventHead(t, s)

	res := mustEvents(t, s, kanban.EventsInput{})
	wantSeqs(t, res)
	if res.Cursor != cursorAt(t, s, head) || res.Head != res.Cursor || res.HeadSeq != head {
		t.Fatalf("cursor %q head %q head seq %d, want %q", res.Cursor, res.Head, res.HeadSeq, cursorAt(t, s, head))
	}
	if res.Epoch != epochOf(t, s) {
		t.Fatalf("epoch = %q, want %q", res.Epoch, epochOf(t, s))
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"events": []any{}, "scope": map[string]any{"board": true}, "cursor": res.Cursor,
		"head": res.Head, "truncated": false, "has_more": false,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("JSON = %s, want %v", b, want)
	}
}

// A cursor returns the events after it with the full envelope.
func TestEventsAfterCursor(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	p := int64(4)
	mustEmit(t, s, kanban.AgentActor("worker-1"),
		kanban.TestEvent{Name: kanban.EventTaskMoved, TaskID: 31, Title: "Gone task", ProjectID: &p, Data: map[string]any{"n": 1}},
		kanban.TestEvent{Name: kanban.EventLabelCreated},
	)

	res := mustEvents(t, s, kanban.EventsInput{Cursor: cursorAt(t, s, start)})
	wantSeqs(t, res, start+1, start+2)
	e := res.Events[0]
	if e.EventID != cursorAt(t, s, e.Seq) || e.Tx != start+1 || e.Name != kanban.EventTaskMoved {
		t.Errorf("event = %+v", e)
	}
	if e.Actor != kanban.AgentActor("worker-1") {
		t.Errorf("actor = %+v", e.Actor)
	}
	if e.Task == nil || *e.Task != (kanban.EventTask{ID: 31, Key: "K-31", Title: "Gone task"}) {
		t.Errorf("task = %+v", e.Task)
	}
	if e.ProjectID == nil || *e.ProjectID != 4 || e.PrevProjectID != nil {
		t.Errorf("project_id %v prev_project_id %v", e.ProjectID, e.PrevProjectID)
	}
	if string(e.Data) != `{"n":1}` {
		t.Errorf("data = %s", e.Data)
	}
	if e.Timestamp.IsZero() {
		t.Errorf("timestamp is zero")
	}
	if l := res.Events[1]; l.Task != nil || l.ProjectID != nil || l.Tx != start+1 {
		t.Errorf("label event = %+v", l)
	}
	if res.Truncated || res.HasMore || res.Cursor != cursorAt(t, s, start+2) {
		t.Errorf("result = %+v", res)
	}
}

// The cursor "0" reads from the oldest retained event and never sets truncated.
func TestEventsCursorZero(t *testing.T) {
	s := newService(t)
	emitN(t, s, 7, 3)
	head := eventHead(t, s)
	pruneThrough(t, s, head-2)

	res := mustEvents(t, s, kanban.EventsInput{Cursor: "0"})
	wantSeqs(t, res, head-1, head)
	if res.Truncated {
		t.Fatalf("truncated = true, want false")
	}
}

// truncated is true for a cursor below the floor, above the head, or of another epoch.
// The call then returns the events after the floor.
func TestEventsTruncated(t *testing.T) {
	s := newService(t)
	emitN(t, s, 7, 5)
	head := eventHead(t, s)
	floor := head - 3
	pruneThrough(t, s, floor)

	for _, tc := range []struct {
		name, cursor string
		truncated    bool
	}{
		{"below floor", cursorAt(t, s, floor-1), true},
		{"above head", cursorAt(t, s, head+1), true},
		{"other epoch", "zzzzzzzz." + fmt.Sprint(floor+1), true},
		{"at floor", cursorAt(t, s, floor), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustEvents(t, s, kanban.EventsInput{Cursor: tc.cursor})
			if res.Truncated != tc.truncated {
				t.Fatalf("truncated = %v, want %v", res.Truncated, tc.truncated)
			}
			wantSeqs(t, res, seqRange(floor+1, head)...)
		})
	}
}

// The head comes from sqlite_sequence and keeps its value when the table is empty.
func TestEventsHeadOfEmptyLog(t *testing.T) {
	s := newService(t)
	emitN(t, s, 7, 3)
	head := eventHead(t, s)
	pruneThrough(t, s, head)

	res := mustEvents(t, s, kanban.EventsInput{Cursor: "0"})
	wantSeqs(t, res)
	if res.Head != cursorAt(t, s, head) || res.Cursor != res.Head || res.Truncated {
		t.Fatalf("result = %+v, want head and cursor %d", res, head)
	}
	if res := mustEvents(t, s, kanban.EventsInput{Cursor: cursorAt(t, s, head)}); res.Truncated {
		t.Fatalf("cursor at head of empty log: truncated = true")
	}
	epoch, seq, err := s.EventHead(t.Context())
	if err != nil || epoch != epochOf(t, s) || seq != head {
		t.Fatalf("EventHead = %q, %d, %v, want %q, %d", epoch, seq, err, epochOf(t, s), head)
	}
}

func TestEventsBadInput(t *testing.T) {
	s := newService(t)
	for _, c := range []string{"abc", "x.y", "e.-1", ".5", "e."} {
		_, err := s.Events(t.Context(), kanban.EventsInput{Cursor: c})
		wantInvalidField(t, err, "cursor")
	}
	_, err := s.Events(t.Context(), kanban.EventsInput{Task: "K-1", Project: "2"})
	wantCode(t, err, kanban.CodeInvalid)
	_, err = s.Events(t.Context(), kanban.EventsInput{Task: "nope"})
	wantCode(t, err, kanban.CodeInvalid)
	_, err = s.Events(t.Context(), kanban.EventsInput{Names: []string{"task.bogus"}})
	wantInvalidField(t, err, "names")
	_, err = s.Events(t.Context(), kanban.EventsInput{Names: []string{"bogus.*"}})
	wantInvalidField(t, err, "names")
	_, err = s.Events(t.Context(), kanban.EventsInput{Limit: -1})
	wantInvalidField(t, err, "limit")
	_, err = s.Events(t.Context(), kanban.EventsInput{Project: "Nope"})
	wantCode(t, err, kanban.CodeNotFound)
}

// A task key or a project name resolves to an id. The id of a deleted task or project needs no row.
func TestEventsScope(t *testing.T) {
	s := newService(t)
	proj := mustProject(t, s, "Kanban")
	start := eventHead(t, s)
	other, gone := proj.ID+1, int64(99)
	mustEmit(t, s, kanban.UserActor(),
		kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: 5, Title: "a", ProjectID: &proj.ID},
		kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: 6, Title: "b", ProjectID: &other, PrevProjectID: &proj.ID},
		kanban.TestEvent{Name: kanban.EventTaskUpdated, TaskID: 7, Title: "c", ProjectID: &other},
		kanban.TestEvent{Name: kanban.EventProjectDeleted, ProjectID: &gone},
		kanban.TestEvent{Name: kanban.EventLabelCreated},
	)
	from := cursorAt(t, s, start)

	for _, tc := range []struct {
		name  string
		in    kanban.EventsInput
		scope kanban.EventScope
		want  []int64
	}{
		{"task key", kanban.EventsInput{Task: "K-5"}, kanban.EventScope{TaskID: 5}, []int64{start + 1}},
		{"task id", kanban.EventsInput{Task: "6"}, kanban.EventScope{TaskID: 6}, []int64{start + 2}},
		{"project name", kanban.EventsInput{Project: "kanban"}, kanban.EventScope{ProjectID: proj.ID}, []int64{start + 1, start + 2}},
		{"project id", kanban.EventsInput{Project: fmt.Sprint(other)}, kanban.EventScope{ProjectID: other}, []int64{start + 2, start + 3}},
		{"deleted project id", kanban.EventsInput{Project: "99"}, kanban.EventScope{ProjectID: 99}, []int64{start + 4}},
		{"resolved scope", kanban.EventsInput{Scope: &kanban.EventScope{ProjectID: 99}}, kanban.EventScope{ProjectID: 99}, []int64{start + 4}},
		{"board", kanban.EventsInput{}, kanban.EventScope{Board: true}, seqRange(start+1, start+5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Cursor = from
			res := mustEvents(t, s, tc.in)
			if res.Scope != tc.scope {
				t.Fatalf("scope = %+v, want %+v", res.Scope, tc.scope)
			}
			wantSeqs(t, res, tc.want...)
		})
	}

	b, _ := json.Marshal(kanban.EventScope{TaskID: 5})
	if string(b) != `{"task_id":5}` {
		t.Errorf("task scope JSON = %s", b)
	}
	b, _ = json.Marshal(kanban.EventScope{ProjectID: 2})
	if string(b) != `{"project_id":2}` {
		t.Errorf("project scope JSON = %s", b)
	}
	for _, sc := range []kanban.EventScope{{}, {TaskID: 1, ProjectID: 2}, {TaskID: 1, Board: true}} {
		_, err := s.Events(t.Context(), kanban.EventsInput{Scope: &sc})
		wantInvalidField(t, err, "scope")
	}
	_, err := s.Events(t.Context(), kanban.EventsInput{Scope: &kanban.EventScope{Board: true}, Task: "K-1"})
	wantCode(t, err, kanban.CodeInvalid)
}

// A name that ends in * matches by prefix. exclude_actors matches the actor name and ignores the kind.
func TestEventsFilters(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	mustEmit(t, s, kanban.AgentActor("coord"),
		kanban.TestEvent{Name: kanban.EventChecklistItemAdded, TaskID: 1, Title: "a"},
		kanban.TestEvent{Name: kanban.EventChecklistAdded, TaskID: 1, Title: "a"},
	)
	mustEmit(t, s, kanban.UserActor(),
		kanban.TestEvent{Name: kanban.EventChecklistItemChecked, TaskID: 1, Title: "a"},
		kanban.TestEvent{Name: kanban.EventTaskMoved, TaskID: 1, Title: "a"},
	)
	from := cursorAt(t, s, start)

	for _, tc := range []struct {
		name string
		in   kanban.EventsInput
		want []int64
	}{
		{"prefix", kanban.EventsInput{Names: []string{"checklist.item_*"}}, []int64{start + 1, start + 3}},
		{"exact", kanban.EventsInput{Names: []string{"task.moved", "checklist.added"}}, []int64{start + 2, start + 4}},
		{"exclude agent", kanban.EventsInput{ExcludeActors: []string{"coord"}}, []int64{start + 3, start + 4}},
		{"exclude user", kanban.EventsInput{ExcludeActors: []string{"user"}}, []int64{start + 1, start + 2}},
		{"both", kanban.EventsInput{Names: []string{"checklist.*"}, ExcludeActors: []string{"coord"}}, []int64{start + 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Cursor = from
			wantSeqs(t, mustEvents(t, s, tc.in), tc.want...)
		})
	}
}

// The limit defaults to 50 and has a maximum of 200. cursor is the last returned seq when
// has_more is true, and the head otherwise.
func TestEventsLimitAndCursor(t *testing.T) {
	s := newService(t)
	start := eventHead(t, s)
	emitN(t, s, 1, 250)
	mustEmit(t, s, kanban.UserActor(), kanban.TestEvent{Name: kanban.EventLabelCreated})
	head := eventHead(t, s)
	from := cursorAt(t, s, start)

	res := mustEvents(t, s, kanban.EventsInput{Cursor: from})
	wantSeqs(t, res, seqRange(start+1, start+50)...)
	if !res.HasMore || res.Cursor != cursorAt(t, s, start+50) || res.Head != cursorAt(t, s, head) {
		t.Fatalf("default limit: has_more %v cursor %q head %q", res.HasMore, res.Cursor, res.Head)
	}

	res = mustEvents(t, s, kanban.EventsInput{Cursor: from, Limit: 1000})
	if len(res.Events) != 200 || !res.HasMore {
		t.Fatalf("max limit: %d events, has_more %v", len(res.Events), res.HasMore)
	}

	// The filter matches 250 events, so the last page ends before the head and cursor is the head.
	res = mustEvents(t, s, kanban.EventsInput{Cursor: cursorAt(t, s, start+200), Names: []string{"task.*"}, Limit: 50})
	wantSeqs(t, res, seqRange(start+201, start+250)...)
	if res.HasMore || res.Cursor != cursorAt(t, s, head) {
		t.Fatalf("last page: has_more %v cursor %q, want head %d", res.HasMore, res.Cursor, head)
	}
}

// After is a scan start from an earlier result. It replaces the cursor and skips the epoch check.
func TestEventsAfter(t *testing.T) {
	s := newService(t)
	emitN(t, s, 1, 2)
	first := mustEvents(t, s, kanban.EventsInput{Task: "K-1"})
	emitN(t, s, 1, 1)
	emitN(t, s, 2, 1)

	res := mustEvents(t, s, kanban.EventsInput{Scope: &first.Scope, After: &first.HeadSeq})
	wantSeqs(t, res, first.HeadSeq+1)
	if res.Truncated {
		t.Fatalf("truncated = true")
	}
	above := eventHead(t, s) + 5
	if res := mustEvents(t, s, kanban.EventsInput{After: &above}); !res.Truncated {
		t.Fatalf("After above head: truncated = false")
	}
}

// Last returns the last Limit matching events in seq order and the head as cursor.
func TestEventsLast(t *testing.T) {
	s := newService(t)
	emitN(t, s, 1, 5)
	emitN(t, s, 2, 1)
	head := eventHead(t, s)

	res := mustEvents(t, s, kanban.EventsInput{Task: "K-1", Last: true, Limit: 2})
	wantSeqs(t, res, head-2, head-1)
	if !res.HasMore || res.Cursor != cursorAt(t, s, head) {
		t.Fatalf("has_more %v cursor %q, want true and head %d", res.HasMore, res.Cursor, head)
	}
	res = mustEvents(t, s, kanban.EventsInput{Task: "K-2", Last: true, Limit: 2})
	wantSeqs(t, res, head)
	if res.HasMore {
		t.Fatalf("has_more = true, want false")
	}
}

// The head and the rows of one read come from one snapshot. A prune and a write of another
// service between the two reads do not change the result.
func TestEventsOneSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	s, other := openAt(t, path), openAt(t, path)
	emitN(t, s, 7, 4)
	kanban.SetEventsHook(s, func() {
		kanban.SetEventsHook(s, nil)
		pruneThrough(t, other, 4)
		emitN(t, other, 7, 1)
	})
	res := mustEvents(t, s, kanban.EventsInput{Cursor: "0"})
	if res.Truncated || res.HeadSeq != 4 {
		t.Fatalf("truncated = %v, head = %d, want false, 4", res.Truncated, res.HeadSeq)
	}
	wantSeqs(t, res, 1, 2, 3, 4)
}
