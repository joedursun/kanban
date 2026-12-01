// Package mcpserver defines the MCP tools. Each handler is a thin call to kanban.Service.
package mcpserver

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// Instructions is the server instructions text that clients show to the model.
const Instructions = "Kanban is the user's personal task board. A task has a key like K-12, a status, an optional project, labels, links to external tickets or pull requests, and checklists. Statuses are backlog, todo, in_progress, blocked, in_review, done. A checklist can be ordered. In an ordered checklist you must complete items from the top down. Call list_tasks to find tasks and get_task to read one task with its checklists before you change it. Call add_comment to add a comment to a task or to reply to a comment. Each task has an assignee, user or agent. Your queue is list_tasks with assignee agent. Before you work on a task, read it and its comments with get_task. Continue a task that is in_progress first. Next, take a task in blocked or in_review. The user assigned it back to you with new comments, so read them, move the task to in_progress, and continue. Otherwise take the first todo task; the user orders that column. Move a task to in_progress when you start it. When you finish, move it to in_review, which assigns it back to the user. If you need the user, add a comment and move the task to blocked."

// New returns an MCP server with the thirteen kanban tools.
func New(svc *kanban.Service, version string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "kanban", Version: version}, &mcp.ServerOptions{Instructions: Instructions})
	addTools(srv, svc)
	return srv
}

// NewHandler returns a stateless streamable HTTP handler with JSON responses.
func NewHandler(srv *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// addTool registers a typed tool whose handler returns only the output and an error.
func addTool[In, Out any](srv *mcp.Server, name string, readOnly bool, desc string, fn func(context.Context, In) (Out, error)) {
	ann := &mcp.ToolAnnotations{ReadOnlyHint: readOnly, OpenWorldHint: new(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc, Annotations: ann},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			out, err := fn(ctx, in)
			return nil, out, err
		})
}
