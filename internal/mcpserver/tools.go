package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// TaskList is the output of list_tasks.
type TaskList struct {
	Tasks []kanban.Task `json:"tasks"`
}

// Catalog is the output of list_projects_and_labels.
type Catalog struct {
	Projects []kanban.Project    `json:"projects"`
	Labels   []kanban.Label      `json:"labels"`
	Statuses []kanban.StatusInfo `json:"statuses"`
}

// Deleted is the output of delete_task.
type Deleted struct {
	Deleted string `json:"deleted"`
}

// Tool inputs. Every optional field has omitempty, so the inferred schema does not require it.

type listTasksIn struct {
	View     string   `json:"view,omitempty" jsonschema:"active (default), backlog, or all"`
	Status   []string `json:"status,omitempty" jsonschema:"only tasks with one of these statuses"`
	Project  string   `json:"project,omitempty" jsonschema:"project name or id; 0 or none means tasks with no project"`
	Labels   []string `json:"labels,omitempty" jsonschema:"label names or ids; a task must have all of them"`
	Assignee string   `json:"assignee,omitempty" jsonschema:"user or agent; agent lists your queue"`
	Query    string   `json:"query,omitempty" jsonschema:"text to find in the title, description, or link labels; a task key such as K-12 also matches that task"`
}

type taskRefIn struct {
	Task string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
}

type newChecklistIn struct {
	Title   string   `json:"title,omitempty"`
	Ordered bool     `json:"ordered,omitempty" jsonschema:"true when the items must be done from the top down"`
	Items   []string `json:"items" jsonschema:"item texts in order"`
}

type createTaskIn struct {
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	Status      string           `json:"status,omitempty" jsonschema:"column; default todo"`
	Assignee    kanban.Author    `json:"assignee,omitempty" jsonschema:"user (default) or agent"`
	Project     string           `json:"project,omitempty" jsonschema:"existing project name or id"`
	Labels      []string         `json:"labels,omitempty" jsonschema:"label names; a new name creates the label"`
	Links       []string         `json:"links,omitempty" jsonschema:"pull request URLs, Linear ticket URLs, ticket IDs such as PRO-1256, or other URLs"`
	Checklists  []newChecklistIn `json:"checklists,omitempty"`
}

type updateTaskIn struct {
	Task        string         `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Title       *string        `json:"title,omitempty"`
	Description *string        `json:"description,omitempty"`
	Project     *string        `json:"project,omitempty" jsonschema:"project name or id; an empty string, 0, or none removes the project"`
	Assignee    *kanban.Author `json:"assignee,omitempty" jsonschema:"user or agent"`
	Labels      *[]string      `json:"labels,omitempty" jsonschema:"the full list of label names"`
	Links       *[]string      `json:"links,omitempty" jsonschema:"the full list of links"`
}

type moveTaskIn struct {
	Task   string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Status string `json:"status,omitempty" jsonschema:"target column; omit to keep the status"`
	Before string `json:"before,omitempty" jsonschema:"key of a task in the target column to put this task above"`
	After  string `json:"after,omitempty" jsonschema:"key of a task in the target column to put this task below"`
}

type saveChecklistIn struct {
	Task        string              `json:"task,omitempty" jsonschema:"task key; give it to create a checklist"`
	ChecklistID int64               `json:"checklist_id,omitempty" jsonschema:"checklist id; give it to edit a checklist"`
	Title       *string             `json:"title,omitempty" jsonschema:"omit on edit to keep the title"`
	Ordered     *bool               `json:"ordered,omitempty" jsonschema:"true when the items must be done from the top down; omit on edit to keep it"`
	Items       *[]kanban.ItemInput `json:"items,omitempty" jsonschema:"the complete item list in order; an item with no id is new; omit on edit to keep the items, or give [] to remove them all"`
}

type addCommentIn struct {
	Task    string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Body    string `json:"body" jsonschema:"comment text"`
	ReplyTo int64  `json:"reply_to,omitempty" jsonschema:"id of a comment from get_task; omit to start a new thread"`
}

type checklistRefIn struct {
	ChecklistID int64 `json:"checklist_id"`
}

type checkItemsIn struct {
	ItemIDs []int64 `json:"item_ids" jsonschema:"item ids from get_task, from the top down"`
	Done    *bool   `json:"done,omitempty" jsonschema:"false to uncheck; default true"`
}

type saveEntityIn struct {
	ID    int64  `json:"id,omitempty" jsonschema:"id of an existing entry to rename or recolor"`
	Name  string `json:"name,omitempty" jsonschema:"required on create; omit on update to keep the name"`
	Color string `json:"color,omitempty" jsonschema:"hex color such as #5e6ad2"`
}

// validStatuses is the status list for tool descriptions.
var validStatuses = "Valid statuses: " + kanban.StatusNames() + "."

// deref returns *p, or the zero value when p is nil.
func deref[T any](p *T) T {
	var v T
	if p != nil {
		v = *p
	}
	return v
}

// taskRef parses a task reference and calls fn with the id.
func taskRef(ref string, fn func(id int64) (kanban.Task, error)) (kanban.Task, error) {
	id, err := kanban.ParseTaskRef(ref)
	if err != nil {
		return kanban.Task{}, err
	}
	return fn(id)
}

// optionalRef parses an optional task reference.
func optionalRef(ref string) (*int64, error) {
	if ref == "" {
		return nil, nil
	}
	id, err := kanban.ParseTaskRef(ref)
	return &id, err
}

func addTools(srv *mcp.Server, svc *kanban.Service) {
	addTool(srv, "list_tasks", true,
		"List tasks on the board as summaries with status, project, labels, links, and checklist progress. `view` is `active` (default: todo, in_progress, blocked, in_review, and tasks done in the last 14 days), `backlog`, or `all`. `assignee` is `user` or `agent`, and `assignee: agent` lists your queue in board order. `query` matches title, description, and link labels, and a task key such as K-12 also matches that one task. So a Linear ticket ID such as PRO-1256 finds every task linked to that ticket. Use get_task to read checklists.",
		func(ctx context.Context, in listTasksIn) (TaskList, error) {
			f := kanban.TaskFilter{View: in.View, Project: in.Project, Labels: in.Labels, Assignee: in.Assignee, Query: in.Query}
			for _, st := range in.Status {
				f.Status = append(f.Status, kanban.Status(st))
			}
			tasks, err := svc.ListTasks(ctx, f)
			return TaskList{Tasks: tasks}, err
		})

	addTool(srv, "get_task", true,
		"Read one task with its description, links, all checklists, and comments. `comments` is a list of threads, oldest first. Each thread has `replies`, and each comment has `author` (`user` or `agent`). Each checklist has `ordered` and `next_item_id`. Each item has `id`, `done`, and `blocked`. Call this before you edit a task or its checklists.",
		func(ctx context.Context, in taskRefIn) (kanban.Task, error) {
			return taskRef(in.Task, func(id int64) (kanban.Task, error) { return svc.GetTask(ctx, id) })
		})

	addTool(srv, "create_task", false,
		"Create a task at the bottom of a column. `status` defaults to `todo`. "+validStatuses+" `assignee` is `user` (default) or `agent`. `project` is an existing project name or id. `labels` are names, and a new name creates the label. `links` are pull request URLs, Linear ticket URLs, bare ticket IDs like PRO-1256, or other URLs. You can include checklists in the same call. Set `ordered` to true when the items must be done in sequence. To break a ticket into tasks, call this once per task and put the ticket ID in `links` of each.",
		func(ctx context.Context, in createTaskIn) (kanban.Task, error) {
			ct := kanban.CreateTaskInput{Title: in.Title, Description: in.Description, Status: kanban.Status(in.Status),
				Assignee: in.Assignee, Project: in.Project, Labels: in.Labels, Links: in.Links}
			for _, cl := range in.Checklists {
				items := make([]kanban.ItemInput, len(cl.Items))
				for i, text := range cl.Items {
					items[i] = kanban.ItemInput{Text: text}
				}
				ct.Checklists = append(ct.Checklists, kanban.ChecklistInput{Title: cl.Title, Ordered: cl.Ordered, Items: items})
			}
			return svc.CreateTask(ctx, ct)
		})

	addTool(srv, "update_task", false,
		"Change fields of a task. Fields you omit do not change. `labels` and `links` replace the full list, so include the entries you want to keep. An empty `project` string removes the task from its project. `assignee` is `user` or `agent`. This tool does not change status. Use move_task for that.",
		func(ctx context.Context, in updateTaskIn) (kanban.Task, error) {
			return taskRef(in.Task, func(id int64) (kanban.Task, error) {
				return svc.UpdateTask(ctx, id, kanban.UpdateTaskInput{Title: in.Title, Description: in.Description,
					Project: in.Project, Assignee: in.Assignee, Labels: in.Labels, Links: in.Links})
			})
		})

	addTool(srv, "move_task", false,
		"Change the status of a task, its position in the column, or both. "+validStatuses+" With no `before` or `after`, the task goes to the bottom of the target column. `before` and `after` are task keys in the target column. Give at most one. The done column sorts by completion time, so a move to done takes no `before` or `after`. A move to blocked, in_review, or done assigns the task to the user.",
		func(ctx context.Context, in moveTaskIn) (kanban.Task, error) {
			return taskRef(in.Task, func(id int64) (kanban.Task, error) {
				before, err := optionalRef(in.Before)
				if err != nil {
					return kanban.Task{}, err
				}
				after, err := optionalRef(in.After)
				if err != nil {
					return kanban.Task{}, err
				}
				return svc.MoveTask(ctx, id, kanban.MoveInput{Status: kanban.Status(in.Status), BeforeID: before, AfterID: after})
			})
		})

	addTool(srv, "delete_task", false,
		"Permanently delete a task with its checklists, links, and comments. This cannot be undone. Move the task to `done` if the work is complete.",
		func(ctx context.Context, in taskRefIn) (Deleted, error) {
			id, err := kanban.ParseTaskRef(in.Task)
			if err == nil {
				err = svc.DeleteTask(ctx, id)
			}
			return Deleted{Deleted: kanban.TaskKey(id)}, err
		})

	addTool(srv, "save_checklist", false,
		"Create a checklist or change one. To create, give `task` and no `checklist_id`. To edit, give `checklist_id` and the fields to change. On edit, each of `title`, `ordered`, and `items` that you omit keeps its stored value. `items` is the complete item list in the order you want. An item with `id` is kept with its done state. An item with no `id` is added. An existing item you leave out of `items` is deleted, and `items: []` deletes all items. `ordered: true` means items must be completed from the top down. This tool does not mark items done. Use check_items for that.",
		func(ctx context.Context, in saveChecklistIn) (kanban.Task, error) {
			switch {
			case (in.Task == "") == (in.ChecklistID == 0):
				return kanban.Task{}, &kanban.Error{Code: kanban.CodeInvalid, Message: "give exactly one of task and checklist_id"}
			case in.Task != "":
				cl := kanban.ChecklistInput{Title: deref(in.Title), Ordered: deref(in.Ordered), Items: deref(in.Items)}
				return taskRef(in.Task, func(id int64) (kanban.Task, error) { return svc.CreateChecklist(ctx, id, cl) })
			default:
				return svc.SaveChecklist(ctx, in.ChecklistID, kanban.ChecklistUpdate{Title: in.Title, Ordered: in.Ordered, Items: in.Items})
			}
		})

	addTool(srv, "delete_checklist", false,
		"Delete a checklist and all its items. This cannot be undone.",
		func(ctx context.Context, in checklistRefIn) (kanban.Task, error) {
			return svc.DeleteChecklist(ctx, in.ChecklistID)
		})

	addTool(srv, "check_items", false,
		"Mark checklist items done, or not done when `done` is false. `done` defaults to true. Item ids come from get_task. In an ordered checklist, an item is blocked until every item above it is done, and a call that marks a blocked item fails with a message that names the blocking item. To complete several items of an ordered checklist in one call, list the ids from the top down. If one item fails, no item changes.",
		func(ctx context.Context, in checkItemsIn) (kanban.Task, error) {
			return svc.SetItemsDone(ctx, in.ItemIDs, in.Done == nil || *in.Done)
		})

	addTool(srv, "add_comment", false,
		"Add a comment to a task as the agent. To reply, give `reply_to` with the id of a comment from get_task. A reply to a reply joins the same thread. Use comments for notes to the user, such as progress, questions, or the reason for a change. You cannot edit or delete comments.",
		func(ctx context.Context, in addCommentIn) (kanban.Task, error) {
			return taskRef(in.Task, func(id int64) (kanban.Task, error) {
				return svc.AddComment(ctx, id, kanban.CommentInput{Body: in.Body, ParentID: in.ReplyTo, Author: kanban.AuthorAgent})
			})
		})

	addTool(srv, "list_projects_and_labels", true,
		"List all projects with their open task counts, all labels, and the valid statuses. Call this to find the exact project and label names before you create or filter tasks.",
		func(ctx context.Context, _ struct{}) (Catalog, error) {
			projects, err := svc.ListProjects(ctx)
			if err != nil {
				return Catalog{}, err
			}
			labels, err := svc.ListLabels(ctx)
			return Catalog{Projects: projects, Labels: labels, Statuses: kanban.StatusList()}, err
		})

	addTool(srv, "save_project", false,
		"Create a project, or rename or recolor one when `id` is given. `name` is required only on create. A project is a named collection of tasks. `color` is a hex value like `#5e6ad2`. The server picks a color when you omit it.",
		func(ctx context.Context, in saveEntityIn) (kanban.Project, error) {
			return svc.SaveProject(ctx, kanban.ProjectInput{ID: in.ID, Name: in.Name, Color: in.Color})
		})

	addTool(srv, "save_label", false,
		"Create a label, or rename or recolor one when `id` is given. `name` is required only on create. You do not need this before create_task, because an unknown label name there creates the label.",
		func(ctx context.Context, in saveEntityIn) (kanban.Label, error) {
			return svc.SaveLabel(ctx, kanban.LabelInput{ID: in.ID, Name: in.Name, Color: in.Color})
		})
}
