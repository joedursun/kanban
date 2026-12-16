package cli_test

import (
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

type roleList struct {
	Roles []kanban.Role `json:"roles"`
}

func TestRoleCommands(t *testing.T) {
	c := newCLI(t)
	const steps = "Reproduce the bug first.\nList what you did not test."

	qa := runJSON[kanban.Role](c, "role", "add", "QA", "-i", steps)
	if qa.ID == 0 || qa.Name != "QA" || qa.Instructions != steps {
		t.Fatalf("role add = %+v", qa)
	}
	planner := runJSON[kanban.Role](c, "role", "add", "Planner")
	if planner.Instructions != "" {
		t.Fatalf("role add with no instructions = %+v", planner)
	}
	if got := runJSON[roleList](c, "role", "list").Roles; len(got) != 2 || got[0] != planner || got[1] != qa {
		t.Fatalf("role list = %+v, want Planner, QA", got)
	}
	if out := c.ok("role", "list"); !strings.Contains(out, "QA") || !strings.Contains(out, "Planner") {
		t.Fatalf("role list text = %q", out)
	}

	// set changes only the flags that are given.
	renamed := runJSON[kanban.Role](c, "role", "set", "qa", "--name", "Tester")
	if renamed != (kanban.Role{ID: qa.ID, Name: "Tester", Instructions: steps}) {
		t.Fatalf("role set --name = %+v, want the instructions kept", renamed)
	}
	cleared := runJSON[kanban.Role](c, "role", "set", idArg(planner.ID), "--instructions", "")
	if cleared != planner {
		t.Fatalf("role set --instructions \"\" = %+v, want %+v", cleared, planner)
	}

	c.fail([]string{"only the user"}, "--as", "agent:w", "role", "add", "Reviewer")
	c.fail([]string{"only the user"}, "--as", "agent:w", "role", "set", "Tester", "--instructions", "x")
	c.fail([]string{"only the user"}, "--as", "agent:w", "role", "rm", "Tester")
	c.fail([]string{"not found"}, "role", "rm", "Reviewer")

	// A task shows its role. show prints the instructions at the end.
	task := runJSON[kanban.Task](c, "task", "add", "x", "--role", "tester")
	if task.Role == nil || task.Role.ID != qa.ID || task.Role.Name != "Tester" {
		t.Fatalf("task add --role = %+v", task.Role)
	}
	c.fail([]string{`role "Ghost" not found`}, "task", "add", "y", "--role", "Ghost")
	shown := runJSON[kanban.Task](c, "task", "show", task.Key)
	if want := (kanban.RoleRef{ID: qa.ID, Name: "Tester", Instructions: steps}); shown.Role == nil || *shown.Role != want {
		t.Fatalf("task show role = %+v, want %+v", shown.Role, want)
	}
	out := c.ok("task", "show", task.Key)
	lineWith(t, out, "role: Tester")
	if want := "\nRole Tester\n  Reproduce the bug first.\n  List what you did not test.\n"; !strings.Contains(out, want) {
		t.Fatalf("task show = %q, want it to contain %q", out, want)
	}

	// An agent sets and clears the role of a task.
	c.ok("--as", "agent:w", "task", "role", task.Key, "Planner")
	if got := runJSON[kanban.Task](c, "task", "show", task.Key).Role; got == nil || got.Name != "Planner" {
		t.Fatalf("task role Planner = %+v", got)
	}
	c.fail([]string{"not found"}, "task", "role", task.Key, "Ghost")
	for _, none := range []string{"none", ""} {
		c.ok("task", "role", task.Key, "Tester")
		c.ok("task", "role", task.Key, none)
		if got := runJSON[kanban.Task](c, "task", "show", task.Key).Role; got != nil {
			t.Fatalf("task role %q = %+v, want no role", none, got)
		}
		if out := c.ok("task", "show", task.Key); strings.Contains(out, "role:") || strings.Contains(out, "\nRole ") {
			t.Fatalf("task show with no role = %q", out)
		}
	}

	// archive show prints the role name and no instructions.
	c.ok("task", "role", task.Key, "Tester")
	c.ok("archive", "add", task.Key)
	out = c.ok("archive", "show", task.Key)
	lineWith(t, out, "role: Tester")
	if strings.Contains(out, "Reproduce the bug first.") {
		t.Fatalf("archive show = %q, want no instructions", out)
	}

	c.ok("role", "rm", "Tester")
	c.ok("role", "rm", idArg(planner.ID))
	if got := runJSON[roleList](c, "role", "list").Roles; got == nil || len(got) != 0 {
		t.Fatalf("role list after rm = %+v, want []", got)
	}
}
