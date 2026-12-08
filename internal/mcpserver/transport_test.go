package mcpserver_test

import (
	"context"
	"net/http"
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

	task := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "over http"})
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

// A client that drops the HTTP request ends a blocked wait_for_events at once.
// The SDK propagates the cancellation only for protocol 2026-07-28 and later, the default of the test client.
// For an older protocol the call lives until its timeout.
func TestWaitForEventsHTTPCancel(t *testing.T) {
	svc := newService(t)
	blocked := make(chan struct{}, 1)
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 5 * time.Millisecond, MCP: []mcpserver.Option{
		mcpserver.WithMaxWait(10 * time.Minute),
		mcpserver.WithBeforeWait(func() { blocked <- struct{}{} }),
	}})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	var inFlight atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inFlight.Add(1)
		defer inFlight.Add(-1)
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(api.Close) // It runs first, so a failed test does not hang in ts.Close.
	cs := clientConnect(t, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1})

	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "wait_for_events", Arguments: map[string]any{"timeout_ms": 600000}})
		errc <- err
	}()
	<-blocked
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("CallTool after cancel = nil error, want a cancellation")
	}
	for deadline := time.Now().Add(5 * time.Second); inFlight.Load() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the handler of the dropped request did not return")
		}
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
