package mcpserver_test

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// waitEnv is a session with one task and a waiter. hook runs before each wait of wait_for_events,
// with the number of the wait in the process, from 1.
type waitEnv struct {
	svc    *kanban.Service
	w      *kanban.Waiter
	cs     *mcp.ClientSession
	taskID int64
	hook   func(n int64)
	waits  atomic.Int64
}

func newWaitEnv(t *testing.T, opts ...mcpserver.Option) *waitEnv {
	t.Helper()
	e := &waitEnv{svc: newService(t)}
	e.w = kanban.NewWaiter(e.svc, 5*time.Millisecond)
	t.Cleanup(e.w.Close)
	task, err := e.svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "watched"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	e.taskID = task.ID
	opts = append([]mcpserver.Option{mcpserver.WithWaiter(e.w), mcpserver.WithBeforeWait(func() {
		if n := e.waits.Add(1); e.hook != nil {
			e.hook(n)
		}
	})}, opts...)
	e.cs = connect(t, e.svc, opts...)
	return e
}

// commit runs fn and returns after the waiter broadcast the change, so that a registered call has its signal.
func (e *waitEnv) commit(t *testing.T, fn func() error) {
	rev := e.w.Rev()
	if err := fn(); err != nil {
		t.Errorf("commit: %v", err)
		return
	}
	for deadline := time.Now().Add(5 * time.Second); e.w.Rev() == rev; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("the waiter did not broadcast the commit")
			return
		}
	}
}

func (e *waitEnv) addComment(t *testing.T) {
	e.commit(t, func() error {
		_, err := e.svc.AddComment(t.Context(), e.taskID, kanban.CommentInput{Body: "hello"})
		return err
	})
}

func (e *waitEnv) addChecklist(t *testing.T) {
	e.commit(t, func() error {
		_, err := e.svc.CreateChecklist(t.Context(), e.taskID, kanban.ChecklistInput{Title: "steps"})
		return err
	})
}

func (e *waitEnv) wait(t *testing.T, args map[string]any) kanban.EventsResult {
	t.Helper()
	return structured[kanban.EventsResult](t, callOK(t, e.cs, "wait_for_events", args))
}

// head returns the head cursor of the event log.
func (e *waitEnv) head(t *testing.T) string {
	t.Helper()
	epoch, head, err := e.svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	return epoch + "." + strconv.FormatInt(head, 10)
}

func eventNames(events []kanban.Event) []kanban.EventName {
	var out []kanban.EventName
	for _, ev := range events {
		out = append(out, ev.Name)
	}
	return out
}

// A commit between the read and the start of the wait wakes the call.
func TestWaitForEventsCommitBeforeWait(t *testing.T) {
	e := newWaitEnv(t)
	e.hook = func(n int64) {
		if n == 1 {
			e.addComment(t)
		}
	}
	start := time.Now()
	res := e.wait(t, map[string]any{"timeout_ms": 20000})
	if time.Since(start) > 10*time.Second {
		t.Fatal("the call did not wake on the commit")
	}
	if got := eventNames(res.Events); len(got) != 1 || got[0] != kanban.EventCommentAdded {
		t.Fatalf("events = %v, want [comment.added]", got)
	}
	if res.Cursor != res.Events[0].EventID || res.Head != res.Cursor || !res.Scope.Board {
		t.Fatalf("result = %+v", res)
	}
}

// A filtered call skips the events that do not match and waits for one that matches.
func TestWaitForEventsFilter(t *testing.T) {
	e := newWaitEnv(t)
	e.hook = func(n int64) {
		switch n {
		case 1:
			e.addChecklist(t)
		case 2:
			e.addComment(t)
		}
	}
	res := e.wait(t, map[string]any{"task": kanban.TaskKey(e.taskID), "names": []string{"comment.*"}, "timeout_ms": 20000})
	if got := eventNames(res.Events); len(got) != 1 || got[0] != kanban.EventCommentAdded {
		t.Fatalf("events = %v, want [comment.added]", got)
	}
	if n := e.waits.Load(); n != 2 {
		t.Fatalf("waits = %d, want 2", n)
	}
	if res.Scope.TaskID != e.taskID || res.Cursor != e.head(t) {
		t.Fatalf("result = %+v, want task scope and the head cursor", res)
	}
}

// On a timeout the call returns no events and the head of its last read, which passed the event that does not match.
func TestWaitForEventsTimeoutCursor(t *testing.T) {
	e := newWaitEnv(t)
	before := e.head(t)
	e.hook = func(n int64) {
		if n == 1 {
			e.addChecklist(t)
		}
	}
	res := e.wait(t, map[string]any{"cursor": before, "names": []string{"comment.added"}, "timeout_ms": 1000})
	if len(res.Events) != 0 || res.Truncated || res.HasMore {
		t.Fatalf("result = %+v, want no events", res)
	}
	if head := e.head(t); res.Cursor != head || res.Head != head || head == before {
		t.Fatalf("cursor = %q, head = %q, want the head %q after the checklist event", res.Cursor, res.Head, head)
	}
	if n := e.waits.Load(); n < 2 {
		t.Fatalf("waits = %d, want a second read after the checklist commit", n)
	}
}

// When the waiter stops, a blocked call returns no events and the head of its last read.
func TestWaitForEventsShutdown(t *testing.T) {
	e := newWaitEnv(t)
	e.hook = func(int64) { e.w.Close() }
	start := time.Now()
	res := e.wait(t, map[string]any{"timeout_ms": 600000})
	if time.Since(start) > 5*time.Second {
		t.Fatal("the call did not return at shutdown")
	}
	if len(res.Events) != 0 || res.Cursor != e.head(t) || res.Cursor != res.Head {
		t.Fatalf("result = %+v, want no events and the head cursor", res)
	}
}

func TestWaitForEventsImmediate(t *testing.T) {
	e := newWaitEnv(t)
	if _, err := e.svc.AddComment(t.Context(), e.taskID, kanban.CommentInput{Body: "hello"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	res := e.wait(t, map[string]any{"timeout_ms": 0})
	if len(res.Events) != 0 || res.Cursor != e.head(t) || !res.Scope.Board {
		t.Fatalf("result = %+v, want no events at the head", res)
	}
	res = e.wait(t, map[string]any{"cursor": "0", "timeout_ms": 0})
	if got := eventNames(res.Events); !slices.Equal(got, []kanban.EventName{kanban.EventTaskCreated, kanban.EventCommentAdded}) {
		t.Fatalf("events from 0 = %v, want [task.created comment.added]", got)
	}
	if n := e.waits.Load(); n != 0 {
		t.Fatalf("waits = %d, want 0 for timeout_ms 0", n)
	}
}

// A truncated read with no events returns at once.
func TestWaitForEventsTruncatedReturnsAtOnce(t *testing.T) {
	e := newWaitEnv(t)
	res := e.wait(t, map[string]any{"cursor": "other.5", "names": []string{"label.deleted"}, "timeout_ms": 600000})
	if !res.Truncated || len(res.Events) != 0 {
		t.Fatalf("result = %+v, want truncated with no events", res)
	}
	if n := e.waits.Load(); n != 0 {
		t.Fatalf("waits = %d, want 0", n)
	}
}

func TestWaitForEventsTimeoutLimits(t *testing.T) {
	t.Run("cap", func(t *testing.T) {
		e := newWaitEnv(t, mcpserver.WithMaxWait(20*time.Millisecond))
		start := time.Now()
		res := e.wait(t, map[string]any{"timeout_ms": 3600000})
		if time.Since(start) > 5*time.Second || len(res.Events) != 0 {
			t.Fatalf("result = %+v after %v, want a return at the cap", res, time.Since(start))
		}
	})
	t.Run("default", func(t *testing.T) {
		e := newWaitEnv(t, mcpserver.WithWaitDefault(20*time.Millisecond))
		start := time.Now()
		e.wait(t, map[string]any{})
		if time.Since(start) > 5*time.Second || e.waits.Load() == 0 {
			t.Fatalf("waits = %d after %v, want a wait of the default", e.waits.Load(), time.Since(start))
		}
	})
	t.Run("default above cap", func(t *testing.T) {
		e := newWaitEnv(t, mcpserver.WithWaitDefault(time.Hour), mcpserver.WithMaxWait(20*time.Millisecond))
		start := time.Now()
		e.wait(t, map[string]any{})
		if time.Since(start) > 5*time.Second {
			t.Fatal("the default was not lowered to the cap")
		}
	})
	t.Run("negative", func(t *testing.T) {
		e := newWaitEnv(t)
		if msg := callErr(t, e.cs, "wait_for_events", map[string]any{"timeout_ms": -1}); !strings.Contains(msg, "timeout_ms") {
			t.Fatalf("error = %q, want it to name timeout_ms", msg)
		}
	})
}

func TestWaitForEventsInvalid(t *testing.T) {
	e := newWaitEnv(t)
	callErr(t, e.cs, "wait_for_events", map[string]any{"task": "K-1", "project": "1", "timeout_ms": 0})
	callErr(t, e.cs, "wait_for_events", map[string]any{"names": []string{"nope"}, "timeout_ms": 0})
}

func TestWaitForEventsDescription(t *testing.T) {
	_, cs := newSession(t)
	tool := listTools(t, cs)["wait_for_events"]
	if tool == nil {
		t.Fatal("wait_for_events is not listed")
	}
	if !strings.Contains(tool.Description, "lower `timeout_ms`") {
		t.Fatalf("description %q does not tell the model to pass a lower timeout_ms", tool.Description)
	}
	props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, p := range []string{"cursor", "task", "project", "names", "exclude_actors", "timeout_ms", "limit"} {
		if _, ok := props[p]; !ok {
			t.Errorf("input schema has no %s property", p)
		}
	}
}

// The description names the event fields and gives the default that the cap lowers.
func TestWaitForEventsDescriptionValues(t *testing.T) {
	cs := connect(t, newService(t), mcpserver.WithWaitDefault(time.Hour), mcpserver.WithMaxWait(30*time.Second))
	desc := listTools(t, cs)["wait_for_events"].Description
	if !strings.Contains(desc, "`timeout_ms` defaults to 30000") {
		t.Errorf("description %q does not give the default 30000 that the cap sets", desc)
	}
	for _, field := range []string{"`seq`", "`event_id`", "`name`", "`timestamp`", "`tx`", "`actor`", "`task`", "`project_id`", "`prev_project_id`", "`data`"} {
		if !strings.Contains(desc, field) {
			t.Errorf("description does not name the event field %s", field)
		}
	}
}
