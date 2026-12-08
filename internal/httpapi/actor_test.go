package httpapi_test

import (
	"fmt"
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

// The user can edit and delete a comment of an agent through REST.
func TestRESTEditsAgentComment(t *testing.T) {
	e := newEnv(t)
	task, err := e.svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "x"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	agentCtx := kanban.WithActor(t.Context(), kanban.AgentActor("worker-1"))
	for _, body := range []string{"first", "second"} {
		if task, err = e.svc.AddComment(agentCtx, task.ID, kanban.CommentInput{Body: body}); err != nil {
			t.Fatalf("AddComment: %v", err)
		}
	}
	first, second := task.Comments[0], task.Comments[1]
	if first.Author != kanban.AuthorAgent {
		t.Fatalf("comment author = %q, want agent", first.Author)
	}

	edited := wantTask(t, e.do(http.MethodPatch, fmt.Sprintf("/api/comments/%d", first.ID), map[string]string{"body": "by the user"}).want(t, http.StatusOK).body, true)
	if c := edited.Comments[0]; c.Body != "by the user" || c.Author != kanban.AuthorAgent {
		t.Fatalf("edited comment = %+v", c)
	}
	deleted := wantTask(t, e.do(http.MethodDelete, fmt.Sprintf("/api/comments/%d", second.ID), nil).want(t, http.StatusOK).body, true)
	if len(deleted.Comments) != 1 || deleted.Comments[0].ID != first.ID {
		t.Fatalf("comments after delete = %+v", deleted.Comments)
	}
}
