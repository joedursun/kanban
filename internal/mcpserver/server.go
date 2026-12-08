// Package mcpserver defines the MCP tools. Each handler is a thin call to kanban.Service.
package mcpserver

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// Instructions is the server instructions text that clients show to the model.
const Instructions = "Kanban is the user's personal task board. A task has a key like K-12, a status, an optional project, labels, links to external tickets or pull requests, and checklists. Statuses are backlog, todo, in_progress, blocked, in_review, done. A checklist can be ordered. In an ordered checklist you must complete items from the top down. Call list_tasks to find tasks and get_task to read one task with its checklists before you change it. Call add_comment to add a comment to a task or to reply to a comment. Call edit_comment or delete_comment to change or remove your own comment. Each task has an assignee, user or agent. Your queue is list_tasks with assignee agent. Before you work on a task, read it and its comments with get_task. Continue a task that is in_progress first. Next, take a task in blocked or in_review. The user assigned it back to you with new comments, so read them, move the task to in_progress, and continue. Otherwise take the first todo task; the user orders that column. Move a task to in_progress when you start it. When you finish, move it to in_review, which assigns it back to the user. If you need the user, add a comment and move the task to blocked. A project has a description and notes. A note is one fact that many tasks of the project use: a constraint, a closed decision, or the path of a plan file. For a task with a project, get_task returns the project description, the pinned notes in full, and the id and title of each other note. With no task, call get_project to read the same block. Call list_project_notes to read the other notes that apply to your work. Do not copy a project note into a task. When a decision task closes, write the answer as a note with save_project_note and put the source link in the body. A note title states the fact. Pin a note only if a task can cause damage without it."

// Option configures New and NewHandler.
type Option func(*options)

type options struct{}

// WithDefaultActor sets the agent name of a write that gives no actor argument and no Kanban-Actor header.
func WithDefaultActor(name string) Option { return func(*options) {} }

// New returns an MCP server with the nineteen kanban tools.
func New(svc *kanban.Service, version string, opts ...Option) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "kanban", Version: version}, &mcp.ServerOptions{Instructions: Instructions})
	addTools(srv, svc)
	return srv
}

// NewHandler returns a stateless streamable HTTP handler with JSON responses.
func NewHandler(srv *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// param is the description of an input property, for text that a struct tag cannot hold.
type param struct{ name, desc string }

// addTool registers a typed tool whose handler returns only the output and an error.
// params replace the descriptions of input properties in the schema that is inferred from In.
func addTool[In, Out any](srv *mcp.Server, name string, readOnly bool, desc string, fn func(context.Context, In) (Out, error), params ...param) {
	ann := &mcp.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: new(false)}
	tool := &mcp.Tool{Name: name, Description: desc, Annotations: ann}
	if len(params) > 0 {
		schema, err := jsonschema.For[In](nil)
		if err != nil {
			panic(fmt.Sprintf("input schema of %s: %v", name, err))
		}
		for _, p := range params {
			schema.Properties[p.name].Description = p.desc
		}
		tool.InputSchema = schema
	}
	mcp.AddTool(srv, tool,
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			out, err := fn(ctx, in)
			return nil, out, err
		})
}
