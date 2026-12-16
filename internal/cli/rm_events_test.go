package cli_test

import (
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// eventNamesAfter returns the names of the events after seq, in seq order.
func eventNamesAfter(t *testing.T, c *cliEnv, after int64) []kanban.EventName {
	t.Helper()
	svc, err := kanban.Open(c.db)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	defer svc.Close()
	res, err := svc.Events(t.Context(), kanban.EventsInput{After: &after, Limit: kanban.MaxEventLimit})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var names []kanban.EventName
	for _, e := range res.Events {
		names = append(names, e.Name)
	}
	return names
}

// eventHeadSeq returns the head seq of the event log.
func eventHeadSeq(t *testing.T, c *cliEnv) int64 {
	t.Helper()
	svc, err := kanban.Open(c.db)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	defer svc.Close()
	_, head, err := svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	return head
}

func TestRmEvents(t *testing.T) {
	c := newCLI(t)
	c.ok("project", "add", "Spike")
	c.ok("role", "add", "QA")
	c.ok("task", "add", "a", "-p", "Spike", "-l", "bug", "--role", "QA")
	c.ok("task", "add", "b", "-p", "Spike", "-l", "bug", "--role", "QA")

	for _, tt := range []struct {
		args []string
		want []kanban.EventName
	}{
		{[]string{"project", "rm", "Spike"}, []kanban.EventName{kanban.EventProjectDeleted, kanban.EventTaskUpdated, kanban.EventTaskUpdated}},
		{[]string{"label", "rm", "bug"}, []kanban.EventName{kanban.EventLabelDeleted, kanban.EventTaskLabelsChanged, kanban.EventTaskLabelsChanged}},
		{[]string{"role", "rm", "QA"}, []kanban.EventName{kanban.EventRoleDeleted, kanban.EventTaskUpdated, kanban.EventTaskUpdated}},
	} {
		head := eventHeadSeq(t, c)
		c.ok(tt.args...)
		if got := eventNamesAfter(t, c, head); !slices.Equal(got, tt.want) {
			t.Errorf("kanban %v: events %v, want %v", tt.args, got, tt.want)
		}
	}
}
