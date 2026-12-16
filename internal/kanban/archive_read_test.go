package kanban_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S5 service tests: search, read and preview of the archive (plan 2, 5.3, 6.8).

func mustSearch(t *testing.T, s *kanban.Service, f kanban.ArchiveFilter) kanban.ArchivePage {
	t.Helper()
	p, err := s.SearchArchive(t.Context(), f)
	if err != nil {
		t.Fatalf("SearchArchive(%+v): %v", f, err)
	}
	if p.Tasks == nil {
		t.Fatalf("SearchArchive(%+v) tasks = nil, want a non-nil slice", f)
	}
	for _, r := range p.Tasks {
		if r.Labels == nil {
			t.Fatalf("SearchArchive(%+v): %s labels = nil, want a non-nil slice", f, r.Key)
		}
	}
	return p
}

func pageIDs(p kanban.ArchivePage) []int64 {
	out := make([]int64, len(p.Tasks))
	for i, r := range p.Tasks {
		out[i] = r.ID
	}
	return out
}

// wantFound checks that a search with f finds the ids of want, in any order, and that total is right.
func wantFound(t *testing.T, s *kanban.Service, f kanban.ArchiveFilter, want ...int64) {
	t.Helper()
	p := mustSearch(t, s, f)
	got := slices.Sorted(slices.Values(pageIDs(p)))
	w := slices.Sorted(slices.Values(want))
	if !slices.Equal(got, w) {
		t.Fatalf("SearchArchive(%+v) ids = %v, want %v", f, got, w)
	}
	if p.Total != len(want) {
		t.Fatalf("SearchArchive(%+v) total = %d, want %d", f, p.Total, len(want))
	}
}

func summaryOf(t *testing.T, p kanban.ArchivePage, id int64) kanban.ArchivedSummary {
	t.Helper()
	for _, r := range p.Tasks {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("page has no row of %s", kanban.TaskKey(id))
	return kanban.ArchivedSummary{}
}

// searchTasks makes and archives the tasks of the search tests.
type searchTasks struct {
	link, pg, sub, order, plain kanban.Task
}

func seedSearch(t *testing.T, e arcEnv) searchTasks {
	t.Helper()
	st := searchTasks{
		link:  mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Fix login", Links: []string{"PRO-1256"}}),
		pg:    mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Tune postgres pool"}),
		sub:   mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Drop subpostgres shim"}),
		order: mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Order form"}),
		plain: mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Plain task", Description: "nothing here"}),
	}
	mustArchive(t, e.s, st.link.ID, st.pg.ID, st.sub.ID, st.order.ID, st.plain.ID)
	return st
}

// 5.3: user text is words. It is never FTS5 syntax, and no query gives an error.
func TestSearchQueryIsPlainText(t *testing.T) {
	e := newArcEnv(t)
	st := seedSearch(t, e)
	q := func(text string) kanban.ArchiveFilter { return kanban.ArchiveFilter{Query: text} }

	wantFound(t, e.s, q("PRO-1256"), st.link.ID)
	wantFound(t, e.s, q("pro-1256"), st.link.ID)
	wantFound(t, e.s, q("postg"), st.pg.ID)
	wantFound(t, e.s, q("POSTGRES"), st.pg.ID)
	wantFound(t, e.s, q("gres"))
	wantFound(t, e.s, q("pool postgres"), st.pg.ID)
	wantFound(t, e.s, q("  postgres\tpool \n"), st.pg.ID)
	wantFound(t, e.s, q(st.plain.Key), st.plain.ID)
	wantFound(t, e.s, q(strings.ToLower(st.plain.Key)), st.plain.ID)

	// Operators are words: OR is the prefix "or", so it finds "Order".
	wantFound(t, e.s, q("OR"), st.order.ID)
	wantFound(t, e.s, q("postgres OR order"))
	wantFound(t, e.s, q("postgres AND pool"))
	wantFound(t, e.s, q("postgres NOT pool"))
	wantFound(t, e.s, q("NEAR(postgres pool)"))
	wantFound(t, e.s, q("title:postgres"))
	wantFound(t, e.s, q("postgres -pool"), st.pg.ID)
	wantFound(t, e.s, q(`"postgres pool"`), st.pg.ID)
	wantFound(t, e.s, q("postgres*"), st.pg.ID)
	wantFound(t, e.s, q("^postgres"), st.pg.ID)
	wantFound(t, e.s, q("(postgres)"), st.pg.ID)

	for _, text := range []string{
		`"`, `*`, `(`, `)`, `:`, `^`, `-x`, `OR`, `NEAR(a b)`, `AND`, `NOT`, `"unclosed`, `a"b`, `{title body}: x`,
		`a + b`, `'`, `\`, `%`, `_`, `--`, `* OR *`, `title:`, `:title`, `NEAR(`, `)(`, `""`, "日本 語", "🚀", "a b",
	} {
		if _, err := e.s.SearchArchive(t.Context(), q(text)); err != nil {
			t.Errorf("SearchArchive(%q): %v, want no error", text, err)
		}
	}
}

// 5.3: filters on project, labels and dates.
func TestSearchFilters(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	alpha, err := e.s.SaveProject(ctx, kanban.ProjectInput{Name: "Alpha", Color: "#4cb782"})
	if err != nil {
		t.Fatal(err)
	}
	gone := mustProject(t, e.s, "Gone")
	reuse := mustProject(t, e.s, "Reuse")
	mustLabel(t, e.s, "bug")
	ui := mustLabel(t, e.s, "ui")
	old := mustLabel(t, e.s, "old")
	a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a", Project: "Alpha", Labels: []string{"bug", "ui"}})
	b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b", Project: "Alpha", Labels: []string{"bug"}})
	g := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "g", Project: "Gone"})
	r := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "r", Project: "Reuse"})
	n := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "n", Labels: []string{"ui"}})
	o := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "o", Labels: []string{"old"}})
	// A live task matches the filters too, and a search must not find it.
	mustCreate(t, e.s, kanban.CreateTaskInput{Title: "live", Project: "Alpha", Labels: []string{"bug"}})
	mustArchive(t, e.s, a.ID, b.ID, g.ID, r.ID, n.ID, o.ID)

	// Rename Alpha, delete Reuse and give its id to a new project, delete Gone and the label old.
	if _, err := e.s.SaveProject(ctx, kanban.ProjectInput{ID: alpha.ID, Name: "Beta"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteProject(ctx, reuse.ID); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	other := mustProject(t, e.s, "Other")
	if other.ID != reuse.ID {
		t.Fatalf("precondition: Other has id %d, want the reused id %d", other.ID, reuse.ID)
	}
	if err := e.s.DeleteProject(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteLabel(ctx, old.ID); err != nil {
		t.Fatal(err)
	}

	id := func(v int64) string { return strconv.FormatInt(v, 10) }
	cases := []struct {
		name string
		f    kanban.ArchiveFilter
		want []int64
	}{
		{"no filter", kanban.ArchiveFilter{}, []int64{a.ID, b.ID, g.ID, r.ID, n.ID, o.ID}},
		{"live id after a rename", kanban.ArchiveFilter{Project: id(alpha.ID)}, []int64{a.ID, b.ID}},
		{"live name after a rename", kanban.ArchiveFilter{Project: "Beta"}, []int64{a.ID, b.ID}},
		{"old name", kanban.ArchiveFilter{Project: "Alpha"}, []int64{a.ID, b.ID}},
		{"deleted project by name", kanban.ArchiveFilter{Project: "gone"}, []int64{g.ID}},
		{"reused id is another project", kanban.ArchiveFilter{Project: id(other.ID)}, nil},
		{"name of the reused id", kanban.ArchiveFilter{Project: "Other"}, nil},
		{"deleted project with a reused id", kanban.ArchiveFilter{Project: "Reuse"}, []int64{r.ID}},
		{"none", kanban.ArchiveFilter{Project: "none"}, []int64{n.ID, o.ID}},
		{"0", kanban.ArchiveFilter{Project: "0"}, []int64{n.ID, o.ID}},
		{"label name", kanban.ArchiveFilter{Labels: []string{"bug"}}, []int64{a.ID, b.ID}},
		{"label live id", kanban.ArchiveFilter{Labels: []string{id(ui.ID)}}, []int64{a.ID, n.ID}},
		{"two labels", kanban.ArchiveFilter{Labels: []string{"bug", id(ui.ID)}}, []int64{a.ID}},
		{"deleted label by name", kanban.ArchiveFilter{Labels: []string{"old"}}, []int64{o.ID}},
		{"project and label", kanban.ArchiveFilter{Project: "Beta", Labels: []string{"ui"}}, []int64{a.ID}},
		{"project and query", kanban.ArchiveFilter{Project: "Beta", Query: "b"}, []int64{b.ID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantFound(t, e.s, c.f, c.want...) })
	}
	if got := summaryOf(t, mustSearch(t, e.s, kanban.ArchiveFilter{}), a.ID).Project; got == nil || got.Name != "Alpha" || got.ID != alpha.ID || got.Color != "#4cb782" {
		t.Fatalf("archived project of a = %+v, want the archived id, name and color", got)
	}
}

// 5.3: created and archived ranges. From is inclusive and To is exclusive. A time zone gives the same instant.
func TestSearchDateRanges(t *testing.T) {
	e := newArcEnv(t)
	c1 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "c1"})
	e.clk.Advance(time.Hour)
	c2 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "c2"})
	e.clk.Advance(time.Hour)
	c3 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "c3"})
	e.clk.Advance(time.Hour)
	a1 := e.clk.Now()
	mustArchive(t, e.s, c3.ID)
	e.clk.Advance(time.Hour)
	mustArchive(t, e.s, c1.ID)
	e.clk.Advance(time.Hour)
	mustArchive(t, e.s, c2.ID)

	at := func(d time.Duration) *time.Time { v := t0.Add(d); return &v }
	zone := time.FixedZone("UTC+5", 5*3600)
	inZone := func(d time.Duration) *time.Time { v := t0.Add(d).In(zone); return &v }
	cases := []struct {
		name string
		f    kanban.ArchiveFilter
		want []int64
	}{
		{"created from", kanban.ArchiveFilter{CreatedFrom: at(time.Hour)}, []int64{c2.ID, c3.ID}},
		{"created to is exclusive", kanban.ArchiveFilter{CreatedTo: at(time.Hour)}, []int64{c1.ID}},
		{"created range", kanban.ArchiveFilter{CreatedFrom: at(time.Hour), CreatedTo: at(2 * time.Hour)}, []int64{c2.ID}},
		{"created range in another zone", kanban.ArchiveFilter{CreatedFrom: inZone(time.Hour), CreatedTo: inZone(2 * time.Hour)}, []int64{c2.ID}},
		{"created to one second later", kanban.ArchiveFilter{CreatedTo: at(time.Hour + time.Second)}, []int64{c1.ID, c2.ID}},
		{"archived from", kanban.ArchiveFilter{ArchivedFrom: ptr(a1.Add(time.Hour))}, []int64{c1.ID, c2.ID}},
		{"archived to is exclusive", kanban.ArchiveFilter{ArchivedTo: ptr(a1.Add(time.Hour))}, []int64{c3.ID}},
		{"archived range", kanban.ArchiveFilter{ArchivedFrom: ptr(a1.Add(time.Hour)), ArchivedTo: ptr(a1.Add(2 * time.Hour))}, []int64{c1.ID}},
		{"empty range", kanban.ArchiveFilter{ArchivedFrom: ptr(a1), ArchivedTo: ptr(a1)}, nil},
		{"both ranges", kanban.ArchiveFilter{CreatedTo: at(2 * time.Hour), ArchivedFrom: ptr(a1.Add(2 * time.Hour))}, []int64{c2.ID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantFound(t, e.s, c.f, c.want...) })
	}
}

// pagesOf reads all pages of f and returns the ids in page order. It fails on a repeated id.
func pagesOf(t *testing.T, s *kanban.Service, f kanban.ArchiveFilter, between func(page int)) []int64 {
	t.Helper()
	var all []int64
	seen := map[int64]bool{}
	for page := 0; ; page++ {
		if page > 100 {
			t.Fatal("more than 100 pages")
		}
		p := mustSearch(t, s, f)
		for _, id := range pageIDs(p) {
			if seen[id] {
				t.Fatalf("page %d repeats %s", page, kanban.TaskKey(id))
			}
			seen[id] = true
		}
		all = append(all, pageIDs(p)...)
		if p.NextCursor == "" {
			return all
		}
		if len(p.Tasks) == 0 {
			t.Fatalf("page %d is empty and has next_cursor %q", page, p.NextCursor)
		}
		f.Cursor = p.NextCursor
		if between != nil {
			between(page)
		}
	}
}

// pagingEnv archives 120 tasks: the first 60 at one time, then the last 60 at a later time.
// It returns the env and the ids in search order: archived_at DESC, id DESC.
func pagingEnv(t *testing.T) (arcEnv, []int64) {
	t.Helper()
	e := newArcEnv(t)
	ids := taskIDs(mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"paged"}, 120)...))
	mustArchive(t, e.s, ids[:60]...)
	e.clk.Advance(time.Second)
	mustArchive(t, e.s, ids[60:]...)
	want := slices.Clone(ids)
	slices.Reverse(want)
	return e, want
}

// 4 and 5.3: keyset paging shows each row once, also with equal archived_at.
func TestSearchPaging(t *testing.T) {
	e, want := pagingEnv(t)
	f := kanban.ArchiveFilter{Limit: 50}
	p1 := mustSearch(t, e.s, f)
	wantIDs(t, "page 1", pageIDs(p1), want[:50])
	if p1.Total != 120 || p1.NextCursor == "" {
		t.Fatalf("page 1 total %d, next_cursor %q, want 120 and a cursor", p1.Total, p1.NextCursor)
	}
	f.Cursor = p1.NextCursor
	p2 := mustSearch(t, e.s, f)
	wantIDs(t, "page 2", pageIDs(p2), want[50:100])
	f.Cursor = p2.NextCursor
	p3 := mustSearch(t, e.s, f)
	wantIDs(t, "page 3", pageIDs(p3), want[100:])
	if p2.Total != 120 || p3.Total != 120 || p2.NextCursor == "" || p3.NextCursor != "" {
		t.Fatalf("totals %d, %d, cursors %q, %q, want 120, 120, a cursor and none", p2.Total, p3.Total, p2.NextCursor, p3.NextCursor)
	}
	wantIDs(t, "all pages", pagesOf(t, e.s, kanban.ArchiveFilter{Limit: 50}, nil), want)
	// A page size that ends inside a group of equal archived_at.
	wantIDs(t, "pages of 7", pagesOf(t, e.s, kanban.ArchiveFilter{Limit: 7}, nil), want)
	// The cursor and a query work together.
	wantIDs(t, "pages with a query", pagesOf(t, e.s, kanban.ArchiveFilter{Limit: 50, Query: "paged"}, nil), want)
}

// 4: a restore or a delete between pages does not skip or repeat a row.
func TestSearchPagingWithChanges(t *testing.T) {
	e, want := pagingEnv(t)
	gone := []int64{want[55], want[60]}
	got := pagesOf(t, e.s, kanban.ArchiveFilter{Limit: 50}, func(page int) {
		if page != 0 {
			return
		}
		mustRestore(t, e.s, want[10], want[55])
		res, err := e.s.DeleteArchived(t.Context(), []int64{want[5], want[60]})
		if err != nil {
			t.Fatal(err)
		}
		wantBulk(t, "DeleteArchived", res, keysOf(want[5], want[60]))
		if p := mustSearch(t, e.s, kanban.ArchiveFilter{}); p.Total != 116 {
			t.Fatalf("total after the changes = %d, want 116", p.Total)
		}
	})
	var rest []int64
	for _, id := range want {
		if !slices.Contains(gone, id) {
			rest = append(rest, id)
		}
	}
	wantIDs(t, "pages with a restore and a delete between them", got, rest)
}

func TestSearchLimitAndCursor(t *testing.T) {
	e := newArcEnv(t)
	ids := taskIDs(mustCreateTitles(t, e.s, kanban.Todo, slices.Repeat([]string{"x"}, 210)...))
	mustArchive(t, e.s, ids...)
	for _, c := range []struct{ limit, want int }{{0, kanban.DefaultArchivePage}, {7, 7}, {kanban.MaxArchivePage, 200}} {
		p := mustSearch(t, e.s, kanban.ArchiveFilter{Limit: c.limit})
		if len(p.Tasks) != c.want || p.Total != 210 || p.NextCursor == "" {
			t.Fatalf("limit %d: %d rows, total %d, next_cursor %q, want %d rows, 210 and a cursor", c.limit, len(p.Tasks), p.Total, p.NextCursor, c.want)
		}
	}
	if kanban.DefaultArchivePage != 50 || kanban.MaxArchivePage != 200 {
		t.Fatalf("DefaultArchivePage, MaxArchivePage = %d, %d, want 50, 200", kanban.DefaultArchivePage, kanban.MaxArchivePage)
	}
	// 12.48: a limit out of range is invalid.
	for _, limit := range []int{-1, kanban.MaxArchivePage + 1} {
		_, err := e.s.SearchArchive(t.Context(), kanban.ArchiveFilter{Limit: limit})
		wantInvalidField(t, err, "limit")
	}
	for _, cur := range []string{"junk", "x,1", stampOf(t0) + ",abc", stampOf(t0), "," + "12", stampOf(t0) + ",12,3"} {
		_, err := e.s.SearchArchive(t.Context(), kanban.ArchiveFilter{Cursor: cur})
		wantInvalidField(t, err, "cursor")
	}
}

// 5.3: match is the first hit outside the title, in the order description, comments, checklist items, link labels.
func TestSearchMatch(t *testing.T) {
	e := newArcEnv(t)
	desc := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "one", Description: "Intro line. The Quokka jumps."})
	comment := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "two"})
	mustComment(t, e.s, comment.ID, kanban.CommentInput{Body: "We saw a Wombat today"})
	item := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "three", Checklists: []kanban.ChecklistInput{
		{Title: "Steps", Items: []kanban.ItemInput{{Text: "feed the narwhal"}}},
	}})
	link := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "four", Links: []string{"TAPIR-77"}})
	title := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Kiwi title", Description: "kiwi too"})
	both := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "six", Description: "an axolotl here"})
	mustComment(t, e.s, both.ID, kanban.CommentInput{Body: "axolotl in a comment"})
	long := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "seven",
		Description: strings.Repeat("filler ", 100) + "Pangolin" + strings.Repeat(" tail", 100)})
	mustArchive(t, e.s, desc.ID, comment.ID, item.ID, link.ID, title.ID, both.ID, long.ID)

	cases := []struct {
		query, field, hit, text string
		id                      int64
	}{
		{"quokka", "description", "Quokka", "Intro line. The Quokka jumps.", desc.ID},
		{"wombat", "comment", "Wombat", "We saw a Wombat today", comment.ID},
		{"narwhal", "checklist", "narwhal", "feed the narwhal", item.ID},
		{"tapir", "link", "TAPIR", "TAPIR-77", link.ID},
		{"axolotl", "description", "axolotl", "an axolotl here", both.ID},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			p := mustSearch(t, e.s, kanban.ArchiveFilter{Query: c.query})
			wantIDs(t, "ids", pageIDs(p), []int64{c.id})
			m := p.Tasks[0].Match
			if m == nil || m.Field != c.field || !strings.EqualFold(m.Hit, c.hit) || m.Before+m.Hit+m.After != c.text {
				t.Fatalf("match = %+v, want field %s, hit %q in %q", m, c.field, c.hit, c.text)
			}
		})
	}

	p := mustSearch(t, e.s, kanban.ArchiveFilter{Query: "kiwi"})
	wantIDs(t, "kiwi ids", pageIDs(p), []int64{title.ID})
	if m := p.Tasks[0].Match; m != nil {
		t.Fatalf("match of a title hit = %+v, want nil", m)
	}
	p = mustSearch(t, e.s, kanban.ArchiveFilter{Query: "pangolin"})
	m := p.Tasks[0].Match
	if m == nil || m.Hit != "Pangolin" || utf8.RuneCountInString(m.Before+m.Hit+m.After) > 160 ||
		!strings.HasSuffix(m.Before, "filler ") || !strings.HasPrefix(m.After, " tail") {
		t.Fatalf("match in a long description = %+v, want the hit with at most 160 characters around it", m)
	}
	for _, r := range mustSearch(t, e.s, kanban.ArchiveFilter{}).Tasks {
		if r.Match != nil {
			t.Fatalf("%s match with no query = %+v, want nil", r.Key, r.Match)
		}
	}
}

var summaryKeys = []string{
	"id", "key", "title", "status", "assignee", "assignee_name", "project", "labels", "comment_count", "attachment_count",
	"created_at", "completed_at", "archived_at", "on_board", "match",
}

// jsonKeys returns the sorted keys of the JSON object of v.
func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("JSON of %T is not an object: %s", v, b)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func wantJSONKeys(t *testing.T, v any, want []string) {
	t.Helper()
	w := slices.Sorted(slices.Values(want))
	if got := jsonKeys(t, v); !slices.Equal(got, w) {
		t.Fatalf("JSON keys of %T = %v, want %v", v, got, w)
	}
}

func TestArchivedSummaryFields(t *testing.T) {
	e := newArcEnv(t)
	rich := seedRich(t, e.s, e.clk)
	bare := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bare", Status: kanban.Backlog})
	e.clk.Advance(time.Hour)
	archivedAt := e.clk.Now()
	mustArchive(t, e.s, rich.task.ID, bare.ID)

	p := mustSearch(t, e.s, kanban.ArchiveFilter{})
	r := summaryOf(t, p, rich.task.ID)
	wantJSONKeys(t, r, summaryKeys)
	wantLabels := []kanban.ArchivedLabel{{Name: "bug", Color: "#f2994a"}, {Name: "ünï", Color: "#bb87fc"}}
	if r.Key != rich.task.Key || r.Title != rich.task.Title || r.Status != kanban.Done || r.Assignee != kanban.AuthorAgent ||
		r.AssigneeName != worker || r.CommentCount != 3 || r.AttachmentCount != 3 || !slices.Equal(r.Labels, wantLabels) ||
		!r.CreatedAt.Equal(rich.task.CreatedAt) || r.CompletedAt == nil || !r.CompletedAt.Equal(*rich.task.CompletedAt) ||
		!r.ArchivedAt.Equal(archivedAt) || r.OnBoard || r.Match != nil {
		t.Fatalf("summary = %+v", r)
	}
	if r.Project == nil || r.Project.ID != rich.task.Project.ID || r.Project.Name != "Kanban" || r.Project.Color != "#eb5757" {
		t.Fatalf("summary project = %+v", r.Project)
	}
	b := summaryOf(t, p, bare.ID)
	if b.Project != nil || b.Labels == nil || len(b.Labels) != 0 || b.CompletedAt != nil || b.Status != kanban.Backlog {
		t.Fatalf("bare summary = %+v", b)
	}
}

// archivedTaskKeys are the JSON keys of an ArchivedTask.
var archivedTaskKeys = []string{
	"id", "key", "title", "description", "status", "assignee", "assignee_name", "position", "project", "role", "labels", "links",
	"checklist_progress", "comment_count", "created_at", "updated_at", "completed_at", "checklists", "comments",
	"archived_at", "on_board", "attachments",
}

func mustArchivedTask(t *testing.T, s *kanban.Service, id int64) kanban.ArchivedTask {
	t.Helper()
	at, err := s.GetArchivedTask(t.Context(), id)
	if err != nil {
		t.Fatalf("GetArchivedTask(%d): %v", id, err)
	}
	return at
}

// asLive returns the task of at with its archived labels as live labels, so contentOf can compare it.
func asLive(at kanban.ArchivedTask) kanban.Task {
	task := at.Task
	task.Labels = make([]kanban.Label, len(at.Labels))
	for i, l := range at.Labels {
		task.Labels[i] = kanban.Label{Name: l.Name, Color: l.Color}
	}
	return task
}

func TestGetArchivedTask(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	rich := seedRich(t, e.s, e.clk)
	bare := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bare"})
	live := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "live"})
	e.clk.Advance(time.Hour)
	archivedAt := e.clk.Now()
	mustArchive(t, e.s, rich.task.ID, bare.ID)

	got := mustArchivedTask(t, e.s, rich.task.ID)
	wantJSONKeys(t, got, archivedTaskKeys)
	if g, w := contentOf(asLive(got)), contentOf(rich.task); g != w {
		t.Fatalf("archived content:\n%s\nwant:\n%s", g, w)
	}
	if got.Labels[0].Name != "bug" || got.Labels[1].Name != "ünï" || got.Labels[1].Color != "#bb87fc" {
		t.Fatalf("labels = %+v, want sorted by name with colors", got.Labels)
	}
	if !got.UpdatedAt.Equal(rich.task.UpdatedAt) || !got.ArchivedAt.Equal(archivedAt) || got.OnBoard ||
		got.Position != 0 || got.ProjectContext != nil {
		t.Fatalf("archived task = %+v", got)
	}
	if got.Project == nil || got.Project.ID != rich.task.Project.ID || got.Project.Name != "Kanban" {
		t.Fatalf("project = %+v", got.Project)
	}
	if len(got.Attachments) != len(rich.atts) {
		t.Fatalf("attachments = %+v, want %d", got.Attachments, len(rich.atts))
	}
	for i, a := range rich.atts {
		g := got.Attachments[i]
		if g.ID != a.ID || g.TaskID != a.TaskID || g.Name != a.Name || g.ContentType != a.ContentType || g.Size != a.Size ||
			g.URL != fmt.Sprintf("/api/attachments/%d", a.ID) || !g.CreatedAt.Equal(a.CreatedAt) {
			t.Fatalf("attachment %d = %+v, want %+v", i, g, a)
		}
	}
	// One labels key with archived labels, and no live label ids.
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Labels []map[string]any `json:"labels"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, l := range raw.Labels {
		if len(l) != 2 || l["name"] == nil || l["color"] == nil {
			t.Fatalf("JSON label = %v, want only name and color", l)
		}
	}

	empty := mustArchivedTask(t, e.s, bare.ID)
	if empty.Labels == nil || empty.Attachments == nil || empty.Checklists == nil || empty.Comments == nil || empty.Links == nil {
		t.Fatalf("archived task with no content = %+v, want non-nil slices", empty)
	}

	for _, id := range []int64{live.ID, 9999} {
		_, err := e.s.GetArchivedTask(ctx, id)
		wantCode(t, err, kanban.CodeNotFound)
	}
}

// The read methods run for any actor.
func TestArchiveReadsAsAgent(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Status: kanban.Done})
	mustCreate(t, e.s, kanban.CreateTaskInput{Title: "y", Status: kanban.Done})
	mustArchive(t, e.s, task.ID)
	agent := kanban.WithActor(t.Context(), kanban.AgentActor(worker))
	if p, err := e.s.SearchArchive(agent, kanban.ArchiveFilter{}); err != nil || p.Total != 1 {
		t.Fatalf("SearchArchive as agent = %+v, %v", p, err)
	}
	if _, err := e.s.GetArchivedTask(agent, task.ID); err != nil {
		t.Fatalf("GetArchivedTask as agent: %v", err)
	}
	if p, err := e.s.ArchivePreview(agent, kanban.ArchivePreviewInput{Status: kanban.Done}); err != nil || p.Count != 1 {
		t.Fatalf("ArchivePreview as agent = %+v, %v, want count 1", p, err)
	}
}

// 5.4: a row in both files with a newer archive copy has on_board true.
func TestSearchOnBoard(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "X", Description: "old text"})
	other := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "Y"})
	e.clk.Advance(time.Hour)
	task = mustUpdate(t, e.s, task.ID, kanban.UpdateTaskInput{Description: ptr("newer text")})
	e.clk.Advance(time.Hour)
	mustArchive(t, e.s, task.ID, other.ID)
	insertLiveCopy(t, e.s, task, "old text", task.UpdatedAt.Add(-time.Hour))

	p := mustSearch(t, e.s, kanban.ArchiveFilter{})
	if !summaryOf(t, p, task.ID).OnBoard || summaryOf(t, p, other.ID).OnBoard {
		t.Fatalf("on_board = %v, %v, want true for the conflict row only", summaryOf(t, p, task.ID).OnBoard, summaryOf(t, p, other.ID).OnBoard)
	}
	if got := mustArchivedTask(t, e.s, task.ID); !got.OnBoard || got.Description != "newer text" {
		t.Fatalf("GetArchivedTask on_board %v, description %q, want true and the archive copy", got.OnBoard, got.Description)
	}
}

// R5 and 6.6: the reads fail with unavailable in a bad state, and the file does not change.
func TestArchiveReadsInDamagedState(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Status: kanban.Done})
	garbage := bytes.Repeat([]byte("not a database "), 600)
	if err := os.MkdirAll(filepath.Dir(arcFile(e.path)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arcFile(e.path), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := e.s.SearchArchive(t.Context(), kanban.ArchiveFilter{Query: "x"})
	wantUnavailable(t, err, "kanban archive recover")
	_, err = e.s.GetArchivedTask(t.Context(), task.ID)
	wantUnavailable(t, err, "kanban archive recover")
	// The preview reads only the live file.
	if p := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Done}); p.Count != 1 {
		t.Fatalf("preview count = %d, want 1", p.Count)
	}
	if got := readFile(t, arcFile(e.path)); !bytes.Equal(got, garbage) {
		t.Fatal("the bytes of the damaged archive.db changed")
	}
}

func mustPreview(t *testing.T, s *kanban.Service, in kanban.ArchivePreviewInput) kanban.ArchivePreview {
	t.Helper()
	p, err := s.ArchivePreview(t.Context(), in)
	if err != nil {
		t.Fatalf("ArchivePreview(%+v): %v", in, err)
	}
	if p.IDs == nil {
		t.Fatalf("ArchivePreview(%+v) ids = nil, want a non-nil slice", in)
	}
	if p.Status != in.Status || p.Truncated != (p.Count > len(p.IDs)) || len(p.IDs) > kanban.MaxBulkIDs {
		t.Fatalf("ArchivePreview(%+v) = status %s, count %d, %d ids, truncated %v", in, p.Status, p.Count, len(p.IDs), p.Truncated)
	}
	return p
}

// previewBoard makes Done and Backlog tasks with each project, label set and assignee, and tasks in
// other columns. The clock advances one minute per task, so the oldest task has the lowest id.
func previewBoard(t *testing.T) arcEnv {
	t.Helper()
	e := newArcEnv(t)
	mustProject(t, e.s, "Alpha")
	mustProject(t, e.s, "Beta")
	mustLabel(t, e.s, "bug")
	mustLabel(t, e.s, "ui")
	assignments := []assignment{toUser, toAgent, toWorker}
	i := 0
	for _, st := range []kanban.Status{kanban.Done, kanban.Backlog} {
		for _, project := range []string{"Alpha", "Beta", ""} {
			for _, labels := range [][]string{nil, {"bug"}, {"bug", "ui"}} {
				for _, a := range assignments {
					title := "task"
					if i%2 == 0 {
						title = "postgres task"
					}
					i++
					task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: title, Status: st, Project: project, Labels: labels})
					mustUpdate(t, e.s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(a.assignee), AssigneeName: ptr(a.name)})
					e.clk.Advance(time.Minute)
				}
			}
		}
	}
	// Tasks in other columns match every filter, so a leak into the preview shows.
	for _, st := range []kanban.Status{kanban.Todo, kanban.InReview} {
		task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "postgres task", Status: st, Project: "Alpha", Labels: []string{"bug", "ui"}})
		mustUpdate(t, e.s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)})
		e.clk.Advance(time.Minute)
	}
	return e
}

func liveIDs(t *testing.T, s *kanban.Service) []int64 {
	t.Helper()
	return slices.Sorted(slices.Values(taskIDs(mustList(t, s, kanban.TaskFilter{View: "all"}))))
}

// 4 and 12: the preview follows the board filters, and the confirm archives exactly the counted tasks.
func TestPreviewFollowsBoardFilters(t *testing.T) {
	filters := []struct {
		name string
		f    func(s *kanban.Service, st kanban.Status) kanban.TaskFilter
	}{
		{"no filter", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{} }},
		{"project name", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{Project: "Alpha"} }},
		{"project id", func(s *kanban.Service, _ kanban.Status) kanban.TaskFilter {
			p, err := s.FindProject(t.Context(), "Beta")
			if err != nil {
				t.Fatal(err)
			}
			return kanban.TaskFilter{Project: strconv.FormatInt(p.ID, 10)}
		}},
		{"no project", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{Project: "none"} }},
		{"label", func(*kanban.Service, kanban.Status) kanban.TaskFilter {
			return kanban.TaskFilter{Labels: []string{"bug"}}
		}},
		{"two labels", func(*kanban.Service, kanban.Status) kanban.TaskFilter {
			return kanban.TaskFilter{Labels: []string{"bug", "ui"}}
		}},
		{"assignee agent", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{Assignee: "agent"} }},
		{"assignee user", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{Assignee: "user"} }},
		{"assignee name", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{AssigneeName: worker} }},
		{"assignee name none", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{AssigneeName: "none"} }},
		{"query", func(*kanban.Service, kanban.Status) kanban.TaskFilter { return kanban.TaskFilter{Query: "postgres"} }},
		{"query key", func(s *kanban.Service, st kanban.Status) kanban.TaskFilter {
			return kanban.TaskFilter{Query: column(t, s, st)[3].Key}
		}},
		{"all filters", func(*kanban.Service, kanban.Status) kanban.TaskFilter {
			return kanban.TaskFilter{Project: "Alpha", Labels: []string{"bug"}, Assignee: "agent", Query: "postgres"}
		}},
		{"view and status are ignored", func(*kanban.Service, kanban.Status) kanban.TaskFilter {
			return kanban.TaskFilter{View: "backlog", Status: []kanban.Status{kanban.Todo}, Project: "Alpha"}
		}},
	}
	for _, st := range []kanban.Status{kanban.Done, kanban.Backlog} {
		for _, c := range filters {
			t.Run(string(st)+" "+c.name, func(t *testing.T) {
				e := previewBoard(t)
				f := c.f(e.s, st)
				board := f
				board.View, board.Status = "all", []kanban.Status{st}
				want := slices.Sorted(slices.Values(taskIDs(mustList(t, e.s, board))))
				if len(want) == 0 {
					t.Fatalf("precondition: filter %+v matches no %s task", f, st)
				}
				p := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: st, Filter: f})
				if p.Count != len(want) || p.Truncated {
					t.Fatalf("preview count %d, truncated %v, want %d, false", p.Count, p.Truncated, len(want))
				}
				wantIDs(t, "preview ids", p.IDs, want)

				before := liveIDs(t, e.s)
				res, err := e.s.ArchiveTasks(t.Context(), p.IDs)
				if err != nil {
					t.Fatal(err)
				}
				wantBulk(t, "ArchiveTasks", res, keysOf(p.IDs...))
				if left := mustList(t, e.s, board); len(left) != 0 {
					t.Fatalf("tasks left after the confirm = %v", taskIDs(left))
				}
				var rest []int64
				for _, id := range before {
					if !slices.Contains(p.IDs, id) {
						rest = append(rest, id)
					}
				}
				wantIDs(t, "live ids after the confirm", liveIDs(t, e.s), rest)
				if after := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: st, Filter: f}); after.Count != 0 || len(after.IDs) != 0 {
					t.Fatalf("preview after the confirm = %+v, want count 0", after)
				}
			})
		}
	}
}

// 4 and 6.8: older_than_days uses completed_at for Done and updated_at for Backlog.
// A task exactly at the limit is not older, as in AutoArchive.
func TestPreviewAgeLimit(t *testing.T) {
	e := newArcEnv(t)
	d1 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "d1", Status: kanban.Done})
	b1 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b1", Status: kanban.Backlog})
	dEdited := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "d edited", Status: kanban.Done})
	bEdited := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b edited", Status: kanban.Backlog})
	e.clk.Advance(time.Second)
	d2 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "d2", Status: kanban.Done})
	b2 := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b2", Status: kanban.Backlog})
	e.clk.Advance(13 * day)
	mustUpdate(t, e.s, dEdited.ID, kanban.UpdateTaskInput{Title: ptr("d edited later")})
	mustUpdate(t, e.s, bEdited.ID, kanban.UpdateTaskInput{Title: ptr("b edited later")})
	// Now is t0 + 14 days + 1 second. The limit of 14 days is t0 + 1 second.
	e.clk.Advance(day)

	older := func(st kanban.Status, days int) kanban.ArchivePreview {
		return mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: st, OlderThanDays: days})
	}
	wantIDs(t, "done older than 14 days", older(kanban.Done, 14).IDs, []int64{d1.ID, dEdited.ID})
	wantIDs(t, "backlog older than 14 days", older(kanban.Backlog, 14).IDs, []int64{b1.ID})
	wantIDs(t, "done with no age limit", older(kanban.Done, 0).IDs, []int64{d1.ID, dEdited.ID, d2.ID})
	// bEdited changed exactly 1 day ago.
	wantIDs(t, "backlog older than 1 day", older(kanban.Backlog, 1).IDs, []int64{b1.ID, b2.ID})
	wantIDs(t, "done older than 15 days", older(kanban.Done, 15).IDs, []int64{})

	// The confirm archives what the preview counted.
	p := older(kanban.Done, 14)
	mustArchive(t, e.s, p.IDs...)
	wantIDs(t, "done left", taskIDs(column(t, e.s, kanban.Done)), []int64{d2.ID})

	e.clk.Advance(time.Second)
	wantIDs(t, "done older than 14 days one second later", older(kanban.Done, 14).IDs, []int64{d2.ID})
	wantIDs(t, "backlog older than 14 days one second later", older(kanban.Backlog, 14).IDs, []int64{b1.ID, b2.ID})
	if p := older(kanban.Done, kanban.AutoArchiveDaysMax); p.Count != 0 {
		t.Fatalf("preview with the highest age limit = %+v", p)
	}
}

func TestPreviewOrderAndStats(t *testing.T) {
	e := newArcEnv(t)
	mustProject(t, e.s, "Alpha")
	mustProject(t, e.s, "Beta")
	late := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "late", Project: "Alpha"})
	mustComment(t, e.s, late.ID, kanban.CommentInput{Body: "c"})
	th := mustComment(t, e.s, late.ID, kanban.CommentInput{Body: "d"}).Comments[1]
	mustComment(t, e.s, late.ID, kanban.CommentInput{Body: "reply", ParentID: th.ID})
	e.clk.Advance(time.Minute)
	early := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "early", Status: kanban.Done, Project: "Beta"})
	mustAttach(t, e.s, early.ID, "a.txt", []byte("a"))
	e.clk.Advance(time.Minute)
	bare := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bare", Status: kanban.Done})
	mustAttach(t, e.s, bare.ID, "b.txt", []byte("b"))
	mustAttach(t, e.s, bare.ID, "c.txt", []byte("c"))
	e.clk.Advance(time.Minute)
	from := early.CompletedAt
	mustMove(t, e.s, late.ID, kanban.MoveInput{Status: kanban.Done})
	to := e.clk.Now()

	p := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Done})
	wantJSONKeys(t, p, []string{"status", "count", "ids", "truncated", "from", "to", "projects", "comments", "attachments"})
	wantIDs(t, "done ids, oldest completed first", p.IDs, []int64{early.ID, bare.ID, late.ID})
	if p.Count != 3 || p.Projects != 2 || p.Comments != 3 || p.Attachments != 3 || p.From == nil || !p.From.Equal(*from) ||
		p.To == nil || !p.To.Equal(to) {
		t.Fatalf("preview = %+v, want count 3, projects 2, comments 3, attachments 3, from %v, to %v", p, from, to)
	}
	f := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Done, Filter: kanban.TaskFilter{Project: "Alpha"}})
	if f.Count != 1 || f.Projects != 1 || f.Comments != 3 || f.Attachments != 0 || !f.From.Equal(to) || !f.To.Equal(to) {
		t.Fatalf("preview of Alpha = %+v", f)
	}

	// Backlog sorts by updated_at.
	x := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Status: kanban.Backlog})
	e.clk.Advance(time.Minute)
	y := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "y", Status: kanban.Backlog})
	e.clk.Advance(time.Minute)
	mustUpdate(t, e.s, x.ID, kanban.UpdateTaskInput{Description: ptr("later")})
	b := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Backlog})
	wantIDs(t, "backlog ids, oldest change first", b.IDs, []int64{y.ID, x.ID})
	if b.Projects != 0 || !b.From.Equal(y.UpdatedAt) || !b.To.Equal(e.clk.Now()) {
		t.Fatalf("backlog preview = %+v", b)
	}

	// No match: count 0, empty ids, no range.
	n := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Backlog, Filter: kanban.TaskFilter{Query: "nothing matches"}})
	if n.Count != 0 || len(n.IDs) != 0 || n.From != nil || n.To != nil || n.Truncated || n.Projects != 0 {
		t.Fatalf("empty preview = %+v", n)
	}
	// The preview opens no archive.
	if fileExists(t, arcFile(e.path)) {
		t.Fatal("ArchivePreview made archive.db")
	}
}

func TestPreviewValidation(t *testing.T) {
	e := newArcEnv(t)
	for _, st := range []kanban.Status{"", kanban.Todo, kanban.InProgress, "nope"} {
		_, err := e.s.ArchivePreview(t.Context(), kanban.ArchivePreviewInput{Status: st})
		wantInvalidField(t, err, "status")
	}
	for _, d := range []int{-1, kanban.AutoArchiveDaysMax + 1} {
		_, err := e.s.ArchivePreview(t.Context(), kanban.ArchivePreviewInput{Status: kanban.Done, OlderThanDays: d})
		wantInvalidField(t, err, "older_than_days")
	}
	mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Backlog, OlderThanDays: kanban.AutoArchiveDaysMax})
	_, err := e.s.ArchivePreview(t.Context(), kanban.ArchivePreviewInput{Status: kanban.Done, Filter: kanban.TaskFilter{Project: "nope"}})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = e.s.ArchivePreview(t.Context(), kanban.ArchivePreviewInput{Status: kanban.Done, Filter: kanban.TaskFilter{Assignee: "bot"}})
	wantInvalidField(t, err, "assignee")
}

// 6.8: more than MaxBulkIDs matches give the oldest MaxBulkIDs ids and truncated.
func TestPreviewTruncated(t *testing.T) {
	e := newArcEnv(t)
	var ids []int64
	for range 1200 {
		ids = append(ids, mustCreate(t, e.s, kanban.CreateTaskInput{Title: "old", Status: kanban.Backlog}).ID)
		e.clk.Advance(time.Second)
	}
	p := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Backlog})
	if p.Count != 1200 || !p.Truncated || len(p.IDs) != kanban.MaxBulkIDs || !p.From.Equal(t0) || !p.To.Equal(t0.Add(999*time.Second)) {
		t.Fatalf("preview = count %d, truncated %v, %d ids, from %v, to %v", p.Count, p.Truncated, len(p.IDs), p.From, p.To)
	}
	wantIDs(t, "the oldest ids", p.IDs, ids[:kanban.MaxBulkIDs])
	mustArchive(t, e.s, p.IDs...)
	rest := mustPreview(t, e.s, kanban.ArchivePreviewInput{Status: kanban.Backlog})
	if rest.Count != 200 || rest.Truncated {
		t.Fatalf("preview after the confirm = count %d, truncated %v, want 200, false", rest.Count, rest.Truncated)
	}
	wantIDs(t, "the rest", rest.IDs, ids[kanban.MaxBulkIDs:])
}
