package mcpserver_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

var toolNames = []string{
	"add_comment", "check_items", "create_task", "delete_checklist", "delete_comment", "delete_project_note", "delete_task",
	"edit_comment", "get_archived_task", "get_project", "get_task", "list_project_notes", "list_projects_and_labels", "list_tasks", "move_task",
	"save_checklist", "save_label", "save_project", "save_project_note", "search_archive", "update_task", "wait_for_events",
}

var readOnlyTools = []string{"list_tasks", "get_task", "list_projects_and_labels", "list_project_notes", "get_project", "wait_for_events",
	"search_archive", "get_archived_task"}

// destructiveTools keep the default DestructiveHint.
var destructiveTools = []string{"delete_task", "delete_checklist", "delete_comment", "delete_project_note"}

const designInstructions = "Kanban is the user's personal task board. A task has a key like K-12, a status, an optional project, labels, links to external tickets or pull requests, and checklists. Statuses are backlog, todo, in_progress, blocked, in_review, done. A checklist can be ordered. In an ordered checklist you must complete items from the top down. Call list_tasks to find tasks and get_task to read one task with its checklists before you change it. Call add_comment to add a comment to a task or to reply to a comment. Call edit_comment or delete_comment to change or remove your own comment. Each task has an assignee, user or agent. A task of the agent can have an assignee_name, the name of one worker agent. If a coordinator gave you a worker name, pass it as actor on each write. Then your queue is list_tasks with assignee_name set to that name, and you work only on those tasks. Otherwise your queue is list_tasks with assignee_name none, the agent tasks with no name. This is the queue of a coordinator and of an agent that works alone, with any actor name. If your prompt gives you a task key, work only on that task. Do not take tasks from the queue. Before you work on a task, read it and its comments with get_task. Continue a task that is in_progress first. Next, take a task in blocked or in_review. The user assigned it back to you with new comments, so read them, move the task to in_progress, and continue. Otherwise take the first todo task; the user orders that column. Move a task to in_progress when you start it. When you finish, move it to in_review, which assigns it back to the user. If you need the user, add a comment and move the task to blocked. A project has a description and notes. A note is one fact that many tasks of the project use: a constraint, a closed decision, or the path of a plan file. For a task with a project, get_task returns the project description, the pinned notes in full, and the id and title of each other note. With no task, call get_project to read the same block. Call list_project_notes to read the other notes that apply to your work. Do not copy a project note into a task. When a decision task closes, write the answer as a note with save_project_note and put the source link in the body. A note title states the fact. Pin a note only if a task can cause damage without it. Call wait_for_events to learn what changed on the board. It returns the events after cursor, and it blocks until an event matches or timeout_ms ends. Pass the returned cursor to the next call. To start, call it with timeout_ms 0, then call list_tasks once. If your client supports resource subscriptions, subscribe to kanban://events, kanban://projects/{id}/events or kanban://tasks/{key}/events. An update has no payload, so call wait_for_events when one arrives. Each write tool takes an optional actor argument, your agent name for that call. A coordinator passes actor on its own writes and gives only that name in exclude_actors. To give a task to a worker, a coordinator calls update_task with assignee agent and assignee_name set to the name of the worker. A move to blocked, in_review or done clears assignee_name. An agent that uses the kanban CLI sets the environment variable KANBAN_ACTOR to NAME, agent or agent:NAME. " + roleInstructions + " " + archiveInstructions

// roleInstructions are the role rules before the archive sentence.
const roleInstructions = "A task can have a role. get_task returns it in role, with the name and the full instructions of the role. The role tells the agent that does the task how to work. The task description and the comments of the user override the role. An agent that gives the task to a worker does not use the role. It gives the worker the task key and tells the worker to call get_task first. list_tasks shows only the role name, so a coordinator can pick a matching worker. To set or remove the role of a task, call update_task with role. Call list_projects_and_labels to find the role names. Only the user can create, edit or delete a role. A move does not change the role."

// archiveInstructions is the sentence of plan 7 at the end of the instructions.
const archiveInstructions = "An archived task is not on the board. Call search_archive to find archived tasks and get_archived_task to read one. Only the user can archive, restore or delete them."

func listTools(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

func TestServerInfo(t *testing.T) {
	if mcpserver.Instructions != designInstructions {
		t.Fatalf("Instructions = %q, want the text from the design", mcpserver.Instructions)
	}
	_, cs := newSession(t)
	init := cs.InitializeResult()
	if init.Instructions != designInstructions {
		t.Fatalf("initialize instructions = %q", init.Instructions)
	}
	if init.ServerInfo == nil || init.ServerInfo.Name != "kanban" || init.ServerInfo.Version != testVersion {
		t.Fatalf("server info = %+v, want kanban %s", init.ServerInfo, testVersion)
	}
}

func TestListToolsAndAnnotations(t *testing.T) {
	_, cs := newSession(t)
	tools := listTools(t, cs)

	names := slices.Sorted(func(yield func(string) bool) {
		for name := range tools {
			if !yield(name) {
				return
			}
		}
	})
	if !slices.Equal(names, toolNames) {
		t.Fatalf("tools = %v, want %v", names, toolNames)
	}

	for _, name := range toolNames {
		t.Run(name, func(t *testing.T) {
			tool := tools[name]
			if strings.TrimSpace(tool.Description) == "" {
				t.Fatal("description is empty")
			}
			schema, ok := tool.InputSchema.(map[string]any)
			if !ok || schema["type"] != "object" {
				t.Fatalf("input schema = %#v, want an object schema", tool.InputSchema)
			}
			a := tool.Annotations
			if a == nil {
				t.Fatal("annotations are missing")
			}
			if want := slices.Contains(readOnlyTools, name); a.ReadOnlyHint != want {
				t.Fatalf("ReadOnlyHint = %v, want %v", a.ReadOnlyHint, want)
			}
			if a.OpenWorldHint == nil || *a.OpenWorldHint {
				t.Fatalf("OpenWorldHint = %v, want false", a.OpenWorldHint)
			}
			if slices.Contains(destructiveTools, name) && a.DestructiveHint != nil && !*a.DestructiveHint {
				t.Fatal("DestructiveHint = false, want the default")
			}
		})
	}

	for _, name := range []string{"create_task", "move_task"} {
		if !strings.Contains(tools[name].Description, validStatuses) {
			t.Fatalf("%s description does not list the valid statuses", name)
		}
	}
	if !strings.Contains(tools["check_items"].Description, "blocked") {
		t.Fatal("check_items description does not state the blocked rule")
	}
	for _, name := range []string{"list_tasks", "create_task", "update_task"} {
		props, _ := tools[name].InputSchema.(map[string]any)["properties"].(map[string]any)
		for _, prop := range []string{"assignee", "assignee_name"} {
			if !strings.Contains(tools[name].Description, prop) {
				t.Fatalf("%s description does not mention %s: %q", name, prop, tools[name].Description)
			}
			if _, ok := props[prop]; !ok {
				t.Fatalf("%s input schema has no %s property", name, prop)
			}
		}
	}
	// list_tasks states the three assignee_name forms and that assignee agent lists all agent tasks.
	// assignee agent is not the queue of the agent.
	listTasks := tools["list_tasks"]
	for _, want := range []string{"`none`", "empty", "all agent tasks"} {
		if !strings.Contains(listTasks.Description, want) {
			t.Fatalf("list_tasks description does not contain %q: %q", want, listTasks.Description)
		}
	}
	// The active view has Done tasks of any age.
	if desc := listTasks.Description; strings.Contains(desc, "14 days") || strings.Contains(desc, "done in the last") {
		t.Fatalf("list_tasks description of the active view: %q", desc)
	}
	assignee, _ := listTasks.InputSchema.(map[string]any)["properties"].(map[string]any)["assignee"].(map[string]any)
	for _, text := range []string{listTasks.Description, fmt.Sprint(assignee["description"])} {
		if strings.Contains(text, "lists your queue") {
			t.Fatalf("list_tasks text names assignee agent as the queue: %q", text)
		}
	}
	// One sentence states that get_task returns the description.
	if desc := listTasks.Description; !hasSentence(desc, "get_task", "description") {
		t.Fatalf("list_tasks description does not state that get_task returns the description: %q", desc)
	}
	if desc := tools["move_task"].Description; !strings.Contains(desc, "assigns the task to the user") {
		t.Fatalf("move_task description does not state the hand-back: %q", desc)
	}
	// A name needs assignee agent. update_task clears it with an empty value, and the hand-back clears it.
	for name, words := range map[string][]string{
		"create_task": {"assignee_name", "agent"},
		"update_task": {"assignee_name", "empty", "clear"},
		"move_task":   {"assignee_name", "clear"},
	} {
		if desc := tools[name].Description; !hasSentence(desc, words...) {
			t.Fatalf("%s description has no sentence with %q: %q", name, words, desc)
		}
	}
	for _, want := range []string{"states the fact", "unpin or merge", "source link"} {
		if desc := tools["save_project_note"].Description; !strings.Contains(desc, want) {
			t.Fatalf("save_project_note description does not contain %q: %q", want, desc)
		}
	}
	if props, _ := tools["save_project"].InputSchema.(map[string]any)["properties"].(map[string]any); props["description"] == nil {
		t.Fatal("save_project input schema has no description property")
	}
	if desc := tools["save_project_note"].Description; !strings.Contains(desc, "get_project") {
		t.Fatalf("save_project_note description does not name get_project: %q", desc)
	}
	// The search rules and the result limit are in the list_project_notes text.
	listNotes := tools["list_project_notes"]
	query, _ := listNotes.InputSchema.(map[string]any)["properties"].(map[string]any)["query"].(map[string]any)
	for _, text := range []string{listNotes.Description, fmt.Sprint(query["description"])} {
		for _, want := range []string{"whole words", "start of a longer word", fmt.Sprintf("at most %d", kanban.NoteSearchMax)} {
			if !strings.Contains(text, want) {
				t.Fatalf("list_project_notes text %q does not contain %q", text, want)
			}
		}
	}
	if !strings.Contains(listNotes.Description, "get_project") {
		t.Fatalf("list_project_notes description does not send an agent with no task to get_project: %q", listNotes.Description)
	}
	noteID, _ := tools["delete_project_note"].InputSchema.(map[string]any)["properties"].(map[string]any)["note_id"].(map[string]any)
	if noteID["description"] == nil {
		t.Fatal("delete_project_note note_id has no description")
	}
}

// hasSentence reports whether one sentence of desc contains all words.
func hasSentence(desc string, words ...string) bool {
	return slices.ContainsFunc(strings.Split(desc, ". "), func(s string) bool {
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	})
}

// resultWords are the words that the last sentence of each write tool description names.
var resultWords = map[string][]string{
	"create_task":      {"item_ids"},
	"update_task":      {"get_task"},
	"move_task":        {"above", "below"},
	"save_checklist":   {"next_item_id"},
	"check_items":      {"next_item_id"},
	"delete_checklist": {"deleted"},
	"add_comment":      {"comment_id", "thread_id"},
	"edit_comment":     {"comment_id", "thread_id"},
	"delete_comment":   {"deleted"},
}

// Each write tool that returns a short result tells what the result has.
func TestWriteToolResultDescriptions(t *testing.T) {
	_, cs := newSession(t)
	tools := listTools(t, cs)
	for name, words := range resultWords {
		t.Run(name, func(t *testing.T) {
			desc := tools[name].Description
			i := strings.LastIndex(desc, "The result has")
			if i < 0 {
				t.Fatalf("description has no sentence that starts with %q: %q", "The result has", desc)
			}
			for _, w := range words {
				if !strings.Contains(desc[i:], w) {
					t.Fatalf("result sentence %q does not name %s", desc[i:], w)
				}
			}
		})
	}
}

// requiredInputs lists the required input properties of each tool. All other properties are optional.
var requiredInputs = map[string][]string{
	"list_tasks":               nil,
	"get_task":                 {"task"},
	"get_archived_task":        {"task"},
	"search_archive":           nil,
	"create_task":              {"title"},
	"update_task":              {"task"},
	"move_task":                {"task"},
	"delete_task":              {"task"},
	"save_checklist":           nil,
	"delete_checklist":         {"checklist_id"},
	"check_items":              {"item_ids"},
	"list_projects_and_labels": nil,
	"save_project":             nil,
	"save_label":               nil,
	"add_comment":              {"task", "body"},
	"edit_comment":             {"comment_id", "body"},
	"delete_comment":           {"comment_id"},
	"list_project_notes":       {"project"},
	"save_project_note":        nil,
	"delete_project_note":      {"note_id"},
	"get_project":              {"project"},
}

func TestRequiredInputs(t *testing.T) {
	_, cs := newSession(t)
	tools := listTools(t, cs)
	for name, want := range requiredInputs {
		t.Run(name, func(t *testing.T) {
			tool, ok := tools[name]
			if !ok {
				t.Fatal("tool is missing")
			}
			schema, _ := tool.InputSchema.(map[string]any)
			var got []string
			if req, ok := schema["required"].([]any); ok {
				for _, r := range req {
					got = append(got, r.(string))
				}
			}
			slices.Sort(got)
			want = slices.Sorted(slices.Values(want))
			if !slices.Equal(got, want) {
				t.Fatalf("required = %v, want %v", got, want)
			}
		})
	}
}

func TestToolOutputs(t *testing.T) {
	_, cs := newSession(t)

	proj := structured[kanban.Project](t, callOK(t, cs, "save_project", map[string]any{"name": "Kanban"}))
	if proj.ID == 0 || proj.Name != "Kanban" || !slices.Contains(kanban.Palette, proj.Color) {
		t.Fatalf("save_project = %+v", proj)
	}
	proj = structured[kanban.Project](t, callOK(t, cs, "save_project", map[string]any{"id": proj.ID, "name": "Board", "color": "#000000"}))
	if proj.Name != "Board" || proj.Color != "#000000" {
		t.Fatalf("save_project update = %+v", proj)
	}
	label := structured[kanban.Label](t, callOK(t, cs, "save_label", map[string]any{"name": "backend"}))
	if label.ID == 0 || label.Name != "backend" {
		t.Fatalf("save_label = %+v", label)
	}

	created := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "First", "project": "Board", "labels": []string{"backend"}})
	if created.Key != "K-1" || created.Checklists == nil || len(created.Checklists) != 0 {
		t.Fatalf("create_task = %+v, want K-1 with checklists []", created)
	}
	if task := callTask(t, cs, "get_task", map[string]any{"task": created.Key}); task.Project == nil || task.Project.Name != "Board" {
		t.Fatalf("get_task project = %+v, want Board", task.Project)
	}
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "Second"})

	brief := callAs[mcpserver.TaskBrief](t, cs, "update_task", map[string]any{"task": "K-1", "title": "Renamed"})
	if brief.Title != "Renamed" {
		t.Fatalf("update_task = %+v", brief)
	}
	moved := callAs[mcpserver.MoveResult](t, cs, "move_task", map[string]any{"task": "1", "status": "in_progress"})
	if moved.Status != kanban.InProgress {
		t.Fatalf("move_task = %+v", moved)
	}
	wantNeighbors(t, moved, "", "")
	saved := callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", map[string]any{"task": "K-1", "title": "c", "items": []any{map[string]any{"text": "a"}}})
	if len(saved.Checklists) != 1 || len(saved.Checklists[0].Items) != 1 {
		t.Fatalf("save_checklist create = %+v", saved.Checklists)
	}
	cl := saved.Checklists[0]
	saved = callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", map[string]any{"checklist_id": cl.ID, "items": []any{
		map[string]any{"id": cl.Items[0].ID, "text": "a"}, map[string]any{"text": "b"},
	}})
	if len(saved.Checklists[0].Items) != 2 {
		t.Fatalf("save_checklist edit = %+v", saved.Checklists)
	}
	saved = callAs[mcpserver.ChecklistResult](t, cs, "check_items", map[string]any{"item_ids": []int64{cl.Items[0].ID}})
	if !saved.Checklists[0].Items[0].Done {
		t.Fatalf("check_items = %+v", saved.Checklists)
	}
	task := callTask(t, cs, "get_task", map[string]any{"task": "k-1"})
	if task.ID != 1 || len(task.Checklists) != 1 {
		t.Fatalf("get_task = %+v", task)
	}
	del := callAs[mcpserver.TaskDeleted](t, cs, "delete_checklist", map[string]any{"checklist_id": cl.ID})
	if want := fmt.Sprintf("checklist %d", cl.ID); del.Deleted != want || del.ChecklistProgress.Total != 0 {
		t.Fatalf("delete_checklist = %+v, want %q and no items", del, want)
	}

	list := structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{}))
	if len(list.Tasks) != 2 {
		t.Fatalf("list_tasks = %+v", list)
	}

	cat := structured[mcpserver.Catalog](t, callOK(t, cs, "list_projects_and_labels", map[string]any{}))
	if len(cat.Projects) != 1 || cat.Projects[0].OpenTasks != 1 || len(cat.Labels) != 1 || !slices.Equal(cat.Statuses, kanban.StatusList()) {
		t.Fatalf("list_projects_and_labels = %+v", cat)
	}

	deleted := structured[mcpserver.Deleted](t, callOK(t, cs, "delete_task", map[string]any{"task": "2"}))
	if deleted.Deleted != "K-2" {
		t.Fatalf("delete_task = %+v, want K-2", deleted)
	}
}

func TestToolInputSemantics(t *testing.T) {
	_, cs := newSession(t)
	callOK(t, cs, "save_project", map[string]any{"name": "Kanban"})
	created := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{
		"title": "x", "description": "keep", "project": "Kanban", "labels": []string{"a", "b"}, "links": []string{"PRO-1"},
		"checklists": []any{map[string]any{"title": "c", "ordered": true, "items": []string{"one", "two"}}},
	})
	if len(created.Checklists) != 1 || created.Checklists[0].Title != "c" || len(created.Checklists[0].ItemIDs) != 2 {
		t.Fatalf("create_task checklists = %+v", created.Checklists)
	}
	items := created.Checklists[0].ItemIDs
	cl := callTask(t, cs, "get_task", map[string]any{"task": "K-1"}).Checklists[0]
	if !cl.Ordered || len(cl.Items) != 2 || cl.Items[0].ID != items[0] || cl.Items[0].Text != "one" || !cl.Items[1].Blocked {
		t.Fatalf("get_task checklist = %+v", cl)
	}

	// Omitted fields do not change. An empty project clears it. Empty lists clear labels and links.
	callAs[mcpserver.TaskBrief](t, cs, "update_task", map[string]any{"task": "K-1", "title": "y"})
	task := callTask(t, cs, "get_task", map[string]any{"task": "K-1"})
	if task.Title != "y" || task.Description != "keep" || task.Project == nil || len(task.Labels) != 2 || len(task.Links) != 1 {
		t.Fatalf("update_task changed omitted fields: %+v", task)
	}
	callAs[mcpserver.TaskBrief](t, cs, "update_task", map[string]any{"task": "K-1", "project": "", "labels": []string{}, "links": []string{}})
	task = callTask(t, cs, "get_task", map[string]any{"task": "K-1"})
	if task.Project != nil || len(task.Labels) != 0 || len(task.Links) != 0 || task.Description != "keep" {
		t.Fatalf("update_task clear = %+v", task)
	}

	// assignee sets the assignee, and an omitted assignee keeps it.
	brief := callAs[mcpserver.TaskBrief](t, cs, "update_task", map[string]any{"task": "K-1", "assignee": "agent"})
	if brief.Assignee != kanban.AuthorAgent || brief.Status != kanban.Todo {
		t.Fatalf("update_task assignee = %+v", brief)
	}
	brief = callAs[mcpserver.TaskBrief](t, cs, "update_task", map[string]any{"task": "K-1", "title": "z"})
	if brief.Assignee != kanban.AuthorAgent {
		t.Fatalf("update_task with no assignee changed it to %q", brief.Assignee)
	}

	// check_items: done defaults to true, and done false unchecks.
	checked := callAs[mcpserver.ChecklistResult](t, cs, "check_items", map[string]any{"item_ids": []int64{items[0]}})
	if !checked.Checklists[0].Items[0].Done {
		t.Fatal("check_items with no done did not mark the item done")
	}
	checked = callAs[mcpserver.ChecklistResult](t, cs, "check_items", map[string]any{"item_ids": []int64{items[0]}, "done": false})
	if checked.Checklists[0].Items[0].Done {
		t.Fatal("check_items with done false did not uncheck the item")
	}

	// move_task: before and after are task keys, and no status keeps the status.
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "second"})
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "third"})
	moved := callAs[mcpserver.MoveResult](t, cs, "move_task", map[string]any{"task": "K-3", "before": "K-1"})
	if moved.Status != kanban.Todo || moved.Position != 0 {
		t.Fatalf("move_task before = %+v", moved)
	}
	wantNeighbors(t, moved, "", "K-1")
	moved = callAs[mcpserver.MoveResult](t, cs, "move_task", map[string]any{"task": "3", "after": "k-2"})
	if moved.Position != 2 {
		t.Fatalf("move_task after: position = %d, want 2", moved.Position)
	}
	wantNeighbors(t, moved, "K-2", "")

	list := structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"status": []string{"todo"}, "query": "second"}))
	if len(list.Tasks) != 1 || list.Tasks[0].Key != "K-2" {
		t.Fatalf("list_tasks = %+v", list.Tasks)
	}

	// create_task takes an assignee, and list_tasks filters by it.
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "fourth", "assignee": "agent"})
	list = structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"assignee": "agent"}))
	if len(list.Tasks) != 2 || list.Tasks[0].Key != "K-1" || list.Tasks[1].Key != "K-4" {
		t.Fatalf("list_tasks assignee agent = %+v, want K-1, K-4", list.Tasks)
	}
	list = structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{"assignee": "user"}))
	if len(list.Tasks) != 2 || list.Tasks[0].Key != "K-2" || list.Tasks[1].Key != "K-3" {
		t.Fatalf("list_tasks assignee user = %+v, want K-2, K-3", list.Tasks)
	}
}

// worker is a worker agent name for assignee_name.
const worker = "worker-k31"

// callNamed calls a tool that returns a task and checks its assignee and assignee_name.
func callNamed(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, assignee, name string) {
	t.Helper()
	m := structured[map[string]any](t, callOK(t, cs, tool, args))
	if m["assignee"] != assignee || m["assignee_name"] != name {
		t.Fatalf("%s(%v): assignee, assignee_name = %v, %v, want %q, %q", tool, args, m["assignee"], m["assignee_name"], assignee, name)
	}
}

// listNamed calls list_tasks and returns one "key assignee_name" entry for each task.
func listNamed(t *testing.T, cs *mcp.ClientSession, args map[string]any) []string {
	t.Helper()
	_, tasks := listTaskMaps(t, cs, args)
	out := []string{}
	for _, m := range tasks {
		out = append(out, fmt.Sprintf("%v %v", m["key"], m["assignee_name"]))
	}
	return out
}

func TestAssigneeNameInputs(t *testing.T) {
	_, cs := newSession(t)
	callNamed(t, cs, "create_task", map[string]any{"title": "named", "assignee": "agent", "assignee_name": worker}, "agent", worker)
	callNamed(t, cs, "create_task", map[string]any{"title": "agent", "assignee": "agent"}, "agent", "")
	callNamed(t, cs, "create_task", map[string]any{"title": "user"}, "user", "")

	// update_task sets the name. An omitted name does not change, and an empty name clears it.
	callNamed(t, cs, "update_task", map[string]any{"task": "K-2", "assignee_name": "worker-k32"}, "agent", "worker-k32")
	callNamed(t, cs, "update_task", map[string]any{"task": "K-2", "title": "agent 2"}, "agent", "worker-k32")
	callNamed(t, cs, "update_task", map[string]any{"task": "K-2", "assignee_name": ""}, "agent", "")

	for _, tc := range []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"assignee": "agent"}, []string{"K-1 " + worker, "K-2 "}},
		{map[string]any{"assignee_name": "none"}, []string{"K-2 "}},
		{map[string]any{"assignee_name": worker}, []string{"K-1 " + worker}},
		{map[string]any{"assignee": "agent", "assignee_name": worker}, []string{"K-1 " + worker}},
	} {
		if got := listNamed(t, cs, tc.args); !slices.Equal(got, tc.want) {
			t.Fatalf("list_tasks(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"create_task", map[string]any{"title": "x", "assignee_name": worker}},
		{"create_task", map[string]any{"title": "x", "assignee": "user", "assignee_name": worker}},
		{"update_task", map[string]any{"task": "K-3", "assignee_name": worker}},
		{"update_task", map[string]any{"task": "K-1", "assignee": "user", "assignee_name": worker}},
		{"update_task", map[string]any{"task": "K-2", "assignee_name": "agent:w1"}},
		{"update_task", map[string]any{"task": "K-2", "assignee_name": "none"}},
		{"list_tasks", map[string]any{"assignee": "user", "assignee_name": worker}},
		{"list_tasks", map[string]any{"assignee_name": "Worker"}},
	} {
		if msg := callErr(t, cs, tc.tool, tc.args); !strings.Contains(msg, "assignee_name") {
			t.Fatalf("%s(%v): error text %q does not name assignee_name", tc.tool, tc.args, msg)
		}
	}
	// The failed writes did not change the tasks.
	if got, want := listNamed(t, cs, map[string]any{}), []string{"K-1 " + worker, "K-2 ", "K-3 "}; !slices.Equal(got, want) {
		t.Fatalf("list_tasks = %q, want %q", got, want)
	}
}

// save_checklist on an existing checklist keeps the fields that the call leaves out.
func TestSaveChecklistEditKeepsOmittedFields(t *testing.T) {
	_, cs := newSession(t)
	created := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "x",
		"checklists": []any{map[string]any{"title": "steps", "ordered": true, "items": []string{"one", "two"}}}})
	clID, ids := created.Checklists[0].ID, created.Checklists[0].ItemIDs

	saved := callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", map[string]any{"checklist_id": clID, "items": []any{
		map[string]any{"id": ids[0], "text": "one"}, map[string]any{"id": ids[1], "text": "two"}, map[string]any{"text": "three"},
	}})
	if len(saved.Checklists) != 1 {
		t.Fatalf("save_checklist edit checklists = %+v, want only the saved checklist", saved.Checklists)
	}
	got := saved.Checklists[0]
	if got.ID != clID || got.Title != "steps" || !got.Ordered || len(got.Items) != 3 {
		t.Fatalf("save_checklist with items only = %+v, want title and ordered kept", got)
	}
	for _, args := range []map[string]any{
		{"checklist_id": clID, "title": "renamed"},
		{"checklist_id": clID, "title": "renamed", "items": nil},
	} {
		got = callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", args).Checklists[0]
		if got.Title != "renamed" || !got.Ordered || len(got.Items) != 3 {
			t.Fatalf("save_checklist(%v) = %+v, want items and ordered kept", args, got)
		}
	}
	stored := callTask(t, cs, "get_task", map[string]any{"task": "K-1"}).Checklists[0]
	var texts []string
	for _, it := range stored.Items {
		texts = append(texts, it.Text)
	}
	if want := []string{"one", "two", "three"}; !slices.Equal(texts, want) {
		t.Fatalf("get_task item texts = %q, want %q", texts, want)
	}
	got = callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", map[string]any{"checklist_id": clID, "items": []any{}}).Checklists[0]
	if len(got.Items) != 0 || !got.Ordered {
		t.Fatalf("save_checklist with empty items = %+v, want no items", got)
	}

	if desc := listTools(t, cs)["save_checklist"].Description; !strings.Contains(desc, "you omit keeps its stored value") {
		t.Fatalf("save_checklist description does not say what an omission keeps: %q", desc)
	}

	// On create, items are optional. The result has only the new checklist.
	saved = callAs[mcpserver.ChecklistResult](t, cs, "save_checklist", map[string]any{"task": "K-1"})
	if len(saved.Checklists) != 1 || saved.Checklists[0].ID == clID || saved.Checklists[0].Ordered || len(saved.Checklists[0].Items) != 0 {
		t.Fatalf("save_checklist create with no fields = %+v", saved.Checklists)
	}
	if n := len(callTask(t, cs, "get_task", map[string]any{"task": "K-1"}).Checklists); n != 2 {
		t.Fatalf("get_task has %d checklists, want 2", n)
	}
}

// add_comment writes as the agent. get_task returns the comments.
func TestAddComment(t *testing.T) {
	_, cs := newSession(t)
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "x"})

	added := callAs[mcpserver.CommentResult](t, cs, "add_comment", map[string]any{"task": "K-1", "body": "  from the agent  "})
	if added.ThreadID != added.CommentID || added.CommentCount != 1 {
		t.Fatalf("add_comment = %+v, want thread_id = comment_id and count 1", added)
	}
	top := added.CommentID

	reply := callAs[mcpserver.CommentResult](t, cs, "add_comment", map[string]any{"task": "1", "body": "a reply", "reply_to": top})
	if reply.ThreadID != top || reply.CommentID == top || reply.CommentCount != 2 {
		t.Fatalf("add_comment reply_to = %+v, want thread %d and count 2", reply, top)
	}

	task := callTask(t, cs, "get_task", map[string]any{"task": "K-1"})
	if len(task.Comments) != 1 || len(task.Comments[0].Replies) != 1 || task.CommentCount != 2 {
		t.Fatalf("get_task comments, count = %+v, %d", task.Comments, task.CommentCount)
	}
	if c := task.Comments[0]; c.ID != top || c.Author != kanban.AuthorAgent || c.Body != "from the agent" {
		t.Fatalf("top comment = %+v, want author agent and the trimmed body", c)
	}
	if r := task.Comments[0].Replies[0]; r.ID != reply.CommentID || r.Author != kanban.AuthorAgent || r.Body != "a reply" {
		t.Fatalf("reply = %+v", r)
	}
	list := structured[mcpserver.TaskList](t, callOK(t, cs, "list_tasks", map[string]any{}))
	if len(list.Tasks) != 1 || list.Tasks[0].CommentCount != 2 {
		t.Fatalf("list_tasks = %+v, want count 2", list.Tasks)
	}

	tools := listTools(t, cs)
	for _, name := range []string{"get_task", "delete_task"} {
		if !strings.Contains(tools[name].Description, "comments") {
			t.Fatalf("%s description does not mention comments: %q", name, tools[name].Description)
		}
	}
}

// edit_comment and delete_comment change only comments of the agent.
func TestEditDeleteComment(t *testing.T) {
	svc, cs := newSession(t)
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "x"})
	added := callAs[mcpserver.CommentResult](t, cs, "add_comment", map[string]any{"task": "K-1", "body": "mine"})
	mine := added.CommentID
	userTask, err := svc.AddComment(t.Context(), added.ID, kanban.CommentInput{Body: "user reply", ParentID: mine})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	userReply := userTask.Comments[0].Replies[0].ID

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"edit_comment", map[string]any{"comment_id": userReply, "body": "x"}},
		{"delete_comment", map[string]any{"comment_id": userReply}},
	} {
		if msg := callErr(t, cs, tc.tool, tc.args); !strings.Contains(msg, "only its own comments") {
			t.Fatalf("%s on a user comment: %q", tc.tool, msg)
		}
	}

	edited := callAs[mcpserver.CommentResult](t, cs, "edit_comment", map[string]any{"comment_id": mine, "body": "  mine 2  "})
	if edited.CommentID != mine || edited.ThreadID != mine {
		t.Fatalf("edit_comment = %+v, want comment and thread %d", edited, mine)
	}
	if c := callTask(t, cs, "get_task", map[string]any{"task": "K-1"}).Comments[0]; c.Body != "mine 2" || c.EditedAt == nil || c.Replies[0].Body != "user reply" {
		t.Fatalf("edited comment = %+v", c)
	}

	del := callAs[mcpserver.TaskDeleted](t, cs, "delete_comment", map[string]any{"comment_id": mine})
	if want := fmt.Sprintf("comment %d", mine); del.Deleted != want || del.CommentCount != 0 {
		t.Fatalf("delete_comment = %+v, want %q and count 0", del, want)
	}

	tools := listTools(t, cs)
	if desc := tools["add_comment"].Description; !strings.Contains(desc, "edit_comment") || strings.Contains(desc, "cannot edit") {
		t.Fatalf("add_comment description = %q", desc)
	}
	for _, name := range []string{"edit_comment", "delete_comment"} {
		if !strings.Contains(tools[name].Description, "own comments") {
			t.Fatalf("%s description does not state the author rule: %q", name, tools[name].Description)
		}
	}
	if !strings.Contains(tools["delete_comment"].Description, "replies") {
		t.Fatal("delete_comment description does not state that replies go too")
	}
}

// save_project and save_label take an id with no name.
func TestSaveEntityWithoutName(t *testing.T) {
	_, cs := newSession(t)
	for _, tool := range []string{"save_project", "save_label"} {
		e := structured[map[string]any](t, callOK(t, cs, tool, map[string]any{"name": "Kanban"}))
		got := structured[map[string]any](t, callOK(t, cs, tool, map[string]any{"id": e["id"], "color": "#000000"}))
		if got["name"] != "Kanban" || got["color"] != "#000000" {
			t.Fatalf("%s recolor = %v, want name kept", tool, got)
		}
		if msg := callErr(t, cs, tool, map[string]any{"color": "#000000"}); !strings.Contains(msg, "name is empty") {
			t.Fatalf("%s with no id and no name: %q", tool, msg)
		}
	}
}

// summaryKeys are the keys of a task in a list_tasks result.
var summaryKeys = []string{"assignee", "assignee_name", "checklist_progress", "comment_count", "completed_at", "id", "key", "labels", "links", "position", "project", "status", "title"}

// createFullTask creates a task with the project, two labels, two links and the description.
// The project must exist.
func createFullTask(t *testing.T, cs *mcp.ClientSession, project, title, desc string) mcpserver.CreateResult {
	t.Helper()
	return callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{
		"title": title, "description": desc, "project": project, "labels": []string{"backend", "urgent"},
		"links": []string{"https://linear.app/acme/issue/PRO-1256/rollout", "https://github.com/acme/api/pull/238"},
	})
}

// listTaskMaps calls list_tasks and decodes the tasks as maps.
func listTaskMaps(t *testing.T, cs *mcp.ClientSession, args map[string]any) (*mcp.CallToolResult, []map[string]any) {
	t.Helper()
	res := callOK(t, cs, "list_tasks", args)
	return res, structured[map[string][]map[string]any](t, res)["tasks"]
}

func TestListTasksSummaryKeys(t *testing.T) {
	_, cs := newSession(t)
	callOK(t, cs, "save_project", map[string]any{"name": "Kanban"})
	desc := strings.TrimSpace(strings.Repeat("The long description of the task. ", 40))
	task := createFullTask(t, cs, "Kanban", "Summary", desc)
	callOK(t, cs, "save_checklist", map[string]any{"task": task.Key, "title": "c", "items": []any{map[string]any{"text": "a"}}})
	callOK(t, cs, "add_comment", map[string]any{"task": task.Key, "body": "a comment"})

	res, tasks := listTaskMaps(t, cs, map[string]any{})
	if len(tasks) != 1 {
		t.Fatalf("list_tasks = %v", tasks)
	}
	got := tasks[0]
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, summaryKeys) {
		t.Fatalf("list_tasks keys = %v, want %v", keys, summaryKeys)
	}
	if got["assignee_name"] != "" {
		t.Fatalf("assignee_name = %#v, want an empty string", got["assignee_name"])
	}
	if got["project"] != "Kanban" {
		t.Fatalf("project = %#v, want the name Kanban", got["project"])
	}
	if a, b := mustJSON(t, got["labels"]), `["backend","urgent"]`; a != b {
		t.Fatalf("labels = %s, want %s", a, b)
	}
	if links, _ := got["links"].([]any); len(links) != 2 {
		t.Fatalf("links = %v, want 2", got["links"])
	}
	if a, b := mustJSON(t, got["checklist_progress"]), `{"done":0,"total":1}`; a != b {
		t.Fatalf("checklist_progress = %s, want %s", a, b)
	}
	if got["comment_count"] != float64(1) {
		t.Fatalf("comment_count = %v, want 1", got["comment_count"])
	}
	if strings.Contains(text(res), "long description") {
		t.Fatal("list_tasks text contains the description")
	}

	full := callTask(t, cs, "get_task", map[string]any{"task": task.Key})
	if full.Description != desc {
		t.Fatalf("get_task description = %q, want %q", full.Description, desc)
	}
}

func TestListTasksQueryMatchesDescription(t *testing.T) {
	_, cs := newSession(t)
	callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "Other", "description": "a horse"})
	want := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "Striped", "description": "This task is about a zebra."})

	res, tasks := listTaskMaps(t, cs, map[string]any{"query": "zebra"})
	if len(tasks) != 1 || tasks[0]["key"] != want.Key {
		t.Fatalf("list_tasks query zebra = %v, want %s", tasks, want.Key)
	}
	if data := mustJSON(t, res.StructuredContent); strings.Contains(data, `"description"`) {
		t.Fatalf("list_tasks result has a description: %s", data)
	}
}

// An unfiltered list of a full board stays small.
func TestListTasksSizeLimit(t *testing.T) {
	_, cs := newSession(t)
	callOK(t, cs, "save_project", map[string]any{"name": "Kanban"})
	line := strings.Repeat("x", 99) + "\n"
	desc := strings.Repeat(line, 80)
	for i := range 36 {
		createFullTask(t, cs, "Kanban", fmt.Sprintf("Task number %d", i+1), desc)
	}

	res, tasks := listTaskMaps(t, cs, map[string]any{"view": "all"})
	if len(tasks) != 36 {
		t.Fatalf("list_tasks returned %d tasks, want 36", len(tasks))
	}
	if n := len(text(res)); n >= 20000 {
		t.Fatalf("list_tasks text is %d characters, want less than 20000", n)
	}
	if n := len(mustJSON(t, res.StructuredContent)); n >= 20000 {
		t.Fatalf("list_tasks structured content is %d characters, want less than 20000", n)
	}
}

// Agents set and clear the role of a task. Only get_task returns the instructions.
func TestRoleTools(t *testing.T) {
	svc, cs := newSession(t)
	tools := listTools(t, cs)
	for name, words := range map[string][]string{
		"get_task":                 {"role", "instructions"},
		"create_task":              {"role", "only the user can create a role"},
		"update_task":              {"role", "none", "removes"},
		"list_tasks":               {"role"},
		"list_projects_and_labels": {"role"},
		"get_archived_task":        {"role", "no instructions"},
	} {
		if desc := tools[name].Description; !hasSentence(desc, words...) {
			t.Fatalf("%s description has no sentence with %q: %q", name, words, desc)
		}
	}
	for _, name := range []string{"create_task", "update_task"} {
		if props, _ := tools[name].InputSchema.(map[string]any)["properties"].(map[string]any); props["role"] == nil {
			t.Fatalf("%s input schema has no role property", name)
		}
	}
	instructions := "Test the error states."
	qa, err := svc.SaveRole(t.Context(), kanban.RoleInput{Name: "QA", Instructions: &instructions})
	if err != nil {
		t.Fatal(err)
	}

	created := callAs[mcpserver.CreateResult](t, cs, "create_task", map[string]any{"title": "x", "role": "qa"})
	task := callTask(t, cs, "get_task", map[string]any{"task": created.Key})
	if want := (kanban.RoleRef{ID: qa.ID, Name: "QA", Instructions: qa.Instructions}); task.Role == nil || *task.Role != want {
		t.Fatalf("get_task role = %+v, want %+v", task.Role, want)
	}
	res, tasks := listTaskMaps(t, cs, map[string]any{})
	if len(tasks) != 1 || tasks[0]["role"] != "QA" {
		t.Fatalf("list_tasks = %v, want role QA", tasks)
	}
	if data := mustJSON(t, res.StructuredContent); strings.Contains(data, "instructions") || strings.Contains(data, "error states") {
		t.Fatalf("list_tasks result has the instructions: %s", data)
	}

	cat := structured[map[string]any](t, callOK(t, cs, "list_projects_and_labels", map[string]any{}))
	if a, b := mustJSON(t, cat["roles"]), fmt.Sprintf(`[{"id":%d,"name":"QA"}]`, qa.ID); a != b {
		t.Fatalf("catalog roles = %s, want %s", a, b)
	}

	if msg := callErr(t, cs, "update_task", map[string]any{"task": created.Key, "role": "Ghost"}); !strings.Contains(msg, `role "Ghost" not found`) {
		t.Fatalf("update_task with an unknown role = %q, want role not found", msg)
	}
	callErr(t, cs, "create_task", map[string]any{"title": "y", "role": "Ghost"})
	if roles, err := svc.ListRoles(t.Context()); err != nil || len(roles) != 1 {
		t.Fatalf("ListRoles = %+v, %v, want only QA", roles, err)
	}

	callOK(t, cs, "update_task", map[string]any{"task": created.Key, "role": ""})
	if task := callTask(t, cs, "get_task", map[string]any{"task": created.Key}); task.Role != nil {
		t.Fatalf("get_task role after clear = %+v, want nil", task.Role)
	}
	_, tasks = listTaskMaps(t, cs, map[string]any{})
	if _, ok := tasks[0]["role"]; ok {
		t.Fatalf("list_tasks task with no role = %v, want no role key", tasks[0])
	}

	callOK(t, cs, "update_task", map[string]any{"task": created.Key, "role": fmt.Sprint(qa.ID)})
	archiveIDs(t, svc, created.ID)
	at := structured[map[string]any](t, callOK(t, cs, "get_archived_task", map[string]any{"task": created.Key}))
	if a, b := mustJSON(t, at["role"]), fmt.Sprintf(`{"id":%d,"name":"QA"}`, qa.ID); a != b {
		t.Fatalf("get_archived_task role = %s, want %s", a, b)
	}
}
