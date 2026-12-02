package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// The same task, created through each front door.
const (
	parityTitle       = "Ship the API"
	parityDescription = "with `position` renumber"
	parityStatus      = "in_review"
	parityProject     = "Kanban"
	parityAssignee    = "agent"
)

var (
	parityLabels = []string{"backend", "api"}
	parityLinks  = []string{"https://github.com/acme/api/pull/238", "PRO-1256", "https://example.com/doc"}
)

func openService(t *testing.T) *kanban.Service {
	t.Helper()
	svc, err := kanban.Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc
}

// restServer starts the REST API on a new database and returns a request function.
// A nil body sends a GET, and other bodies send a POST of JSON.
func restServer(t *testing.T) func(path string, body any, want int) []byte {
	t.Helper()
	api, err := httpapi.New(openService(t), httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	return func(path string, body any, want int) []byte {
		t.Helper()
		var resp *http.Response
		var err error
		if body == nil {
			resp, err = http.Get(ts.URL + path)
		} else {
			data, _ := json.Marshal(body)
			resp, err = http.Post(ts.URL+path, "application/json", bytes.NewReader(data))
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s: status %d, body %s", path, resp.StatusCode, out)
		}
		return out
	}
}

// mcpSession serves the MCP tools on a new database and returns a call function that fails on a tool error.
func mcpSession(t *testing.T) func(name string, args any) []byte {
	t.Helper()
	srv := mcpserver.New(openService(t), "test")
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), clientT, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })

	return func(name string, args any) []byte {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("call %s: tool error %+v", name, res.Content)
		}
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

func viaREST(t *testing.T) []byte {
	t.Helper()
	post := restServer(t)
	post("/api/projects", map[string]any{"name": parityProject}, 201)
	return post("/api/tasks", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
	}, 201)
}

func viaMCP(t *testing.T) []byte {
	t.Helper()
	call := mcpSession(t)
	call("save_project", map[string]any{"name": parityProject})
	return call("create_task", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
	})
}

func viaCLI(t *testing.T) []byte {
	t.Helper()
	c := newCLI(t)
	c.ok("project", "add", parityProject)
	args := []string{"task", "add", parityTitle, "-d", parityDescription, "-s", parityStatus, "-p", parityProject, "-a", parityAssignee}
	for _, l := range parityLabels {
		args = append(args, "-l", l)
	}
	for _, l := range parityLinks {
		args = append(args, "--link", l)
	}
	return []byte(c.ok(append(args, "--json")...))
}

// withoutTimes decodes a task and drops its timestamps and those of its pinned notes.
func withoutTimes(t *testing.T, name string, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: decode %s: %v", name, data, err)
	}
	dropKeys(t, name, m, "created_at", "updated_at", "completed_at")
	if pc, ok := m["project_context"].(map[string]any); ok {
		notes, _ := pc["pinned_notes"].([]any)
		for _, n := range notes {
			dropKeys(t, name, n.(map[string]any), "created_at", "updated_at")
		}
	}
	return m
}

// dropKeys deletes keys from m and fails the test when one is missing.
func dropKeys(t *testing.T, name string, m map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Fatalf("%s: object has no %s: %v", name, k, m)
		}
		delete(m, k)
	}
}

func TestParity(t *testing.T) {
	rest := withoutTimes(t, "REST", viaREST(t))
	if rest["assignee"] != parityAssignee {
		t.Fatalf("REST task assignee = %v, want %s", rest["assignee"], parityAssignee)
	}
	for name, data := range map[string][]byte{"MCP": viaMCP(t), "CLI": viaCLI(t)} {
		got := withoutTimes(t, name, data)
		if !reflect.DeepEqual(got, rest) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(rest)
			t.Fatalf("%s task differs from REST task:\n%s %s\nREST %s", name, name, a, b)
		}
	}
}

// The project block of a task, built through each front door.
const (
	parityProjectDescription = "Why the board exists"
	parityPinnedTitle        = "Postgres 15 is the minimum"
	parityPinnedBody         = "source https://example.com/db"
	parityOtherTitle         = "Deploy through the blue pipeline"
	parityOtherBody          = "postgres migrations run first"
)

func TestParityProjectContext(t *testing.T) {
	post := restServer(t)
	post("/api/projects", map[string]any{"name": parityProject, "description": parityProjectDescription}, 201)
	post("/api/projects/1/notes", map[string]any{"title": parityPinnedTitle, "body": parityPinnedBody, "pinned": true}, 201)
	post("/api/projects/1/notes", map[string]any{"title": parityOtherTitle, "body": parityOtherBody}, 201)
	post("/api/tasks", map[string]any{"title": parityTitle, "project": parityProject}, 201)
	rest := withoutTimes(t, "REST", post("/api/tasks/1", nil, 200))
	pc, ok := rest["project_context"].(map[string]any)
	if !ok || pc["description"] != parityProjectDescription {
		t.Fatalf("REST project_context = %v", rest["project_context"])
	}

	call := mcpSession(t)
	call("save_project", map[string]any{"name": parityProject, "description": parityProjectDescription})
	call("save_project_note", map[string]any{"project": parityProject, "title": parityPinnedTitle, "body": parityPinnedBody, "pinned": true})
	call("save_project_note", map[string]any{"project": parityProject, "title": parityOtherTitle, "body": parityOtherBody})
	call("create_task", map[string]any{"title": parityTitle, "project": parityProject})
	mcpTask := call("get_task", map[string]any{"task": "K-1"})

	c := newCLI(t)
	c.ok("project", "add", parityProject, "--description", parityProjectDescription)
	c.ok("note", "add", parityProject, parityPinnedTitle, "-b", parityPinnedBody, "--pinned")
	c.ok("note", "add", parityProject, parityOtherTitle, "-b", parityOtherBody)
	c.ok("task", "add", parityTitle, "-p", parityProject)
	cliTask := []byte(c.ok("task", "show", "K-1", "--json"))

	for name, data := range map[string][]byte{"MCP": mcpTask, "CLI": cliTask} {
		got := withoutTimes(t, name, data)
		if !reflect.DeepEqual(got, rest) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(rest)
			t.Fatalf("%s task differs from REST task:\n%s %s\nREST %s", name, name, a, b)
		}
	}
}
