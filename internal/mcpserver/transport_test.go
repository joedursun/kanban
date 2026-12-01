package mcpserver_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

// TestStreamableHTTP runs MCP through the full httpapi handler, with its security middleware.
func TestStreamableHTTP(t *testing.T) {
	svc := newService(t)
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	cs := clientConnect(t, &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	})
	if init := cs.InitializeResult(); init == nil || init.ServerInfo == nil || init.ServerInfo.Name != "kanban" {
		t.Fatalf("initialize result = %+v", init)
	}
	if n := len(listTools(t, cs)); n != len(toolNames) {
		t.Fatalf("tools/list returned %d tools, want %d", n, len(toolNames))
	}

	task := callTask(t, cs, "create_task", map[string]any{"title": "over http"})
	got, err := svc.GetTask(t.Context(), task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Title != "over http" {
		t.Fatalf("service task = %+v", got)
	}
	if init := cs.InitializeResult(); init.ServerInfo.Version != kanban.Version {
		t.Fatalf("server version = %q, want kanban.Version %q", init.ServerInfo.Version, kanban.Version)
	}
}
