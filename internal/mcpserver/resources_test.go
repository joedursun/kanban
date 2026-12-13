package mcpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// eventsResource is the JSON of an events resource.
type eventsResource struct {
	Scope  kanban.EventScope `json:"scope"`
	Head   string            `json:"head"`
	Events []kanban.Event    `json:"events"`
}

// legacyConnect connects a client that uses resources/subscribe, so that Subscribe returns the error of the server.
func legacyConnect(t *testing.T, svc *kanban.Service) *mcp.ClientSession {
	t.Helper()
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := mcpserver.New(svc, testVersion).Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	cs, err := client.Connect(t.Context(), clientT, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestSubscribeURIForms(t *testing.T) {
	cs := legacyConnect(t, newService(t))
	if caps := cs.InitializeResult().Capabilities; caps.Resources == nil || !caps.Resources.Subscribe {
		t.Fatalf("resources capability = %+v, want subscribe", caps.Resources)
	}
	for _, uri := range []string{"kanban://events", "kanban://projects/2/events", "kanban://tasks/K-31/events"} {
		if err := cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: uri}); err != nil {
			t.Errorf("Subscribe(%s): %v", uri, err)
		}
		if err := cs.Unsubscribe(t.Context(), &mcp.UnsubscribeParams{URI: uri}); err != nil {
			t.Errorf("Unsubscribe(%s): %v", uri, err)
		}
	}
	for _, uri := range []string{"kanban://events/", "kanban://tasks/31/events", "kanban://tasks/k-31/events",
		"kanban://tasks/K-0/events", "kanban://projects/0/events", "kanban://projects/web/events",
		"kanban://projects/2/events/x", "kanban://tasks", "other://events"} {
		if err := cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: uri}); err == nil {
			t.Errorf("Subscribe(%s) = nil, want an error", uri)
		}
	}
}

func TestReadEventsResource(t *testing.T) {
	svc, cs := newSession(t)
	ctx := t.Context()
	p, err := svc.SaveProject(ctx, kanban.ProjectInput{Name: "web"})
	if err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	task, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "in web", Project: "web"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	for i := range 55 {
		if _, err := svc.AddComment(ctx, task.ID, kanban.CommentInput{Body: fmt.Sprint(i)}); err != nil {
			t.Fatalf("AddComment: %v", err)
		}
	}
	if _, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "other"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	epoch, head, err := svc.EventHead(ctx)
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	wantHead := fmt.Sprintf("%s.%d", epoch, head)

	for _, tc := range []struct {
		uri   string
		scope kanban.EventScope
		last  string // name of the last event
	}{
		{"kanban://events", kanban.EventScope{Board: true}, string(kanban.EventTaskCreated)},
		{fmt.Sprintf("kanban://projects/%d/events", p.ID), kanban.EventScope{ProjectID: p.ID}, string(kanban.EventCommentAdded)},
		{"kanban://tasks/" + task.Key + "/events", kanban.EventScope{TaskID: task.ID}, string(kanban.EventCommentAdded)},
	} {
		res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: tc.uri})
		if err != nil {
			t.Fatalf("ReadResource(%s): %v", tc.uri, err)
		}
		if res.TTLMs != 0 || res.CacheScope != "private" {
			t.Errorf("%s: ttlMs %d, cacheScope %q, want 0 and private", tc.uri, res.TTLMs, res.CacheScope)
		}
		if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" || res.Contents[0].URI != tc.uri {
			t.Fatalf("%s: contents = %+v", tc.uri, res.Contents)
		}
		var got eventsResource
		if err := json.Unmarshal([]byte(res.Contents[0].Text), &got); err != nil {
			t.Fatalf("%s: decode %q: %v", tc.uri, res.Contents[0].Text, err)
		}
		if got.Head != wantHead || got.Scope != tc.scope {
			t.Errorf("%s: head %q scope %+v, want %q %+v", tc.uri, got.Head, got.Scope, wantHead, tc.scope)
		}
		if len(got.Events) != 50 || string(got.Events[49].Name) != tc.last ||
			!slices.IsSortedFunc(got.Events, func(a, b kanban.Event) int { return int(a.Seq - b.Seq) }) {
			t.Errorf("%s: %d events, want the last 50 in seq order ending with %s", tc.uri, len(got.Events), tc.last)
		}
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "kanban://tasks/k-1/events"}); err == nil {
		t.Error("ReadResource of a lower-case key = nil error, want an error")
	}
}

func TestEventURIs(t *testing.T) {
	p2, p3 := int64(2), int64(3)
	got := mcpserver.EventURIs(kanban.Event{Task: &kanban.EventTask{ID: 31, Key: "K-31"}, ProjectID: &p3, PrevProjectID: &p2})
	want := []string{"kanban://events", "kanban://projects/3/events", "kanban://projects/2/events", "kanban://tasks/K-31/events"}
	if !slices.Equal(got, want) {
		t.Errorf("EventURIs = %v, want %v", got, want)
	}
	if got := mcpserver.EventURIs(kanban.Event{}); !slices.Equal(got, []string{"kanban://events"}) {
		t.Errorf("EventURIs of a board event = %v", got)
	}
}

// Over /mcp, a subscriptions/listen stream receives notifications/resources/updated for the subscribed URI only.
func TestResourceUpdatedHTTP(t *testing.T) {
	svc := newService(t)
	ctx := t.Context()
	watched, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "watched"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	other, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "other"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	updated := make(chan string, 100)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			updated <- req.Params.URI
		},
	})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })

	watchedURI := "kanban://tasks/" + watched.Key + "/events"
	for _, uri := range []string{watchedURI, "kanban://tasks/" + other.Key + "/events"} {
		if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: uri}); err != nil {
			t.Fatalf("Subscribe(%s): %v", uri, err)
		}
	}
	// Subscribe returns before the server acknowledges the listen, so commit until a notification arrives.
	deadline := time.After(10 * time.Second)
	for {
		if _, err := svc.AddComment(ctx, watched.ID, kanban.CommentInput{Body: "wake"}); err != nil {
			t.Fatalf("AddComment: %v", err)
		}
		select {
		case uri := <-updated:
			if uri != watchedURI {
				t.Fatalf("notification for %s, want %s", uri, watchedURI)
			}
			return
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatal("no notifications/resources/updated")
		}
	}
}

// The notifier goroutine stops when the waiter stops.
func TestNotifierStopsWithWaiter(t *testing.T) {
	svc := newService(t)
	w := kanban.NewWaiter(svc, 5*time.Millisecond)
	t.Cleanup(w.Close)
	done, err := mcpserver.StartNotifier(svc, w)
	if err != nil {
		t.Fatalf("StartNotifier: %v", err)
	}
	select {
	case <-done:
		t.Fatal("the notifier stopped before the waiter")
	case <-time.After(20 * time.Millisecond):
	}
	w.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the notifier did not stop with the waiter")
	}
}
