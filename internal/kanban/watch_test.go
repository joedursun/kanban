package kanban_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

const watchDeadline = 5 * time.Second

func TestWatchSeesWriteFromOtherService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.db")
	watcher := openAt(t, path)
	writer := openAt(t, path)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch, err := watcher.Watch(ctx, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if ch == nil {
		t.Fatal("Watch returned a nil channel")
	}

	mustCreate(t, writer, kanban.CreateTaskInput{Title: "x"})
	select {
	case _, ok := <-ch:
		if !ok {
			t.Fatal("channel closed before the change")
		}
	case <-time.After(watchDeadline):
		t.Fatal("no change after a write by another Service")
	}

	cancel()
	deadline := time.After(watchDeadline)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("channel did not close after cancel")
		}
	}
}
