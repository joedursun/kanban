package mcpserver_test

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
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

// Over HTTP, wait_for_events wakes on a commit and returns at server shutdown, on the waiter of httpapi.
func TestWaitForEventsHTTP(t *testing.T) {
	svc := newService(t)
	task, err := svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "watched"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	var waits atomic.Int64
	blocked := make(chan struct{})
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 5 * time.Millisecond, MCP: []mcpserver.Option{
		mcpserver.WithBeforeWait(func() {
			switch waits.Add(1) {
			case 1:
				if _, err := svc.AddComment(context.Background(), task.ID, kanban.CommentInput{Body: "wake"}); err != nil {
					t.Errorf("AddComment: %v", err)
				}
			case 2:
				close(blocked)
			}
		}),
	}})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewUnstartedServer(api)
	ts.Config.RegisterOnShutdown(api.Close)
	ts.Start()
	t.Cleanup(ts.Close)
	cs := clientConnect(t, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1})

	res := structured[kanban.EventsResult](t, callOK(t, cs, "wait_for_events", map[string]any{"timeout_ms": 30000}))
	if len(res.Events) != 1 || res.Events[0].Name != kanban.EventCommentAdded {
		t.Fatalf("events = %+v, want one comment.added", res.Events)
	}

	go func() {
		<-blocked
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ts.Config.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	}()
	start := time.Now()
	last := structured[kanban.EventsResult](t, callOK(t, cs, "wait_for_events", map[string]any{"cursor": res.Cursor, "timeout_ms": 30000}))
	if time.Since(start) > 5*time.Second {
		t.Fatal("the call did not return inside the shutdown wait")
	}
	if len(last.Events) != 0 || last.Cursor != res.Cursor {
		t.Fatalf("result at shutdown = %+v, want no events and cursor %q", last, res.Cursor)
	}
}
