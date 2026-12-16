package kanban_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S2 tests: archive, restore, delete, cleanup, id reservation and events.

// stampOf returns tm as stored text.
func stampOf(tm time.Time) string { return tm.UTC().Truncate(time.Second).Format(time.RFC3339) }

var errHook = errors.New("hook failure")

// failAt returns an archive hook that fails at stage.
func failAt(stage string) func(string) error {
	return func(got string) error {
		if got == stage {
			return errHook
		}
		return nil
	}
}

// insertLiveCopy puts a row of id into the live file with raw SQL, as a restore of kanban.db from a backup does.
func insertLiveCopy(t *testing.T, s *kanban.Service, task kanban.Task, description string, updatedAt time.Time) {
	t.Helper()
	pos := len(column(t, s, kanban.Todo))
	if _, err := kanban.DB(s).ExecContext(t.Context(), `INSERT INTO tasks (id, title, description, status, position, created_at, updated_at)
		VALUES (?, ?, ?, 'todo', ?, ?, ?)`, task.ID, task.Title, description, pos, stampOf(task.CreatedAt), stampOf(updatedAt)); err != nil {
		t.Fatalf("insert live copy of %s: %v", task.Key, err)
	}
}

func TestArchiveAndRestoreRoundTrip(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	rich := seedRich(t, e.s, e.clk)
	p, err := e.s.FindProject(ctx, "Kanban")
	if err != nil {
		t.Fatal(err)
	}
	bare := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bare", Status: kanban.Backlog})
	others := mustCreateTitles(t, e.s, kanban.Backlog, "b1", "b2")
	e.clk.Advance(time.Hour)
	archivedAt := e.clk.Now()
	start := eventHead(t, e.s)

	mustArchive(t, e.s, rich.task.ID, bare.ID)

	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventTaskArchived, kanban.EventTaskArchived)
	for _, ev := range evs {
		if ev.Actor != kanban.UserActor() {
			t.Fatalf("event %d actor = %+v, want user", ev.Seq, ev.Actor)
		}
	}
	wantEventRef(t, evs[0], rich.task.ID, rich.task.Title, &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{
		"status": "done", "assignee": "agent", "assignee_name": worker, "auto": false, "labels": []string{"bug", "ünï"},
		"counts": map[string]any{"comments": 3, "checklists": 2, "items": 5, "attachments": 3},
	})
	wantEventRef(t, evs[1], bare.ID, "bare", nil, nil)
	wantEventData(t, evs[1], map[string]any{
		"status": "backlog", "assignee": "user", "assignee_name": "", "auto": false, "labels": []string{},
		"counts": map[string]any{"comments": 0, "checklists": 0, "items": 0, "attachments": 0},
	})

	// The live rows are gone, and the archive rows hold the full content.
	wantNotLive(t, e.s, rich.task.ID)
	wantNotLive(t, e.s, bare.ID)
	_, err = e.s.GetTask(ctx, rich.task.ID)
	wantMessage(t, err, rich.task.Key+" is archived", "get_archived_task")
	row := wantArchived(t, e.path, rich.task.ID, rich.task.Title,
		richDescription, "first 💬 comment, edited", "re: 日本 reply", "second thread", "Notes ✓", "α", "PRO-1256", "#7", "blob.bin", "Kanban")
	if row.Status != "done" || row.ArchivedAt != stampOf(archivedAt) || row.UpdatedAt != stampOf(rich.task.UpdatedAt) {
		t.Fatalf("archive row = %+v, want status done, archived_at %s, updated_at %s", row, stampOf(archivedAt), stampOf(rich.task.UpdatedAt))
	}
	wantArchived(t, e.path, bare.ID, "bare")
	db := rawArc(t, e.path)
	var pName, pColor string
	var comments, atts int
	if err := db.QueryRowContext(ctx, "SELECT project_name, project_color, comment_count, attachment_count FROM archived_tasks WHERE id = ?",
		rich.task.ID).Scan(&pName, &pColor, &comments, &atts); err != nil {
		t.Fatal(err)
	}
	if pName != "Kanban" || pColor != "#eb5757" || comments != 3 || atts != 3 {
		t.Fatalf("archive columns = %q %q %d %d, want Kanban #eb5757 3 3", pName, pColor, comments, atts)
	}
	if got := archivedLabels(t, e.path, rich.task.ID); !slices.Equal(got, []string{"bug #f2994a", "ünï #bb87fc"}) {
		t.Fatalf("archived labels = %v", got)
	}
	if n := queryInt(t, db, "SELECT count(*) FROM archived_attachments WHERE task_id = ?", rich.task.ID); n != 3 {
		t.Fatalf("archived attachments = %d, want 3", n)
	}
	if got := ftsHits(t, e.path, "zebracorn"); !slices.Equal(got, []int64{rich.task.ID}) {
		t.Fatalf("fts hits of a description word = %v, want [%d]", got, rich.task.ID)
	}
	// GetAttachment falls back to the archive, so inline images still show.
	wantRichAttachments(t, e.s, rich)
	wantColumn(t, e.s, kanban.Backlog, taskIDs(others)...)

	// A new task takes the free checklist and item ids, so restore must give new ids.
	squat := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "squat", Checklists: []kanban.ChecklistInput{
		{Title: "c1", Items: []kanban.ItemInput{{Text: "1"}, {Text: "2"}, {Text: "3"}}}, {Title: "c2", Items: []kanban.ItemInput{{Text: "4"}, {Text: "5"}}},
	}})
	e.clk.Advance(time.Hour)
	restoredAt := e.clk.Now()
	start = eventHead(t, e.s)

	mustRestore(t, e.s, rich.task.ID, bare.ID)

	evs = eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventTaskRestored, kanban.EventTaskRestored)
	wantEventRef(t, evs[0], rich.task.ID, rich.task.Title, &p.ID, nil)
	wantEventData(t, evs[0], map[string]any{
		"status": "done", "position": 0, "assignee": "agent", "assignee_name": worker,
		"archived_at": stampOf(archivedAt), "created_project": nil, "created_labels": []string{},
	})
	wantEventRef(t, evs[1], bare.ID, "bare", nil, nil)
	wantEventData(t, evs[1], map[string]any{
		"status": "backlog", "position": 2, "assignee": "user", "assignee_name": "",
		"archived_at": stampOf(archivedAt), "created_project": nil, "created_labels": []string{},
	})

	got := wantContent(t, e.s, rich.task)
	if got.Position != 0 || !got.UpdatedAt.Equal(restoredAt) {
		t.Fatalf("restored Done task position %d, updated_at %v, want 0, %v", got.Position, got.UpdatedAt, restoredAt)
	}
	if got := queryText(t, kanban.DB(e.s), "SELECT restored_at FROM tasks WHERE id = ?", rich.task.ID); got != stampOf(restoredAt) {
		t.Fatalf("restored_at = %q, want %q", got, stampOf(restoredAt))
	}
	wantRichAttachments(t, e.s, rich)
	wantContent(t, e.s, bare)
	wantColumn(t, e.s, kanban.Backlog, append(taskIDs(others), bare.ID)...)
	wantContent(t, e.s, squat)
	for _, id := range []int64{rich.task.ID, bare.ID} {
		wantNotArchived(t, e.path, id)
	}
	if got := ftsHits(t, e.path, "zebracorn"); len(got) != 0 {
		t.Fatalf("fts hits after restore = %v, want none", got)
	}

	// A second round trip keeps the same content.
	mustArchive(t, e.s, rich.task.ID)
	mustRestore(t, e.s, rich.task.ID)
	wantContent(t, e.s, rich.task)
	wantRichAttachments(t, e.s, rich)
}

// archivedLabels returns "name color" of each archived label of id, sorted by name.
func archivedLabels(t *testing.T, livePath string, id int64) []string {
	t.Helper()
	rows, err := rawArc(t, livePath).QueryContext(t.Context(), "SELECT name, color FROM archived_labels WHERE task_id = ? ORDER BY name", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name, color string
		if err := rows.Scan(&name, &color); err != nil {
			t.Fatal(err)
		}
		out = append(out, name+" "+color)
	}
	return out
}

func TestRestoreMakesDeletedProjectAndLabel(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	p, err := e.s.SaveProject(ctx, kanban.ProjectInput{Name: "Gone", Color: "#4cb782", Description: ptr("Gone notes")})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.s.SaveLabel(ctx, kanban.LabelInput{Name: "lost", Color: "#95a2b3"})
	if err != nil {
		t.Fatal(err)
	}
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "t", Project: "Gone", Labels: []string{"lost"}})
	mustArchive(t, e.s, task.ID)
	if err := e.s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteLabel(ctx, l.ID); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	start := eventHead(t, e.s)

	got, err := e.s.RestoreTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RestoreTask: %v", err)
	}
	if got.Project == nil || got.Project.Name != "Gone" || got.Project.Color != "#4cb782" {
		t.Fatalf("restored project = %+v, want Gone #4cb782", got.Project)
	}
	if gp, err := e.s.FindProject(ctx, "Gone"); err != nil || gp.Description != "Gone notes" {
		t.Fatalf("restored project = %+v, %v, want description %q", gp, err, "Gone notes")
	}
	if len(got.Labels) != 1 || got.Labels[0].Name != "lost" || got.Labels[0].Color != "#95a2b3" {
		t.Fatalf("restored labels = %+v, want lost #95a2b3", got.Labels)
	}
	if g, w := contentOf(got), contentOf(mustGet(t, e.s, task.ID)); g != w {
		t.Fatalf("RestoreTask returned:\n%s\nGetTask:\n%s", g, w)
	}
	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventProjectCreated, kanban.EventLabelCreated, kanban.EventTaskRestored)
	wantIDPtr(t, evs[0], "project_id", evs[0].ProjectID, &got.Project.ID)
	wantEventData(t, evs[0], map[string]any{"name": "Gone", "color": "#4cb782", "description": "Gone notes"})
	wantEventData(t, evs[2], map[string]any{
		"status": "todo", "position": 0, "assignee": "user", "assignee_name": "",
		"archived_at": stampOf(t0), "created_project": "Gone", "created_labels": []string{"lost"},
	})
}

func TestRestoreProjectMatch(t *testing.T) {
	setup := func(t *testing.T) (arcEnv, kanban.Project, kanban.Task) {
		e := newArcEnv(t)
		p, err := e.s.SaveProject(t.Context(), kanban.ProjectInput{Name: "Kanban", Color: "#eb5757"})
		if err != nil {
			t.Fatal(err)
		}
		task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "t", Project: "Kanban"})
		mustArchive(t, e.s, task.ID)
		e.clk.Advance(time.Hour)
		return e, p, task
	}
	// restore restores id and returns its project and the event names.
	restore := func(t *testing.T, e arcEnv, id int64) (*kanban.ProjectRef, []kanban.EventName) {
		start := eventHead(t, e.s)
		mustRestore(t, e.s, id)
		var names []kanban.EventName
		for _, ev := range eventsAfter(t, e.s, start) {
			names = append(names, ev.Name)
		}
		return mustGet(t, e.s, id).Project, names
	}
	restoredOnly := []kanban.EventName{kanban.EventTaskRestored}

	t.Run("renamed", func(t *testing.T) {
		e, p, task := setup(t)
		if _, err := e.s.SaveProject(t.Context(), kanban.ProjectInput{ID: p.ID, Name: "Renamed"}); err != nil {
			t.Fatal(err)
		}
		got, names := restore(t, e, task.ID)
		if got == nil || got.ID != p.ID || got.Name != "Renamed" {
			t.Fatalf("project = %+v, want id %d named Renamed", got, p.ID)
		}
		if !slices.Equal(names, restoredOnly) {
			t.Fatalf("events = %v, want %v", names, restoredOnly)
		}
	})
	t.Run("id reused by another project", func(t *testing.T) {
		e, p, task := setup(t)
		if err := e.s.DeleteProject(t.Context(), p.ID); err != nil {
			t.Fatal(err)
		}
		other := mustProject(t, e.s, "Other")
		if other.ID != p.ID {
			t.Fatalf("precondition: Other has id %d, want the reused id %d", other.ID, p.ID)
		}
		got, names := restore(t, e, task.ID)
		if got == nil || got.ID == other.ID || got.Name != "Kanban" || got.Color != "#eb5757" {
			t.Fatalf("project = %+v, want a new project Kanban #eb5757, not Other", got)
		}
		if want := []kanban.EventName{kanban.EventProjectCreated, kanban.EventTaskRestored}; !slices.Equal(names, want) {
			t.Fatalf("events = %v, want %v", names, want)
		}
		if n := len(mustList(t, e.s, kanban.TaskFilter{View: "all", Project: "Other"})); n != 0 {
			t.Fatalf("Other has %d tasks, want 0", n)
		}
	})
	t.Run("same name made again", func(t *testing.T) {
		e, p, task := setup(t)
		if err := e.s.DeleteProject(t.Context(), p.ID); err != nil {
			t.Fatal(err)
		}
		again, err := e.s.SaveProject(t.Context(), kanban.ProjectInput{Name: "kanban", Color: "#527bde"})
		if err != nil {
			t.Fatal(err)
		}
		got, names := restore(t, e, task.ID)
		if got == nil || got.ID != again.ID || got.Name != "kanban" {
			t.Fatalf("project = %+v, want the project %d by name", got, again.ID)
		}
		if !slices.Equal(names, restoredOnly) {
			t.Fatalf("events = %v, want %v", names, restoredOnly)
		}
	})
}

// 6.2: restore step 1 runs with synchronous=FULL on its connection only.
func TestRestoreSyncFull(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	var levels []int
	kanban.SetSyncHook(e.s, func(level int) { levels = append(levels, level) })
	mustRestore(t, e.s, task.ID)
	if !slices.Equal(levels, []int{2}) {
		t.Fatalf("synchronous in restore step 1 = %v, want [2]", levels)
	}
	var conns []*sql.Conn
	for range 4 {
		c, err := kanban.DB(e.s).Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		if v := queryInt(t, c, "PRAGMA synchronous"); v != 1 {
			t.Fatalf("live conn %d synchronous = %d after restore, want 1", i, v)
		}
		c.Close()
	}
}

// A failure after the archive commit leaves the ticket in both files. The cleanup keeps the live one.
func TestArchiveFailureAfterCommitKeepsBoth(t *testing.T) {
	e := newArcEnv(t)
	rich := seedRich(t, e.s, e.clk)
	e.clk.Advance(time.Hour)
	kanban.SetArchiveHook(e.s, failAt("archive.committed"))
	start := eventHead(t, e.s)

	_, err := e.s.ArchiveTasks(t.Context(), []int64{rich.task.ID})
	if !errors.Is(err, errHook) {
		t.Fatalf("ArchiveTasks = %v, want the hook error", err)
	}
	wantContent(t, e.s, rich.task)
	wantArchived(t, e.path, rich.task.ID, rich.task.Title, richDescription)
	wantEventNames(t, eventsAfter(t, e.s, start))

	// The next start runs the cleanup.
	s2 := e.open(t)
	mustSettle(t, s2, keysOf(rich.task.ID), nil)
	wantContent(t, s2, rich.task)
	wantRichAttachments(t, s2, rich)
	wantNotArchived(t, e.path, rich.task.ID)
	if got := ftsHits(t, e.path, "zebracorn"); len(got) != 0 {
		t.Fatalf("fts hits after cleanup = %v, want none", got)
	}
}

// A failure after restore step 1 leaves the ticket in both files. The cleanup keeps the live one.
func TestRestoreFailureAfterStepOneKeepsBoth(t *testing.T) {
	e := newArcEnv(t)
	rich := seedRich(t, e.s, e.clk)
	mustArchive(t, e.s, rich.task.ID)
	e.clk.Advance(time.Hour)
	kanban.SetArchiveHook(e.s, failAt("restore.committed"))
	start := eventHead(t, e.s)

	_, err := e.s.RestoreTasks(t.Context(), []int64{rich.task.ID})
	if !errors.Is(err, errHook) {
		t.Fatalf("RestoreTasks = %v, want the hook error", err)
	}
	wantContent(t, e.s, rich.task)
	wantArchived(t, e.path, rich.task.ID, rich.task.Title, richDescription)
	wantEventNames(t, eventsAfter(t, e.s, start), kanban.EventTaskRestored)

	s2 := e.open(t)
	mustSettle(t, s2, keysOf(rich.task.ID), nil)
	wantContent(t, s2, rich.task)
	wantRichAttachments(t, s2, rich)
	wantNotArchived(t, e.path, rich.task.ID)
}

// The live file comes back from a backup that is older than the archive copy.
func TestConflictKeepsBothCopies(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "X", Description: "old text"})
	e.clk.Advance(time.Hour)
	task = mustUpdate(t, e.s, task.ID, kanban.UpdateTaskInput{Description: ptr("newer text")})
	e.clk.Advance(time.Hour)
	mustArchive(t, e.s, task.ID)
	insertLiveCopy(t, e.s, task, "old text", task.UpdatedAt.Add(-time.Hour))

	mustSettle(t, e.s, nil, keysOf(task.ID))
	if got := mustGet(t, e.s, task.ID); got.Description != "old text" {
		t.Fatalf("live description = %q, want the old copy", got.Description)
	}
	row := wantArchived(t, e.path, task.ID, "X", "newer text")

	_, err := e.s.RestoreTask(ctx, task.ID)
	wantCode(t, err, kanban.CodeConflict)
	res, err := e.s.RestoreTasks(ctx, []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "RestoreTasks", res, []string{}, task.Key+" conflict")

	res, err = e.s.ArchiveTasks(ctx, []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "ArchiveTasks", res, []string{}, task.Key+" conflict")
	if got := mustGet(t, e.s, task.ID); got.Description != "old text" {
		t.Fatalf("live description after the skipped archive = %q", got.Description)
	}
	if again := wantArchived(t, e.path, task.ID, "X", "newer text"); *again != *row {
		t.Fatalf("archive row changed: %+v, want %+v", again, row)
	}

	res, err = e.s.DeleteArchived(ctx, []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(task.ID))
	wantNotArchived(t, e.path, task.ID)
	if got := mustGet(t, e.s, task.ID); got.Description != "old text" {
		t.Fatalf("live description after the delete = %q", got.Description)
	}
	mustSettle(t, e.s, nil, nil)
}

// 12.3: with equal updated_at, an archive attachment that the live ticket does not have makes a conflict.
func TestTieWithMissingAttachment(t *testing.T) {
	cases := []struct {
		name     string
		liveAtts func(t *testing.T, s *kanban.Service, task kanban.Task, a kanban.Attachment)
		conflict bool
	}{
		{"live has none", func(*testing.T, *kanban.Service, kanban.Task, kanban.Attachment) {}, true},
		{"live has the same", insertLiveAttachment, false},
		{"live has the same and one more", func(t *testing.T, s *kanban.Service, task kanban.Task, a kanban.Attachment) {
			insertLiveAttachment(t, s, task, a)
			mustAttach(t, s, task.ID, "later.txt", []byte("later"))
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newArcEnv(t)
			ctx := t.Context()
			task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "X", Description: "body"})
			a := mustAttach(t, e.s, task.ID, "a.txt", attachedBytes)
			e.clk.Advance(time.Hour)
			mustArchive(t, e.s, task.ID)
			insertLiveCopy(t, e.s, task, "body", task.UpdatedAt)
			c.liveAtts(t, e.s, task, a)

			if !c.conflict {
				mustSettle(t, e.s, keysOf(task.ID), nil)
				wantNotArchived(t, e.path, task.ID)
				wantAttachment(t, e.s, a, attachedBytes)
				return
			}
			mustSettle(t, e.s, nil, keysOf(task.ID))
			wantArchived(t, e.path, task.ID, "X", "a.txt")
			if n := liveCount(t, e.s, task.ID); n != 1 {
				t.Fatalf("live rows = %d, want 1", n)
			}
			res, err := e.s.ArchiveTasks(ctx, []int64{task.ID})
			if err != nil {
				t.Fatal(err)
			}
			wantBulk(t, "ArchiveTasks", res, []string{}, task.Key+" conflict")
			_, err = e.s.RestoreTask(ctx, task.ID)
			wantCode(t, err, kanban.CodeConflict)
			if n := liveCount(t, e.s, task.ID); n != 1 {
				t.Fatalf("live rows = %d, want 1", n)
			}
			wantArchived(t, e.path, task.ID, "X", "a.txt")
		})
	}
}

var attachedBytes = []byte("archived bytes")

// insertLiveAttachment puts a with attachedBytes back into the live file with raw SQL.
func insertLiveAttachment(t *testing.T, s *kanban.Service, task kanban.Task, a kanban.Attachment) {
	t.Helper()
	if _, err := kanban.DB(s).ExecContext(t.Context(), `INSERT INTO attachments (id, task_id, name, content_type, size, data, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, a.ID, task.ID, a.Name, a.ContentType, a.Size, attachedBytes, stampOf(a.CreatedAt)); err != nil {
		t.Fatalf("insert live attachment: %v", err)
	}
}

// 5.5: after kanban.db comes back from an old backup, new ids stay above every archived id.
func TestReserveIDsAfterOldBackup(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Todo, slices.Repeat([]string{"t"}, 50)...)
	if tasks[49].ID != 50 {
		t.Fatalf("precondition: last id = %d, want 50", tasks[49].ID)
	}
	for i := range 12 {
		mustComment(t, e.s, tasks[49].ID, kanban.CommentInput{Body: fmt.Sprintf("c%d", i)})
		mustAttach(t, e.s, tasks[48].ID, fmt.Sprintf("f%d.txt", i), []byte{byte('a' + i)})
	}
	mustArchive(t, e.s, taskIDs(tasks)...)
	setSeq := func() {
		t.Helper()
		res, err := kanban.DB(e.s).ExecContext(t.Context(), "UPDATE sqlite_sequence SET seq = 10 WHERE name IN ('tasks', 'comments', 'attachments')")
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 3 {
			t.Fatalf("sqlite_sequence rows set = %d, want 3", n)
		}
	}
	setSeq()
	mustSettle(t, e.s, nil, nil)

	next := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "next"})
	if next.ID != 51 {
		t.Fatalf("next task id = %d, want 51", next.ID)
	}
	if c := mustComment(t, e.s, next.ID, kanban.CommentInput{Body: "c"}).Comments[0]; c.ID != 13 {
		t.Fatalf("next comment id = %d, want 13", c.ID)
	}
	if a := mustAttach(t, e.s, next.ID, "n.txt", []byte("n")); a.ID != 13 {
		t.Fatalf("next attachment id = %d, want 13", a.ID)
	}
	db := rawArc(t, e.path)
	for name, want := range map[string]int64{"tasks": 50, "comments": 12, "attachments": 12} {
		if got := queryInt(t, db, "SELECT seq FROM id_floor WHERE name = ?", name); got != want {
			t.Fatalf("id_floor %s = %d, want %d", name, got, want)
		}
	}

	// A deleted archived id stays reserved.
	if err := e.s.DeleteTask(t.Context(), next.ID); err != nil {
		t.Fatal(err)
	}
	res, err := e.s.DeleteArchived(t.Context(), []int64{50})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(50))
	setSeq()
	mustSettle(t, e.s, nil, nil)
	if again := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "again"}); again.ID != 51 {
		t.Fatalf("task id after the delete of K-50 = %d, want 51", again.ID)
	}
	if got := queryInt(t, db, "SELECT seq FROM id_floor WHERE name = 'tasks'"); got != 50 {
		t.Fatalf("id_floor tasks after the delete = %d, want 50", got)
	}
}

func TestArchiveWritesNeedUser(t *testing.T) {
	e := newArcEnv(t)
	live := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "live"})
	archived := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "archived"})
	mustArchive(t, e.s, archived.ID)
	start := eventHead(t, e.s)

	agent := kanban.WithActor(t.Context(), kanban.AgentActor(worker))
	_, err := e.s.ArchiveTasks(agent, []int64{live.ID})
	wantCode(t, err, kanban.CodeForbidden)
	_, err = e.s.RestoreTasks(agent, []int64{archived.ID})
	wantCode(t, err, kanban.CodeForbidden)
	_, err = e.s.RestoreTask(agent, archived.ID)
	wantCode(t, err, kanban.CodeForbidden)
	_, err = e.s.DeleteArchived(agent, []int64{archived.ID})
	wantCode(t, err, kanban.CodeForbidden)
	_, err = e.s.VerifyArchive(agent)
	wantCode(t, err, kanban.CodeForbidden)

	wantContent(t, e.s, live)
	wantNotArchived(t, e.path, live.ID)
	wantNotLive(t, e.s, archived.ID)
	wantArchived(t, e.path, archived.ID, "archived")
	wantEventNames(t, eventsAfter(t, e.s, start))
}

func TestBulkLimits(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	if kanban.MaxBulkIDs != 1000 {
		t.Fatalf("MaxBulkIDs = %d, want 1000", kanban.MaxBulkIDs)
	}
	tooMany := make([]int64, kanban.MaxBulkIDs+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	calls := map[string]func([]int64) (kanban.BulkResult, error){
		"ArchiveTasks":   func(ids []int64) (kanban.BulkResult, error) { return e.s.ArchiveTasks(ctx, ids) },
		"RestoreTasks":   func(ids []int64) (kanban.BulkResult, error) { return e.s.RestoreTasks(ctx, ids) },
		"DeleteArchived": func(ids []int64) (kanban.BulkResult, error) { return e.s.DeleteArchived(ctx, ids) },
	}
	for name, call := range calls {
		for _, ids := range [][]int64{nil, {}, tooMany} {
			_, err := call(ids)
			if err == nil {
				t.Fatalf("%s with %d ids: no error", name, len(ids))
			}
			wantInvalidField(t, err, "ids")
		}
		res, err := call([]int64{999})
		if err != nil {
			t.Fatalf("%s of a missing id: %v", name, err)
		}
		wantBulk(t, name, res, []string{}, "K-999 not_found")
	}
	_, err := e.s.RestoreTask(ctx, 999)
	wantCode(t, err, kanban.CodeNotFound)
	wantArchived(t, e.path, task.ID, "x")
}

// 120 ids take 3 holds of the live lock, of 50, 50 and 20 tasks.
func TestArchiveBatches(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"t"}, 120)...)
	var stages []string
	kanban.SetArchiveHook(e.s, func(stage string) error { stages = append(stages, stage); return nil })
	start := eventHead(t, e.s)
	mustArchive(t, e.s, taskIDs(tasks)...)
	// The copy after a bulk archive and its check have their own stages.
	stages = slices.DeleteFunc(stages, func(st string) bool { return strings.HasPrefix(st, "copy.") || st == "check.row" })
	if want := slices.Repeat([]string{"archive.committed"}, 3); !slices.Equal(stages, want) {
		t.Fatalf("hook stages = %v, want %v", stages, want)
	}
	evs := eventsAfter(t, e.s, start)
	if len(evs) != 120 {
		t.Fatalf("events = %d, want 120", len(evs))
	}
	for i, ev := range evs {
		if ev.Name != kanban.EventTaskArchived || *ev.TaskID != tasks[i].ID {
			t.Fatalf("event %d = %s of %d, want task.archived of %d", i, ev.Name, *ev.TaskID, tasks[i].ID)
		}
	}
	if n := len(column(t, e.s, kanban.Done)); n != 0 {
		t.Fatalf("Done has %d tasks, want 0", n)
	}
	if n := queryInt(t, rawArc(t, e.path), "SELECT count(*) FROM archived_tasks"); n != 120 {
		t.Fatalf("archived rows = %d, want 120", n)
	}
}

func TestBulkDuplicateIDs(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	a, b := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"}), mustCreate(t, e.s, kanban.CreateTaskInput{Title: "b"})
	start := eventHead(t, e.s)
	res, err := e.s.ArchiveTasks(ctx, []int64{b.ID, a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "ArchiveTasks", res, keysOf(b.ID, a.ID))
	wantEventNames(t, eventsAfter(t, e.s, start), kanban.EventTaskArchived, kanban.EventTaskArchived)

	start = eventHead(t, e.s)
	res, err = e.s.RestoreTasks(ctx, []int64{a.ID, a.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "RestoreTasks", res, keysOf(a.ID))
	wantEventNames(t, eventsAfter(t, e.s, start), kanban.EventTaskRestored)
	wantContent(t, e.s, a)

	res, err = e.s.DeleteArchived(ctx, []int64{b.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(b.ID))
}

func TestDeleteArchived(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	mustLabel(t, e.s, "bug")
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "quagga gone", Description: "okapi", Status: kanban.Done, Labels: []string{"bug"}})
	mustComment(t, e.s, task.ID, kanban.CommentInput{Body: "c"})
	big := make([]byte, 1<<20)
	rand.Read(big)
	a := mustAttach(t, e.s, task.ID, "big.bin", big)
	mustArchive(t, e.s, task.ID)
	db := rawArc(t, e.path)
	if got := ftsHits(t, e.path, "okapi"); !slices.Equal(got, []int64{task.ID}) {
		t.Fatalf("fts hits before the delete = %v", got)
	}
	checkpoint(t, db)
	pagesBefore := dbBytes(t, db)
	sizeBefore := fileSize(t, arcFile(e.path))

	watcher := e.open(t)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := watcher.Watch(wctx, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	start := eventHead(t, e.s)

	res, err := e.s.DeleteArchived(ctx, []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "DeleteArchived", res, keysOf(task.ID))

	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventTaskArchiveDeleted)
	wantEventRef(t, evs[0], task.ID, "quagga gone", nil, nil)
	wantEventData(t, evs[0], map[string]any{"status": "done", "counts": map[string]any{"comments": 1, "attachments": 1}})
	wantNotArchived(t, e.path, task.ID)
	for _, word := range []string{"okapi", "quagga"} {
		if got := ftsHits(t, e.path, word); len(got) != 0 {
			t.Fatalf("fts hits of %q after the delete = %v", word, got)
		}
	}
	wantNoAttachment(t, e.s, a.ID)
	_, err = e.s.GetTask(ctx, task.ID)
	wantCode(t, err, kanban.CodeNotFound)
	if strings.Contains(err.Error(), "archived") {
		t.Fatalf("GetTask after the delete = %q, want no archive hint", err)
	}
	select {
	case <-ch:
	case <-time.After(watchDeadline):
		t.Fatal("Watch on another service did not fire after the delete")
	}

	if after := dbBytes(t, db); after > pagesBefore-512<<10 {
		t.Fatalf("archive pages = %d bytes after the delete, want at most %d", after, pagesBefore-512<<10)
	}
	checkpoint(t, db)
	if after := fileSize(t, arcFile(e.path)); after > sizeBefore-512<<10 {
		t.Fatalf("archive.db = %d bytes after the delete, was %d, want 512 KB less", after, sizeBefore)
	}
}

// checkpoint moves the WAL of db into the main file and truncates the WAL.
func checkpoint(t *testing.T, db *sql.DB) {
	t.Helper()
	var busy, logPages, done int
	if err := db.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &done); err != nil || busy != 0 {
		t.Fatalf("wal_checkpoint = busy %d, %v", busy, err)
	}
}

// dbBytes returns page_count times page_size of db.
func dbBytes(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	return queryInt(t, db, "PRAGMA page_count") * queryInt(t, db, "PRAGMA page_size")
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// The attachment byte limit ends a batch early. A task larger than the limit still goes, alone.
func TestArchiveBatchBytes(t *testing.T) {
	e := newArcEnv(t)
	kanban.SetArchiveBatchBytes(e.s, 1000)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c", "d", "e")
	for i, size := range []int{600, 300, 200, 1500, 100} {
		mustAttach(t, e.s, tasks[i].ID, "f.bin", make([]byte, size))
	}
	var stages []string
	kanban.SetArchiveHook(e.s, func(stage string) error { stages = append(stages, stage); return nil })
	mustArchive(t, e.s, taskIDs(tasks)...)
	// Batches: a and b (900 bytes), c, d (1500 bytes, alone), e.
	if want := slices.Repeat([]string{"archive.committed"}, 4); !slices.Equal(stages, want) {
		t.Fatalf("hook stages = %v, want %v", stages, want)
	}
	for _, task := range tasks {
		wantNotLive(t, e.s, task.ID)
		wantArchived(t, e.path, task.ID, task.Title)
	}
}

// 13: sqlite_sequence goes back and a new task gets the id of an archived task. They are two tickets.
func TestIDReuseIsAnotherTicket(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	old := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "old", Description: "old text"})
	mustArchive(t, e.s, old.ID)
	row := wantArchived(t, e.path, old.ID, "old", "old text")
	if _, err := kanban.DB(e.s).ExecContext(ctx, "UPDATE sqlite_sequence SET seq = 0 WHERE name = 'tasks'"); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	reused := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "new", Description: "new text"})
	if reused.ID != old.ID {
		t.Fatalf("precondition: new task id = %d, want %d", reused.ID, old.ID)
	}
	e.clk.Advance(time.Hour)
	wantBoth := func(after string) {
		t.Helper()
		wantContent(t, e.s, reused)
		if again := wantArchived(t, e.path, old.ID, "old", "old text"); *again != *row {
			t.Fatalf("archive row after %s = %+v, want %+v", after, again, row)
		}
	}
	wantOther := func(what string, res kanban.BulkResult, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		wantBulk(t, what, res, []string{}, old.Key+" conflict")
		if msg := res.Skipped[0].Message; !strings.Contains(msg, "different ticket") {
			t.Fatalf("%s message = %q, want it to name a different ticket", what, msg)
		}
		wantBoth(what)
	}

	mustSettle(t, e.s, nil, keysOf(old.ID))
	wantBoth("SettleArchive")
	res, err := e.s.RestoreTasks(ctx, []int64{old.ID})
	wantOther("RestoreTasks", res, err)
	res, err = e.s.ArchiveTasks(ctx, []int64{reused.ID})
	wantOther("ArchiveTasks", res, err)
	mustSettle(t, e.s, nil, keysOf(old.ID))
	wantBoth("a second SettleArchive")
}

// 5.1 step 5: a row that fails the read back goes from the archive, and its live task stays.
func TestArchiveReadBackDropsBadRow(t *testing.T) {
	damages := map[string]string{
		"doc":        "UPDATE archived_tasks SET doc = x'00' WHERE id = ?",
		"attachment": "UPDATE archived_attachments SET data = x'00' WHERE task_id = ?",
	}
	for name, damage := range damages {
		t.Run(name, func(t *testing.T) {
			e := newArcEnv(t)
			ctx := t.Context()
			bad := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "bad", Description: "kept"})
			a := mustAttach(t, e.s, bad.ID, "a.txt", attachedBytes)
			good := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "good"})
			kanban.SetArchiveHook(e.s, func(stage string) error {
				if stage != "archive.committed" {
					return nil
				}
				_, err := rawArc(t, e.path).ExecContext(ctx, damage, bad.ID)
				return err
			})
			res, err := e.s.ArchiveTasks(ctx, []int64{bad.ID, good.ID})
			if err != nil {
				t.Fatalf("ArchiveTasks: %v", err)
			}
			wantBulk(t, "ArchiveTasks", res, keysOf(good.ID), bad.Key+" internal")
			wantContent(t, e.s, bad)
			wantAttachment(t, e.s, a, attachedBytes)
			wantNotArchived(t, e.path, bad.ID)
			wantNotLive(t, e.s, good.ID)
			wantArchived(t, e.path, good.ID, "good")
		})
	}
}

// 5.2 step 2: restore checks the bytes of each archived attachment.
func TestRestoreSkipsBadAttachment(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustAttach(t, e.s, task.ID, "a.txt", attachedBytes)
	mustArchive(t, e.s, task.ID)
	if _, err := rawArc(t, e.path).ExecContext(t.Context(), "UPDATE archived_attachments SET data = x'00' WHERE task_id = ?", task.ID); err != nil {
		t.Fatal(err)
	}
	res, err := e.s.RestoreTasks(t.Context(), []int64{task.ID})
	if err != nil {
		t.Fatalf("RestoreTasks: %v", err)
	}
	wantBulk(t, "RestoreTasks", res, []string{}, task.Key+" internal")
	wantNotLive(t, e.s, task.ID)
	wantArchived(t, e.path, task.ID, "x", "a.txt")
}

// A comment id that is live on another task stops the restore of that task only. No partial row stays,
// and the archive copy stays, also after a cleanup.
func TestRestoreCommentIDCollision(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	rich := seedRich(t, e.s, e.clk)
	plain := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "plain"})
	other := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "other"})
	mustArchive(t, e.s, rich.task.ID, plain.ID)
	cid := rich.task.Comments[0].ID
	if _, err := kanban.DB(e.s).ExecContext(ctx, "INSERT INTO comments (id, task_id, author, body, created_at) VALUES (?, ?, 'user', 'squat', ?)",
		cid, other.ID, stampOf(e.clk.Now())); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	start := eventHead(t, e.s)

	res, err := e.s.RestoreTasks(ctx, []int64{rich.task.ID, plain.ID})
	if err != nil {
		t.Fatalf("RestoreTasks: %v", err)
	}
	wantBulk(t, "RestoreTasks", res, keysOf(plain.ID), rich.task.Key+" conflict")
	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventTaskRestored)
	wantEventRef(t, evs[0], plain.ID, "plain", nil, nil)
	wantNotLive(t, e.s, rich.task.ID)
	for _, table := range []string{"task_labels", "task_links", "checklists", "comments", "attachments"} {
		if n := queryInt(t, kanban.DB(e.s), "SELECT count(*) FROM "+table+" WHERE task_id = ?", rich.task.ID); n != 0 {
			t.Fatalf("%s has %d rows of %s, want 0", table, n, rich.task.Key)
		}
	}
	wantContent(t, e.s, plain)
	wantArchived(t, e.path, rich.task.ID, rich.task.Title, richDescription, "re: 日本 reply")
	mustSettle(t, e.s, nil, nil)
	wantArchived(t, e.path, rich.task.ID, rich.task.Title, richDescription, "re: 日本 reply")
}

// holdLiveLock takes the live write lock on a second service until the returned func runs.
func holdLiveLock(t *testing.T, e arcEnv) (release func()) {
	t.Helper()
	tx, err := kanban.DB(e.open(t)).BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), "UPDATE settings SET value = value WHERE key = 'auto_archive_days'"); err != nil {
		t.Fatal(err)
	}
	return func() { tx.Rollback() }
}

// wantBlocked checks that ch gets nothing for blockWait. It runs release before a failure.
func wantBlocked(t *testing.T, ch <-chan bulkOut, release func(), what string) {
	t.Helper()
	select {
	case out := <-ch:
		release()
		t.Fatalf("%s finished while another process holds the live lock: %+v, %v", what, out.res, out.err)
	case <-time.After(blockWait):
	}
}

// R1: DeleteArchived changes the archive only under the live write lock.
func TestDeleteWaitsForLiveLock(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	release := holdLiveLock(t, e)
	ch := goBulk(func() (kanban.BulkResult, error) { return e.s.DeleteArchived(t.Context(), []int64{task.ID}) })
	wantBlocked(t, ch, release, "DeleteArchived")
	wantArchived(t, e.path, task.ID, "x")
	release()
	out := recvBulk(t, ch, "DeleteArchived did not finish")
	if out.err != nil {
		t.Fatalf("DeleteArchived: %v", out.err)
	}
	wantBulk(t, "DeleteArchived", out.res, keysOf(task.ID))
	wantNotArchived(t, e.path, task.ID)
}

// R1: restore step 2 changes the archive only under the live write lock.
func TestRestoreStepTwoWaitsForLiveLock(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	e.clk.Advance(time.Hour)
	reached, resume := pauseAt(t, e.s, "restore.committed")
	ch := goBulk(func() (kanban.BulkResult, error) { return e.s.RestoreTasks(t.Context(), []int64{task.ID}) })
	waitFor(t, reached, "restore did not reach restore.committed")
	release := holdLiveLock(t, e)
	close(resume)
	wantBlocked(t, ch, release, "restore step 2")
	wantArchived(t, e.path, task.ID, "x")
	release()
	out := recvBulk(t, ch, "RestoreTasks did not finish")
	if out.err != nil {
		t.Fatalf("RestoreTasks: %v", out.err)
	}
	wantBulk(t, "RestoreTasks", out.res, keysOf(task.ID))
	wantNotArchived(t, e.path, task.ID)
	wantContent(t, e.s, task)
}

// 5.5: an archive of lower ids after higher ids keeps each id_floor.
func TestIDFloorOnlyGoesUp(t *testing.T) {
	e := newArcEnv(t)
	low := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "low"})
	high := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "high"})
	for _, task := range []kanban.Task{low, high} {
		mustComment(t, e.s, task.ID, kanban.CommentInput{Body: "c"})
		mustAttach(t, e.s, task.ID, "a.txt", []byte("a"))
	}
	mustArchive(t, e.s, high.ID)
	mustArchive(t, e.s, low.ID)
	db := rawArc(t, e.path)
	for name, want := range map[string]int64{"tasks": high.ID, "comments": 2, "attachments": 2} {
		if got := queryInt(t, db, "SELECT seq FROM id_floor WHERE name = ?", name); got != want {
			t.Fatalf("id_floor %s = %d, want %d", name, got, want)
		}
	}
}

// GetAttachment does not return archived bytes that fail their SHA-256.
func TestArchivedAttachmentChecksBytes(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	a := mustAttach(t, e.s, task.ID, "a.txt", attachedBytes)
	mustArchive(t, e.s, task.ID)
	wantAttachment(t, e.s, a, attachedBytes)
	bad := bytes.Repeat([]byte("x"), len(attachedBytes))
	if _, err := rawArc(t, e.path).ExecContext(t.Context(), "UPDATE archived_attachments SET data = ? WHERE id = ?", bad, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, data, err := e.s.GetAttachment(t.Context(), a.ID); err == nil {
		t.Fatalf("GetAttachment of changed archived bytes = %q, want an error", data)
	}
}

// Restore keeps the created_at of each checklist.
func TestRestoreKeepsChecklistCreatedAt(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Checklists: []kanban.ChecklistInput{{Title: "c", Items: []kanban.ItemInput{{Text: "1"}}}}})
	q := "SELECT created_at FROM checklists WHERE task_id = ?"
	want := queryText(t, kanban.DB(e.s), q, task.ID)
	mustArchive(t, e.s, task.ID)
	e.clk.Advance(time.Hour)
	mustRestore(t, e.s, task.ID)
	if got := queryText(t, kanban.DB(e.s), q, task.ID); got != want {
		t.Fatalf("checklist created_at after restore = %q, want %q", got, want)
	}
}

// 16: archive, restore and delete open the archive before they ask for the live lock.
func TestArchiveOpensBeforeLiveLock(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, "a", "b", "c")
	mustArchive(t, e.s, tasks[1].ID, tasks[2].ID)
	calls := map[string]func(*kanban.Service) (kanban.BulkResult, error){
		"ArchiveTasks": func(s *kanban.Service) (kanban.BulkResult, error) {
			return s.ArchiveTasks(t.Context(), []int64{tasks[0].ID})
		},
		"RestoreTasks": func(s *kanban.Service) (kanban.BulkResult, error) {
			return s.RestoreTasks(t.Context(), []int64{tasks[1].ID})
		},
		"DeleteArchived": func(s *kanban.Service) (kanban.BulkResult, error) {
			return s.DeleteArchived(t.Context(), []int64{tasks[2].ID})
		},
	}
	for name, call := range calls {
		var s *kanban.Service
		var open []bool
		s = openAt(t, e.path, kanban.WithClock(e.clk.Now), kanban.WithWriteHook(func(kanban.Actor) {
			open = append(open, kanban.ArchiveDB(s) != nil)
		}))
		res, err := call(s)
		if err != nil || len(res.Keys) != 1 {
			t.Fatalf("%s = %+v, %v, want one key", name, res, err)
		}
		if len(open) == 0 || slices.Contains(open, false) {
			t.Fatalf("%s: archive open at each live write = %v, want all true", name, open)
		}
	}
}

// An archived task holds its role by id and created_at. Read and restore look up the live role.
// Restore never creates a role.
func TestArchivedRole(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, e arcEnv, r kanban.Role) // runs after the archive
		want   func(r kanban.Role) *kanban.Role            // the live role that the task gets; nil for none
		roles  int                                         // live roles after the restore
	}{
		{"kept", func(*testing.T, arcEnv, kanban.Role) {}, func(r kanban.Role) *kanban.Role { return &r }, 1},
		{"renamed", func(t *testing.T, e arcEnv, r kanban.Role) {
			if _, err := e.s.SaveRole(t.Context(), kanban.RoleInput{ID: r.ID, Name: "Tester", Instructions: ptr("new")}); err != nil {
				t.Fatal(err)
			}
		}, func(r kanban.Role) *kanban.Role { return &kanban.Role{ID: r.ID, Name: "Tester", Instructions: "new"} }, 1},
		{"deleted", func(t *testing.T, e arcEnv, r kanban.Role) {
			if err := e.s.DeleteRole(t.Context(), r.ID); err != nil {
				t.Fatal(err)
			}
		}, func(kanban.Role) *kanban.Role { return nil }, 0},
		{"same name made again", func(t *testing.T, e arcEnv, r kanban.Role) {
			if err := e.s.DeleteRole(t.Context(), r.ID); err != nil {
				t.Fatal(err)
			}
			mustRole(t, e.s, "QA", "Test it.")
		}, func(kanban.Role) *kanban.Role { return nil }, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newArcEnv(t)
			r := mustRole(t, e.s, "QA", "Test it.")
			task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "t", Role: "QA"})
			mustArchive(t, e.s, task.ID)
			e.clk.Advance(time.Hour)
			tt.change(t, e, r)
			wantArchivedRestoredRole(t, e, task.ID, tt.want(r))
			if n := len(mustRoles(t, e.s)); n != tt.roles {
				t.Fatalf("ListRoles has %d roles, want %d", n, tt.roles)
			}
		})
	}
}

// A live role that got the id of an archived role, as after a backup copied over the live file, does not attach.
func TestReusedRoleIDDoesNotAttach(t *testing.T) {
	e := newArcEnv(t)
	r := mustRole(t, e.s, "QA", "Test it.")
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "t", Role: "QA"})
	mustArchive(t, e.s, task.ID)
	if err := e.s.DeleteRole(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := kanban.DB(e.s).ExecContext(t.Context(), "UPDATE sqlite_sequence SET seq = ? WHERE name = 'roles'", r.ID-1); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	other := mustRole(t, e.s, "Other", "Do other work.")
	if other.ID != r.ID {
		t.Fatalf("precondition: Other has id %d, want the reused id %d", other.ID, r.ID)
	}
	wantArchivedRestoredRole(t, e, task.ID, nil)
	if roles := mustRoles(t, e.s); len(roles) != 1 || roles[0] != other {
		t.Fatalf("ListRoles = %+v, want only Other", roles)
	}
}

// A task with no role archives to a doc with no role field, and reads and restores with no role.
func TestDocWithoutRoleField(t *testing.T) {
	e := newArcEnv(t)
	mustRole(t, e.s, "QA", "")
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "t"})
	mustArchive(t, e.s, task.ID)
	var doc map[string]any
	if err := json.Unmarshal([]byte(wantArchived(t, e.path, task.ID, "t").JSON), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["role"]; ok {
		t.Fatalf("archive doc has a role field: %v", doc["role"])
	}
	wantArchivedRestoredRole(t, e, task.ID, nil)
}

// wantArchivedRestoredRole checks the role of an archived task, then restores it and checks the live role.
// GetArchivedTask shows the id and the name only. Restore gives no role event.
func wantArchivedRestoredRole(t *testing.T, e arcEnv, id int64, want *kanban.Role) {
	t.Helper()
	at, err := e.s.GetArchivedTask(t.Context(), id)
	if err != nil {
		t.Fatalf("GetArchivedTask: %v", err)
	}
	b, err := json.Marshal(at)
	if err != nil {
		t.Fatal(err)
	}
	start := eventHead(t, e.s)
	mustRestore(t, e.s, id)
	wantEventNames(t, eventsAfter(t, e.s, start), kanban.EventTaskRestored)
	got := mustGet(t, e.s, id)
	if want == nil {
		wantRole(t, "archived", at.Role, nil)
		if !strings.Contains(string(b), `"role":null`) {
			t.Fatalf("archived task JSON = %s, want role null", b)
		}
		wantRole(t, "restored", got.Role, nil)
		return
	}
	wantRole(t, "archived", at.Role, listRef(*want))
	if w := fmt.Sprintf(`"role":{"id":%d,"name":%q}`, want.ID, want.Name); !strings.Contains(string(b), w) {
		t.Fatalf("archived task JSON = %s, want %s", b, w)
	}
	wantRole(t, "restored", got.Role, fullRef(*want))
}
