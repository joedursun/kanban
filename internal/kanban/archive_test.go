package kanban_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the archive helpers and the S1 tests: file creation, states and R5.

// arcFile returns the path of archive.db for the live file at livePath.
func arcFile(livePath string) string {
	return filepath.Join(filepath.Dir(livePath), "archive", "archive.db")
}

// arcCopyFile returns the path of the rolling copy for the live file at livePath.
func arcCopyFile(livePath string) string {
	return filepath.Join(filepath.Dir(livePath), "archive", "archive-copy.db")
}

func fileExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %s: %v", path, err)
	}
	return err == nil
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rawArc opens archive.db with the driver and no service. Call it only when the file exists,
// because the driver makes a missing file.
func rawArc(t *testing.T, livePath string) *sql.DB {
	t.Helper()
	path := arcFile(livePath)
	if !fileExists(t, path) {
		t.Fatalf("rawArc: %s does not exist", path)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func queryInt(t *testing.T, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func queryText(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var s string
	if err := db.QueryRowContext(t.Context(), q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

// arcEnv is one live file with a fake clock. Each open call acts as one more process.
type arcEnv struct {
	path string
	clk  *fakeClock
	s    *kanban.Service
}

func newArcEnv(t *testing.T) arcEnv {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k.db")
	clk := newClock()
	return arcEnv{path: path, clk: clk, s: openAt(t, path, kanban.WithClock(clk.Now))}
}

// open opens one more service on the same files with the same clock.
func (e arcEnv) open(t *testing.T) *kanban.Service {
	t.Helper()
	return openAt(t, e.path, kanban.WithClock(e.clk.Now))
}

func keysOf(ids ...int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = kanban.TaskKey(id)
	}
	return out
}

// wantBulk checks the keys and the skips of a bulk result. A skip is "K-12 code".
func wantBulk(t *testing.T, what string, res kanban.BulkResult, keys []string, skips ...string) {
	t.Helper()
	if res.Keys == nil || res.Skipped == nil {
		t.Fatalf("%s: keys %v, skipped %v, want non-nil slices", what, res.Keys, res.Skipped)
	}
	if !slices.Equal(res.Keys, keys) {
		t.Fatalf("%s keys = %v, want %v", what, res.Keys, keys)
	}
	got := make([]string, len(res.Skipped))
	for i, s := range res.Skipped {
		got[i] = s.Key + " " + s.Code
		if s.Message == "" {
			t.Errorf("%s: skip of %s has no message", what, s.Key)
		}
	}
	if !slices.Equal(got, skips) {
		t.Fatalf("%s skipped = %v, want %v", what, got, skips)
	}
}

func mustArchive(t *testing.T, s *kanban.Service, ids ...int64) {
	t.Helper()
	res, err := s.ArchiveTasks(t.Context(), ids)
	if err != nil {
		t.Fatalf("ArchiveTasks(%v): %v", ids, err)
	}
	wantBulk(t, "ArchiveTasks", res, keysOf(ids...))
}

func mustStatus(t *testing.T, s *kanban.Service) kanban.ArchiveStatus {
	t.Helper()
	st, err := s.ArchiveStatus(t.Context())
	if err != nil {
		t.Fatalf("ArchiveStatus: %v", err)
	}
	return st
}

func mustRestore(t *testing.T, s *kanban.Service, ids ...int64) {
	t.Helper()
	res, err := s.RestoreTasks(t.Context(), ids)
	if err != nil {
		t.Fatalf("RestoreTasks(%v): %v", ids, err)
	}
	wantBulk(t, "RestoreTasks", res, keysOf(ids...))
}

func mustSettle(t *testing.T, s *kanban.Service, removed, conflicts []string) {
	t.Helper()
	rep, err := s.SettleArchive(t.Context())
	if err != nil {
		t.Fatalf("SettleArchive: %v", err)
	}
	if !slices.Equal(rep.Removed, removed) || !slices.Equal(rep.Conflicts, conflicts) {
		t.Fatalf("SettleArchive = removed %v, conflicts %v, want removed %v, conflicts %v", rep.Removed, rep.Conflicts, removed, conflicts)
	}
}

// liveCount returns the number of live task rows with id.
func liveCount(t *testing.T, s *kanban.Service, id int64) int64 {
	t.Helper()
	return queryInt(t, kanban.DB(s), "SELECT count(*) FROM tasks WHERE id = ?", id)
}

// wantNotLive checks that the live file has no row of id and that GetTask fails with not_found.
func wantNotLive(t *testing.T, s *kanban.Service, id int64) {
	t.Helper()
	if n := liveCount(t, s, id); n != 0 {
		t.Fatalf("live file has %d rows of %s, want 0", n, kanban.TaskKey(id))
	}
	_, err := s.GetTask(t.Context(), id)
	wantCode(t, err, kanban.CodeNotFound)
}

// arcRow is the plain columns of one archived_tasks row and its checked JSON.
type arcRow struct {
	Title, Status, UpdatedAt, ArchivedAt string
	Format                               int
	JSON                                 string
}

// readArcRow returns the row of id in archive.db, or nil when there is none.
// It checks the row format: gzip of JSON, SHA-256 of the JSON, format 1.
func readArcRow(t *testing.T, livePath string, id int64) *arcRow {
	t.Helper()
	if !fileExists(t, arcFile(livePath)) {
		return nil
	}
	var r arcRow
	var sum, doc []byte
	err := rawArc(t, livePath).QueryRowContext(t.Context(), `SELECT title, status, updated_at, archived_at, format, sha256, doc
		FROM archived_tasks WHERE id = ?`, id).Scan(&r.Title, &r.Status, &r.UpdatedAt, &r.ArchivedAt, &r.Format, &sum, &doc)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		t.Fatalf("read archive row %s: %v", kanban.TaskKey(id), err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(doc))
	if err != nil {
		t.Fatalf("archive row %s: doc is not gzip: %v", kanban.TaskKey(id), err)
	}
	js, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("archive row %s: gunzip: %v", kanban.TaskKey(id), err)
	}
	if got := sha256.Sum256(js); !bytes.Equal(got[:], sum) {
		t.Fatalf("archive row %s: sha256 %x, want %x", kanban.TaskKey(id), sum, got)
	}
	if !json.Valid(js) || r.Format != 1 {
		t.Fatalf("archive row %s: format %d, valid JSON %v, want 1, true", kanban.TaskKey(id), r.Format, json.Valid(js))
	}
	r.JSON = string(js)
	return &r
}

// jsonText returns s as it appears inside a JSON string.
func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// wantArchived checks that archive.db has a valid row of id with the title and each text part in its doc.
func wantArchived(t *testing.T, livePath string, id int64, title string, parts ...string) *arcRow {
	t.Helper()
	r := readArcRow(t, livePath, id)
	if r == nil {
		t.Fatalf("archive.db has no row of %s", kanban.TaskKey(id))
	}
	if r.Title != title {
		t.Fatalf("archive row %s title = %q, want %q", kanban.TaskKey(id), r.Title, title)
	}
	for _, p := range append([]string{title}, parts...) {
		if !strings.Contains(r.JSON, jsonText(p)) {
			t.Fatalf("archive doc of %s does not contain %q", kanban.TaskKey(id), p)
		}
	}
	return r
}

// wantNotArchived checks that archive.db has no row of id in any table.
func wantNotArchived(t *testing.T, livePath string, id int64) {
	t.Helper()
	if !fileExists(t, arcFile(livePath)) {
		return
	}
	db := rawArc(t, livePath)
	for _, q := range []string{
		"SELECT count(*) FROM archived_tasks WHERE id = ?",
		"SELECT count(*) FROM archived_labels WHERE task_id = ?",
		"SELECT count(*) FROM archived_attachments WHERE task_id = ?",
	} {
		if n := queryInt(t, db, q, id); n != 0 {
			t.Fatalf("%s with id %d = %d, want 0", q, id, n)
		}
	}
}

// ftsHits returns the rowids of archive_fts that match one word.
func ftsHits(t *testing.T, livePath, word string) []int64 {
	t.Helper()
	rows, err := rawArc(t, livePath).QueryContext(t.Context(), "SELECT rowid FROM archive_fts WHERE archive_fts MATCH ? ORDER BY rowid", word)
	if err != nil {
		t.Fatalf("fts match %q: %v", word, err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// richTask is a task with every kind of content, and the bytes of its attachments.
type richTask struct {
	task kanban.Task // GetTask after the setup
	atts []kanban.Attachment
	data [][]byte
}

// richDescription has unicode text and a reference to an attachment.
const richDescription = "Füße 🚀 日本語\nSecond line with `code` and ümlauts.\n\nzebracorn"

// seedRich makes a Done task in project Kanban with two labels, three link kinds, two checklists
// with done items, an edited thread with a reply, a second thread and three attachments.
func seedRich(t *testing.T, s *kanban.Service, clk *fakeClock) richTask {
	t.Helper()
	ctx := t.Context()
	if _, err := s.FindProject(ctx, "Kanban"); err != nil {
		if _, err := s.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban", Color: "#eb5757"}); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
	}
	for name, color := range map[string]string{"bug": "#f2994a", "ünï": "#bb87fc"} {
		if _, err := s.FindLabel(ctx, name); err != nil {
			if _, err := s.SaveLabel(ctx, kanban.LabelInput{Name: name, Color: color}); err != nil {
				t.Fatalf("SaveLabel(%q): %v", name, err)
			}
		}
	}
	task := mustCreate(t, s, kanban.CreateTaskInput{
		Title: "Rich ✓ 日本 task", Description: richDescription, Status: kanban.InProgress,
		Assignee: kanban.AuthorAgent, AssigneeName: worker, Project: "Kanban", Labels: []string{"ünï", "bug"},
		Links: []string{"PRO-1256", "https://github.com/o/r/pull/7", "https://example.com/a?b=c"},
		Checklists: []kanban.ChecklistInput{
			{Title: "Steps", Ordered: true, Items: []kanban.ItemInput{{Text: "one"}, {Text: "two"}, {Text: "three"}}},
			{Title: "Notes ✓", Items: []kanban.ItemInput{{Text: "α"}, {Text: "β"}}},
		},
	})
	done := []int64{task.Checklists[0].Items[0].ID, task.Checklists[1].Items[1].ID}
	if _, err := s.SetItemsDone(ctx, done, true); err != nil {
		t.Fatalf("SetItemsDone: %v", err)
	}
	clk.Advance(time.Minute)
	first := mustComment(t, s, task.ID, kanban.CommentInput{Body: "first 💬 comment"}).Comments[0]
	agent := kanban.WithActor(ctx, kanban.AgentActor(worker))
	if _, err := s.AddComment(agent, task.ID, kanban.CommentInput{Body: "re: 日本 reply", ParentID: first.ID}); err != nil {
		t.Fatalf("AddComment reply: %v", err)
	}
	clk.Advance(time.Minute)
	if _, err := s.EditComment(ctx, first.ID, "first 💬 comment, edited"); err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	mustComment(t, s, task.ID, kanban.CommentInput{Body: "second thread"})
	bin := make([]byte, 256)
	for i := range bin {
		bin[i] = byte(i)
	}
	rt := richTask{data: [][]byte{pngData, []byte("notes ü 日本\n"), bin}}
	for i, name := range []string{"shot.png", "notes.txt", "blob.bin"} {
		rt.atts = append(rt.atts, mustAttach(t, s, task.ID, name, rt.data[i]))
	}
	clk.Advance(time.Minute)
	mustMove(t, s, task.ID, kanban.MoveInput{Status: kanban.Done})
	// The move to Done hands the task back to the user. Give it to the worker again, so the round trip must keep the name.
	mustUpdate(t, s, task.ID, kanban.UpdateTaskInput{Assignee: ptr(kanban.AuthorAgent), AssigneeName: ptr(worker)})
	rt.task = mustGet(t, s, task.ID)
	return rt
}

// wantRichAttachments checks the metadata and the bytes of each attachment of rt.
func wantRichAttachments(t *testing.T, s *kanban.Service, rt richTask) {
	t.Helper()
	for i, a := range rt.atts {
		wantAttachment(t, s, a, rt.data[i])
	}
}

// contentOf returns the JSON of the parts of a task that archive and restore keep.
// It leaves out position, updated_at, the project id and the checklist and item ids.
func contentOf(task kanban.Task) string {
	type item struct {
		Text          string
		Done, Blocked bool
	}
	type checklist struct {
		Title   string
		Ordered bool
		Next    int // index of NextItemID, -1 for none
		Items   []item
	}
	c := struct {
		ID                      int64
		Key, Title, Description string
		Status                  kanban.Status
		Assignee                kanban.Author
		AssigneeName            string
		Project                 *[2]string
		Labels                  [][2]string
		Links                   []kanban.Link
		Progress                kanban.Progress
		CommentCount            int
		CreatedAt               string
		CompletedAt             *string
		Checklists              []checklist
		Comments                []kanban.Thread
	}{
		ID: task.ID, Key: task.Key, Title: task.Title, Description: task.Description, Status: task.Status,
		Assignee: task.Assignee, AssigneeName: task.AssigneeName, Links: task.Links, Progress: task.ChecklistProgress,
		CommentCount: task.CommentCount, CreatedAt: task.CreatedAt.UTC().Format(time.RFC3339), Comments: task.Comments,
	}
	if task.Project != nil {
		c.Project = &[2]string{task.Project.Name, task.Project.Color}
	}
	for _, l := range task.Labels {
		c.Labels = append(c.Labels, [2]string{l.Name, l.Color})
	}
	if task.CompletedAt != nil {
		v := task.CompletedAt.UTC().Format(time.RFC3339)
		c.CompletedAt = &v
	}
	for _, cl := range task.Checklists {
		out := checklist{Title: cl.Title, Ordered: cl.Ordered, Next: -1}
		for i, it := range cl.Items {
			out.Items = append(out.Items, item{it.Text, it.Done, it.Blocked})
			if cl.NextItemID != nil && *cl.NextItemID == it.ID {
				out.Next = i
			}
		}
		c.Checklists = append(c.Checklists, out)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(b)
}

// wantContent checks that the live task id has the content of want.
func wantContent(t *testing.T, s *kanban.Service, want kanban.Task) kanban.Task {
	t.Helper()
	got := mustGet(t, s, want.ID)
	if g, w := contentOf(got), contentOf(want); g != w {
		t.Fatalf("content of %s:\n%s\nwant:\n%s", want.Key, g, w)
	}
	return got
}

// wantUnavailable checks that err is unavailable and that its message contains each part.
func wantUnavailable(t *testing.T, err error, parts ...string) {
	t.Helper()
	wantCode(t, err, kanban.CodeUnavailable)
	wantMessage(t, err, parts...)
}

// wantArcState checks the state and the message that the archive of s has after one open.
func wantArcState(t *testing.T, s *kanban.Service, create bool, want kanban.ArchiveState, msg ...string) error {
	t.Helper()
	got, gotMsg, err := kanban.OpenArchiveState(t.Context(), s, create)
	if got != want {
		t.Fatalf("archive state = %q (message %q, err %v), want %q", got, gotMsg, err, want)
	}
	for _, m := range msg {
		if !strings.Contains(gotMsg, m) {
			t.Fatalf("archive message %q does not contain %q", gotMsg, m)
		}
	}
	return err
}

// wantBoardWorks checks R5: the board reads and writes, and an archive call fails with unavailable.
func wantBoardWorks(t *testing.T, s *kanban.Service, msg ...string) {
	t.Helper()
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "still works"})
	if got := mustList(t, s, kanban.TaskFilter{View: "all"}); !slices.Contains(taskIDs(got), task.ID) {
		t.Fatalf("ListTasks does not list the new task %d", task.ID)
	}
	_, err := s.ArchiveTasks(t.Context(), []int64{task.ID})
	wantUnavailable(t, err, msg...)
	wantContent(t, s, task)
	_, err = s.RestoreTasks(t.Context(), []int64{task.ID})
	wantUnavailable(t, err, msg...)
	_, err = s.DeleteArchived(t.Context(), []int64{task.ID})
	wantUnavailable(t, err, msg...)
}

// R5: Open, writes and reads do not make or open the archive.
func TestOpenDoesNotTouchArchive(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustList(t, e.s, kanban.TaskFilter{View: "all"})
	mustGet(t, e.s, task.ID)
	if dir := filepath.Dir(arcFile(e.path)); fileExists(t, dir) {
		t.Fatalf("%s exists after Open, CreateTask, ListTasks and GetTask", dir)
	}
}

func TestNewArchiveFile(t *testing.T) {
	e := newArcEnv(t)
	// A second service, so the state none of this open does not stay on e.s.
	if err := wantArcState(t, e.open(t), false, kanban.ArchiveNone); fileExists(t, arcFile(e.path)) {
		t.Fatalf("an open with no create made archive.db (err %v)", err)
	}
	if err := wantArcState(t, e.s, true, kanban.ArchiveOK); err != nil {
		t.Fatalf("open with create: %v", err)
	}

	dir := filepath.Dir(arcFile(e.path))
	for path, mode := range map[string]os.FileMode{dir: 0o700, arcFile(e.path): 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != mode {
			t.Fatalf("%s mode = %o, want %o", path, got, mode)
		}
	}
	db := rawArc(t, e.path)
	if v := queryInt(t, db, "PRAGMA user_version"); v != 1 {
		t.Fatalf("user_version = %d, want 1", v)
	}
	if v := queryInt(t, db, "PRAGMA auto_vacuum"); v != 2 {
		t.Fatalf("auto_vacuum = %d, want 2 (incremental)", v)
	}
	if m := queryText(t, db, "PRAGMA journal_mode"); m != "wal" {
		t.Fatalf("journal_mode = %q, want wal", m)
	}
	for _, table := range []string{"archived_tasks", "archived_labels", "archived_attachments", "id_floor", "archive_meta", "archive_fts"} {
		if n := queryInt(t, db, "SELECT count(*) FROM sqlite_master WHERE name = ?", table); n != 1 {
			t.Fatalf("table %s is missing", table)
		}
	}
	if got, want := queryText(t, db, "SELECT value FROM archive_meta WHERE key = 'board_epoch'"), epochOf(t, e.s); got != want {
		t.Fatalf("board_epoch = %q, want the live epoch %q", got, want)
	}
	// R3: each archive connection runs with synchronous=FULL.
	arc := kanban.ArchiveDB(e.s)
	if arc == nil {
		t.Fatal("ArchiveDB is nil after an open")
	}
	var conns []*sql.Conn
	for range 3 {
		c, err := arc.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		if v := queryInt(t, c, "PRAGMA synchronous"); v != 2 {
			t.Fatalf("archive conn %d synchronous = %d, want 2", i, v)
		}
		if v := queryInt(t, c, "PRAGMA secure_delete"); v != 1 {
			t.Fatalf("archive conn %d secure_delete = %d, want 1", i, v)
		}
		c.Close()
	}
}

// R4: the board had an archive and archive.db is gone. No new file appears.
func TestArchiveMissingAfterMarker(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(arcFile(e.path) + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}

	s := e.open(t)
	err := wantArcState(t, s, true, kanban.ArchiveMissing, "archive.db is missing", "kanban archive recover")
	wantUnavailable(t, err, "kanban archive recover")
	wantBoardWorks(t, s, "kanban archive recover")
	if fileExists(t, arcFile(e.path)) {
		t.Fatal("archive.db exists again, want no new file (R4)")
	}
}

// R4: only the rolling copy exists. No new file appears.
func TestArchiveMissingWithOnlyCopy(t *testing.T) {
	e := newArcEnv(t)
	if err := os.MkdirAll(filepath.Dir(arcCopyFile(e.path)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arcCopyFile(e.path), []byte("copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := wantArcState(t, e.s, true, kanban.ArchiveMissing, "kanban archive recover")
	wantUnavailable(t, err)
	wantBoardWorks(t, e.s)
	if fileExists(t, arcFile(e.path)) {
		t.Fatal("archive.db exists, want no new file next to a copy (R4)")
	}
	if got := readFile(t, arcCopyFile(e.path)); string(got) != "copy" {
		t.Fatalf("copy bytes = %q, want them unchanged", got)
	}
}

func TestArchiveDamaged(t *testing.T) {
	e := newArcEnv(t)
	garbage := bytes.Repeat([]byte("not a database "), 600)
	if err := os.MkdirAll(filepath.Dir(arcFile(e.path)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arcFile(e.path), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	err := wantArcState(t, e.s, true, kanban.ArchiveDamaged, "archive.db is damaged", "kanban archive recover")
	wantUnavailable(t, err, "kanban archive recover")
	wantBoardWorks(t, e.s)
	// A second process sees the same state.
	s2 := e.open(t)
	wantArcState(t, s2, true, kanban.ArchiveDamaged)
	wantBoardWorks(t, s2)
	if got := readFile(t, arcFile(e.path)); !bytes.Equal(got, garbage) {
		t.Fatal("the bytes of the damaged archive.db changed")
	}
}

func TestArchiveTooNew(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "kept"})
	mustArchive(t, e.s, task.ID)
	if _, err := rawArc(t, e.path).ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}

	s := e.open(t)
	err := wantArcState(t, s, true, kanban.ArchiveTooNew, "archive.db is from a newer kanban. Upgrade kanban.")
	wantUnavailable(t, err, "Upgrade kanban")
	wantBoardWorks(t, s, "Upgrade kanban")
	db := rawArc(t, e.path)
	if v := queryInt(t, db, "PRAGMA user_version"); v != 99 {
		t.Fatalf("user_version = %d, want 99 unchanged", v)
	}
	wantArchived(t, e.path, task.ID, "kept")
}

// Two board files in one directory: the second one does not take an archive with rows.
func TestArchiveForeign(t *testing.T) {
	dir := t.TempDir()
	clk := newClock()
	aPath := filepath.Join(dir, "a.db")
	a := openAt(t, aPath, kanban.WithClock(clk.Now))
	b := openAt(t, filepath.Join(dir, "b.db"), kanban.WithClock(clk.Now))
	task := mustCreate(t, a, kanban.CreateTaskInput{Title: "of a"})
	mustArchive(t, a, task.ID)

	msg := "archive.db belongs to another board file, named a.db. Move the archive folder away to start a new archive."
	err := wantArcState(t, b, true, kanban.ArchiveForeign, msg)
	wantUnavailable(t, err, msg)
	wantBoardWorks(t, b, msg)

	wantArchived(t, aPath, task.ID, "of a")
	if got := queryText(t, rawArc(t, aPath), "SELECT value FROM archive_meta WHERE key = 'board_epoch'"); got != epochOf(t, a) {
		t.Fatalf("board_epoch = %q, want the epoch of a %q", got, epochOf(t, a))
	}
	if err := wantArcState(t, a, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("the owner board: %v", err)
	}
}

// An empty archive with another epoch goes to the board that opens it.
func TestEmptyForeignArchiveIsTaken(t *testing.T) {
	dir := t.TempDir()
	clk := newClock()
	a := openAt(t, filepath.Join(dir, "a.db"), kanban.WithClock(clk.Now))
	bPath := filepath.Join(dir, "b.db")
	b := openAt(t, bPath, kanban.WithClock(clk.Now))
	if err := wantArcState(t, a, true, kanban.ArchiveOK); err != nil {
		t.Fatal(err)
	}

	if err := wantArcState(t, b, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("open of an empty archive with another epoch: %v", err)
	}
	if got := queryText(t, rawArc(t, bPath), "SELECT value FROM archive_meta WHERE key = 'board_epoch'"); got != epochOf(t, b) {
		t.Fatalf("board_epoch = %q, want the epoch of b %q", got, epochOf(t, b))
	}
	task := mustCreate(t, b, kanban.CreateTaskInput{Title: "of b"})
	mustArchive(t, b, task.ID)
	wantArchived(t, bPath, task.ID, "of b")
}

// Archive calls other than ArchiveTasks do not make the archive. In state none, restore and delete skip each id with not_found (12.36).
func TestArchiveNoneForOtherCalls(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	res, err := e.s.RestoreTasks(t.Context(), []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "RestoreTasks", res, []string{}, task.Key+" not_found")
	res, err = e.s.DeleteArchived(t.Context(), []int64{task.ID})
	if err != nil {
		t.Fatal(err)
	}
	wantBulk(t, "DeleteArchived", res, []string{}, task.Key+" not_found")
	if fileExists(t, arcFile(e.path)) {
		t.Fatal("a restore or a delete made archive.db")
	}
	wantContent(t, e.s, task)
}

// vacuumCopy writes a copy of the live file of s to dst.
func vacuumCopy(t *testing.T, s *kanban.Service, dst string) {
	t.Helper()
	if _, err := kanban.DB(s).ExecContext(t.Context(), "VACUUM INTO ?", dst); err != nil {
		t.Fatal(err)
	}
}

// 14: a backup of the live file next to it has the same epoch. Its cleanup must not touch the archive.
func TestBackupCopyInSameDirIsForeign(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x", Description: "kept"})
	bak := e.path + ".v9-backup.bak"
	vacuumCopy(t, e.s, bak)
	mustArchive(t, e.s, task.ID)
	row := wantArchived(t, e.path, task.ID, "x", "kept")

	b := openAt(t, bak, kanban.WithClock(e.clk.Now))
	_, err := b.SettleArchive(t.Context())
	wantUnavailable(t, err, "archive.db belongs to another board file, named k.db.", "Move the archive folder away")
	if again := wantArchived(t, e.path, task.ID, "x", "kept"); *again != *row {
		t.Fatalf("archive row = %+v, want %+v", again, row)
	}
	if err := wantArcState(t, e.s, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("the owner board: %v", err)
	}
}

// 14: the restore steps of the migrations README copy a backup over the live file. The archive stays bound and nothing is lost.
func TestBackupRestoredOverLiveFile(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	edited := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "edited", Description: "before"})
	same := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "same", Description: "same text"})
	bak := e.path + ".v9-backup.bak"
	vacuumCopy(t, e.s, bak)
	e.clk.Advance(time.Hour)
	edited = mustUpdate(t, e.s, edited.ID, kanban.UpdateTaskInput{Description: ptr("after")})
	mustArchive(t, e.s, edited.ID, same.ID)
	row := wantArchived(t, e.path, edited.ID, "edited", "after")
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.path, readFile(t, bak), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(e.path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}

	s := e.open(t)
	mustSettle(t, s, keysOf(same.ID), keysOf(edited.ID))
	wantContent(t, s, same)
	if got := mustGet(t, s, edited.ID); got.Description != "before" {
		t.Fatalf("live description = %q, want the backup copy", got.Description)
	}
	if again := wantArchived(t, e.path, edited.ID, "edited", "after"); *again != *row {
		t.Fatalf("archive row = %+v, want %+v", again, row)
	}
	if next := mustCreate(t, s, kanban.CreateTaskInput{Title: "next"}); next.ID <= same.ID {
		t.Fatalf("next task id = %d, want above %d", next.ID, same.ID)
	}
	if _, err := s.DeleteArchived(ctx, []int64{edited.ID}); err != nil {
		t.Fatalf("DeleteArchived on the restored board: %v", err)
	}
}

// 15: a cancelled context while the archive opens is a plain error. It sets no state.
func TestArchiveOpenCancelIsNotDamage(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "x"})
	mustArchive(t, e.s, task.ID)
	s := e.open(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state, msg, err := kanban.OpenArchiveState(ctx, s, false)
	if !errors.Is(err, context.Canceled) || state == kanban.ArchiveDamaged || strings.Contains(err.Error()+msg, "recover") {
		t.Fatalf("open with a cancelled context = state %q, message %q, err %v, want context.Canceled and no damage", state, msg, err)
	}
	if err := wantArcState(t, s, false, kanban.ArchiveOK); err != nil {
		t.Fatalf("open after the cancel: %v", err)
	}
	wantArchived(t, e.path, task.ID, "x")
}
