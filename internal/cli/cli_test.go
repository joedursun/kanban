package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/kanban"
)

// cliEnv runs commands against one database file.
type cliEnv struct {
	t   *testing.T
	db  string
	env cli.Env
}

func newCLI(t *testing.T) *cliEnv {
	return &cliEnv{t: t, db: filepath.Join(t.TempDir(), "k.db")}
}

// run runs the CLI with --db and returns the exit code and the output.
func (c *cliEnv) run(args ...string) (code int, stdout, stderr string) {
	return runEnv(c.env, append([]string{"--db", c.db}, args...)...)
}

func runRaw(args ...string) (code int, stdout, stderr string) { return runEnv(cli.Env{}, args...) }

func runEnv(env cli.Env, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = env.Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// ok runs the CLI and fails the test when the exit code is not 0.
func (c *cliEnv) ok(args ...string) string {
	c.t.Helper()
	code, stdout, stderr := c.run(args...)
	if code != 0 {
		c.t.Fatalf("kanban %s: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
	}
	return stdout
}

// runJSON runs the CLI with --json and decodes stdout into T.
func runJSON[T any](c *cliEnv, args ...string) T {
	c.t.Helper()
	stdout := c.ok(append(args, "--json")...)
	var v T
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		c.t.Fatalf("kanban %s: decode %T from %q: %v", strings.Join(args, " "), v, stdout, err)
	}
	return v
}

type taskList struct {
	Tasks []kanban.Task `json:"tasks"`
}

func TestTaskCommands(t *testing.T) {
	c := newCLI(t)

	project := runJSON[kanban.Project](c, "project", "add", "Kanban", "--color", "#112233")
	if project.Name != "Kanban" || project.Color != "#112233" {
		t.Fatalf("project add = %+v", project)
	}

	first := runJSON[kanban.Task](c, "task", "add", "Write tests")
	if first.Key != "K-1" || first.Status != kanban.Todo {
		t.Fatalf("task add = %+v", first)
	}
	second := runJSON[kanban.Task](c, "task", "add", "Ship it",
		"-s", "in_progress", "-p", "Kanban", "-l", "backend", "-l", "api",
		"--link", "PRO-1256", "--link", "https://github.com/acme/api/pull/238", "-d", "the description")
	if second.Key != "K-2" || second.Status != kanban.InProgress || second.Project == nil ||
		second.Project.Name != "Kanban" || len(second.Labels) != 2 || len(second.Links) != 2 ||
		second.Description != "the description" {
		t.Fatalf("task add with flags = %+v", second)
	}

	list := runJSON[taskList](c, "task", "list")
	if len(list.Tasks) != 2 {
		t.Fatalf("task list = %+v", list)
	}
	for _, task := range list.Tasks {
		if task.Checklists != nil {
			t.Fatalf("task list includes checklists: %+v", task)
		}
	}
	filtered := runJSON[taskList](c, "task", "list", "-q", "pro-1256", "-l", "backend", "-p", "Kanban", "-s", "in_progress", "--view", "all")
	if len(filtered.Tasks) != 1 || filtered.Tasks[0].Key != "K-2" {
		t.Fatalf("task list with filters = %+v", filtered)
	}

	moved := runJSON[kanban.Task](c, "task", "move", "K-1", "done")
	if moved.Status != kanban.Done || moved.CompletedAt == nil {
		t.Fatalf("task move = %+v", moved)
	}
	shown := runJSON[kanban.Task](c, "task", "show", "1")
	if shown.Status != kanban.Done || shown.Checklists == nil {
		t.Fatalf("task show = %+v", shown)
	}

	deleted := runJSON[struct {
		Deleted string `json:"deleted"`
	}](c, "task", "rm", "k-1")
	if deleted.Deleted != "K-1" {
		t.Fatalf("task rm = %+v", deleted)
	}
	list = runJSON[taskList](c, "task", "list", "--view", "all")
	if len(list.Tasks) != 1 || list.Tasks[0].Key != "K-2" {
		t.Fatalf("task list after rm = %+v", list)
	}

	third := runJSON[kanban.Task](c, "task", "add", "Agent work", "-a", "agent")
	if third.Key != "K-3" || third.Assignee != kanban.AuthorAgent {
		t.Fatalf("task add -a agent = %+v", third)
	}
	list = runJSON[taskList](c, "task", "list", "-a", "agent")
	if len(list.Tasks) != 1 || list.Tasks[0].Key != "K-3" {
		t.Fatalf("task list -a agent = %+v, want K-3", list)
	}
	assigned := runJSON[kanban.Task](c, "task", "assign", "K-2", "agent")
	if assigned.Assignee != kanban.AuthorAgent || assigned.Status != kanban.InProgress {
		t.Fatalf("task assign = %+v, want agent and status kept", assigned)
	}
	list = runJSON[taskList](c, "task", "list", "--assignee", "agent")
	if len(list.Tasks) != 2 || list.Tasks[0].Key != "K-3" || list.Tasks[1].Key != "K-2" {
		t.Fatalf("task list --assignee agent = %+v, want K-3, K-2", list)
	}
	if out := c.ok("task", "show", "K-2"); !strings.Contains(out, "assignee: agent") {
		t.Fatalf("task show does not print the assignee:\n%s", out)
	}

	// Text output is free form and not checked, but it must not fail.
	c.ok("task", "list")
	c.ok("task", "show", "K-2")
}

// wantNamed runs a command that prints a task and checks its assignee and assignee_name.
func (c *cliEnv) wantNamed(assignee, name string, args ...string) {
	c.t.Helper()
	m := runJSON[map[string]any](c, args...)
	if m["assignee"] != assignee || m["assignee_name"] != name {
		c.t.Fatalf("kanban %s: assignee, assignee_name = %v, %v, want %q, %q", strings.Join(args, " "), m["assignee"], m["assignee_name"], assignee, name)
	}
}

// listNamed runs task list with args and returns one "key assignee_name" entry for each task.
func (c *cliEnv) listNamed(args ...string) []string {
	c.t.Helper()
	out := []string{}
	for _, m := range runJSON[map[string][]map[string]any](c, append([]string{"task", "list"}, args...)...)["tasks"] {
		out = append(out, fmt.Sprintf("%v %v", m["key"], m["assignee_name"]))
	}
	return out
}

func TestTaskAssigneeName(t *testing.T) {
	c := newCLI(t)
	c.wantNamed("agent", parityWorker, "task", "add", "Named", "-a", "agent", "--assignee-name", parityWorker)
	c.wantNamed("agent", "", "task", "add", "Plain", "-a", "agent")

	// task assign sets the name only when the flag is given. An empty flag value clears it.
	c.wantNamed("agent", parityWorker, "task", "assign", "K-2", "agent", "--assignee-name", parityWorker)
	c.wantNamed("agent", parityWorker, "task", "assign", "K-2", "agent")
	c.wantNamed("agent", "", "task", "assign", "K-2", "agent", "--assignee-name", "")

	if got, want := c.listNamed("--assignee-name", "none"), []string{"K-2 "}; !slices.Equal(got, want) {
		t.Fatalf("task list --assignee-name none = %q, want %q", got, want)
	}
	if got, want := c.listNamed("--assignee-name", parityWorker), []string{"K-1 " + parityWorker}; !slices.Equal(got, want) {
		t.Fatalf("task list --assignee-name %s = %q, want %q", parityWorker, got, want)
	}

	// The text output shows the name after the assignee.
	named := "agent " + parityWorker
	if out := c.ok("task", "show", "K-1"); !strings.Contains(out, "assignee: "+named) {
		t.Fatalf("task show does not print %q:\n%s", named, out)
	}
	if out := c.ok("task", "list"); !strings.Contains(out, named) {
		t.Fatalf("task list does not print %q:\n%s", named, out)
	}

	// An assignment to the user clears the name.
	c.wantNamed("user", "", "task", "assign", "K-1", "user")

	// A name needs the assignee agent.
	if code, stdout, _ := c.run("task", "add", "x", "--assignee-name", parityWorker); code != 1 || stdout != "" {
		t.Fatalf("task add --assignee-name with no -a: exit %d, stdout %q, want exit 1 and no output", code, stdout)
	}
}

// indentOf returns the leading spaces and tabs of the first line that contains s.
func indentOf(t *testing.T, out, s string) int {
	t.Helper()
	for line := range strings.Lines(out) {
		if strings.Contains(line, s) {
			return len(line) - len(strings.TrimLeft(line, " \t"))
		}
	}
	t.Fatalf("output has no line with %q:\n%s", s, out)
	return 0
}

// task show prints the comment threads. The CLI has no comment commands, so the test adds them through the service.
func TestTaskShowComments(t *testing.T) {
	c := newCLI(t)
	c.ok("task", "add", "x")
	svc, err := kanban.Open(c.db)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	task, err := svc.AddComment(t.Context(), 1, kanban.CommentInput{Body: "top note"})
	if err == nil {
		_, err = svc.AddComment(kanban.WithActor(t.Context(), kanban.AgentActor(kanban.DefaultAgentName)), 1, kanban.CommentInput{Body: "reply note", ParentID: task.Comments[0].ID})
	}
	svc.Close()
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	shown := runJSON[kanban.Task](c, "task", "show", "K-1")
	if len(shown.Comments) != 1 || len(shown.Comments[0].Replies) != 1 || shown.CommentCount != 2 {
		t.Fatalf("task show comments, count = %+v, %d", shown.Comments, shown.CommentCount)
	}
	if shown.Comments[0].Body != "top note" || shown.Comments[0].Replies[0].Author != kanban.AuthorAgent {
		t.Fatalf("task show comments = %+v", shown.Comments)
	}

	out := c.ok("task", "show", "K-1")
	if top, reply := indentOf(t, out, "top note"), indentOf(t, out, "reply note"); reply <= top {
		t.Fatalf("reply indent = %d, want more than the comment indent %d:\n%s", reply, top, out)
	}
}

func TestProjectAndLabelCommands(t *testing.T) {
	c := newCLI(t)
	c.ok("project", "add", "Kanban")
	c.ok("project", "add", "Other")
	c.ok("task", "add", "x", "-p", "Kanban", "-l", "backend")

	projects := runJSON[struct {
		Projects []kanban.Project `json:"projects"`
	}](c, "project", "list")
	if len(projects.Projects) != 2 || projects.Projects[0].Name != "Kanban" || projects.Projects[0].OpenTasks != 1 {
		t.Fatalf("project list = %+v", projects)
	}
	labels := runJSON[struct {
		Labels []kanban.Label `json:"labels"`
	}](c, "label", "list")
	if len(labels.Labels) != 1 || labels.Labels[0].Name != "backend" {
		t.Fatalf("label list = %+v", labels)
	}

	c.ok("project", "rm", "kanban")
	c.ok("project", "rm", "2")
	c.ok("label", "rm", "backend")

	projects = runJSON[struct {
		Projects []kanban.Project `json:"projects"`
	}](c, "project", "list")
	labels = runJSON[struct {
		Labels []kanban.Label `json:"labels"`
	}](c, "label", "list")
	if len(projects.Projects) != 0 || len(labels.Labels) != 0 {
		t.Fatalf("after rm: projects %+v, labels %+v", projects, labels)
	}
	task := runJSON[kanban.Task](c, "task", "show", "K-1")
	if task.Project != nil || len(task.Labels) != 0 {
		t.Fatalf("task after project and label rm = %+v", task)
	}
}

func TestErrorExit(t *testing.T) {
	c := newCLI(t)
	c.ok("task", "add", "x")
	c.ok("project", "add", "Kanban")

	tests := []struct {
		name string
		args []string
		want string // stderr is "error: " + want + "\n"
	}{
		{"unknown status", []string{"task", "move", "K-1", "nope"},
			`unknown status "nope", valid statuses: backlog, todo, in_progress, blocked, in_review, done`},
		{"blank title in json mode", []string{"task", "add", "  ", "--json"}, ""},
		{"unknown assignee", []string{"task", "assign", "K-1", "bot"}, ""},
		{"unknown task", []string{"task", "show", "K-99"}, ""},
		{"unknown project", []string{"project", "rm", "nope"}, ""},
		{"long note title", []string{"note", "add", "Kanban", strings.Repeat("x", kanban.NoteTitleMax+1)},
			"title has 81 characters, the limit is 80; state the fact in one line and put the detail in body"},
		{"unknown note", []string{"note", "rm", "999"}, "note 999 not found"},
		{"unknown note project", []string{"note", "list", "nope"}, ""},
		{"unknown command", []string{"nope"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := c.run(tt.args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasPrefix(stderr, "error: ") || !strings.HasSuffix(stderr, "\n") || len(stderr) <= len("error: \n") {
				t.Fatalf("stderr = %q, want \"error: <message>\\n\"", stderr)
			}
			if tt.want != "" && stderr != "error: "+tt.want+"\n" {
				t.Fatalf("stderr = %q, want %q", stderr, "error: "+tt.want+"\n")
			}
		})
	}
}

func TestDBFromEnvironment(t *testing.T) {
	db := filepath.Join(t.TempDir(), "env.db")
	t.Setenv("KANBAN_DB", db)
	if code, _, stderr := runRaw("task", "add", "from env"); code != 0 {
		t.Fatalf("task add: exit %d, stderr %q", code, stderr)
	}
	c := &cliEnv{t: t, db: db}
	list := runJSON[taskList](c, "task", "list")
	if len(list.Tasks) != 1 || list.Tasks[0].Title != "from env" {
		t.Fatalf("task list on $KANBAN_DB file = %+v", list)
	}
}

func TestVersion(t *testing.T) {
	code, stdout, _ := runRaw("version")
	if code != 0 || !strings.Contains(stdout, kanban.Version) {
		t.Fatalf("version: exit %d, stdout %q, want it to contain %q", code, stdout, kanban.Version)
	}
}
