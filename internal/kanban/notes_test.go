package kanban_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// sameNote compares two notes by their JSON.
func sameNote(a, b kanban.Note) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// wantPinLimit fails the test when err is not the pinned limit conflict.
func wantPinLimit(t *testing.T, err error) {
	t.Helper()
	wantCode(t, err, kanban.CodeConflict)
	wantMessage(t, err, fmt.Sprintf("has %d pinned notes, the limit is %d", kanban.PinnedNotesMax, kanban.PinnedNotesMax), "unpin or merge")
}

func TestCreateNote(t *testing.T) {
	s, clk := newClockService(t)
	p := mustProject(t, s, "Kanban")

	n := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("  Postgres 15 is the minimum  "), Body: ptr("  see https://example.com/db \n")})
	if n.ID == 0 || n.ProjectID != p.ID || n.Title != "Postgres 15 is the minimum" || n.Body != "see https://example.com/db" || n.Pinned {
		t.Fatalf("note = %+v, want trimmed title and body, not pinned", n)
	}
	if !n.CreatedAt.Equal(clk.Now()) || !n.UpdatedAt.Equal(clk.Now()) {
		t.Fatalf("created_at, updated_at = %v, %v, want %v", n.CreatedAt, n.UpdatedAt, clk.Now())
	}

	// The project ref is a name in any case or an id. A nil body is empty.
	for _, ref := range []string{"kanban", "KANBAN", strconv.FormatInt(p.ID, 10)} {
		got := mustNote(t, s, ref, kanban.NoteInput{Title: ptr("via " + ref)})
		if got.ProjectID != p.ID || got.Body != "" || got.Pinned {
			t.Fatalf("CreateNote(%q) = %+v", ref, got)
		}
	}
	if got := mustNotes(t, s, "Kanban", kanban.NoteFilter{}); len(got) != 4 || !sameNote(got[0], n) {
		t.Fatalf("ListNotes = %+v, want 4 notes with %+v first", got, n)
	}

	_, err := s.CreateNote(t.Context(), "nope", kanban.NoteInput{Title: ptr("x")})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.CreateNote(t.Context(), "", kanban.NoteInput{Title: ptr("x")})
	wantInvalidField(t, err, "project")
}

func TestNoteLimits(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	title := ptr("fact")

	bad := []struct {
		name  string
		in    kanban.NoteInput
		field string
		want  string // a substring of the message
	}{
		{"nil title", kanban.NoteInput{}, "title", "title is empty"},
		{"empty title", kanban.NoteInput{Title: ptr("")}, "title", "title is empty"},
		{"blank title", kanban.NoteInput{Title: ptr(" \t ")}, "title", "title is empty"},
		{"title with newline", kanban.NoteInput{Title: ptr("one\ntwo")}, "title", "title must be one line"},
		{"title with carriage return", kanban.NoteInput{Title: ptr("one\rtwo")}, "title", "title must be one line"},
		{"title over limit", kanban.NoteInput{Title: ptr(strings.Repeat("x", kanban.NoteTitleMax+1))}, "title",
			fmt.Sprintf("title has %d characters, the limit is %d", kanban.NoteTitleMax+1, kanban.NoteTitleMax)},
		{"body over limit", kanban.NoteInput{Title: title, Body: ptr(strings.Repeat("x", kanban.NoteBodyMax+1))}, "body",
			fmt.Sprintf("body has %d characters, the limit is %d", kanban.NoteBodyMax+1, kanban.NoteBodyMax)},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.CreateNote(t.Context(), "Kanban", tt.in)
			wantInvalidField(t, err, tt.field)
			wantMessage(t, err, tt.want)
		})
	}
	if got := mustNotes(t, s, "Kanban", kanban.NoteFilter{}); len(got) != 0 {
		t.Fatalf("failed creates stored %+v", got)
	}

	// Limits count characters after trim, not bytes.
	good := []struct {
		name string
		in   kanban.NoteInput
	}{
		{"title at limit", kanban.NoteInput{Title: ptr(strings.Repeat("x", kanban.NoteTitleMax))}},
		{"multi-byte title at limit", kanban.NoteInput{Title: ptr(strings.Repeat("é", kanban.NoteTitleMax))}},
		{"title at limit with spaces", kanban.NoteInput{Title: ptr("  " + strings.Repeat("x", kanban.NoteTitleMax) + "  ")}},
		{"body at limit", kanban.NoteInput{Title: title, Body: ptr(strings.Repeat("x", kanban.NoteBodyMax))}},
		{"multi-byte body at limit", kanban.NoteInput{Title: title, Body: ptr(strings.Repeat("日", kanban.NoteBodyMax))}},
		{"empty body", kanban.NoteInput{Title: title, Body: ptr("")}},
	}
	for _, tt := range good {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.CreateNote(t.Context(), "Kanban", tt.in); err != nil {
				t.Fatalf("CreateNote: %v", err)
			}
		})
	}
}

func TestUpdateNote(t *testing.T) {
	s, clk := newClockService(t)
	mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})
	n := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("old"), Body: ptr("body"), Pinned: ptr(true)})
	clk.Advance(time.Hour)

	got, err := s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Title: ptr("  new  ")})
	if err != nil {
		t.Fatalf("UpdateNote title: %v", err)
	}
	if got.ID != n.ID || got.ProjectID != n.ProjectID || got.Title != "new" || got.Body != "body" || !got.Pinned {
		t.Fatalf("note = %+v, want new title with body and pinned kept", got)
	}
	if !got.CreatedAt.Equal(n.CreatedAt) || !got.UpdatedAt.Equal(clk.Now()) {
		t.Fatalf("created_at, updated_at = %v, %v, want %v, %v", got.CreatedAt, got.UpdatedAt, n.CreatedAt, clk.Now())
	}

	got, err = s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Body: ptr(""), Pinned: ptr(false)})
	if err != nil {
		t.Fatalf("UpdateNote body and pinned: %v", err)
	}
	if got.Title != "new" || got.Body != "" || got.Pinned {
		t.Fatalf("note = %+v, want title kept, body cleared, not pinned", got)
	}
	if stored := mustNotes(t, s, "Kanban", kanban.NoteFilter{}); len(stored) != 1 || !sameNote(stored[0], got) {
		t.Fatalf("stored notes = %+v, want %+v", stored, got)
	}

	// Note writes do not touch the tasks of the project.
	if again := mustGet(t, s, task.ID); !again.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatalf("task updated_at = %v, want %v", again.UpdatedAt, task.UpdatedAt)
	}

	_, err = s.UpdateNote(t.Context(), 999, kanban.NoteInput{Title: ptr("x")})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Title: ptr(" ")})
	wantInvalidField(t, err, "title")
	_, err = s.UpdateNote(t.Context(), n.ID, kanban.NoteInput{Body: ptr(strings.Repeat("x", kanban.NoteBodyMax+1))})
	wantInvalidField(t, err, "body")
	if stored := mustNotes(t, s, "Kanban", kanban.NoteFilter{}); !sameNote(stored[0], got) {
		t.Fatalf("failed updates changed the note: %+v", stored[0])
	}
}

func TestPinnedNotesLimit(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	mustProject(t, s, "Other")
	for i := range kanban.PinnedNotesMax {
		mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr(fmt.Sprintf("pinned %d", i)), Pinned: ptr(true)})
	}
	loose := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("loose")})

	_, err := s.CreateNote(t.Context(), "Kanban", kanban.NoteInput{Title: ptr("one more"), Pinned: ptr(true)})
	wantPinLimit(t, err)
	_, err = s.UpdateNote(t.Context(), loose.ID, kanban.NoteInput{Title: ptr("loose 2"), Pinned: ptr(true)})
	wantPinLimit(t, err)

	notes := mustNotes(t, s, "Kanban", kanban.NoteFilter{})
	if len(notes) != kanban.PinnedNotesMax+1 {
		t.Fatalf("notes = %d, want %d", len(notes), kanban.PinnedNotesMax+1)
	}
	if last := notes[len(notes)-1]; last.ID != loose.ID || last.Title != "loose" || last.Pinned {
		t.Fatalf("loose note = %+v, want it unchanged", last)
	}

	// A write that does not pin a note does not check the limit.
	first := notes[0]
	if _, err := s.UpdateNote(t.Context(), first.ID, kanban.NoteInput{Title: ptr("renamed"), Pinned: ptr(true)}); err != nil {
		t.Fatalf("edit of a pinned note at the limit: %v", err)
	}
	if _, err := s.CreateNote(t.Context(), "Kanban", kanban.NoteInput{Title: ptr("not pinned"), Pinned: ptr(false)}); err != nil {
		t.Fatalf("create of a note that is not pinned at the limit: %v", err)
	}

	// The limit is per project.
	mustNote(t, s, "Other", kanban.NoteInput{Title: ptr("other"), Pinned: ptr(true)})

	// After an unpin, a pin passes.
	if _, err := s.UpdateNote(t.Context(), first.ID, kanban.NoteInput{Pinned: ptr(false)}); err != nil {
		t.Fatalf("unpin: %v", err)
	}
	got, err := s.UpdateNote(t.Context(), loose.ID, kanban.NoteInput{Pinned: ptr(true)})
	if err != nil || !got.Pinned {
		t.Fatalf("pin after unpin = %+v, %v", got, err)
	}
}

func TestDeleteNote(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	a := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("a")})
	b := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("b")})

	if err := s.DeleteNote(t.Context(), b.ID); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	wantIDs(t, "notes", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{})), []int64{a.ID})
	wantCode(t, s.DeleteNote(t.Context(), b.ID), kanban.CodeNotFound)
	wantCode(t, s.DeleteNote(t.Context(), 999), kanban.CodeNotFound)

	// b had the highest id, and a new note does not reuse it.
	if c := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("c")}); c.ID <= b.ID {
		t.Fatalf("new note id = %d, want more than the deleted id %d", c.ID, b.ID)
	}
}

func TestDeleteProjectRemovesNotes(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Kanban")
	mustProject(t, s, "Other")
	gone := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("gone")})
	kept := mustNote(t, s, "Other", kanban.NoteInput{Title: ptr("kept")})
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})

	if err := s.DeleteProject(t.Context(), p.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if got := mustGet(t, s, task.ID); got.Project != nil {
		t.Fatalf("task project = %+v, want nil", got.Project)
	}
	_, err := s.ListNotes(t.Context(), "Kanban", kanban.NoteFilter{})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.UpdateNote(t.Context(), gone.ID, kanban.NoteInput{Title: ptr("x")})
	wantCode(t, err, kanban.CodeNotFound)
	wantIDs(t, "other notes", noteIDs(mustNotes(t, s, "Other", kanban.NoteFilter{})), []int64{kept.ID})

	// A new project with the same name has no notes.
	mustProject(t, s, "Kanban")
	if got := mustNotes(t, s, "Kanban", kanban.NoteFilter{}); len(got) != 0 {
		t.Fatalf("notes of the new project = %+v, want none", got)
	}
}

func TestListNotes(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	mustProject(t, s, "Other")
	mustProject(t, s, "Empty")
	a := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("a")})
	b := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("b"), Pinned: ptr(true)})
	c := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("c")})
	d := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("d"), Pinned: ptr(true)})
	other := mustNote(t, s, "Other", kanban.NoteInput{Title: ptr("other")})

	tests := []struct {
		name string
		f    kanban.NoteFilter
		want []int64
	}{
		{"empty filter is pinned first, then id", kanban.NoteFilter{}, []int64{b.ID, d.ID, a.ID, c.ID}},
		{"blank query is empty", kanban.NoteFilter{Query: "  \t "}, []int64{b.ID, d.ID, a.ID, c.ID}},
		{"ids in standard order", kanban.NoteFilter{IDs: []int64{c.ID, a.ID, d.ID}}, []int64{d.ID, a.ID, c.ID}},
		{"duplicate ids", kanban.NoteFilter{IDs: []int64{a.ID, a.ID}}, []int64{a.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantIDs(t, "notes", noteIDs(mustNotes(t, s, "Kanban", tt.f)), tt.want)
		})
	}

	// IDs return full notes.
	if got := mustNotes(t, s, "Kanban", kanban.NoteFilter{IDs: []int64{b.ID}}); !sameNote(got[0], b) {
		t.Fatalf("note = %+v, want %+v", got[0], b)
	}
	if got := mustNotes(t, s, "Empty", kanban.NoteFilter{}); len(got) != 0 {
		t.Fatalf("notes of an empty project = %+v", got)
	}

	_, err := s.ListNotes(t.Context(), "Kanban", kanban.NoteFilter{IDs: []int64{a.ID, other.ID}})
	wantCode(t, err, kanban.CodeNotFound)
	wantMessage(t, err, fmt.Sprintf("note %d not found in project %q", other.ID, "Kanban"))
	_, err = s.ListNotes(t.Context(), "Kanban", kanban.NoteFilter{IDs: []int64{999}})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.ListNotes(t.Context(), "Kanban", kanban.NoteFilter{Query: "a", IDs: []int64{a.ID}})
	wantInvalidField(t, err, "query")
	_, err = s.ListNotes(t.Context(), "nope", kanban.NoteFilter{})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.ListNotes(t.Context(), "", kanban.NoteFilter{})
	wantInvalidField(t, err, "project")
}

func TestSearchNotes(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	mustProject(t, s, "Other")
	note := func(project, title, body string, pinned bool) int64 {
		return mustNote(t, s, project, kanban.NoteInput{Title: &title, Body: &body, Pinned: &pinned}).ID
	}
	minimum := note("Kanban", "Postgres 15 is the minimum version", "", false)
	deploy := note("Kanban", "Deploy through the blue pipeline", "Run postgres migrations before the deploy", false)
	columns := note("Kanban", "Never drop columns", "Use 100% safe_migrations only", true)
	cache := note("Kanban", "Cache TTL is 5 minutes", "", false)
	cafe := note("Kanban", "Café opens at nine", "", false)
	note("Other", "Postgres in another project", "", false)

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{"title or body", "postgres", []int64{minimum, deploy}},
		{"more words rank first", "POSTGRES deploy", []int64{deploy, minimum}},
		{"ties keep pinned first", "migrations", []int64{columns, deploy}},
		{"ignores case", "NEVER", []int64{columns}},
		{"ignores case beyond ASCII", "CAFÉ", []int64{cafe}},
		{"percent is not a word", "%", []int64{}},
		{"underscore splits words", "safe_migrations", []int64{columns, deploy}},
		// With the repeat counted twice, cache would rank first.
		{"repeated word counts once", "ttl TTL minimum", []int64{minimum, cache}},
		{"no match", "kubernetes", []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantIDs(t, "notes", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{Query: tt.query})), tt.want)
		})
	}

	// Search returns full notes.
	got := mustNotes(t, s, "Kanban", kanban.NoteFilter{Query: "deploy"})
	if len(got) != 1 || got[0].Body != "Run postgres migrations before the deploy" {
		t.Fatalf("search = %+v, want the full deploy note", got)
	}
}

func TestSearchNotesWholeWords(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	note := func(title, body string) int64 {
		return mustNote(t, s, "Kanban", kanban.NoteInput{Title: &title, Body: &body}).ID
	}
	feedback := note("Feedback form posts to Slack", "")
	index := note("The db index lives in ui-docs", "added in commit be5dbae")
	deployment := note("Deployment runs at noon", "")

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{"a word of one character is dropped", "a", []int64{}},
		{"only dropped words", "a b - % _", []int64{}},
		{"short word matches only an equal word", "db", []int64{index}},
		{"short word is not a prefix", "dep", []int64{}},
		{"long word matches the start of a word", "deploy", []int64{deployment}},
		{"long word does not match inside a word", "back", []int64{}},
		{"commit hash", "be5dbae", []int64{index}},
		{"hyphenated word", "ui-docs", []int64{index}},
		{"sentence", "add a db index", []int64{index}},
		{"more words rank first", "slack deployment noon", []int64{deployment, feedback}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantIDs(t, "notes", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{Query: tt.query})), tt.want)
		})
	}
}

func TestSearchNotesLimit(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	var ids []int64
	for i := range kanban.NoteSearchMax + 2 {
		ids = append(ids, mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr(fmt.Sprintf("fact %d", i))}).ID)
	}
	wantIDs(t, "query", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{Query: "fact"})), ids[:kanban.NoteSearchMax])
	// The limit is only for a query.
	wantIDs(t, "all", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{})), ids)
	wantIDs(t, "ids", noteIDs(mustNotes(t, s, "Kanban", kanban.NoteFilter{IDs: ids})), ids)
}

func TestGetProjectContext(t *testing.T) {
	s := newService(t)
	if _, err := s.SaveProject(t.Context(), kanban.ProjectInput{Name: "Kanban", Description: ptr("Why the board exists")}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	pinned := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("Pinned fact"), Body: ptr("detail"), Pinned: ptr(true)})
	other := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("Other fact"), Body: ptr("not in the block")})
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})

	pc, err := s.GetProjectContext(t.Context(), "kanban")
	if err != nil {
		t.Fatalf("GetProjectContext: %v", err)
	}
	if pc.Description != "Why the board exists" || len(pc.PinnedNotes) != 1 || !sameNote(pc.PinnedNotes[0], pinned) {
		t.Fatalf("project context = %+v", pc)
	}
	if want := []kanban.NoteRef{{ID: other.ID, Title: "Other fact"}}; !slices.Equal(pc.OtherNotes, want) {
		t.Fatalf("other notes = %+v, want %+v", pc.OtherNotes, want)
	}
	// It is the block that GetTask returns.
	a, _ := json.Marshal(pc)
	b, _ := json.Marshal(mustGet(t, s, task.ID).ProjectContext)
	if string(a) != string(b) {
		t.Fatalf("GetProjectContext = %s, GetTask block = %s", a, b)
	}

	mustProject(t, s, "Empty")
	if pc, err := s.GetProjectContext(t.Context(), "Empty"); err != nil || pc.PinnedNotes == nil || pc.OtherNotes == nil {
		t.Fatalf("block of a project with no notes = %#v, %v, want non-nil slices", pc, err)
	}
	_, err = s.GetProjectContext(t.Context(), "nope")
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.GetProjectContext(t.Context(), " ")
	wantInvalidField(t, err, "project")
}

func TestGetTaskProjectContext(t *testing.T) {
	s := newService(t)
	p, err := s.SaveProject(t.Context(), kanban.ProjectInput{Name: "Kanban", Description: ptr("Why the board exists")})
	if err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	mustProject(t, s, "Empty")
	one := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("Pinned one"), Body: ptr("detail one"), Pinned: ptr(true)})
	other := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("Other fact"), Body: ptr("not in the block")})
	two := mustNote(t, s, "Kanban", kanban.NoteInput{Title: ptr("Pinned two"), Pinned: ptr(true)})
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})
	empty := mustCreate(t, s, kanban.CreateTaskInput{Title: "y", Project: "Empty"})
	bare := mustCreate(t, s, kanban.CreateTaskInput{Title: "z"})

	pc := mustGet(t, s, task.ID).ProjectContext
	if pc == nil {
		t.Fatal("ProjectContext = nil, want the project block")
	}
	if pc.Description != "Why the board exists" {
		t.Fatalf("description = %q", pc.Description)
	}
	if len(pc.PinnedNotes) != 2 || !sameNote(pc.PinnedNotes[0], one) || !sameNote(pc.PinnedNotes[1], two) {
		t.Fatalf("pinned notes = %+v, want %+v and %+v in full", pc.PinnedNotes, one, two)
	}
	if want := []kanban.NoteRef{{ID: other.ID, Title: "Other fact"}}; !slices.Equal(pc.OtherNotes, want) {
		t.Fatalf("other notes = %+v, want %+v", pc.OtherNotes, want)
	}

	pc = mustGet(t, s, empty.ID).ProjectContext
	if pc == nil || pc.Description != "" || pc.PinnedNotes == nil || len(pc.PinnedNotes) != 0 || pc.OtherNotes == nil || len(pc.OtherNotes) != 0 {
		t.Fatalf("block of a project with no notes = %#v, want empty and non-nil slices", pc)
	}
	if pc := mustGet(t, s, bare.ID).ProjectContext; pc != nil {
		t.Fatalf("block of a task with no project = %+v, want nil", pc)
	}

	if err := s.DeleteProject(t.Context(), p.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if pc := mustGet(t, s, task.ID).ProjectContext; pc != nil {
		t.Fatalf("block after DeleteProject = %+v, want nil", pc)
	}
}
