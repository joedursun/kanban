package mcpserver

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// URIs of the events resources. A task URI uses the task key, such as kanban://tasks/K-31/events.
const (
	boardEventsURI      = "kanban://events"
	projectEventsURIFmt = "kanban://projects/{id}/events"
	taskEventsURIFmt    = "kanban://tasks/{key}/events"
	eventsMIMEType      = "application/json"
	resourceEventLimit  = 50
)

var (
	projectEventsURIRE = regexp.MustCompile(`^kanban://projects/([1-9][0-9]*)/events$`)
	taskEventsURIRE    = regexp.MustCompile(`^kanban://tasks/(` + kanban.KeyPrefix + `-[1-9][0-9]*)/events$`)
)

func projectEventsURI(id int64) string {
	return "kanban://projects/" + strconv.FormatInt(id, 10) + "/events"
}

func taskEventsURI(id int64) string { return "kanban://tasks/" + kanban.TaskKey(id) + "/events" }

// parseEventsURI returns the scope of an events resource URI. It accepts only the three URI forms.
func parseEventsURI(uri string) (kanban.EventScope, bool) {
	if uri == boardEventsURI {
		return kanban.EventScope{Board: true}, true
	}
	if m := projectEventsURIRE.FindStringSubmatch(uri); m != nil {
		id, err := strconv.ParseInt(m[1], 10, 64)
		return kanban.EventScope{ProjectID: id}, err == nil
	}
	if m := taskEventsURIRE.FindStringSubmatch(uri); m != nil {
		id, err := kanban.ParseTaskRef(m[1])
		return kanban.EventScope{TaskID: id}, err == nil
	}
	return kanban.EventScope{}, false
}

// eventURIs returns the URIs of the events resources that e matches.
func eventURIs(e kanban.Event) []string {
	uris := []string{boardEventsURI}
	if e.ProjectID != nil {
		uris = append(uris, projectEventsURI(*e.ProjectID))
	}
	if e.PrevProjectID != nil && (e.ProjectID == nil || *e.PrevProjectID != *e.ProjectID) {
		uris = append(uris, projectEventsURI(*e.PrevProjectID))
	}
	if e.Task != nil {
		uris = append(uris, taskEventsURI(e.Task.ID))
	}
	return uris
}

// eventsResource is the content of an events resource.
type eventsResource struct {
	Scope  kanban.EventScope `json:"scope"`
	Head   string            `json:"head"`
	Events []kanban.Event    `json:"events"`
}

// addResources registers the events resource and its two templates.
func addResources(srv *mcp.Server, svc *kanban.Service) {
	read := func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		sc, ok := parseEventsURI(uri)
		if !ok {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		res, err := svc.Events(ctx, kanban.EventsInput{Scope: &sc, Last: true, Limit: resourceEventLimit})
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(eventsResource{Scope: res.Scope, Head: res.Head, Events: res.Events})
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{
			Cacheable: mcp.Cacheable{TTLMs: 0, CacheScope: "private"},
			Contents:  []*mcp.ResourceContents{{URI: uri, MIMEType: eventsMIMEType, Text: string(data)}},
		}, nil
	}
	const desc = "The head cursor and the last 50 events. Subscribe for a wake-up, then call wait_for_events."
	srv.AddResource(&mcp.Resource{URI: boardEventsURI, Name: "board-events", Description: desc, MIMEType: eventsMIMEType}, read)
	srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: projectEventsURIFmt, Name: "project-events",
		Description: desc + " The id is a project id.", MIMEType: eventsMIMEType}, read)
	srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: taskEventsURIFmt, Name: "task-events",
		Description: desc + " The key is a task key such as K-12.", MIMEType: eventsMIMEType}, read)
}

// notifier calls Server.ResourceUpdated for the events resources that each new event matches.
// It starts one goroutine at the first subscription. The goroutine stops when the waiter stops.
type notifier struct {
	svc    *kanban.Service
	waiter *kanban.Waiter
	srv    *mcp.Server

	mu      sync.Mutex
	started bool
	done    chan struct{} // closed when the goroutine stops
}

// subscribe accepts only the URIs of the events resources.
func (n *notifier) subscribe(ctx context.Context, req *mcp.SubscribeRequest) error {
	if _, ok := parseEventsURI(req.Params.URI); !ok {
		return mcp.ResourceNotFoundError(req.Params.URI)
	}
	return n.start(ctx)
}

func (n *notifier) unsubscribe(context.Context, *mcp.UnsubscribeRequest) error { return nil }

// start registers on the waiter and reads the head before the subscription starts, so no later event is lost.
// ctx is only for the read of the head. The goroutine stops when the waiter stops.
func (n *notifier) start(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.started {
		return nil
	}
	reg, err := n.waiter.Register()
	if err != nil {
		return err
	}
	_, head, err := n.svc.EventHead(ctx)
	if err != nil {
		reg.Unregister()
		return err
	}
	n.started, n.done = true, make(chan struct{})
	go n.run(reg, head)
	return nil
}

func (n *notifier) run(reg *kanban.Registration, head int64) {
	defer close(n.done)
	defer reg.Unregister()
	for {
		select {
		case <-reg.Done():
			return
		case <-reg.C():
			head = n.notify(head)
		}
	}
}

// notify reads the events after seq after and notifies their URIs once each. It returns the last seq that it read.
// On a read error it keeps the events that it read, and the next change reads the rest.
func (n *notifier) notify(after int64) int64 {
	ctx := context.Background()
	board := kanban.EventScope{Board: true}
	var uris []string
	seen := map[string]bool{}
	for {
		res, err := n.svc.Events(ctx, kanban.EventsInput{Scope: &board, After: &after, Limit: kanban.MaxEventLimit})
		if err != nil {
			break
		}
		for _, e := range res.Events {
			for _, uri := range eventURIs(e) {
				if !seen[uri] {
					seen[uri] = true
					uris = append(uris, uri)
				}
			}
		}
		if !res.HasMore {
			after = res.HeadSeq
			break
		}
		after = res.Events[len(res.Events)-1].Seq
	}
	for _, uri := range uris {
		_ = n.srv.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: uri})
	}
	return after
}
