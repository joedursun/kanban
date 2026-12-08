package mcpserver_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

func TestCommentToolsEmitEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	svc, err := kanban.Open(path)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	cs := connect(t, svc)
	task, err := svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "x"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	id := callAs[mcpserver.CommentResult](t, cs, "add_comment", map[string]any{"task": task.Key, "body": "mine"}).CommentID
	callOK(t, cs, "edit_comment", map[string]any{"comment_id": id, "body": "mine 2"})
	callOK(t, cs, "delete_comment", map[string]any{"comment_id": id})

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	names := commentEventNames(t.Context(), t, db)
	want := []string{string(kanban.EventCommentAdded), string(kanban.EventCommentEdited), string(kanban.EventCommentDeleted)}
	if !slices.Equal(names, want) {
		t.Fatalf("comment events = %v, want %v", names, want)
	}
}

// commentEventNames returns the names of the comment events in seq order.
func commentEventNames(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT name FROM events WHERE name LIKE 'comment.%' ORDER BY seq")
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read events: %v", err)
	}
	return out
}
