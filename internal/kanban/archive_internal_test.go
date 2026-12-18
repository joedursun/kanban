package kanban

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// This file is an internal test of the row format, the migration runner on the archive, and an old service.

func sampleDoc() archiveDoc {
	parent := int64(40)
	edited := "2026-07-24T15:10:00Z"
	completed := "2026-07-24T16:00:00Z"
	return archiveDoc{
		Format: 1,
		Task: docTask{
			ID: 12, Title: "Füße 🚀 日本語", Description: "", Status: Done, Assignee: AuthorAgent, AssigneeName: "worker-k31",
			Position: 3, CreatedAt: "2026-07-24T15:04:05Z", UpdatedAt: "2026-07-24T16:00:00Z", CompletedAt: &completed,
		},
		Project:    &docProject{ID: 3, Name: "Kanban", Color: "#4cb782", Description: "ü", CreatedAt: "2026-01-02T03:04:05Z"},
		Labels:     []ArchivedLabel{{Name: "bug", Color: "#eb5757"}, {Name: "ünï", Color: "#bb87fc"}},
		Links:      []Link{{Kind: LinkTicket, Label: "PRO-1256"}, {Kind: LinkPR, Label: "#7", URL: "https://github.com/o/r/pull/7"}, {Kind: LinkURL, Label: "example.com", URL: "https://example.com/"}},
		Checklists: []docChecklist{{ID: 5, Title: "Steps", Ordered: true, CreatedAt: "2026-07-24T15:04:05Z", Items: []docItem{{ID: 8, Text: "α", Done: true}, {ID: 9, Text: "β"}}}},
		Comments: []docComment{
			{ID: 40, Author: AuthorUser, Body: "first 💬", CreatedAt: "2026-07-24T15:05:00Z", EditedAt: &edited},
			{ID: 41, ParentID: &parent, Author: AuthorAgent, Body: "re: 日本", CreatedAt: "2026-07-24T15:06:00Z"},
		},
		Attachments: []docAttachment{{ID: 7, Name: "shot.png", ContentType: "image/png", Size: 70, CreatedAt: "2026-07-24T15:07:00Z", SHA256: strings.Repeat("ab", 32)}},
	}
}

// gunzip returns the bytes inside a gzip stream.
func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func gzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDocRoundTrip(t *testing.T) {
	want := sampleDoc()
	doc, sum, err := encodeDoc(want)
	if err != nil {
		t.Fatalf("encodeDoc: %v", err)
	}
	js := gunzip(t, doc)
	if h := sha256.Sum256(js); !bytes.Equal(sum, h[:]) {
		t.Fatalf("sum = %x, want SHA-256 of the JSON %x", sum, h)
	}
	if !json.Valid(js) || !bytes.Contains(js, []byte(`"format":1`)) {
		t.Fatalf("doc JSON = %s, want valid JSON with format 1", js)
	}
	got, err := decodeDoc(doc, sum)
	if err != nil {
		t.Fatalf("decodeDoc: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decodeDoc = %+v, want %+v", got, want)
	}
}

// A doc holds its role by id and created_at. A doc with no role has no role field, as a doc from before roles.
func TestDocRole(t *testing.T) {
	js, err := json.Marshal(sampleDoc())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(js, []byte(`"role"`)) {
		t.Fatalf("doc with no role = %s, want no role field", js)
	}

	want := sampleDoc()
	want.Role = &docRole{ID: 4, CreatedAt: "2026-07-01T00:00:00Z"}
	doc, sum, err := encodeDoc(want)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(gunzip(t, doc), []byte(`"role":{"id":4,"created_at":"2026-07-01T00:00:00Z"}`)) {
		t.Fatalf("doc JSON = %s, want the role id and created_at", gunzip(t, doc))
	}
	got, err := decodeDoc(doc, sum)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decodeDoc = %+v, %v, want %+v", got, err, want)
	}

	old := []byte(`{"format":1,"task":{"id":1,"title":"t","description":"","status":"todo","assignee":"user","assignee_name":"",` +
		`"position":0,"created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T03:04:05Z","completed_at":null,"restored_at":null},` +
		`"project":null,"labels":[],"links":[],"checklists":[],"comments":[],"attachments":[]}`)
	h := sha256.Sum256(old)
	got, err = decodeDoc(gzipBytes(t, old), h[:])
	if err != nil || got.Role != nil || got.Task.Title != "t" {
		t.Fatalf("decodeDoc of a doc from before roles = %+v, %v, want title t and no role", got, err)
	}
}

// One changed byte fails the check, in the JSON or in the gzip stream.
func TestDocChecksumMismatch(t *testing.T) {
	doc, sum, err := encodeDoc(sampleDoc())
	if err != nil {
		t.Fatal(err)
	}
	js := gunzip(t, doc)
	i := bytes.Index(js, []byte("PRO-1256"))
	if i < 0 {
		t.Fatal("the JSON has no PRO-1256")
	}
	changed := bytes.Clone(js)
	changed[i+4] = '9'
	_, err = decodeDoc(gzipBytes(t, changed), sum)
	if err == nil || CodeOf(err) != "internal" {
		t.Fatalf("decodeDoc of a changed JSON byte = %v (code %q), want an internal error", err, CodeOf(err))
	}

	flipped := bytes.Clone(doc)
	flipped[len(flipped)/2] ^= 0xff
	if _, err := decodeDoc(flipped, sum); err == nil || CodeOf(err) != "internal" {
		t.Fatalf("decodeDoc of a changed gzip byte = %v (code %q), want an internal error", err, CodeOf(err))
	}

	badSum := bytes.Clone(sum)
	badSum[0] ^= 1
	if _, err := decodeDoc(doc, badSum); err == nil || CodeOf(err) != "internal" {
		t.Fatalf("decodeDoc with a changed sum = %v, want an internal error", err)
	}
}

func TestDocFormatTooNew(t *testing.T) {
	d := sampleDoc()
	d.Format = 2
	js, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(js)
	_, err = decodeDoc(gzipBytes(t, js), h[:])
	if CodeOf(err) != CodeUnavailable {
		t.Fatalf("decodeDoc of format 2 = %v (code %q), want unavailable", err, CodeOf(err))
	}
	if msg := err.Error(); msg != "archive row K-12 has format 2, upgrade kanban" {
		t.Fatalf("message = %q", msg)
	}
}

// realArchiveMigrations returns a copy of the embedded archive migration files.
func realArchiveMigrations(t *testing.T) fstest.MapFS {
	t.Helper()
	files, err := fs.Glob(archiveMigrations, "archive_migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("archive migrations = %v, %v", files, err)
	}
	fsys := fstest.MapFS{}
	for _, name := range files {
		data, err := fs.ReadFile(archiveMigrations, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data}
	}
	return fsys
}

const archiveGlob = "archive_migrations/*.sql"

// newArchiveAt makes a live file and its archive at version 1, then closes the service.
// It returns the path of archive.db.
func newArchiveAt(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k.db")
	s := openInternal(t, path)
	if _, err := s.archive(t.Context(), true); err != nil {
		t.Fatalf("archive open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.Dir(path), "archive", "archive.db")
}

// The live runner also migrates the archive: a second archive file applies after a backup.
func TestArchiveRunnerAppliesNextFile(t *testing.T) {
	arc := newArchiveAt(t)
	fsys := realArchiveMigrations(t)
	fsys["archive_migrations/0002_synthetic.sql"] = &fstest.MapFile{Data: []byte(syntheticSQL)}
	db := rawDB(t, arc)
	if v := userVersion(t, db); v != 1 {
		t.Fatalf("user_version = %d, want 1", v)
	}
	if err := migrate(t.Context(), db, func() time.Time { return backupTime }, fsys, archiveGlob, arc); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if v := userVersion(t, db); v != 2 {
		t.Fatalf("user_version = %d, want 2", v)
	}
	for _, table := range []string{"synthetic", "archived_tasks", "id_floor"} {
		if !tableExists(t, db, table) {
			t.Fatalf("table %s is missing", table)
		}
	}
	bak := backupName(arc, 1, backupTime)
	if got := backups(t, arc, "v*"); len(got) != 1 || got[0] != bak {
		t.Fatalf("backups = %v, want [%s]", got, bak)
	}
	if v := userVersion(t, rawDB(t, bak)); v != 1 {
		t.Fatalf("backup user_version = %d, want 1", v)
	}
	// A second run changes nothing and writes no backup.
	if err := migrate(t.Context(), db, func() time.Time { return backupTime.Add(time.Hour) }, fsys, archiveGlob, arc); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := backups(t, arc, "v*"); len(got) != 1 {
		t.Fatalf("backups after a second run = %v, want one", got)
	}
}

func TestArchiveRunnerSchemaTooNew(t *testing.T) {
	arc := newArchiveAt(t)
	db := rawDB(t, arc)
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	err := migrate(t.Context(), db, time.Now, realArchiveMigrations(t), archiveGlob, arc)
	if !errors.Is(err, errSchemaTooNew) {
		t.Fatalf("migrate of version 99 = %v, want errSchemaTooNew", err)
	}
	if !strings.Contains(err.Error(), "upgrade kanban") {
		t.Fatalf("error %q does not tell the user to upgrade", err)
	}
	if v := userVersion(t, db); v != 99 {
		t.Fatalf("user_version = %d, want 99", v)
	}
}

// A service that opened the live file before migration 0009 keeps working, as an old binary does.
func TestOldServiceAfterArchiveMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	old := openFS(t, path, migrationsThrough(t, 8))
	if v := userVersion(t, old.db); v != 8 {
		t.Fatalf("user_version = %d, want 8", v)
	}
	s := openInternal(t, path)
	if v := userVersion(t, s.db); v != latestMigration(t) || latestMigration(t) < 9 {
		t.Fatalf("user_version = %d, want %d (9 or more)", v, latestMigration(t))
	}
	ctx := t.Context()
	archived, err := s.CreateTask(ctx, CreateTaskInput{Title: "archived"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchiveTasks(ctx, []int64{archived.ID}); err != nil {
		t.Fatalf("ArchiveTasks: %v", err)
	}

	task, err := old.CreateTask(ctx, CreateTaskInput{Title: "by old"})
	if err != nil {
		t.Fatalf("old CreateTask: %v", err)
	}
	if task.ID <= archived.ID {
		t.Fatalf("old CreateTask id = %d, want above the archived id %d", task.ID, archived.ID)
	}
	if _, err := old.MoveTask(ctx, task.ID, MoveInput{Status: Done}); err != nil {
		t.Fatalf("old MoveTask: %v", err)
	}
	tasks, err := old.ListTasks(ctx, TaskFilter{View: "all"})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("old ListTasks = %v, %v, want only %d", tasks, err, task.ID)
	}
	_, err = old.GetTask(ctx, archived.ID)
	if CodeOf(err) != CodeNotFound {
		t.Fatalf("old GetTask of the archived id = %v, want not_found", err)
	}
	if got, err := s.GetTask(ctx, task.ID); err != nil || got.Status != Done || got.CompletedAt == nil {
		t.Fatalf("new GetTask of the old task = %+v, %v, want done with completed_at", got, err)
	}
}

// codeErr is an error with a SQLite result code.
type codeErr int

func (c codeErr) Error() string { return fmt.Sprintf("sqlite code %d", int(c)) }
func (c codeErr) Code() int     { return int(c) }

// 15: a CORRUPT code from the live file does not mark a sound archive.
func TestArcFailNeedsArchiveDamage(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))
	if _, err := s.archive(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := s.arcFail(t.Context(), codeErr(sqliteCorrupt)); err == nil {
		t.Fatal("arcFail returned nil")
	}
	if _, err := s.archive(t.Context(), false); err != nil {
		t.Fatalf("archive after a live CORRUPT error = %v, want ok", err)
	}
}

// 17: pinned discards a connection whose pragma does not go back, as in an open transaction.
func TestPinnedReadsPragmaBack(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))
	ctx := t.Context()
	err := pinned(ctx, s.db, "foreign_keys", 0, 1, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "BEGIN")
		return err
	})
	if err == nil {
		t.Fatal("pinned = nil, want an error for the pragma that stays off")
	}
	var conns []*sql.Conn
	for range 4 {
		c, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		var fk int
		if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
			t.Fatalf("conn %d foreign_keys = %d, %v, want 1", i, fk, err)
		}
		c.Close()
	}
}

// 12.15 and 12.32: these codes do not show damage. They give a plain error that does not name recover.
func TestNotDamageCodes(t *testing.T) {
	for _, code := range []int{3, sqliteBusy, sqliteLocked, 8, 10, 13, 14} {
		state, msg, err := unread(t.Context(), codeErr(code))
		if state != "" || msg != "" || err == nil || strings.Contains(err.Error(), "recover") {
			t.Errorf("unread(code %d) = %q, %q, %v, want a plain error and no state", code, state, msg, err)
		}
	}
	for _, code := range []int{sqliteCorrupt, sqliteNotADB} {
		if state, _, _ := unread(t.Context(), codeErr(code)); state != ArchiveDamaged {
			t.Errorf("unread(code %d) state = %q, want damaged", code, state)
		}
	}
}

// A board path with pattern characters still shows the recovering sets and loses its temp files.
func TestArchiveFilesInPatternPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "boards [work")
	path := filepath.Join(dir, "archive.db")
	set := path + ".recovering-1"
	for _, p := range []string{set, set + "-wal", path + ".tmp-1"} {
		if err := ensureFile(p); err != nil {
			t.Fatal(err)
		}
	}
	sets, err := recoveringSets(path)
	if err != nil || !slices.Equal(sets, []string{set}) {
		t.Fatalf("recoveringSets(%q) = %v, %v, want [%s]", path, sets, err, set)
	}
	removeTemps(path + ".tmp-")
	if _, err := os.Stat(path + ".tmp-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat of the temp file after removeTemps = %v, want not exist", err)
	}
}

// A cancelled context during the quick_check of arcFail does not mark the archive damaged.
func TestArcFailCancelIsNotDamage(t *testing.T) {
	s := openInternal(t, filepath.Join(t.TempDir(), "k.db"))
	if _, err := s.archive(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.arcFail(ctx, codeErr(sqliteCorrupt)); err == nil {
		t.Fatal("arcFail returned nil")
	}
	if _, err := s.archive(t.Context(), false); err != nil {
		t.Fatalf("archive after a cancelled quick_check = %v, want ok", err)
	}
}
