package cli_test

import (
	"sync"
	"testing"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/kanban"
)

// lastWriteActor records the actor of each store write and returns a func that gives the last one.
func lastWriteActor(t *testing.T) func() kanban.Actor {
	var mu sync.Mutex
	var last kanban.Actor
	cli.SetOpenOptions(t, kanban.WithWriteHook(func(a kanban.Actor) {
		mu.Lock()
		defer mu.Unlock()
		last = a
	}))
	return func() kanban.Actor {
		mu.Lock()
		defer mu.Unlock()
		a := last
		last = kanban.Actor{}
		return a
	}
}

func TestCLIActor(t *testing.T) {
	last := lastWriteActor(t)
	c := newCLI(t)
	worker1 := kanban.AgentActor("worker-1")
	worker2 := kanban.AgentActor("worker-2")
	tests := []struct {
		name string
		env  string
		args []string
		want kanban.Actor
	}{
		{"default", "", nil, kanban.UserActor()},
		{"flag", "", []string{"--as", "agent:worker-1"}, worker1},
		{"flag agent", "", []string{"--as", "agent"}, kanban.AgentActor(kanban.DefaultAgentName)},
		{"flag bare name", "", []string{"--as", "worker-1"}, worker1},
		{"env bare name", "worker-2", nil, worker2},
		{"env", "agent:worker-2", nil, worker2},
		{"env user", "user", nil, kanban.UserActor()},
		{"flag over env", "agent:worker-2", []string{"--as", "agent:worker-1"}, worker1},
		{"flag user over env", "agent:worker-2", []string{"--as", "user"}, kanban.UserActor()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KANBAN_ACTOR", tt.env)
			c.t = t
			c.ok(append(tt.args, "task", "add", tt.name)...)
			if got := last(); got != tt.want {
				t.Fatalf("store actor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCLIActorInvalid(t *testing.T) {
	c := newCLI(t)
	for _, tt := range []struct{ env, flag string }{
		{"", "agent:user"},
		{"", "Bot"},
		{"agent:Bad", ""},
		{"agent:worker-1", "agent:"},
	} {
		t.Setenv("KANBAN_ACTOR", tt.env)
		args := []string{"task", "add", "x"}
		if tt.flag != "" {
			args = append([]string{"--as", tt.flag}, args...)
		}
		if code, _, stderr := c.run(args...); code != 1 || stderr == "" {
			t.Errorf("env %q, flag %q: exit %d, stderr %q, want exit 1 with an error", tt.env, tt.flag, code, stderr)
		}
	}
	if list := runJSON[taskList](c, "task", "list"); len(list.Tasks) != 0 {
		t.Fatalf("tasks after invalid actors = %+v, want none", list.Tasks)
	}
}
