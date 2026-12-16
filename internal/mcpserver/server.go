// Package mcpserver defines the MCP tools. Each handler is a thin call to kanban.Service.
package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// Instructions is the server instructions text that clients show to the model.
const Instructions = "Kanban is the user's personal task board. A task has a key like K-12, a status, an optional project, labels, links to external tickets or pull requests, and checklists. Statuses are backlog, todo, in_progress, blocked, in_review, done. A checklist can be ordered. In an ordered checklist you must complete items from the top down. Call list_tasks to find tasks and get_task to read one task with its checklists before you change it. Call add_comment to add a comment to a task or to reply to a comment. Call edit_comment or delete_comment to change or remove your own comment. Each task has an assignee, user or agent. A task of the agent can have an assignee_name, the name of one worker agent. If a coordinator gave you a worker name, pass it as actor on each write. Then your queue is list_tasks with assignee_name set to that name, and you work only on those tasks. Otherwise your queue is list_tasks with assignee_name none, the agent tasks with no name. This is the queue of a coordinator and of an agent that works alone, with any actor name. If your prompt gives you a task key, work only on that task. Do not take tasks from the queue. Before you work on a task, read it and its comments with get_task. Continue a task that is in_progress first. Next, take a task in blocked or in_review. The user assigned it back to you with new comments, so read them, move the task to in_progress, and continue. Otherwise take the first todo task; the user orders that column. Move a task to in_progress when you start it. When you finish, move it to in_review, which assigns it back to the user. If you need the user, add a comment and move the task to blocked. A project has a description and notes. A note is one fact that many tasks of the project use: a constraint, a closed decision, or the path of a plan file. For a task with a project, get_task returns the project description, the pinned notes in full, and the id and title of each other note. With no task, call get_project to read the same block. Call list_project_notes to read the other notes that apply to your work. Do not copy a project note into a task. When a decision task closes, write the answer as a note with save_project_note and put the source link in the body. A note title states the fact. Pin a note only if a task can cause damage without it. Call wait_for_events to learn what changed on the board. It returns the events after cursor, and it blocks until an event matches or timeout_ms ends. Pass the returned cursor to the next call. To start, call it with timeout_ms 0, then call list_tasks once. If your client supports resource subscriptions, subscribe to kanban://events, kanban://projects/{id}/events or kanban://tasks/{key}/events. An update has no payload, so call wait_for_events when one arrives. Each write tool takes an optional actor argument, your agent name for that call. A coordinator passes actor on its own writes and gives only that name in exclude_actors. To give a task to a worker, a coordinator calls update_task with assignee agent and assignee_name set to the name of the worker. A move to blocked, in_review or done clears assignee_name. An agent that uses the kanban CLI sets the environment variable KANBAN_ACTOR to NAME, agent or agent:NAME. A task can have a role. get_task returns it in role, with the name and the full instructions of the role. The role tells the agent that does the task how to work. The task description and the comments of the user override the role. An agent that gives the task to a worker does not use the role. It gives the worker the task key and tells the worker to call get_task first. list_tasks shows only the role name, so a coordinator can pick a matching worker. To set or remove the role of a task, call update_task with role. Call list_projects_and_labels to find the role names. Only the user can create, edit or delete a role. A move does not change the role. An archived task is not on the board. Call search_archive to find archived tasks and get_archived_task to read one. Only the user can archive, restore or delete them."

// ActorHeader is the HTTP header that sets the agent name of the writes of a /mcp request.
const ActorHeader = "Kanban-Actor"

// Option configures New and NewHandler.
type Option func(*options)

type options struct {
	defaultActor string         // agent name of a write with no actor argument and no ActorHeader
	waitDefault  time.Duration  // wait of wait_for_events with no timeout_ms
	maxWait      time.Duration  // cap of the wait of wait_for_events
	waiter       *kanban.Waiter // wakes wait_for_events
	beforeWait   func()         // test hook between a read and the wait
}

// WithDefaultActor sets the agent name of a write that gives no actor argument and no Kanban-Actor header.
func WithDefaultActor(name string) Option {
	return func(o *options) { o.defaultActor = name }
}

// New returns an MCP server with the kanban tools and the events resources.
func New(svc *kanban.Service, version string, opts ...Option) *mcp.Server {
	o := options{waitDefault: DefaultHTTPWait, maxWait: MaxHTTPWait}
	for _, opt := range opts {
		opt(&o)
	}
	if o.waiter == nil {
		o.waiter = kanban.NewWaiter(svc, 0)
	}
	n := &notifier{svc: svc, waiter: o.waiter}
	srv := mcp.NewServer(&mcp.Implementation{Name: "kanban", Version: version}, &mcp.ServerOptions{
		Instructions: Instructions, SubscribeHandler: n.subscribe, UnsubscribeHandler: n.unsubscribe})
	n.srv = srv
	addTools(&toolSet{srv: srv, opts: o}, svc)
	addResources(srv, svc)
	return srv
}

// NewHandler returns a stateless streamable HTTP handler with JSON responses for a server from New.
// The end of an HTTP request cancels its tool call.
func NewHandler(svc *kanban.Service, version string, opts ...Option) http.Handler {
	srv := New(svc, version, opts...)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, PropagateRequestCancellation: true})
}

// toolSet is the server that addTool registers tools on, with the options of New.
type toolSet struct {
	srv  *mcp.Server
	opts options
}

// ParseAgentActor parses NAME, agent or agent:NAME. MCP writes as an agent, so kind user gives an invalid error.
func ParseAgentActor(v string) (kanban.Actor, error) {
	a, err := kanban.ParseActor(v)
	if err == nil && a.Kind != kanban.AuthorAgent {
		err = &kanban.Error{Code: kanban.CodeInvalid, Field: "actor", Message: "MCP writes as an agent, so the actor cannot be user"}
	}
	return a, err
}

// writeActor returns the agent actor of a write: the actor argument, then ActorHeader, then the default of the server, then agent.
// An invalid ActorHeader fails each call. req.Extra is nil over stdio.
func (o options) writeActor(req *mcp.CallToolRequest, arg string) (kanban.Actor, error) {
	var header string
	if req != nil && req.Extra != nil {
		header = req.Extra.Header.Get(ActorHeader)
	}
	if header != "" {
		if _, err := ParseAgentActor(header); err != nil {
			return kanban.Actor{}, err
		}
	}
	return ParseAgentActor(cmp.Or(arg, header, o.defaultActor, kanban.DefaultAgentName))
}

// actorIn is the optional actor argument of each write tool. Embed it last in the input of a write tool.
type actorIn struct {
	Actor string `json:"actor,omitempty" jsonschema:"your agent name for this call only, such as worker-1; omit it to use the name of the connection"`
}

func (a actorIn) actorArg() string { return a.Actor }

// actorArg is an input with the actor argument.
type actorArg interface{ actorArg() string }

// param is the description of an input property, for text that a struct tag cannot hold.
type param struct{ name, desc string }

// schemaTypes are the schemas of the Go types whose inferred schema does not match their JSON.
var schemaTypes = map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[json.RawMessage](): {Type: "object"}}

// schemaFor returns the schema of T for the tool name.
func schemaFor[T any](name string) *jsonschema.Schema {
	schema, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: schemaTypes})
	if err != nil {
		panic(fmt.Sprintf("schema of %T for %s: %v", *new(T), name, err))
	}
	return schema
}

// addTool registers a typed tool whose handler returns only the output and an error.
// Each tool runs with the agent actor from options.writeActor (12.47). The In of a write tool must embed actorIn.
// params replace the descriptions of input properties in the schema that is inferred from In.
func addTool[In, Out any](ts *toolSet, name string, readOnly bool, desc string, fn func(context.Context, In) (Out, error), params ...param) {
	ann := &mcp.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: new(false)}
	tool := &mcp.Tool{Name: name, Description: desc, Annotations: ann}
	tool.OutputSchema = schemaFor[Out](name)
	if len(params) > 0 {
		schema := schemaFor[In](name)
		for _, p := range params {
			schema.Properties[p.name].Description = p.desc
		}
		tool.InputSchema = schema
	}
	if _, ok := any(*new(In)).(actorArg); ok == readOnly {
		panic(fmt.Sprintf("input of %s: the input of a write tool, and only of a write tool, embeds actorIn", name))
	}
	mcp.AddTool(ts.srv, tool,
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			arg := ""
			if a, ok := any(in).(actorArg); ok {
				arg = a.actorArg()
			}
			actor, err := ts.opts.writeActor(req, arg)
			if err != nil {
				var zero Out
				return nil, zero, err
			}
			out, err := fn(kanban.WithActor(ctx, actor), in)
			return nil, out, err
		})
}
