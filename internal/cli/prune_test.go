package cli_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/kanban"
)

// eventCount returns the number of retained events in the database of c.
func eventCount(t *testing.T, c *cliEnv) int {
	t.Helper()
	svc, err := kanban.Open(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	res, err := svc.Events(context.Background(), kanban.EventsInput{Cursor: "0", Limit: kanban.MaxEventLimit})
	if err != nil {
		t.Fatal(err)
	}
	return len(res.Events)
}

// "kanban mcp" prunes old events at start. The other commands do not prune.
func TestEventRetention(t *testing.T) {
	c := newCLI(t)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	svc, err := kanban.Open(c.db, kanban.WithClock(func() time.Time { return t0 }))
	if err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "old"})
	if err == nil {
		_, err = svc.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "old"})
	}
	svc.Close()
	if err != nil {
		t.Fatal(err)
	}
	cli.SetOpenOptions(t, kanban.WithClock(func() time.Time { return t0.Add(31 * 24 * time.Hour) }))

	c.ok("task", "list")
	old := eventCount(t, c)
	if old == 0 {
		t.Fatal("no events after task list, want the old events")
	}
	for _, args := range [][]string{{"--event-retention", "0"}, {"--event-retention", "32d"}, {"--event-retention", "800h"}} {
		_, wait := startMCP(t, c, args...)
		wait()
		if n := eventCount(t, c); n != old {
			t.Fatalf("events after mcp %q = %d, want %d", args, n, old)
		}
	}
	_, wait := startMCP(t, c)
	wait()
	if n := eventCount(t, c); n != 0 {
		t.Fatalf("events after mcp with the default retention = %d, want 0", n)
	}
}

// serve and mcp have --event-retention with the default 30d. Other commands do not have it.
func TestEventRetentionFlag(t *testing.T) {
	c := newCLI(t)
	for _, cmd := range []string{"serve", "mcp"} {
		out := c.ok(cmd, "--help")
		if !strings.Contains(out, "--event-retention") || !strings.Contains(out, "30d") {
			t.Errorf("%s --help does not show --event-retention with default 30d:\n%s", cmd, out)
		}
		for _, bad := range []string{"-1h", "x", "1.5d", "-2d"} {
			if code, _, stderr := c.run(cmd, "--event-retention", bad); code != 1 || !strings.Contains(stderr, "event-retention") {
				t.Errorf("%s --event-retention %q: exit %d, stderr %q, want exit 1 with a flag error", cmd, bad, code, stderr)
			}
		}
	}
	if code, _, stderr := c.run("task", "list", "--event-retention", "1d"); code != 1 || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("task list --event-retention: exit %d, stderr %q, want an unknown flag error", code, stderr)
	}
}
