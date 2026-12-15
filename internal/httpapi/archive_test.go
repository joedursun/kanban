package httpapi_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S5 REST tests of the archive and settings routes (plan section 4).

var (
	settingsKeys      = []string{"auto_archive_days"}
	archiveStatusKeys = []string{"state", "message", "path", "copy_path", "copy_at", "checked_at", "tasks", "bytes", "conflicts"}
	previewKeys       = []string{"status", "count", "ids", "truncated", "from", "to", "projects", "comments", "attachments"}
	bulkKeys          = []string{"keys", "skipped"}
	archivePageKeys   = []string{"tasks", "total", "next_cursor"}
	archivedRowKeys   = []string{"id", "key", "title", "status", "assignee", "assignee_name", "project", "labels", "comment_count",
		"attachment_count", "created_at", "completed_at", "archived_at", "on_board", "match"}
	archivedTaskKeys = append(slices.Clone(taskKeys), "checklists", "comments", "archived_at", "on_board", "attachments")
)

// envAt starts a server on the database file at path.
func envAt(t *testing.T, path string) *env {
	t.Helper()
	svc := openService(t, path)
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	return &env{t: t, path: path, svc: svc, api: api, url: ts.URL}
}

// arcFileOf returns the path of archive.db next to the live file at path.
func arcFileOf(path string) string { return filepath.Join(filepath.Dir(path), "archive", "archive.db") }

// rawDB opens a SQLite file with the driver and no service.
func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func mustTask(t *testing.T, svc *kanban.Service, in kanban.CreateTaskInput) kanban.Task {
	t.Helper()
	task, err := svc.CreateTask(t.Context(), in)
	if err != nil {
		t.Fatalf("CreateTask(%+v): %v", in, err)
	}
	return task
}

func mustArchiveIDs(t *testing.T, svc *kanban.Service, ids ...int64) {
	t.Helper()
	res, err := svc.ArchiveTasks(t.Context(), ids)
	if err != nil || len(res.Keys) != len(ids) {
		t.Fatalf("ArchiveTasks(%v) = %+v, %v", ids, res, err)
	}
}

// idsBody returns the body {"ids": [...]}.
func idsBody(ids ...int64) map[string]any {
	if ids == nil {
		ids = []int64{}
	}
	return map[string]any{"ids": ids}
}

// manyIDs returns n ids from start.
func manyIDs(start int64, n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = start + int64(i)
	}
	return out
}

// wantObject checks the keys of an object body and decodes it strictly into T.
func wantObject[T any](t *testing.T, r response, keys []string) T {
	t.Helper()
	wantKeys(t, object(t, r.body), keys...)
	return decodeStrict[T](t, r.body)
}

// wantBulkBody checks a 200 BulkResult body. A skip is "K-12 code".
func wantBulkBody(t *testing.T, r response, keys []string, skips ...string) {
	t.Helper()
	r.want(t, 200)
	res := wantObject[kanban.BulkResult](t, r, bulkKeys)
	if res.Keys == nil || res.Skipped == nil {
		t.Fatalf("bulk body %s has a null list", r.body)
	}
	got := make([]string, len(res.Skipped))
	for i, s := range res.Skipped {
		got[i] = s.Key + " " + s.Code
	}
	if !slices.Equal(res.Keys, keys) || !slices.Equal(got, skips) {
		t.Fatalf("bulk body = %s, want keys %v, skipped %v", r.body, keys, skips)
	}
}

// wantPage checks an ArchivePage body and returns the keys of its rows.
func wantPage(t *testing.T, r response) (kanban.ArchivePage, []string) {
	t.Helper()
	r.want(t, 200)
	m := object(t, r.body)
	wantKeys(t, m, archivePageKeys...)
	rows, ok := m["tasks"].([]any)
	if !ok {
		t.Fatalf("tasks is not an array: %s", r.body)
	}
	for _, row := range rows {
		wantKeys(t, row.(map[string]any), archivedRowKeys...)
	}
	p := decodeStrict[kanban.ArchivePage](t, r.body)
	keys := make([]string, len(p.Tasks))
	for i, s := range p.Tasks {
		keys[i] = s.Key
	}
	return p, keys
}

func wantPageKeys(t *testing.T, r response, want ...string) kanban.ArchivePage {
	t.Helper()
	p, keys := wantPage(t, r)
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(keys, want) || p.Total != len(want) {
		t.Fatalf("page keys %v, total %d, want %v", keys, p.Total, want)
	}
	return p
}

func wantPreview(t *testing.T, r response, ids ...int64) kanban.ArchivePreview {
	t.Helper()
	r.want(t, 200)
	if !bytes.Contains(r.body, []byte(`"ids":[`)) {
		t.Fatalf("preview ids is not an array: %s", r.body)
	}
	p := wantObject[kanban.ArchivePreview](t, r, previewKeys)
	if ids == nil {
		ids = []int64{}
	}
	if !slices.Equal(p.IDs, ids) || p.Count != len(ids) {
		t.Fatalf("preview = %s, want ids %v", r.body, ids)
	}
	return p
}

func wantArchiveState(t *testing.T, e *env, want kanban.ArchiveState) kanban.ArchiveStatus {
	t.Helper()
	r := e.do("GET", "/api/archive/status", nil).want(t, 200)
	st := wantObject[kanban.ArchiveStatus](t, r, archiveStatusKeys)
	if st.State != want {
		t.Fatalf("archive state = %q, want %q: %s", st.State, want, r.body)
	}
	if !bytes.Contains(r.body, []byte(`"conflicts":[`)) {
		t.Fatalf("conflicts is not an array: %s", r.body)
	}
	return st
}

// run runs one step of a test whose steps share state. A failure stops the test.
func run(t *testing.T, name string, fn func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, fn) {
		t.FailNow()
	}
}

func TestSettingsRoutes(t *testing.T) {
	e := newEnv(t)
	get := func() kanban.Settings {
		return wantObject[kanban.Settings](t, e.do("GET", "/api/settings", nil).want(t, 200), settingsKeys)
	}
	if s := get(); s.AutoArchiveDays != kanban.DefaultAutoArchiveDays {
		t.Fatalf("settings = %+v, want 14", s)
	}
	for _, days := range []int{30, 0, kanban.AutoArchiveDaysMax} {
		r := e.do("PATCH", "/api/settings", map[string]any{"auto_archive_days": days}).want(t, 200)
		if s := wantObject[kanban.Settings](t, r, settingsKeys); s.AutoArchiveDays != days {
			t.Fatalf("PATCH %d = %+v", days, s)
		}
	}
	if s := wantObject[kanban.Settings](t, e.do("PATCH", "/api/settings", map[string]any{}).want(t, 200), settingsKeys); s.AutoArchiveDays != kanban.AutoArchiveDaysMax {
		t.Fatalf("PATCH {} = %+v, want the value kept", s)
	}
	for _, days := range []int{-1, kanban.AutoArchiveDaysMax + 1} {
		wantInvalidField(t, e.do("PATCH", "/api/settings", map[string]any{"auto_archive_days": days}), "auto_archive_days")
	}
	wantError(t, e.do("PATCH", "/api/settings", map[string]any{"auto_archive_days": "7"}), 400, kanban.CodeInvalid)
	wantError(t, e.do("PATCH", "/api/settings", map[string]any{"days": 7}), 400, kanban.CodeInvalid)
	wantError(t, e.do("PATCH", "/api/settings", `{"auto_archive_days": 7}`), 400, kanban.CodeInvalid)
	if s := get(); s.AutoArchiveDays != kanban.AutoArchiveDaysMax {
		t.Fatalf("settings after bad requests = %+v", s)
	}
}

func TestMetaArchiveLimits(t *testing.T) {
	e := newEnv(t)
	limits, ok := object(t, e.do("GET", "/api/meta", nil).want(t, 200).body)["limits"].(map[string]any)
	if !ok {
		t.Fatal("meta has no limits object")
	}
	if limits["bulk_ids"] != float64(1000) || limits["archive_page"] != float64(200) {
		t.Fatalf("limits = %v, want bulk_ids 1000 and archive_page 200", limits)
	}
}

// TestArchiveRoutes walks each archive route of section 4 in order. The steps share state.
func TestArchiveRoutes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.svc.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban"}); err != nil {
		t.Fatal(err)
	}
	k1 := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "First", Description: "keep me", Status: kanban.Done, Project: "Kanban",
		Labels: []string{"backend"}, Links: []string{"PRO-1256"},
		Checklists: []kanban.ChecklistInput{{Title: "Rollout", Items: []kanban.ItemInput{{Text: "one"}}}}})
	if _, err := e.svc.AddComment(ctx, k1.ID, kanban.CommentInput{Body: "note"}); err != nil {
		t.Fatal(err)
	}
	att, err := e.svc.AddAttachment(ctx, k1.ID, "shot.png", pngData)
	if err != nil {
		t.Fatal(err)
	}
	k2 := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "Second", Status: kanban.Done})
	k3 := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "Third", Status: kanban.Backlog})
	k4 := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "Fourth"})
	liveAtt := e.do("GET", att.URL, nil).want(t, 200)

	run(t, "status none", func(t *testing.T) {
		st := wantArchiveState(t, e, kanban.ArchiveNone)
		if st.Message != "" || st.Tasks != 0 {
			t.Fatalf("status = %+v", st)
		}
	})
	run(t, "preview", func(t *testing.T) {
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done", nil), k1.ID, k2.ID)
		wantPreview(t, e.do("GET", "/api/archive/preview?status=backlog", nil), k3.ID)
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&project=Kanban", nil), k1.ID)
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&label=backend", nil), k1.ID)
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&q=Second", nil), k2.ID)
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&assignee=agent", nil))
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&assignee_name=none", nil))
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&older_than_days=1", nil))
		wantPreview(t, e.do("GET", "/api/archive/preview?status=done&older_than_days=0", nil), k1.ID, k2.ID)
		p := wantPreview(t, e.do("GET", "/api/archive/preview?status=done&project=Kanban", nil), k1.ID)
		if p.Comments != 1 || p.Attachments != 1 || p.Projects != 1 || p.Status != kanban.Done {
			t.Fatalf("preview stats = %+v", p)
		}
		for _, q := range []string{"", "?status=todo", "?status=", "?older_than_days=1"} {
			wantInvalidField(t, e.do("GET", "/api/archive/preview"+q, nil), "status")
		}
		for _, v := range []string{"-1", "3651", "x", "1.5"} {
			wantInvalidField(t, e.do("GET", "/api/archive/preview?status=done&older_than_days="+v, nil), "older_than_days")
		}
		wantError(t, e.do("GET", "/api/archive/preview?status=done&project=nope", nil), 404, kanban.CodeNotFound)
	})
	run(t, "archive", func(t *testing.T) {
		wantInvalidField(t, e.do("POST", "/api/archive", idsBody()), "ids")
		wantInvalidField(t, e.do("POST", "/api/archive", map[string]any{}), "ids")
		wantInvalidField(t, e.do("POST", "/api/archive", idsBody(manyIDs(1, kanban.MaxBulkIDs+1)...)), "ids")
		wantError(t, e.do("POST", "/api/archive", map[string]any{"ids": []string{"K-1"}}), 400, kanban.CodeInvalid)
		wantError(t, e.do("POST", "/api/archive", map[string]any{"keys": []int64{1}}), 400, kanban.CodeInvalid)
		wantError(t, e.do("POST", "/api/archive", `{"ids": [1]}`), 400, kanban.CodeInvalid)
		wantInvalidField(t, e.do("POST", "/api/archive", map[string]any{"ids": []int64{k1.ID}, "status": "nope"}), "status")
		wantBulkBody(t, e.do("POST", "/api/archive", map[string]any{"ids": []int64{k1.ID}, "status": "in_review"}), []string{}, k1.Key+" conflict")
		wantBulkBody(t, e.do("POST", "/api/archive", idsBody(k1.ID, k2.ID)), []string{k1.Key, k2.Key})
		wantBulkBody(t, e.do("POST", "/api/archive", idsBody(999)), []string{}, "K-999 not_found")
		if st := wantArchiveState(t, e, kanban.ArchiveOK); st.Tasks != 2 || st.Message != "" {
			t.Fatalf("status after archive = %+v", st)
		}
	})
	run(t, "list", func(t *testing.T) {
		wantPageKeys(t, e.do("GET", "/api/archive", nil), k2.Key, k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?q=First", nil), k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?q="+url.QueryEscape("PRO-1256"), nil), k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?q="+url.QueryEscape(`"(*:^ OR`), nil))
		wantPageKeys(t, e.do("GET", "/api/archive?project=Kanban", nil), k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?project=none", nil), k2.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?label=backend", nil), k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?label=backend&label=nope", nil))
		future := url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		past := url.QueryEscape(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
		wantPageKeys(t, e.do("GET", "/api/archive?created_from="+future, nil))
		wantPageKeys(t, e.do("GET", "/api/archive?archived_to="+past, nil))
		wantPageKeys(t, e.do("GET", "/api/archive?created_from="+past+"&created_to="+future, nil), k2.Key, k1.Key)
		wantPageKeys(t, e.do("GET", "/api/archive?archived_from="+past+"&archived_to="+future, nil), k2.Key, k1.Key)

		p, keys := wantPage(t, e.do("GET", "/api/archive?limit=1", nil))
		if !slices.Equal(keys, []string{k2.Key}) || p.Total != 2 || p.NextCursor == "" {
			t.Fatalf("page 1 = %+v", p)
		}
		p, keys = wantPage(t, e.do("GET", "/api/archive?limit=1&cursor="+url.QueryEscape(p.NextCursor), nil))
		if !slices.Equal(keys, []string{k1.Key}) || p.Total != 2 || p.NextCursor != "" {
			t.Fatalf("page 2 = %+v", p)
		}
		for _, param := range []string{"created_from", "created_to", "archived_from", "archived_to"} {
			wantInvalidField(t, e.do("GET", "/api/archive?"+param+"=yesterday", nil), param)
		}
		wantInvalidField(t, e.do("GET", "/api/archive?limit=abc", nil), "limit")
		// 12.48 and 12.50: limits of q and limit, and a YYYY-MM-DD day as in MCP.
		wantInvalidField(t, e.do("GET", "/api/archive?limit=201", nil), "limit")
		wantInvalidField(t, e.do("GET", "/api/archive?q="+strings.Repeat("x", 501), nil), "q")
		wantPageKeys(t, e.do("GET", "/api/archive?archived_from=2000-01-01", nil), k2.Key, k1.Key)
		wantInvalidField(t, e.do("GET", "/api/archive?cursor=junk", nil), "cursor")
	})
	run(t, "get one", func(t *testing.T) {
		r := e.do("GET", "/api/archive/K-1", nil).want(t, 200)
		wantKeys(t, object(t, r.body), archivedTaskKeys...)
		at := decodeStrict[kanban.ArchivedTask](t, r.body)
		if at.Key != k1.Key || at.Description != "keep me" || len(at.Comments) != 1 || len(at.Checklists) != 1 ||
			len(at.Labels) != 1 || at.Labels[0].Name != "backend" || len(at.Attachments) != 1 || at.Attachments[0].URL != att.URL {
			t.Fatalf("archived task = %s", r.body)
		}
		for _, ref := range []string{"1", "k-1"} {
			if got := e.do("GET", "/api/archive/"+ref, nil).want(t, 200); !bytes.Equal(got.body, r.body) {
				t.Fatalf("/api/archive/%s = %s, want %s", ref, got.body, r.body)
			}
		}
		wantError(t, e.do("GET", "/api/archive/K-999", nil), 404, kanban.CodeNotFound)
		wantError(t, e.do("GET", fmt.Sprintf("/api/archive/%s", k4.Key), nil), 404, kanban.CodeNotFound)
		wantError(t, e.do("GET", "/api/archive/X-1", nil), 400, kanban.CodeInvalid)
		ae := wantError(t, e.do("GET", "/api/tasks/K-1", nil), 404, kanban.CodeNotFound)
		if !strings.Contains(ae.Error.Message, "is archived") || !strings.Contains(ae.Error.Message, "/api/archive/K-1") {
			t.Fatalf("GET /api/tasks/K-1 of an archived task: %q", ae.Error.Message)
		}
	})
	run(t, "attachment fallback", func(t *testing.T) {
		r := e.do("GET", att.URL, nil).want(t, 200)
		if !bytes.Equal(r.body, pngData) {
			t.Fatalf("archived attachment has %d bytes, want %d", len(r.body), len(pngData))
		}
		for _, h := range []string{"Content-Type", "Content-Disposition", "Content-Security-Policy", "X-Content-Type-Options",
			"Cross-Origin-Resource-Policy", "Cache-Control", "Last-Modified", "Content-Length"} {
			if got, want := r.header.Get(h), liveAtt.header.Get(h); got != want {
				t.Errorf("%s = %q, want the live value %q", h, got, want)
			}
		}
	})
	run(t, "restore one", func(t *testing.T) {
		r := e.do("POST", "/api/archive/K-1/restore", nil).want(t, 200)
		wantTaskWithProject(t, r.body)
		if got := e.do("GET", "/api/tasks/K-1", nil).want(t, 200); !bytes.Equal(got.body, r.body) {
			t.Fatalf("restore body:\n%s\nGET /api/tasks/K-1:\n%s", r.body, got.body)
		}
		wantError(t, e.do("POST", "/api/archive/K-1/restore", nil), 404, kanban.CodeNotFound)
		wantError(t, e.do("POST", "/api/archive/K-999/restore", nil), 404, kanban.CodeNotFound)
	})
	run(t, "restore many", func(t *testing.T) {
		wantInvalidField(t, e.do("POST", "/api/archive/restore", idsBody()), "ids")
		wantInvalidField(t, e.do("POST", "/api/archive/restore", idsBody(manyIDs(1, kanban.MaxBulkIDs+1)...)), "ids")
		wantBulkBody(t, e.do("POST", "/api/archive/restore", idsBody(k2.ID, 999)), []string{k2.Key}, "K-999 not_found")
		wantTask(t, e.do("GET", "/api/tasks/"+k2.Key, nil).want(t, 200).body, true)
	})
	run(t, "delete one", func(t *testing.T) {
		wantBulkBody(t, e.do("POST", "/api/archive", idsBody(k2.ID)), []string{k2.Key})
		r := e.do("DELETE", "/api/archive/"+k2.Key, nil).want(t, 204)
		if len(r.body) != 0 {
			t.Fatalf("204 body = %q", r.body)
		}
		wantError(t, e.do("DELETE", "/api/archive/"+k2.Key, nil), 404, kanban.CodeNotFound)
		wantError(t, e.do("GET", "/api/archive/"+k2.Key, nil), 404, kanban.CodeNotFound)
		wantError(t, e.do("DELETE", "/api/archive/"+k4.Key, nil), 404, kanban.CodeNotFound)
		wantTask(t, e.do("GET", "/api/tasks/"+k4.Key, nil).want(t, 200).body, true)
	})
	run(t, "delete many", func(t *testing.T) {
		wantBulkBody(t, e.do("POST", "/api/archive", idsBody(k3.ID)), []string{k3.Key})
		wantInvalidField(t, e.do("POST", "/api/archive/delete", idsBody()), "ids")
		wantInvalidField(t, e.do("POST", "/api/archive/delete", idsBody(manyIDs(1, kanban.MaxBulkIDs+1)...)), "ids")
		wantBulkBody(t, e.do("POST", "/api/archive/delete", idsBody(k3.ID, 999)), []string{k3.Key}, "K-999 not_found")
		wantPageKeys(t, e.do("GET", "/api/archive", nil))
		// MaxBulkIDs ids with 13 digits each fit in the body limit.
		ids := manyIDs(1_000_000_000_000, kanban.MaxBulkIDs)
		r := e.do("POST", "/api/archive/delete", idsBody(ids...)).want(t, 200)
		if res := decodeStrict[kanban.BulkResult](t, r.body); len(res.Keys) != 0 || len(res.Skipped) != kanban.MaxBulkIDs {
			t.Fatalf("delete of %d unknown ids: %d keys, %d skips", len(ids), len(res.Keys), len(res.Skipped))
		}
	})
}

// insertLiveRow puts a live row of task into the live file with raw SQL, as a restore of kanban.db from a backup does.
func insertLiveRow(t *testing.T, path string, task kanban.Task, updatedAt time.Time) {
	t.Helper()
	stamp := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339) }
	if _, err := rawDB(t, path).ExecContext(t.Context(), `INSERT INTO tasks (id, title, description, status, position, created_at, updated_at)
		VALUES (?, ?, 'old', 'todo', 0, ?, ?)`, task.ID, task.Title, stamp(task.CreatedAt), stamp(updatedAt)); err != nil {
		t.Fatalf("insert live row of %s: %v", task.Key, err)
	}
}

// 5.4: a ticket in both files with a newer archive copy.
func TestArchiveConflictRoutes(t *testing.T) {
	e := newEnv(t)
	task := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "X"})
	mustArchiveIDs(t, e.svc, task.ID)
	insertLiveRow(t, e.path, task, task.UpdatedAt.Add(-time.Hour))

	ae := wantError(t, e.do("POST", "/api/archive/K-1/restore", nil), 409, kanban.CodeConflict)
	if !strings.Contains(ae.Error.Message, "K-1") {
		t.Fatalf("conflict message = %q, want the key", ae.Error.Message)
	}
	wantBulkBody(t, e.do("POST", "/api/archive/restore", idsBody(task.ID)), []string{}, "K-1 conflict")
	wantBulkBody(t, e.do("POST", "/api/archive", idsBody(task.ID)), []string{}, "K-1 conflict")
	if at := decodeStrict[kanban.ArchivedTask](t, e.do("GET", "/api/archive/K-1", nil).want(t, 200).body); !at.OnBoard {
		t.Fatal("archived task on_board = false, want true")
	}
	if p, _ := wantPage(t, e.do("GET", "/api/archive", nil)); len(p.Tasks) != 1 || !p.Tasks[0].OnBoard {
		t.Fatalf("page = %+v, want one row with on_board", p)
	}
	e.do("DELETE", "/api/archive/K-1", nil).want(t, 204)
	if got := wantTask(t, e.do("GET", "/api/tasks/K-1", nil).want(t, 200).body, true); got.Description != "old" {
		t.Fatalf("live task after the delete of the archive copy = %+v", got)
	}
}

// 4: the literal routes win over /api/archive/{id}.
func TestArchiveLiteralRoutes(t *testing.T) {
	e := newEnv(t)
	a := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "a", Status: kanban.Done})
	b := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "b", Status: kanban.Done})
	mustArchiveIDs(t, e.svc, a.ID, b.ID)
	wantArchiveState(t, e, kanban.ArchiveOK)
	mustTask(t, e.svc, kanban.CreateTaskInput{Title: "c", Status: kanban.Done})
	wantObject[kanban.ArchivePreview](t, e.do("GET", "/api/archive/preview?status=done", nil).want(t, 200), previewKeys)
	wantBulkBody(t, e.do("POST", "/api/archive/restore", idsBody(a.ID)), []string{a.Key})
	wantBulkBody(t, e.do("POST", "/api/archive/delete", idsBody(b.ID)), []string{b.Key})
}

// badState is one archive state that is not ok or none, made before the server starts.
type badState struct {
	state kanban.ArchiveState
	hint  string // a part of the message
	// make prepares the files and returns the path of the live file for the server.
	make func(t *testing.T) string
}

// archivedBoard makes a live file with K-1 archived and K-2 live, and closes it.
func archivedBoard(t *testing.T, path string) {
	t.Helper()
	svc, err := kanban.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	a := mustTask(t, svc, kanban.CreateTaskInput{Title: "archived", Status: kanban.Done})
	mustTask(t, svc, kanban.CreateTaskInput{Title: "live", Status: kanban.Done})
	mustArchiveIDs(t, svc, a.ID)
}

var badStates = []badState{
	{kanban.ArchiveDamaged, "kanban archive recover", func(t *testing.T) string {
		path := filepath.Join(t.TempDir(), "k.db")
		archivedBoard(t, path)
		for _, suffix := range []string{"-wal", "-shm"} {
			os.Remove(arcFileOf(path) + suffix)
		}
		if err := os.WriteFile(arcFileOf(path), bytes.Repeat([]byte("not a database "), 600), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}},
	{kanban.ArchiveTooNew, "Upgrade kanban", func(t *testing.T) string {
		path := filepath.Join(t.TempDir(), "k.db")
		archivedBoard(t, path)
		if _, err := rawDB(t, arcFileOf(path)).ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
			t.Fatal(err)
		}
		return path
	}},
	{kanban.ArchiveMissing, "kanban archive recover", func(t *testing.T) string {
		path := filepath.Join(t.TempDir(), "k.db")
		archivedBoard(t, path)
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(arcFileOf(path) + suffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		return path
	}},
	{kanban.ArchiveForeign, "another board file", func(t *testing.T) string {
		dir := t.TempDir()
		archivedBoard(t, filepath.Join(dir, "a.db"))
		path := filepath.Join(dir, "b.db")
		svc, err := kanban.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		mustTask(t, svc, kanban.CreateTaskInput{Title: "one", Status: kanban.Done})
		mustTask(t, svc, kanban.CreateTaskInput{Title: "live", Status: kanban.Done})
		return path
	}},
}

// R5 and 6.6: each bad state gives 503 on the archive routes, and the board routes still work.
func TestArchiveRoutesInBadStates(t *testing.T) {
	for _, bs := range badStates {
		t.Run(string(bs.state), func(t *testing.T) {
			path := bs.make(t)
			var before []byte
			if bs.state == kanban.ArchiveDamaged {
				before, _ = os.ReadFile(arcFileOf(path))
			}
			e := envAt(t, path)
			st := wantArchiveState(t, e, bs.state)
			if !strings.Contains(st.Message, bs.hint) {
				t.Fatalf("status message %q does not contain %q", st.Message, bs.hint)
			}
			for _, req := range []struct {
				method, path string
				body         any
			}{
				{"GET", "/api/archive", nil},
				{"GET", "/api/archive?q=x&limit=5", nil},
				{"GET", "/api/archive/K-1", nil},
				{"POST", "/api/archive", idsBody(2)},
				{"POST", "/api/archive/restore", idsBody(1)},
				{"POST", "/api/archive/delete", idsBody(1)},
				{"POST", "/api/archive/K-1/restore", nil},
				{"DELETE", "/api/archive/K-1", nil},
			} {
				ae := wantError(t, e.do(req.method, req.path, req.body), 503, kanban.CodeUnavailable)
				if !strings.Contains(ae.Error.Message, bs.hint) {
					t.Errorf("%s %s message = %q, want it to contain %q", req.method, req.path, ae.Error.Message, bs.hint)
				}
			}
			// The board routes work.
			e.do("GET", "/api/meta", nil).want(t, 200)
			wantTaskList(t, e.do("GET", "/api/tasks?view=all", nil).want(t, 200).body)
			wantTask(t, e.do("GET", "/api/tasks/K-2", nil).want(t, 200).body, true)
			wantTask(t, e.do("PATCH", "/api/tasks/K-2", map[string]any{"title": "still works"}).want(t, 200).body, true)
			wantTask(t, e.do("POST", "/api/tasks", map[string]any{"title": "new"}).want(t, 201).body, true)
			e.do("GET", "/api/projects", nil).want(t, 200)
			e.do("GET", "/api/settings", nil).want(t, 200)
			e.do("PATCH", "/api/settings", map[string]any{"auto_archive_days": 20}).want(t, 200)
			wantObject[kanban.ArchivePreview](t, e.do("GET", "/api/archive/preview?status=done", nil).want(t, 200), previewKeys)
			if bs.state != kanban.ArchiveForeign {
				wantError(t, e.do("GET", "/api/tasks/K-1", nil), 404, kanban.CodeNotFound)
			}
			if before != nil {
				if after, _ := os.ReadFile(arcFileOf(path)); !bytes.Equal(after, before) {
					t.Fatal("the bytes of the damaged archive.db changed")
				}
			}
		})
	}
}

// With no archive yet, the reads of the live file work and make no file. The first archive makes it.
func TestArchiveRoutesNoArchive(t *testing.T) {
	e := newEnv(t)
	task := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "x", Status: kanban.Done})
	wantArchiveState(t, e, kanban.ArchiveNone)
	wantPreview(t, e.do("GET", "/api/archive/preview?status=done", nil), task.ID)
	wantError(t, e.do("GET", "/api/tasks/K-9", nil), 404, kanban.CodeNotFound)
	if _, err := os.Stat(arcFileOf(e.path)); !os.IsNotExist(err) {
		t.Fatalf("a read made archive.db: %v", err)
	}
	wantBulkBody(t, e.do("POST", "/api/archive", idsBody(task.ID)), []string{task.Key})
	wantArchiveState(t, e, kanban.ArchiveOK)
}

// The cross-origin and host checks cover the archive and settings routes.
func TestArchiveRoutesSecurity(t *testing.T) {
	e := newEnv(t)
	a := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "archived", Status: kanban.Done})
	b := mustTask(t, e.svc, kanban.CreateTaskInput{Title: "live", Status: kanban.Done})
	mustArchiveIDs(t, e.svc, a.ID)
	u, err := url.Parse(e.url)
	if err != nil {
		t.Fatal(err)
	}

	writes := []struct {
		method, path string
		body         any
	}{
		{"PATCH", "/api/settings", map[string]any{"auto_archive_days": 1}},
		{"POST", "/api/archive", idsBody(b.ID)},
		{"POST", "/api/archive/restore", idsBody(a.ID)},
		{"POST", "/api/archive/delete", idsBody(a.ID)},
		{"POST", "/api/archive/K-1/restore", nil},
		{"DELETE", "/api/archive/K-1", nil},
	}
	for _, w := range writes {
		for name, headers := range map[string]map[string]string{
			"cross-site":     {"Sec-Fetch-Site": "cross-site"},
			"same-site":      {"Sec-Fetch-Site": "same-site"},
			"foreign origin": {"Origin": "http://evil.example"},
			"foreign host":   {"Host": "evil.example:" + u.Port()},
		} {
			t.Run(w.method+" "+w.path+" "+name, func(t *testing.T) {
				wantError(t, e.request(w.method, w.path, w.body, mergeJSON(headers)), 403, kanban.CodeForbidden)
			})
		}
	}
	for _, path := range []string{"/api/settings", "/api/archive", "/api/archive/K-1", "/api/archive/status", "/api/archive/preview?status=done", "/api/attachments/1"} {
		wantError(t, e.request("GET", path, nil, map[string]string{"Host": "evil.example"}), 403, kanban.CodeForbidden)
		r := e.request("GET", path, nil, map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"})
		if v := r.header.Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("GET %s: Access-Control-Allow-Origin = %q, want none", path, v)
		}
	}

	// Nothing changed.
	if s := decodeStrict[kanban.Settings](t, e.do("GET", "/api/settings", nil).want(t, 200).body); s.AutoArchiveDays != kanban.DefaultAutoArchiveDays {
		t.Fatalf("settings = %+v, want the default", s)
	}
	e.do("GET", "/api/archive/K-1", nil).want(t, 200)
	wantTask(t, e.do("GET", "/api/tasks/"+b.Key, nil).want(t, 200).body, true)
}
