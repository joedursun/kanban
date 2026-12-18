package kanban

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"path/filepath"
	"testing"
	"time"
)

const watchWait = 5 * time.Second

// A watch whose connection breaks pins a new connection. It sends one wake-up for a change that
// it can have missed, and it sees the later changes.
func TestWatchRecoversFromBrokenConn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	watcher, writer := openInternal(t, path), openInternal(t, path)
	conns := make(chan *sql.Conn, 2)
	watcher.watchHook = func(c *sql.Conn) { conns <- c }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch, err := watcher.Watch(ctx, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	wantWake := func(what string) {
		t.Helper()
		select {
		case _, ok := <-ch:
			if !ok {
				t.Fatalf("the channel closed, want a wake-up %s", what)
			}
		case <-time.After(watchWait):
			t.Fatalf("no wake-up %s", what)
		}
	}

	first := <-conns
	// ErrBadConn makes the pool discard the connection.
	if err := first.Raw(func(any) error { return driver.ErrBadConn }); err == nil {
		t.Fatal("Raw with ErrBadConn = nil, want the error")
	}
	wantWake("after the connection broke")
	select {
	case second := <-conns:
		if second == first {
			t.Fatal("the watch pinned the broken connection again")
		}
	case <-time.After(watchWait):
		t.Fatal("the watch pinned no new connection")
	}

	if _, err := writer.CreateTask(t.Context(), CreateTaskInput{Title: "x"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	wantWake("after a write on the new connection")
}
