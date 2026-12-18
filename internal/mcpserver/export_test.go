package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// WithBeforeWait makes wait_for_events call fn after each read that finds no event, before the wait starts.
var WithBeforeWait = withBeforeWait

// EventURIs returns the URIs of the events resources that an event matches.
var EventURIs = eventURIs

// StartNotifier starts the resources notifier of a server on w. done is closed when its goroutine stops.
func StartNotifier(svc *kanban.Service, w *kanban.Waiter) (done <-chan struct{}, err error) {
	n := &notifier{svc: svc, waiter: w, srv: mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)}
	if err := n.start(context.Background()); err != nil {
		return nil, err
	}
	return n.done, nil
}

// AddReadOnlyTool adds a read-only tool name to srv. The tool calls fn with the context of the call.
func AddReadOnlyTool(srv *mcp.Server, name string, fn func(context.Context) error) {
	addTool(&toolSet{srv: srv}, name, true, "test tool", func(ctx context.Context, _ struct{}) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
}
