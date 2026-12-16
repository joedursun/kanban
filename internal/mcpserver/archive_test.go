package mcpserver_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// This file has the S7 tests of the read-only archive tools (plan section 7).

func archiveIDs(t *testing.T, svc *kanban.Service, ids ...int64) {
	t.Helper()
	res, err := svc.ArchiveTasks(t.Context(), ids)
	if err != nil || len(res.Keys) != len(ids) {
		t.Fatalf("ArchiveTasks(%v) = %+v, %v", ids, res, err)
	}
}

func createTitled(t *testing.T, svc *kanban.Service, title string) kanban.Task {
	t.Helper()
	task, err := svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: title, Status: kanban.Done})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func pageKeys(p kanban.ArchivePage) []string {
	out := []string{}
	for _, s := range p.Tasks {
		out = append(out, s.Key)
	}
	return out
}

// 12.47: a read-only tool runs with the agent actor, so a write in its handler fails like a write of an agent.
func TestReadOnlyToolRunsAsAgent(t *testing.T) {
	svc := newService(t)
	task := createTitled(t, svc, "stays")
	srv := mcpserver.New(svc, testVersion)
	mcpserver.AddReadOnlyTool(srv, "probe", func(ctx context.Context) error {
		_, err := svc.ArchiveTasks(ctx, []int64{task.ID})
		return err
	})
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	if msg := callErr(t, clientConnect(t, clientT), "probe", map[string]any{}); !strings.Contains(msg, "only the user") {
		t.Fatalf("probe error = %q, want the forbidden text", msg)
	}
	if _, err := svc.GetTask(t.Context(), task.ID); err != nil {
		t.Fatalf("GetTask after the probe: %v", err)
	}
}

// 7: no tool archives, restores or deletes. The archive tools are read only and take no actor.
func TestArchiveToolsReadOnly(t *testing.T) {
	_, cs := newSession(t)
	tools := listTools(t, cs)
	var archiveTools []string
	for name, tool := range tools {
		if strings.Contains(name, "archive") || strings.Contains(name, "restore") {
			archiveTools = append(archiveTools, name)
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s: ReadOnlyHint = false, want true", name)
			}
		}
	}
	slices.Sort(archiveTools)
	if want := []string{"get_archived_task", "search_archive"}; !slices.Equal(archiveTools, want) {
		t.Fatalf("tools with archive or restore in the name = %v, want %v", archiveTools, want)
	}
	wantProps := map[string][]string{
		"search_archive":    {"archived_from", "archived_to", "created_from", "created_to", "cursor", "labels", "limit", "project", "query"},
		"get_archived_task": {"task"},
	}
	for name, want := range wantProps {
		props, _ := tools[name].InputSchema.(map[string]any)["properties"].(map[string]any)
		var got []string
		for p := range props {
			got = append(got, p)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s properties = %v, want %v", name, got, want)
		}
		if strings.TrimSpace(tools[name].Description) == "" {
			t.Errorf("%s has no description", name)
		}
	}
	if !strings.HasSuffix(cs.InitializeResult().Instructions, archiveInstructions) {
		t.Fatal("instructions do not end with the archive sentence")
	}
}

// 5.6: get_task on an archived key names get_archived_task.
func TestGetTaskOnArchivedKey(t *testing.T) {
	svc, cs := newSession(t)
	task := createTitled(t, svc, "x")
	archiveIDs(t, svc, task.ID)
	msg := callErr(t, cs, "get_task", map[string]any{"task": task.Key})
	if !strings.Contains(msg, "get_archived_task") || !strings.Contains(msg, task.Key) {
		t.Fatalf("get_task error = %q, want it to name get_archived_task", msg)
	}
	// The write tools on an archived key fail too.
	for tool, args := range map[string]map[string]any{
		"update_task": {"task": task.Key, "title": "y"},
		"move_task":   {"task": task.Key, "status": "todo"},
		"add_comment": {"task": task.Key, "body": "z"},
	} {
		callErr(t, cs, tool, args)
	}
}

func TestGetArchivedTaskTool(t *testing.T) {
	svc, cs := newSession(t)
	ctx := t.Context()
	if _, err := svc.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "First", Description: "keep me", Status: kanban.Done,
		Project: "Kanban", Labels: []string{"backend"}, Links: []string{"PRO-1256"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddComment(ctx, task.ID, kanban.CommentInput{Body: "note"}); err != nil {
		t.Fatal(err)
	}
	live := createTitled(t, svc, "live")
	archiveIDs(t, svc, task.ID)

	for _, ref := range []string{"K-1", "1", "k-1"} {
		at := callAs[kanban.ArchivedTask](t, cs, "get_archived_task", map[string]any{"task": ref})
		if at.Key != "K-1" || at.Description != "keep me" || len(at.Comments) != 1 || len(at.Labels) != 1 ||
			at.Labels[0].Name != "backend" || at.Project == nil || at.Project.Name != "Kanban" || at.Attachments == nil {
			t.Fatalf("get_archived_task %s = %+v", ref, at)
		}
	}
	if msg := callErr(t, cs, "get_archived_task", map[string]any{"task": live.Key}); !strings.Contains(msg, "not found") {
		t.Fatalf("get_archived_task of a live task = %q, want not found", msg)
	}
	callErr(t, cs, "get_archived_task", map[string]any{"task": "K-99"})
	callErr(t, cs, "get_archived_task", map[string]any{"task": "X-1"})
}

// 12.48: a query of more than 500 characters is invalid, and the error names the query argument.
func TestSearchArchiveLongQuery(t *testing.T) {
	_, cs := newSession(t)
	callOK(t, cs, "search_archive", map[string]any{"query": strings.Repeat("x", 500)})
	if msg := callErr(t, cs, "search_archive", map[string]any{"query": strings.Repeat("x", 501)}); !strings.Contains(msg, "query") {
		t.Fatalf("error text = %q, want it to name query", msg)
	}
}

// 7: search_archive pages with next_cursor.
func TestSearchArchiveCursor(t *testing.T) {
	svc, cs := newSession(t)
	var ids []int64
	for range 5 {
		ids = append(ids, createTitled(t, svc, "paged").ID)
	}
	archiveIDs(t, svc, ids...)
	var got []string
	args := map[string]any{"limit": 2, "query": "paged"}
	for page := 0; ; page++ {
		if page > 5 {
			t.Fatal("too many pages")
		}
		p := callAs[kanban.ArchivePage](t, cs, "search_archive", args)
		if p.Total != 5 || len(p.Tasks) > 2 {
			t.Fatalf("page %d = %+v", page, p)
		}
		got = append(got, pageKeys(p)...)
		if p.NextCursor == "" {
			break
		}
		args = map[string]any{"limit": 2, "query": "paged", "cursor": p.NextCursor}
	}
	if want := []string{"K-5", "K-4", "K-3", "K-2", "K-1"}; !slices.Equal(got, want) {
		t.Fatalf("keys over the pages = %v, want %v", got, want)
	}
	callErr(t, cs, "search_archive", map[string]any{"cursor": "junk"})
	// User text is never search syntax.
	for _, q := range []string{`"`, `NEAR(a b)`, `title:x`, `*`, `-x`, `(`} {
		callOK(t, cs, "search_archive", map[string]any{"query": q})
	}
}

// 7: dates are RFC3339 or YYYY-MM-DD as UTC days, and _to is exclusive.
func TestSearchArchiveDates(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 7, 24, 23, 59, 59, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	set := func(tm time.Time) {
		mu.Lock()
		defer mu.Unlock()
		now = tm
	}
	svc := newService(t, kanban.WithClock(clock))
	cs := connect(t, svc)
	a := createTitled(t, svc, "a")
	archiveIDs(t, svc, a.ID)
	set(time.Date(2026, 7, 25, 0, 0, 0, 0, time.UTC))
	b := createTitled(t, svc, "b")
	archiveIDs(t, svc, b.ID)

	cases := []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"created_from": "2026-07-25"}, []string{b.Key}},
		{map[string]any{"created_to": "2026-07-25"}, []string{a.Key}},
		{map[string]any{"archived_from": "2026-07-24", "archived_to": "2026-07-25"}, []string{a.Key}},
		{map[string]any{"archived_from": "2026-07-25T00:00:00Z"}, []string{b.Key}},
		{map[string]any{"archived_to": "2026-07-25T02:00:00+02:00"}, []string{a.Key}},
		{map[string]any{"created_from": "2026-07-26"}, []string{}},
	}
	for _, c := range cases {
		if got := pageKeys(callAs[kanban.ArchivePage](t, cs, "search_archive", c.args)); !slices.Equal(got, c.want) {
			t.Errorf("search_archive %v = %v, want %v", c.args, got, c.want)
		}
	}
	for _, bad := range []string{"yesterday", "07/25/2026", "2026-7-25"} {
		callErr(t, cs, "search_archive", map[string]any{"created_from": bad})
	}
}

// R5: the tools fail with the state message, and the board tools still work.
func TestArchiveToolsInDamagedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	first, err := kanban.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	task := createTitled(t, first, "x")
	archiveIDs(t, first, task.ID)
	first.Close()
	arc := filepath.Join(filepath.Dir(path), "archive", "archive.db")
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(arc + suffix)
	}
	if err := os.WriteFile(arc, bytes.Repeat([]byte("not a database "), 600), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := kanban.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	cs := connect(t, svc)
	for tool, args := range map[string]map[string]any{
		"search_archive":    {},
		"get_archived_task": {"task": task.Key},
	} {
		if msg := callErr(t, cs, tool, args); !strings.Contains(msg, "kanban archive recover") {
			t.Fatalf("%s error = %q, want the recover hint", tool, msg)
		}
	}
	callOK(t, cs, "list_tasks", map[string]any{})
}
