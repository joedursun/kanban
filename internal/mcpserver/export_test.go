package mcpserver

import (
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
	if err := n.start(); err != nil {
		return nil, err
	}
	return n.done, nil
}
