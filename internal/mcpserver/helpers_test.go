package mcpserver_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

const testVersion = "test-version"

func newService(t *testing.T, opts ...kanban.Option) *kanban.Service {
	t.Helper()
	svc, err := kanban.Open(filepath.Join(t.TempDir(), "k.db"), opts...)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc
}

// connect starts the MCP server on in-memory transports and returns a client session.
func connect(t *testing.T, svc *kanban.Service, opts ...mcpserver.Option) *mcp.ClientSession {
	t.Helper()
	srv := mcpserver.New(svc, testVersion, opts...)
	if srv == nil {
		t.Fatal("mcpserver.New returned nil")
	}
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	t.Cleanup(func() { ss.Close() })
	return clientConnect(t, clientT)
}

// clientConnect connects a test client over transport.
func clientConnect(t *testing.T, transport mcp.Transport) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	cs, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// newSession opens a new database and connects to it.
func newSession(t *testing.T) (*kanban.Service, *mcp.ClientSession) {
	t.Helper()
	svc := newService(t)
	return svc, connect(t, svc)
}

// call calls a tool and fails the test on a protocol error.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s(%v): %v", name, args, err)
	}
	return res
}

// callOK calls a tool and fails the test when the result is an error.
func callOK(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res := call(t, cs, name, args)
	if res.IsError {
		t.Fatalf("call %s(%v): tool error %q", name, args, text(res))
	}
	return res
}

// callErr calls a tool and returns the error text. It fails the test when the result is not an error.
func callErr(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	res := call(t, cs, name, args)
	if !res.IsError {
		t.Fatalf("call %s(%v): IsError = false, want true; content %q", name, args, text(res))
	}
	return text(res)
}

// text joins the text content of a result.
func text(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// structured decodes the structured content of a result into T and rejects unknown fields.
func structured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var v T
	if res.StructuredContent == nil {
		t.Fatalf("result has no structured content; text %q", text(res))
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %T from %s: %v", v, data, err)
	}
	return v
}

// callTask calls a tool that returns a task and decodes it.
func callTask(t *testing.T, cs *mcp.ClientSession, name string, args any) kanban.Task {
	t.Helper()
	return structured[kanban.Task](t, callOK(t, cs, name, args))
}

// callAs calls a tool and decodes its result into T.
func callAs[T any](t *testing.T, cs *mcp.ClientSession, name string, args any) T {
	t.Helper()
	return structured[T](t, callOK(t, cs, name, args))
}

// mustJSON returns the JSON of v.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const validStatuses = "backlog, todo, in_progress, blocked, in_review, done"
