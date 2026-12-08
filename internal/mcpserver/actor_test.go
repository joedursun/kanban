package mcpserver_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// writeActors returns a service that records the actor of each write and a func that returns the last one.
func writeActors(t *testing.T) (*kanban.Service, func() kanban.Actor) {
	t.Helper()
	var mu sync.Mutex
	var last kanban.Actor
	svc := newService(t, kanban.WithWriteHook(func(a kanban.Actor) {
		mu.Lock()
		defer mu.Unlock()
		last = a
	}))
	return svc, func() kanban.Actor {
		mu.Lock()
		defer mu.Unlock()
		a := last
		last = kanban.Actor{}
		return a
	}
}

// withActor returns a copy of args with the actor argument set to name.
func withActor(args map[string]any, name string) map[string]any {
	out := map[string]any{"actor": name}
	for k, v := range args {
		out[k] = v
	}
	return out
}

// writeCalls is one call of each write tool, in an order that works on a new database.
var writeCalls = []struct {
	tool string
	args map[string]any
}{
	{"save_project", map[string]any{"name": "P"}},
	{"save_label", map[string]any{"name": "L"}},
	{"create_task", map[string]any{"title": "t", "checklists": []any{map[string]any{"items": []string{"a"}}}}},
	{"update_task", map[string]any{"task": "K-1", "title": "t2"}},
	{"move_task", map[string]any{"task": "K-1", "status": "in_progress"}},
	{"save_checklist", map[string]any{"checklist_id": 1, "title": "c"}},
	{"check_items", map[string]any{"item_ids": []int64{1}}},
	{"delete_checklist", map[string]any{"checklist_id": 1}},
	{"add_comment", map[string]any{"task": "K-1", "body": "x"}},
	{"edit_comment", map[string]any{"comment_id": 1, "body": "y"}},
	{"delete_comment", map[string]any{"comment_id": 1}},
	{"save_project_note", map[string]any{"project": "P", "title": "n"}},
	{"delete_project_note", map[string]any{"note_id": 1}},
	{"delete_task", map[string]any{"task": "K-1"}},
}

// Each write tool has an optional actor argument. Read-only tools have none.
func TestActorArgumentSchema(t *testing.T) {
	_, cs := newSession(t)
	for name, tool := range listTools(t, cs) {
		props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		actor, ok := props["actor"].(map[string]any)
		if slices.Contains(readOnlyTools, name) {
			if ok {
				t.Errorf("%s: read-only tool has an actor argument", name)
			}
			continue
		}
		if !ok || actor["type"] != "string" || actor["description"] == nil {
			t.Errorf("%s: actor argument = %#v, want a string with a description", name, props["actor"])
		}
	}
}

// Each write tool runs as the actor argument, then the connection default, then agent.
func TestWriteToolActor(t *testing.T) {
	var covered []string
	for _, c := range writeCalls {
		covered = append(covered, c.tool)
	}
	var writes []string
	for _, name := range toolNames {
		if !slices.Contains(readOnlyTools, name) {
			writes = append(writes, name)
		}
	}
	if slices.Sort(covered); !slices.Equal(covered, writes) {
		t.Fatalf("writeCalls covers %v, want each write tool %v", covered, writes)
	}

	for _, tt := range []struct {
		name string
		opts []mcpserver.Option
		arg  string
		want kanban.Actor
	}{
		{"no default", nil, "", kanban.AgentActor(kanban.DefaultAgentName)},
		{"default", []mcpserver.Option{mcpserver.WithDefaultActor("worker-1")}, "", kanban.AgentActor("worker-1")},
		{"argument over default", []mcpserver.Option{mcpserver.WithDefaultActor("worker-1")}, "coord", kanban.AgentActor("coord")},
		{"argument", nil, "coord", kanban.AgentActor("coord")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, last := writeActors(t)
			cs := connect(t, svc, tt.opts...)
			for _, c := range writeCalls {
				args := c.args
				if tt.arg != "" {
					args = withActor(args, tt.arg)
				}
				callOK(t, cs, c.tool, args)
				if got := last(); got != tt.want {
					t.Fatalf("%s: store actor = %+v, want %+v", c.tool, got, tt.want)
				}
			}
		})
	}
}

// The actor argument takes NAME, agent and agent:NAME, the forms of --actor and KANBAN_ACTOR.
func TestActorArgumentForms(t *testing.T) {
	svc, last := writeActors(t)
	cs := connect(t, svc, mcpserver.WithDefaultActor("worker-1"))
	for _, tt := range []struct {
		arg  string
		want kanban.Actor
	}{
		{"coord", kanban.AgentActor("coord")},
		{"agent", kanban.AgentActor(kanban.DefaultAgentName)},
		{"agent:coord", kanban.AgentActor("coord")},
	} {
		callOK(t, cs, "create_task", map[string]any{"title": "x", "actor": tt.arg})
		if got := last(); got != tt.want {
			t.Errorf("actor %q: store actor = %+v, want %+v", tt.arg, got, tt.want)
		}
	}
}

// An MCP caller cannot set kind user or an invalid name.
func TestActorArgumentInvalid(t *testing.T) {
	svc, cs := newSession(t)
	for _, name := range []string{"user", "Bad", "agent:user", "agent:", "user:x", " "} {
		msg := callErr(t, cs, "create_task", map[string]any{"title": "x", "actor": name})
		if !strings.Contains(msg, "actor") {
			t.Errorf("actor %q: error text = %q, want it to name the actor", name, msg)
		}
	}
	if tasks, err := svc.ListTasks(t.Context(), kanban.TaskFilter{View: "all"}); err != nil || len(tasks) != 0 {
		t.Fatalf("tasks after invalid actors = %+v, %v; want none", tasks, err)
	}
}

// headerTransport adds the Kanban-Actor header to each request.
type headerTransport struct{ actor string }

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Kanban-Actor", h.actor)
	return http.DefaultTransport.RoundTrip(r)
}

// httpSession connects to /mcp of the full httpapi handler. A non-empty header sets Kanban-Actor.
func httpSession(t *testing.T, svc *kanban.Service, header string) *mcp.ClientSession {
	t.Helper()
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	transport := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1}
	if header != "" {
		transport.HTTPClient = &http.Client{Transport: headerTransport{header}}
	}
	return clientConnect(t, transport)
}

func TestHTTPActor(t *testing.T) {
	for _, tt := range []struct {
		name, header, arg string
		want              kanban.Actor
	}{
		{"no header", "", "", kanban.AgentActor(kanban.DefaultAgentName)},
		{"header", "worker-1", "", kanban.AgentActor("worker-1")},
		{"header agent", "agent", "", kanban.AgentActor(kanban.DefaultAgentName)},
		{"header agent:NAME", "agent:worker-1", "", kanban.AgentActor("worker-1")},
		{"argument agent:NAME over header", "worker-1", "agent:coord", kanban.AgentActor("coord")},
		{"argument over header", "worker-1", "coord", kanban.AgentActor("coord")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, last := writeActors(t)
			cs := httpSession(t, svc, tt.header)
			args := map[string]any{"title": "x"}
			if tt.arg != "" {
				args = withActor(args, tt.arg)
			}
			callOK(t, cs, "create_task", args)
			if got := last(); got != tt.want {
				t.Fatalf("store actor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// An invalid header fails each write, also a write with a valid actor argument.
func TestHTTPActorHeaderInvalid(t *testing.T) {
	for _, header := range []string{"user", "Bad", "agent:user"} {
		svc := newService(t)
		cs := httpSession(t, svc, header)
		for _, args := range []map[string]any{{"title": "x"}, {"title": "x", "actor": "coord"}} {
			if msg := callErr(t, cs, "create_task", args); !strings.Contains(msg, "actor") {
				t.Errorf("header %q, args %v: error text = %q, want it to name the actor", header, args, msg)
			}
		}
		if tasks, err := svc.ListTasks(t.Context(), kanban.TaskFilter{View: "all"}); err != nil || len(tasks) != 0 {
			t.Fatalf("header %q: tasks = %+v, %v; want none", header, tasks, err)
		}
	}
}
