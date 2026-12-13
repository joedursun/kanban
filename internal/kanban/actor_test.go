package kanban_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestActorFromEmptyContext(t *testing.T) {
	want := kanban.Actor{Kind: kanban.AuthorUser, Name: "user"}
	if got := kanban.ActorFrom(context.Background()); got != want {
		t.Fatalf("ActorFrom(empty) = %+v, want %+v", got, want)
	}
	if got := kanban.UserActor(); got != want {
		t.Fatalf("UserActor() = %+v, want %+v", got, want)
	}
}

func TestWithActor(t *testing.T) {
	a := kanban.AgentActor("worker-1")
	if a != (kanban.Actor{Kind: kanban.AuthorAgent, Name: "worker-1"}) {
		t.Fatalf("AgentActor = %+v", a)
	}
	if got := kanban.ActorFrom(kanban.WithActor(t.Context(), a)); got != a {
		t.Fatalf("ActorFrom = %+v, want %+v", got, a)
	}
}

func TestActorValidate(t *testing.T) {
	for _, a := range []kanban.Actor{
		kanban.UserActor(),
		kanban.AgentActor(kanban.DefaultAgentName),
		kanban.AgentActor("worker-1"),
		kanban.AgentActor("a.b_c-9"),
		kanban.AgentActor("0"),
		kanban.AgentActor(strings.Repeat("a", 64)),
	} {
		if err := a.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", a, err)
		}
	}
	for _, a := range []kanban.Actor{
		kanban.AgentActor("user"),
		kanban.AgentActor(""),
		kanban.AgentActor("Worker"),
		kanban.AgentActor("-worker"),
		kanban.AgentActor(".worker"),
		kanban.AgentActor("a b"),
		kanban.AgentActor("a:b"),
		kanban.AgentActor(strings.Repeat("a", 65)),
		{Kind: kanban.AuthorUser, Name: "bob"},
		{Kind: "bot", Name: "bot"},
		{},
	} {
		wantInvalidField(t, a.Validate(), "actor")
	}
}

func TestParseActor(t *testing.T) {
	for in, want := range map[string]kanban.Actor{
		"user":           kanban.UserActor(),
		"agent":          kanban.AgentActor("agent"),
		"agent:worker-1": kanban.AgentActor("worker-1"),
		"worker-1":       kanban.AgentActor("worker-1"),
		"bot":            kanban.AgentActor("bot"),
	} {
		got, err := kanban.ParseActor(in)
		if err != nil || got != want {
			t.Errorf("ParseActor(%q) = %+v, %v, want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "Bot", "agent:", "agent:user", "agent:Bad", "user:bob", "user:user", "bob:worker-1", "Agent"} {
		_, err := kanban.ParseActor(in)
		wantInvalidField(t, err, "actor")
	}
}

// recordActors returns an Option that records the actor of each write and a func that returns the records.
func recordActors() (kanban.Option, func() []kanban.Actor) {
	var mu sync.Mutex
	var got []kanban.Actor
	return kanban.WithWriteHook(func(a kanban.Actor) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, a)
		}), func() []kanban.Actor {
			mu.Lock()
			defer mu.Unlock()
			return append([]kanban.Actor(nil), got...)
		}
}

func TestWriteHookGetsActor(t *testing.T) {
	opt, got := recordActors()
	s := newService(t, opt)
	mustCreate(t, s, kanban.CreateTaskInput{Title: "as user"})
	agent := kanban.AgentActor("worker-1")
	if _, err := s.CreateTask(kanban.WithActor(t.Context(), agent), kanban.CreateTaskInput{Title: "as agent"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := s.ListTasks(t.Context(), kanban.TaskFilter{}); err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	actors := got()
	if len(actors) != 2 || actors[0] != kanban.UserActor() || actors[1] != agent {
		t.Fatalf("write actors = %+v, want [user/user agent/worker-1]", actors)
	}
}

func TestWriteWithInvalidActor(t *testing.T) {
	s := newService(t)
	ctx := kanban.WithActor(t.Context(), kanban.AgentActor("user"))
	_, err := s.CreateTask(ctx, kanban.CreateTaskInput{Title: "x"})
	wantInvalidField(t, err, "actor")
	tasks, err := s.ListTasks(t.Context(), kanban.TaskFilter{View: "all"})
	if err != nil || len(tasks) != 0 {
		t.Fatalf("tasks after a failed write = %d, %v, want 0", len(tasks), err)
	}
}
