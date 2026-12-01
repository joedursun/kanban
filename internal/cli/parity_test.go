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

func viaREST(t *testing.T) []byte {
	t.Helper()
	api, err := httpapi.New(openService(t), httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	post := func(path string, body any, want int) []byte {
		t.Helper()
		data, _ := json.Marshal(body)
		resp, err := http.Post(ts.URL+path, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("POST %s: status %d, body %s", path, resp.StatusCode, out)
		}
		return out
	}
	post("/api/projects", map[string]any{"name": parityProject}, 201)
	return post("/api/tasks", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
	}, 201)
}

func viaMCP(t *testing.T) []byte {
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

	call := func(name string, args any) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("call %s: tool error %+v", name, res.Content)
		}
		return res
	}
	call("save_project", map[string]any{"name": parityProject})
	res := call("create_task", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
	})
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return data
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

// withoutTimes decodes a task and drops its timestamps.
func withoutTimes(t *testing.T, name string, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: decode %s: %v", name, data, err)
	}
	for _, k := range []string{"created_at", "updated_at", "completed_at"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("%s: task has no %s: %s", name, k, data)
		}
		delete(m, k)
	}
	return m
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
