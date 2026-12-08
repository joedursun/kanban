package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

// The REST front door writes as user/user, also when the request context already has another actor.
func TestRESTActor(t *testing.T) {
	var mu sync.Mutex
	var actors []kanban.Actor
	svc, err := kanban.Open(filepath.Join(t.TempDir(), "k.db"), kanban.WithWriteHook(func(a kanban.Actor) {
		mu.Lock()
		defer mu.Unlock()
		actors = append(actors, a)
	}))
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	api, err := httpapi.New(svc, httpapi.Options{})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	agent := kanban.AgentActor("worker-1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r.WithContext(kanban.WithActor(r.Context(), agent)))
	}))
	t.Cleanup(ts.Close)
	e := &env{t: t, svc: svc, api: api, url: ts.URL}

	e.request(http.MethodPost, "/api/tasks", map[string]string{"title": "x"}, map[string]string{"Kanban-Actor": "worker-1"}).want(t, http.StatusCreated)
	task := wantTask(t, e.do(http.MethodPost, "/api/tasks/K-1/comments", map[string]string{"body": "note"}).want(t, http.StatusCreated).body, true)
	if task.Comments[0].Author != kanban.AuthorUser {
		t.Fatalf("comment author = %q, want user", task.Comments[0].Author)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(actors) != 2 || actors[0] != kanban.UserActor() || actors[1] != kanban.UserActor() {
		t.Fatalf("store actors = %+v, want two user/user", actors)
	}
}
