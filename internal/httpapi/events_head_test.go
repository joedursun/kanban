package httpapi_test

import (
	"net/http"
	"testing"
)

func TestEventsCarryHead(t *testing.T) {
	e := newEnv(t)
	ch := e.subscribe()
	epoch, _, err := e.svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}

	e.do(http.MethodPost, "/api/tasks", map[string]any{"title": "one"}).want(t, http.StatusCreated)
	first := nextChangeData(t, ch)
	if first.Head == nil || first.Epoch != epoch {
		t.Fatalf("first change = head %v, epoch %q, want a head and epoch %q", first.Head, first.Epoch, epoch)
	}

	// A comment write emits an event, so the head grows.
	e.do(http.MethodPost, "/api/tasks/K-1/comments", map[string]any{"body": "note"}).want(t, http.StatusCreated)
	second := nextChangeData(t, ch)
	if second.Head == nil || *second.Head <= *first.Head {
		t.Fatalf("head did not grow: %v then %v", *first.Head, second.Head)
	}
	if second.Epoch != epoch {
		t.Fatalf("epoch = %q, want %q", second.Epoch, epoch)
	}
	_, head, err := e.svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	if *second.Head != head {
		t.Fatalf("feed head = %d, want %d", *second.Head, head)
	}
}
