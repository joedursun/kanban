package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// Timeout defaults and caps of wait_for_events for each transport.
const (
	DefaultHTTPWait  = 50 * time.Second
	MaxHTTPWait      = 50 * time.Second
	DefaultStdioWait = 240 * time.Second
	MaxStdioWait     = 25 * time.Minute
)

// WithWaitDefault sets the wait of a wait_for_events call that gives no timeout_ms. The default is DefaultHTTPWait.
func WithWaitDefault(d time.Duration) Option {
	return func(o *options) { o.waitDefault = d }
}

// WithMaxWait sets the cap of the wait of wait_for_events. The default is MaxHTTPWait.
func WithMaxWait(d time.Duration) Option {
	return func(o *options) { o.maxWait = d }
}

// WithWaiter sets the waiter that wakes wait_for_events. Close it to end the blocked calls.
// With no waiter, New makes one that starts at the first wait and never stops.
func WithWaiter(w *kanban.Waiter) Option {
	return func(o *options) { o.waiter = w }
}

// withBeforeWait sets a function that runs after each read that finds no event, before the wait.
func withBeforeWait(fn func()) Option {
	return func(o *options) { o.beforeWait = fn }
}

type waitIn struct {
	Cursor        string   `json:"cursor,omitempty" jsonschema:"cursor from an earlier result; omit it to start at the head, or give 0 for the oldest event"`
	Task          string   `json:"task,omitempty" jsonschema:"task key or id; only events of this task"`
	Project       string   `json:"project,omitempty" jsonschema:"project name or id; only events of this project"`
	Names         []string `json:"names,omitempty" jsonschema:"event names to include; a name that ends in * matches by prefix, such as checklist.item_*"`
	ExcludeActors []string `json:"exclude_actors,omitempty" jsonschema:"actor names to drop, such as your own name"`
	TimeoutMS     *int64   `json:"timeout_ms,omitempty" jsonschema:"how long to wait in milliseconds when no event matches; 0 returns at once"`
	Limit         int      `json:"limit,omitempty" jsonschema:"at most this many events; default 50, maximum 200"`
}

// waitTimeout returns the wait for the timeout_ms argument ms, lowered to the cap.
func (o options) waitTimeout(ms *int64) (time.Duration, error) {
	d := o.waitDefault
	if ms != nil {
		if *ms < 0 {
			return 0, &kanban.Error{Code: kanban.CodeInvalid, Field: "timeout_ms", Message: fmt.Sprintf("timeout_ms %d is negative", *ms)}
		}
		d = time.Duration(min(*ms, o.maxWait.Milliseconds())) * time.Millisecond
	}
	return min(d, o.maxWait), nil
}

// waitForEvents reads the events of in. When no event matches, it waits for a change and reads again.
// It registers before the first read, so a commit after a read always wakes it.
// On a timeout, a cancellation or a stop of the waiter, it returns the last read, which has no events.
func waitForEvents(ctx context.Context, svc *kanban.Service, o options, in waitIn) (kanban.EventsResult, error) {
	timeout, err := o.waitTimeout(in.TimeoutMS)
	if err != nil {
		return kanban.EventsResult{}, err
	}
	q := kanban.EventsInput{Cursor: in.Cursor, Task: in.Task, Project: in.Project,
		Names: in.Names, ExcludeActors: in.ExcludeActors, Limit: in.Limit}
	if timeout == 0 {
		return svc.Events(ctx, q)
	}
	reg, err := o.waiter.Register()
	if err != nil {
		return kanban.EventsResult{}, err
	}
	defer reg.Unregister()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var last *kanban.EventsResult
	for {
		res, err := svc.Events(ctx, q)
		if err != nil && last != nil && ctx.Err() != nil {
			return *last, nil
		}
		if err != nil || len(res.Events) > 0 || res.Truncated {
			return res, err
		}
		last = &res
		if o.beforeWait != nil {
			o.beforeWait()
		}
		select {
		case <-reg.C():
		case <-timer.C:
			return res, nil
		case <-ctx.Done():
			return res, nil
		case <-reg.Done():
			return res, nil
		}
		q = kanban.EventsInput{Scope: &res.Scope, After: &res.HeadSeq, Names: in.Names, ExcludeActors: in.ExcludeActors, Limit: in.Limit}
	}
}
