package cli_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

type noteList struct {
	Notes []kanban.Note `json:"notes"`
}

func idArg(id int64) string { return strconv.FormatInt(id, 10) }

// listNoteIDs runs "note list" with args and returns the note ids.
func listNoteIDs(c *cliEnv, args ...string) []int64 {
	c.t.Helper()
	list := runJSON[noteList](c, append([]string{"note", "list"}, args...)...)
	if list.Notes == nil {
		c.t.Fatalf("note list %v: notes = nil, want a list", args)
	}
	ids := make([]int64, len(list.Notes))
	for i, n := range list.Notes {
		ids[i] = n.ID
	}
	return ids
}

// lineWith returns the first line of out that contains s.
func lineWith(t *testing.T, out, s string) string {
	t.Helper()
	for line := range strings.Lines(out) {
		if strings.Contains(line, s) {
			return line
		}
	}
	t.Fatalf("output has no line with %q:\n%s", s, out)
	return ""
}

func TestNoteCommands(t *testing.T) {
	c := newCLI(t)
	c.ok("project", "add", "Kanban")

	pinned := runJSON[kanban.Note](c, "note", "add", "Kanban", "Postgres 15 is the minimum", "-b", "source https://example.com/db", "--pinned")
	if pinned.ID == 0 || pinned.Title != "Postgres 15 is the minimum" || pinned.Body != "source https://example.com/db" || !pinned.Pinned {
		t.Fatalf("note add --pinned = %+v", pinned)
	}
	other := runJSON[kanban.Note](c, "note", "add", "kanban", "Deploy through the blue pipeline", "--body", "postgres migrations run first")
	if other.Pinned || other.ProjectID != pinned.ProjectID {
		t.Fatalf("note add = %+v", other)
	}

	tests := []struct {
		name string
		args []string
		want []int64
	}{
		{"all", []string{"Kanban"}, []int64{pinned.ID, other.ID}},
		{"query ranks", []string{"Kanban", "-q", "postgres deploy"}, []int64{other.ID, pinned.ID}},
		{"ids", []string{"Kanban", "--id", idArg(other.ID), "--id", idArg(pinned.ID)}, []int64{pinned.ID, other.ID}},
		{"no match", []string{"Kanban", "-q", "kubernetes"}, []int64{}},
	}
	for _, tt := range tests {
		if got := listNoteIDs(c, tt.args...); !slices.Equal(got, tt.want) {
			t.Fatalf("note list %s = %v, want %v", tt.name, got, tt.want)
		}
	}

	// edit changes only the flags that are given.
	edited := runJSON[kanban.Note](c, "note", "edit", idArg(other.ID), "--title", "Deploy through the green pipeline")
	if edited.Title != "Deploy through the green pipeline" || edited.Body != other.Body || edited.Pinned {
		t.Fatalf("note edit --title = %+v, want body and pinned kept", edited)
	}
	edited = runJSON[kanban.Note](c, "note", "edit", idArg(other.ID), "--pinned=true")
	if !edited.Pinned || edited.Title != "Deploy through the green pipeline" {
		t.Fatalf("note edit --pinned=true = %+v", edited)
	}
	edited = runJSON[kanban.Note](c, "note", "edit", idArg(pinned.ID), "--pinned=false")
	if edited.Pinned || edited.Title != pinned.Title || edited.Body != pinned.Body {
		t.Fatalf("note edit --pinned=false = %+v, want only pinned changed", edited)
	}
	edited = runJSON[kanban.Note](c, "note", "edit", idArg(pinned.ID), "--body", "")
	if edited.Body != "" || edited.Title != pinned.Title {
		t.Fatalf("note edit --body \"\" = %+v, want body cleared", edited)
	}

	// With --id or -q, the text list also prints the body of each note, indented.
	for _, args := range [][]string{{"--id", idArg(other.ID)}, {"-q", "pipeline"}} {
		out := c.ok(append([]string{"note", "list", "Kanban"}, args...)...)
		if !strings.Contains(out, "postgres migrations run first") || indentOf(t, out, "postgres migrations run first") <= indentOf(t, out, "green pipeline") {
			t.Fatalf("note list %v does not print the indented body:\n%s", args, out)
		}
	}

	// The text list has one line per note with a "*" for a pinned note.
	out := c.ok("note", "list", "Kanban")
	if strings.Contains(out, "postgres migrations run first") {
		t.Fatalf("note list with no filter prints a body:\n%s", out)
	}
	if line := lineWith(t, out, "green pipeline"); !strings.Contains(line, idArg(other.ID)) || !strings.Contains(line, "*") {
		t.Fatalf("line of the pinned note = %q, want its id and a *", line)
	}
	if line := lineWith(t, out, "Postgres 15"); !strings.Contains(line, idArg(pinned.ID)) || strings.Contains(line, "*") {
		t.Fatalf("line of the note that is not pinned = %q, want its id and no *", line)
	}

	deleted := runJSON[struct {
		Deleted string `json:"deleted"`
	}](c, "note", "rm", idArg(pinned.ID))
	if want := fmt.Sprintf("note %d", pinned.ID); deleted.Deleted != want {
		t.Fatalf("note rm = %+v, want %q", deleted, want)
	}
	if out := c.ok("note", "rm", idArg(other.ID)); out != fmt.Sprintf("deleted note %d\n", other.ID) {
		t.Fatalf("note rm text = %q", out)
	}
	if got := listNoteIDs(c, "Kanban"); len(got) != 0 {
		t.Fatalf("notes after rm = %v, want none", got)
	}

	// Text output of add and edit is free form, but it must not fail.
	c.ok("note", "add", "Kanban", "text mode")
	c.ok("note", "edit", "3", "--title", "text mode 2")
}

func TestProjectDescriptionCommands(t *testing.T) {
	c := newCLI(t)
	p := runJSON[kanban.Project](c, "project", "add", "Kanban", "--color", "#112233", "--description", "Why the board exists")
	if p.Description != "Why the board exists" {
		t.Fatalf("project add --description = %+v", p)
	}

	steps := []struct {
		args []string
		want kanban.Project
	}{
		{[]string{"kanban", "--description", "New scope"}, kanban.Project{Name: "Kanban", Color: "#112233", Description: "New scope"}},
		{[]string{idArg(p.ID), "--name", "Board"}, kanban.Project{Name: "Board", Color: "#112233", Description: "New scope"}},
		{[]string{"Board", "--color", "#000000"}, kanban.Project{Name: "Board", Color: "#000000", Description: "New scope"}},
		{[]string{"Board", "--description", ""}, kanban.Project{Name: "Board", Color: "#000000", Description: ""}},
	}
	for _, st := range steps {
		got := runJSON[kanban.Project](c, append([]string{"project", "set"}, st.args...)...)
		st.want.ID = p.ID
		if got != st.want {
			t.Fatalf("project set %v = %+v, want %+v", st.args, got, st.want)
		}
	}

	c.ok("project", "set", "Board", "--description", "listed")
	projects := runJSON[struct {
		Projects []kanban.Project `json:"projects"`
	}](c, "project", "list")
	if len(projects.Projects) != 1 || projects.Projects[0].Description != "listed" {
		t.Fatalf("project list = %+v", projects)
	}
}

func TestTaskShowProjectContext(t *testing.T) {
	c := newCLI(t)
	c.ok("project", "add", "Kanban", "--description", "Why the board exists")
	c.ok("note", "add", "Kanban", "Pinned fact title", "-b", "pinned body line", "--pinned")
	other := runJSON[kanban.Note](c, "note", "add", "Kanban", "Other fact title", "-b", "other body text")
	c.ok("task", "add", "x", "-p", "Kanban")

	shown := runJSON[kanban.Task](c, "task", "show", "K-1")
	if pc := shown.ProjectContext; pc == nil || pc.Description != "Why the board exists" || len(pc.PinnedNotes) != 1 || len(pc.OtherNotes) != 1 {
		t.Fatalf("task show --json project_context = %+v", shown.ProjectContext)
	}

	out := c.ok("task", "show", "K-1")
	for _, want := range []string{"Why the board exists", "Pinned notes", "Pinned fact title", "pinned body line", "Other notes",
		fmt.Sprintf("%d  Other fact title", other.ID)} {
		if !strings.Contains(out, want) {
			t.Fatalf("task show does not contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "other body text") {
		t.Fatalf("task show prints the body of a note that is not pinned:\n%s", out)
	}
	if title, body := indentOf(t, out, "Pinned fact title"), indentOf(t, out, "pinned body line"); body <= title {
		t.Fatalf("pinned body indent = %d, want more than the title indent %d:\n%s", body, title, out)
	}
}
