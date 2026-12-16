package cli_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// The same task, created through each front door.
const (
	parityTitle       = "Ship the API"
	parityDescription = "with `position` renumber"
	parityStatus      = "in_review"
	parityProject     = "Kanban"
	parityAssignee    = "agent"
	parityWorker      = "worker-k31"
	parityRole        = "QA"
	parityRoleSteps   = "Test the error states."
)

var (
	parityLabels = []string{"backend", "api"}
	parityLinks  = []string{"https://github.com/acme/api/pull/238", "PRO-1256", "https://example.com/doc"}
)

func openService(t *testing.T) *kanban.Service {
	t.Helper()
	return openDB(t, filepath.Join(t.TempDir(), "k.db"))
}

// openDB opens the database file at path until the end of the test.
func openDB(t *testing.T, path string) *kanban.Service {
	t.Helper()
	svc, err := kanban.Open(path)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc
}

// restServer starts the REST API on a new database and returns a request function.
// A nil body sends a GET, and other bodies send a POST of JSON.
func restServer(t *testing.T) func(path string, body any, want int) []byte {
	t.Helper()
	do := restClient(t, openService(t))
	return func(path string, body any, want int) []byte {
		t.Helper()
		method := http.MethodPost
		if body == nil {
			method = http.MethodGet
		}
		return do(method, path, body, want)
	}
}

// restClient starts the REST API on svc and returns a request function. A non-nil body is sent as JSON.
func restClient(t *testing.T, svc *kanban.Service) func(method, path string, body any, want int) []byte {
	t.Helper()
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	return func(method, path string, body any, want int) []byte {
		t.Helper()
		var r io.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			r = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, r)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, body %s", method, path, resp.StatusCode, out)
		}
		return out
	}
}

// mcpSession serves the MCP tools on a new database and returns a call function that fails on a tool error.
func mcpSession(t *testing.T) func(name string, args any) []byte {
	t.Helper()
	return mcpCaller(t, mcpConnect(t, openService(t)))
}

// mcpConnect serves the MCP tools on svc with opts and returns a connected client session.
func mcpConnect(t *testing.T, svc *kanban.Service, opts ...mcpserver.Option) *mcp.ClientSession {
	t.Helper()
	srv := mcpserver.New(svc, "test", opts...)
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), clientT, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// mcpCaller returns a call function on cs that fails on a tool error.
func mcpCaller(t *testing.T, cs *mcp.ClientSession) func(name string, args any) []byte {
	t.Helper()
	return func(name string, args any) []byte {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("call %s: tool error %+v", name, res.Content)
		}
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

func viaREST(t *testing.T) []byte {
	t.Helper()
	post := restServer(t)
	post("/api/projects", map[string]any{"name": parityProject}, 201)
	post("/api/roles", map[string]any{"name": parityRole, "instructions": parityRoleSteps}, 201)
	return post("/api/tasks", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
		"assignee_name": parityWorker, "role": parityRole,
	}, 201)
}

// viaMCP creates the task over MCP and returns the create_task result and the get_task result.
// MCP cannot create a role, so the service creates it.
func viaMCP(t *testing.T) (created, full []byte) {
	t.Helper()
	svc := openService(t)
	steps := parityRoleSteps
	if _, err := svc.SaveRole(t.Context(), kanban.RoleInput{Name: parityRole, Instructions: &steps}); err != nil {
		t.Fatalf("SaveRole: %v", err)
	}
	call := mcpCaller(t, mcpConnect(t, svc))
	call("save_project", map[string]any{"name": parityProject})
	created = call("create_task", map[string]any{
		"title": parityTitle, "description": parityDescription, "status": parityStatus,
		"project": parityProject, "labels": parityLabels, "links": parityLinks, "assignee": parityAssignee,
		"assignee_name": parityWorker, "role": parityRole,
	})
	return created, call("get_task", map[string]any{"task": "K-1"})
}

func viaCLI(t *testing.T) []byte {
	t.Helper()
	c := newCLI(t)
	c.ok("project", "add", parityProject)
	c.ok("role", "add", parityRole, "-i", parityRoleSteps)
	args := []string{"task", "add", parityTitle, "-d", parityDescription, "-s", parityStatus, "-p", parityProject, "-a", parityAssignee,
		"--assignee-name", parityWorker, "--role", parityRole}
	for _, l := range parityLabels {
		args = append(args, "-l", l)
	}
	for _, l := range parityLinks {
		args = append(args, "--link", l)
	}
	return []byte(c.ok(append(args, "--json")...))
}

// decodeMap decodes a JSON object.
func decodeMap(t *testing.T, name string, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: decode %s: %v", name, data, err)
	}
	return m
}

// withoutTimes decodes a task and drops its timestamps and those of its pinned notes.
func withoutTimes(t *testing.T, name string, data []byte) map[string]any {
	t.Helper()
	m := decodeMap(t, name, data)
	dropKeys(t, name, m, "created_at", "updated_at", "completed_at")
	if pc, ok := m["project_context"].(map[string]any); ok {
		notes, _ := pc["pinned_notes"].([]any)
		for _, n := range notes {
			dropKeys(t, name, n.(map[string]any), "created_at", "updated_at")
		}
	}
	return m
}

// dropKeys deletes keys from m and fails the test when one is missing.
func dropKeys(t *testing.T, name string, m map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Fatalf("%s: object has no %s: %v", name, k, m)
		}
		delete(m, k)
	}
}

// wantSame fails the test when the task of a front door differs from the REST task.
func wantSame(t *testing.T, name string, got, rest map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, rest) {
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(rest)
		t.Fatalf("%s task differs from REST task:\n%s %s\nREST %s", name, name, a, b)
	}
}

// briefKeys are the task keys of an MCP write result.
var briefKeys = []string{"id", "key", "title", "status", "assignee", "assignee_name", "position", "checklist_progress", "comment_count"}

// briefOf returns the create_task result that agrees with the REST task m.
func briefOf(m map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range briefKeys {
		out[k] = m[k]
	}
	checklists := []any{}
	lists, _ := m["checklists"].([]any)
	for _, c := range lists {
		cl := c.(map[string]any)
		ids := []any{}
		items, _ := cl["items"].([]any)
		for _, it := range items {
			ids = append(ids, it.(map[string]any)["id"])
		}
		checklists = append(checklists, map[string]any{"id": cl["id"], "title": cl["title"], "item_ids": ids})
	}
	out["checklists"] = checklists
	return out
}

func TestParity(t *testing.T) {
	rest := withoutTimes(t, "REST", viaREST(t))
	if rest["assignee"] != parityAssignee || rest["assignee_name"] != parityWorker {
		t.Fatalf("REST task assignee, assignee_name = %v, %v, want %s, %s", rest["assignee"], rest["assignee_name"], parityAssignee, parityWorker)
	}
	if role, _ := rest["role"].(map[string]any); len(role) != 2 || role["name"] != parityRole {
		t.Fatalf("REST task role = %v, want the id and name of %s", rest["role"], parityRole)
	}
	created, full := viaMCP(t)
	mcpFull := withoutTimes(t, "MCP get_task", full)
	delete(mcpFull, "project_context")
	// get_task alone has the role instructions.
	if role, _ := mcpFull["role"].(map[string]any); role == nil || role["instructions"] != parityRoleSteps {
		t.Fatalf("MCP get_task role = %v, want the instructions %q", mcpFull["role"], parityRoleSteps)
	} else {
		delete(role, "instructions")
	}
	wantSame(t, "MCP get_task", mcpFull, rest)
	wantSame(t, "CLI", withoutTimes(t, "CLI", viaCLI(t)), rest)
	wantSame(t, "MCP create_task", decodeMap(t, "MCP create_task", created), briefOf(rest))
}

// The project block of a task, built through each front door.
const (
	parityProjectDescription = "Why the board exists"
	parityPinnedTitle        = "Postgres 15 is the minimum"
	parityPinnedBody         = "source https://example.com/db"
	parityOtherTitle         = "Deploy through the blue pipeline"
	parityOtherBody          = "postgres migrations run first"
)

func TestParityProjectContext(t *testing.T) {
	post := restServer(t)
	post("/api/projects", map[string]any{"name": parityProject, "description": parityProjectDescription}, 201)
	post("/api/projects/1/notes", map[string]any{"title": parityPinnedTitle, "body": parityPinnedBody, "pinned": true}, 201)
	post("/api/projects/1/notes", map[string]any{"title": parityOtherTitle, "body": parityOtherBody}, 201)
	post("/api/tasks", map[string]any{"title": parityTitle, "project": parityProject}, 201)
	rest := withoutTimes(t, "REST", post("/api/tasks/1", nil, 200))
	pc, ok := rest["project_context"].(map[string]any)
	if !ok || pc["description"] != parityProjectDescription {
		t.Fatalf("REST project_context = %v", rest["project_context"])
	}

	call := mcpSession(t)
	call("save_project", map[string]any{"name": parityProject, "description": parityProjectDescription})
	call("save_project_note", map[string]any{"project": parityProject, "title": parityPinnedTitle, "body": parityPinnedBody, "pinned": true})
	call("save_project_note", map[string]any{"project": parityProject, "title": parityOtherTitle, "body": parityOtherBody})
	call("create_task", map[string]any{"title": parityTitle, "project": parityProject})
	mcpTask := call("get_task", map[string]any{"task": "K-1"})

	c := newCLI(t)
	c.ok("project", "add", parityProject, "--description", parityProjectDescription)
	c.ok("note", "add", parityProject, parityPinnedTitle, "-b", parityPinnedBody, "--pinned")
	c.ok("note", "add", parityProject, parityOtherTitle, "-b", parityOtherBody)
	c.ok("task", "add", parityTitle, "-p", parityProject)
	cliTask := []byte(c.ok("task", "show", "K-1", "--json"))

	for name, data := range map[string][]byte{"MCP": mcpTask, "CLI": cliTask} {
		wantSame(t, name, withoutTimes(t, name, data), rest)
	}
}

// Agent names of the event parity front doors.
const (
	eventCLIActor = "worker-cli"
	eventMCPActor = "worker-mcp"
)

// eventCase is one change, given in the form of each front door.
// The REST request is method, path and body, and status is the REST status code. The MCP call is tool and args.
// cli is nil when the CLI has no command for the change.
type eventCase struct {
	name         string
	want         []kanban.EventName
	method, path string
	body         any
	status       int
	tool         string
	args         map[string]any
	cli          []string
}

// eventNewTask is the task of the create case, for REST and MCP.
var eventNewTask = map[string]any{"title": "Write docs", "description": "d", "status": "todo", "assignee": "agent",
	"assignee_name": parityWorker, "project": "Kanban", "labels": []string{"api"}, "links": []string{"PRO-1256"}}

var eventCases = []eventCase{
	{
		name: "create task", want: []kanban.EventName{kanban.EventTaskCreated},
		method: "POST", path: "/api/tasks", status: 201,
		body: eventNewTask,
		tool: "create_task",
		args: eventNewTask,
		cli:  []string{"task", "add", "Write docs", "-d", "d", "-s", "todo", "-a", "agent", "--assignee-name", parityWorker, "-p", "Kanban", "-l", "api", "--link", "PRO-1256"},
	},
	{
		name: "update task", want: []kanban.EventName{kanban.EventTaskUpdated},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"title": "Port the lexer", "description": "new", "project": "Other"},
		tool: "update_task", args: map[string]any{"task": "K-1", "title": "Port the lexer", "description": "new", "project": "Other"},
	},
	{
		name: "assign task", want: []kanban.EventName{kanban.EventTaskAssigned},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"assignee": "user"},
		tool: "update_task", args: map[string]any{"task": "K-1", "assignee": "user"},
		cli: []string{"task", "assign", "K-1", "user"},
	},
	{
		name: "assign task to a named agent", want: []kanban.EventName{kanban.EventTaskAssigned},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"assignee_name": parityWorker},
		tool: "update_task", args: map[string]any{"task": "K-1", "assignee_name": parityWorker},
		cli: []string{"task", "assign", "K-1", "agent", "--assignee-name", parityWorker},
	},
	{
		name: "move with hand-back", want: []kanban.EventName{kanban.EventTaskMoved, kanban.EventTaskAssigned},
		method: "POST", path: "/api/tasks/1/move", body: map[string]any{"status": "in_review"},
		tool: "move_task", args: map[string]any{"task": "K-1", "status": "in_review"},
		cli: []string{"task", "move", "K-1", "in_review"},
	},
	{
		name: "set role", want: []kanban.EventName{kanban.EventTaskUpdated},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"role": "Reviewer"},
		tool: "update_task", args: map[string]any{"task": "K-1", "role": "Reviewer"},
		cli: []string{"task", "role", "K-1", "Reviewer"},
	},
	{
		name: "clear role", want: []kanban.EventName{kanban.EventTaskUpdated},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"role": ""},
		tool: "update_task", args: map[string]any{"task": "K-1", "role": ""},
		cli: []string{"task", "role", "K-1", "none"},
	},
	{
		name: "change labels", want: []kanban.EventName{kanban.EventTaskLabelsChanged},
		method: "PATCH", path: "/api/tasks/1", body: map[string]any{"labels": []string{"api"}},
		tool: "update_task", args: map[string]any{"task": "K-1", "labels": []string{"api"}},
	},
	{
		name: "add comment", want: []kanban.EventName{kanban.EventCommentAdded},
		method: "POST", path: "/api/tasks/1/comments", status: 201, body: map[string]any{"body": "second", "parent_id": 1},
		tool: "add_comment", args: map[string]any{"task": "K-1", "body": "second", "reply_to": 1},
	},
	{
		name: "edit own comment", want: []kanban.EventName{kanban.EventCommentEdited},
		method: "PATCH", path: "/api/comments/1", body: map[string]any{"body": "first, edited"},
		tool: "edit_comment", args: map[string]any{"comment_id": 1, "body": "first, edited"},
	},
	{
		name: "delete own comment", want: []kanban.EventName{kanban.EventCommentDeleted},
		method: "DELETE", path: "/api/comments/1",
		tool: "delete_comment", args: map[string]any{"comment_id": 1},
	},
	{
		name: "check item", want: []kanban.EventName{kanban.EventChecklistItemChecked},
		method: "POST", path: "/api/checklist-items/done", body: map[string]any{"item_ids": []int64{1}, "done": true},
		tool: "check_items", args: map[string]any{"item_ids": []int64{1}},
	},
}

// eventDoor is one front door on its own seeded database. do applies a change through the front door.
type eventDoor struct {
	name  string
	actor kanban.Actor
	svc   *kanban.Service
	do    func(c eventCase)
}

// eventDoors returns REST, MCP and, when the CLI has the change, the CLI, each on its own seeded database.
func eventDoors(t *testing.T, c eventCase) []eventDoor {
	t.Helper()
	restSvc := openService(t)
	rest := restClient(t, restSvc)
	mcpSvc := openService(t)
	call := mcpCaller(t, mcpConnect(t, mcpSvc, mcpserver.WithDefaultActor(eventMCPActor)))
	doors := []eventDoor{
		{"REST", kanban.UserActor(), restSvc, func(c eventCase) { rest(c.method, c.path, c.body, cmp.Or(c.status, http.StatusOK)) }},
		{"MCP", kanban.AgentActor(eventMCPActor), mcpSvc, func(c eventCase) { call(c.tool, c.args) }},
	}
	if c.cli != nil {
		cl := newCLI(t)
		doors = append(doors, eventDoor{"CLI", kanban.AgentActor(eventCLIActor), openDB(t, cl.db),
			func(c eventCase) { cl.ok(append([]string{"--as", "agent:" + eventCLIActor}, c.cli...)...) }})
	}
	for _, d := range doors {
		seedEventBoard(t, d.svc, d.actor)
	}
	return doors
}

// seedEventBoard adds two projects, two labels, two roles, and task K-1 with the role QA, a checklist and a comment by actor.
// The labels exist before each change, so no change creates a label.
func seedEventBoard(t *testing.T, svc *kanban.Service, actor kanban.Actor) {
	t.Helper()
	ctx := t.Context()
	for _, p := range []string{"Kanban", "Other"} {
		if _, err := svc.SaveProject(ctx, kanban.ProjectInput{Name: p}); err != nil {
			t.Fatalf("SaveProject %s: %v", p, err)
		}
	}
	for _, l := range []string{"backend", "api"} {
		if _, err := svc.SaveLabel(ctx, kanban.LabelInput{Name: l}); err != nil {
			t.Fatalf("SaveLabel %s: %v", l, err)
		}
	}
	for _, r := range []string{"QA", "Reviewer"} {
		if _, err := svc.SaveRole(ctx, kanban.RoleInput{Name: r}); err != nil {
			t.Fatalf("SaveRole %s: %v", r, err)
		}
	}
	task, err := svc.CreateTask(ctx, kanban.CreateTaskInput{Title: "Port the parser", Description: "old",
		Status: kanban.InProgress, Assignee: kanban.AuthorAgent, Project: "Kanban", Labels: []string{"backend"}, Role: "QA",
		Checklists: []kanban.ChecklistInput{{Title: "Steps", Items: []kanban.ItemInput{{Text: "Write"}, {Text: "Ship"}}}}})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := svc.AddComment(kanban.WithActor(ctx, actor), task.ID, kanban.CommentInput{Body: "first"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
}

// eventsAfter returns the events after seq after.
func eventsAfter(t *testing.T, svc *kanban.Service, after int64) []kanban.Event {
	t.Helper()
	res, err := svc.Events(t.Context(), kanban.EventsInput{After: &after, Limit: kanban.MaxEventLimit})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return res.Events
}

// parityEvent is the part of an event that must match across front doors.
type parityEvent struct {
	Name          kanban.EventName  `json:"name"`
	Task          *kanban.EventTask `json:"task"`
	ProjectID     *int64            `json:"project_id"`
	PrevProjectID *int64            `json:"prev_project_id"`
	Data          map[string]any    `json:"data"`
}

// doorEvents applies c through d and returns its events. Each event must have the actor of d.
// A payload "author" is the kind of the actor, so the function checks it and drops it.
func doorEvents(t *testing.T, d eventDoor, c eventCase) []parityEvent {
	t.Helper()
	_, head, err := d.svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	d.do(c)
	var out []parityEvent
	for _, e := range eventsAfter(t, d.svc, head) {
		if e.Actor != d.actor {
			t.Errorf("%s: %s actor = %+v, want %+v", d.name, e.Name, e.Actor, d.actor)
		}
		pe := parityEvent{Name: e.Name, Task: e.Task, ProjectID: e.ProjectID, PrevProjectID: e.PrevProjectID}
		if err := json.Unmarshal(e.Data, &pe.Data); err != nil {
			t.Fatalf("%s: decode %s data %s: %v", d.name, e.Name, e.Data, err)
		}
		if author, ok := pe.Data["author"]; ok {
			if author != string(d.actor.Kind) {
				t.Errorf("%s: %s author = %v, want %s", d.name, e.Name, author, d.actor.Kind)
			}
			delete(pe.Data, "author")
		}
		out = append(out, pe)
	}
	return out
}

func TestEventParity(t *testing.T) {
	for _, c := range eventCases {
		t.Run(c.name, func(t *testing.T) {
			var rest []parityEvent
			for i, d := range eventDoors(t, c) {
				got := doorEvents(t, d, c)
				if i == 0 {
					rest = got
					names := make([]kanban.EventName, len(got))
					for j, e := range got {
						names[j] = e.Name
					}
					if !slices.Equal(names, c.want) {
						t.Fatalf("REST events = %v, want %v", names, c.want)
					}
					continue
				}
				if !reflect.DeepEqual(got, rest) {
					a, _ := json.Marshal(got)
					b, _ := json.Marshal(rest)
					t.Errorf("%s events differ from REST events:\n%s  %s\nREST %s", d.name, d.name, a, b)
				}
			}
		})
	}
}

// An agent edits and deletes only its own comments. A refused change emits no event.
func TestEventParityForeignComment(t *testing.T) {
	svc := openService(t)
	seedEventBoard(t, svc, kanban.UserActor())
	cs := mcpConnect(t, svc, mcpserver.WithDefaultActor(eventMCPActor))
	_, head, err := svc.EventHead(t.Context())
	if err != nil {
		t.Fatalf("EventHead: %v", err)
	}
	for _, c := range eventCases {
		if c.tool != "edit_comment" && c.tool != "delete_comment" {
			continue
		}
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil {
			t.Fatalf("call %s: %v", c.tool, err)
		}
		if !res.IsError {
			t.Errorf("%s of a user comment by an agent succeeded, want a tool error", c.tool)
		}
	}
	if evs := eventsAfter(t, svc, head); len(evs) != 0 {
		t.Fatalf("events after refused comment changes = %+v, want none", evs)
	}
}
