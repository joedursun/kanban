package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// TaskList is the output of list_tasks.
type TaskList struct {
	Tasks []TaskSummary `json:"tasks"`
}

// TaskBrief is the task part of list_tasks and of each write result. It has no description, checklists or comments.
type TaskBrief struct {
	ID                int64           `json:"id"` // events refer to a task by this id
	Key               string          `json:"key"`
	Title             string          `json:"title"`
	Status            kanban.Status   `json:"status"`
	Assignee          kanban.Author   `json:"assignee"`
	AssigneeName      string          `json:"assignee_name"`
	Position          int             `json:"position"`
	ChecklistProgress kanban.Progress `json:"checklist_progress"`
	CommentCount      int             `json:"comment_count"`
}

func brief(t kanban.Task) TaskBrief {
	return TaskBrief{ID: t.ID, Key: t.Key, Title: t.Title, Status: t.Status, Assignee: t.Assignee, AssigneeName: t.AssigneeName,
		Position: t.Position, ChecklistProgress: t.ChecklistProgress, CommentCount: t.CommentCount}
}

// TaskSummary is a task in list_tasks.
type TaskSummary struct {
	TaskBrief
	Project     string        `json:"project,omitempty"` // project name
	Role        string        `json:"role,omitempty"`    // role name
	Labels      []string      `json:"labels"`            // label names, never nil
	Links       []kanban.Link `json:"links"`
	CompletedAt *time.Time    `json:"completed_at"`
}

func summarize(t kanban.Task) TaskSummary {
	s := TaskSummary{
		TaskBrief:   brief(t),
		Labels:      make([]string, len(t.Labels)),
		Links:       t.Links,
		CompletedAt: t.CompletedAt,
	}
	if t.Project != nil {
		s.Project = t.Project.Name
	}
	if t.Role != nil {
		s.Role = t.Role.Name
	}
	for i, l := range t.Labels {
		s.Labels[i] = l.Name
	}
	return s
}

// CreateResult is the output of create_task.
type CreateResult struct {
	TaskBrief
	Checklists []NewChecklist `json:"checklists"` // never nil
}

// NewChecklist gives the ids of a new checklist and of its items, in the order given.
type NewChecklist struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	ItemIDs []int64 `json:"item_ids"` // never nil
}

// MoveResult is the output of move_task.
type MoveResult struct {
	TaskBrief
	Above *string `json:"above"` // task key; null at an end of the column
	Below *string `json:"below"`
}

// ChecklistResult is the output of save_checklist and check_items. It has only the changed checklists.
type ChecklistResult struct {
	TaskBrief
	Checklists []ChecklistBrief `json:"checklists"`
}

// ChecklistBrief is a checklist with no item text.
type ChecklistBrief struct {
	ID         int64       `json:"id"`
	Title      string      `json:"title"`
	Ordered    bool        `json:"ordered"`
	NextItemID *int64      `json:"next_item_id"`
	Items      []ItemState `json:"items"` // never nil
}

// ItemState is a checklist item with no text.
type ItemState struct {
	ID      int64 `json:"id"`
	Done    bool  `json:"done"`
	Blocked bool  `json:"blocked"`
}

// CommentResult is the output of add_comment and edit_comment.
type CommentResult struct {
	TaskBrief
	CommentID int64 `json:"comment_id"`
	ThreadID  int64 `json:"thread_id"` // id of the top-level comment of the thread
}

// TaskDeleted is the output of delete_checklist and delete_comment.
type TaskDeleted struct {
	TaskBrief
	Deleted string `json:"deleted"` // for example "checklist 5" or "comment 7"
}

// checklistResult returns the task brief with each checklist for which keep is true.
func checklistResult(t kanban.Task, keep func(kanban.Checklist) bool) ChecklistResult {
	out := ChecklistResult{TaskBrief: brief(t), Checklists: []ChecklistBrief{}}
	for _, cl := range t.Checklists {
		if !keep(cl) {
			continue
		}
		cb := ChecklistBrief{ID: cl.ID, Title: cl.Title, Ordered: cl.Ordered, NextItemID: cl.NextItemID, Items: make([]ItemState, len(cl.Items))}
		for i, it := range cl.Items {
			cb.Items[i] = ItemState{ID: it.ID, Done: it.Done, Blocked: it.Blocked}
		}
		out.Checklists = append(out.Checklists, cb)
	}
	return out
}

// newestChecklist returns the id of the checklist that a create added. The service loads the task in the
// same transaction, and the checklists table has an INTEGER PRIMARY KEY, so the new row has the largest id.
func newestChecklist(t kanban.Task) int64 {
	var id int64
	for _, cl := range t.Checklists {
		id = max(id, cl.ID)
	}
	return id
}

// newestComment returns the id of the comment that AddComment added. The service loads the task in the
// same transaction, and the comments table has AUTOINCREMENT, so the new row has the largest id.
func newestComment(t kanban.Task) int64 {
	var id int64
	for _, th := range t.Comments {
		id = max(id, th.ID)
		for _, c := range th.Replies {
			id = max(id, c.ID)
		}
	}
	return id
}

// commentResult returns the task brief with the comment id and the id of its thread.
func commentResult(t kanban.Task, id int64) CommentResult {
	out := CommentResult{TaskBrief: brief(t), CommentID: id}
	for _, th := range t.Comments {
		if th.ID == id || slices.ContainsFunc(th.Replies, func(c kanban.Comment) bool { return c.ID == id }) {
			out.ThreadID = th.ID
		}
	}
	return out
}

// Catalog is the output of list_projects_and_labels.
type Catalog struct {
	Projects []kanban.Project    `json:"projects"`
	Labels   []kanban.Label      `json:"labels"`
	Roles    []kanban.RoleRef    `json:"roles"` // never nil; no instructions
	Statuses []kanban.StatusInfo `json:"statuses"`
}

// NoteList is the output of list_project_notes.
type NoteList struct {
	Notes []kanban.Note `json:"notes"`
}

// Deleted is the output of delete_task and delete_project_note.
type Deleted struct {
	Deleted string `json:"deleted"`
}

// Tool inputs. Every optional field has omitempty, so the inferred schema does not require it.

type listTasksIn struct {
	View         string   `json:"view,omitempty" jsonschema:"active (default), backlog, or all"`
	Status       []string `json:"status,omitempty" jsonschema:"only tasks with one of these statuses"`
	Project      string   `json:"project,omitempty" jsonschema:"project name or id; 0 or none means tasks with no project"`
	Labels       []string `json:"labels,omitempty" jsonschema:"label names or ids; a task must have all of them"`
	Assignee     string   `json:"assignee,omitempty" jsonschema:"user or agent; agent lists all agent tasks"`
	AssigneeName string   `json:"assignee_name,omitempty" jsonschema:"worker name; none means the agent tasks with no name"`
	Query        string   `json:"query,omitempty" jsonschema:"text to find in the title, description, or link labels; a task key such as K-12 also matches that task"`
}

type taskRefIn struct {
	Task string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
}

type searchArchiveIn struct {
	Query        string   `json:"query,omitempty" jsonschema:"words; each word must match the start of a word in the title, description, comments, checklists or link labels; a task key such as K-12 also matches that task"`
	Project      string   `json:"project,omitempty" jsonschema:"project name or id; 0 or none means tasks with no project"`
	Labels       []string `json:"labels,omitempty" jsonschema:"label names or ids; a task must have all of them"`
	CreatedFrom  string   `json:"created_from,omitempty" jsonschema:"RFC3339 time, or YYYY-MM-DD as a UTC day"`
	CreatedTo    string   `json:"created_to,omitempty" jsonschema:"RFC3339 time, or YYYY-MM-DD as a UTC day; exclusive"`
	ArchivedFrom string   `json:"archived_from,omitempty" jsonschema:"RFC3339 time, or YYYY-MM-DD as a UTC day"`
	ArchivedTo   string   `json:"archived_to,omitempty" jsonschema:"RFC3339 time, or YYYY-MM-DD as a UTC day; exclusive"`
	Limit        int      `json:"limit,omitempty" jsonschema:"rows per page; default 50, at most 200"`
	Cursor       string   `json:"cursor,omitempty" jsonschema:"next_cursor of the earlier page"`
}

// archiveFilter turns the input of search_archive into a filter.
func (in searchArchiveIn) archiveFilter() (kanban.ArchiveFilter, error) {
	f := kanban.ArchiveFilter{Query: in.Query, Project: in.Project, Labels: in.Labels, Limit: in.Limit, Cursor: in.Cursor}
	var err error
	for _, d := range []struct {
		field, v string
		dst      **time.Time
	}{
		{"created_from", in.CreatedFrom, &f.CreatedFrom}, {"created_to", in.CreatedTo, &f.CreatedTo},
		{"archived_from", in.ArchivedFrom, &f.ArchivedFrom}, {"archived_to", in.ArchivedTo, &f.ArchivedTo},
	} {
		if *d.dst, err = kanban.ParseTimeParam(d.field, d.v); err != nil {
			return f, err
		}
	}
	return f, nil
}

type deleteTaskIn struct {
	taskRefIn
	actorIn
}

type newChecklistIn struct {
	Title   string   `json:"title,omitempty"`
	Ordered bool     `json:"ordered,omitempty" jsonschema:"true when the items must be done from the top down"`
	Items   []string `json:"items" jsonschema:"item texts in order"`
}

type createTaskIn struct {
	Title        string           `json:"title"`
	Description  string           `json:"description,omitempty"`
	Status       string           `json:"status,omitempty" jsonschema:"column; default todo"`
	Assignee     kanban.Author    `json:"assignee,omitempty" jsonschema:"user (default) or agent"`
	AssigneeName string           `json:"assignee_name,omitempty" jsonschema:"worker name; needs assignee agent"`
	Project      string           `json:"project,omitempty" jsonschema:"existing project name or id"`
	Role         string           `json:"role,omitempty" jsonschema:"existing role name or id"`
	Labels       []string         `json:"labels,omitempty" jsonschema:"label names; a new name creates the label"`
	Links        []string         `json:"links,omitempty" jsonschema:"pull request URLs, Linear ticket URLs, ticket IDs such as PRO-1256, or other URLs"`
	Checklists   []newChecklistIn `json:"checklists,omitempty"`
	actorIn
}

type updateTaskIn struct {
	Task         string         `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Title        *string        `json:"title,omitempty"`
	Description  *string        `json:"description,omitempty"`
	Project      *string        `json:"project,omitempty" jsonschema:"project name or id; an empty string, 0, or none removes the project"`
	Role         *string        `json:"role,omitempty" jsonschema:"existing role name or id; an empty string, 0, or none removes the role"`
	Assignee     *kanban.Author `json:"assignee,omitempty" jsonschema:"user or agent"`
	AssigneeName *string        `json:"assignee_name,omitempty" jsonschema:"worker name; needs assignee agent; an empty string clears the name"`
	Labels       *[]string      `json:"labels,omitempty" jsonschema:"the full list of label names"`
	Links        *[]string      `json:"links,omitempty" jsonschema:"the full list of links"`
	actorIn
}

type moveTaskIn struct {
	Task   string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Status string `json:"status,omitempty" jsonschema:"target column; omit to keep the status"`
	Before string `json:"before,omitempty" jsonschema:"key of a task in the target column to put this task above"`
	After  string `json:"after,omitempty" jsonschema:"key of a task in the target column to put this task below"`
	actorIn
}

type saveChecklistIn struct {
	Task        string              `json:"task,omitempty" jsonschema:"task key; give it to create a checklist"`
	ChecklistID int64               `json:"checklist_id,omitempty" jsonschema:"checklist id; give it to edit a checklist"`
	Title       *string             `json:"title,omitempty" jsonschema:"omit on edit to keep the title"`
	Ordered     *bool               `json:"ordered,omitempty" jsonschema:"true when the items must be done from the top down; omit on edit to keep it"`
	Items       *[]kanban.ItemInput `json:"items,omitempty" jsonschema:"the complete item list in order; an item with no id is new; omit on edit to keep the items, or give [] to remove them all"`
	actorIn
}

type addCommentIn struct {
	Task    string `json:"task" jsonschema:"task key such as K-12, or the number 12"`
	Body    string `json:"body" jsonschema:"comment text"`
	ReplyTo int64  `json:"reply_to,omitempty" jsonschema:"id of a comment from get_task; omit to start a new thread"`
	actorIn
}

type editCommentIn struct {
	CommentID int64  `json:"comment_id" jsonschema:"id of one of your comments from get_task"`
	Body      string `json:"body" jsonschema:"the new comment text"`
	actorIn
}

type commentRefIn struct {
	CommentID int64 `json:"comment_id" jsonschema:"id of one of your comments from get_task"`
	actorIn
}

type checklistRefIn struct {
	ChecklistID int64 `json:"checklist_id"`
	actorIn
}

type checkItemsIn struct {
	ItemIDs []int64 `json:"item_ids" jsonschema:"item ids from get_task, from the top down"`
	Done    *bool   `json:"done,omitempty" jsonschema:"false to uncheck; default true"`
	actorIn
}

type saveEntityIn struct {
	ID    int64  `json:"id,omitempty" jsonschema:"id of an existing entry to rename or recolor"`
	Name  string `json:"name,omitempty" jsonschema:"required on create; omit on update to keep the name"`
	Color string `json:"color,omitempty" jsonschema:"hex color such as #527bde"`
	actorIn
}

type saveProjectIn struct {
	ID          int64   `json:"id,omitempty" jsonschema:"id of an existing project to change"`
	Name        string  `json:"name,omitempty" jsonschema:"required on create; omit on update to keep the name"`
	Color       string  `json:"color,omitempty" jsonschema:"hex color such as #527bde"`
	Description *string `json:"description,omitempty" jsonschema:"motivation and scope of the project; omit to keep it, or give an empty string to clear it"`
	actorIn
}

type listNotesIn struct {
	Project string  `json:"project" jsonschema:"project name or id"`
	Query   string  `json:"query,omitempty"` // described by searchRule
	IDs     []int64 `json:"ids,omitempty" jsonschema:"note ids from the other_notes list of get_task"`
}

type saveNoteIn struct {
	Project string  `json:"project,omitempty" jsonschema:"project name or id; give it to create a note"`
	NoteID  int64   `json:"note_id,omitempty" jsonschema:"note id; give it to edit a note"`
	Title   *string `json:"title,omitempty" jsonschema:"one line that states the fact; required on create"`
	Body    *string `json:"body,omitempty" jsonschema:"the detail and the source link"`
	Pinned  *bool   `json:"pinned,omitempty" jsonschema:"true only if a task can cause damage without this note; default false"`
	actorIn
}

type noteRefIn struct {
	NoteID int64 `json:"note_id" jsonschema:"id of the note to delete"`
	actorIn
}

type projectRefIn struct {
	Project string `json:"project" jsonschema:"project name or id"`
}

// searchRule tells what a list_project_notes query matches.
var searchRule = fmt.Sprintf("words to find in the title or body of a note; whole words match, and a word of 4 or more letters also matches the start of a longer word, so deploy finds deployment; words of one letter are ignored; at most %d notes, the notes that match more words first", kanban.NoteSearchMax)

// resultFields starts the result sentence of each write tool description that returns a task brief.
const resultFields = "The result has the task fields `id`, `key`, `title`, `status`, `assignee`, `assignee_name`, `position`, `checklist_progress` and `comment_count`, with no description or comments"

// commentFields is the result sentence of add_comment and edit_comment.
const commentFields = resultFields + ", and also `comment_id` and `thread_id`, the id of the top-level comment of the thread."

// mapTask returns f(t), or err when err is not nil.
func mapTask[T any](t kanban.Task, err error, f func(kanban.Task) T) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return f(t), nil
}

// deleted returns a function that maps a task to a TaskDeleted result for the deleted entry "what id".
func deleted(what string, id int64) func(kanban.Task) TaskDeleted {
	return func(t kanban.Task) TaskDeleted {
		return TaskDeleted{TaskBrief: brief(t), Deleted: what + " " + strconv.FormatInt(id, 10)}
	}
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

func addTools(ts *toolSet, svc *kanban.Service) {
	addTool(ts, "list_tasks", true,
		"List tasks on the board as summaries. A summary has `id`, `key`, `title`, `status`, `assignee`, `assignee_name`, `position`, the project name in `project` if the task has a project, the role name in `role` if the task has a role, the label names in `labels`, `links`, `checklist_progress`, `comment_count`, and `completed_at`. `view` is `active` (default: todo, in_progress, blocked, in_review, and done), `backlog`, or `all`. `assignee` is `user` or `agent`, and `assignee: agent` lists all agent tasks in board order, with and without a worker name. An empty `assignee_name` does not filter. `assignee_name` `none` lists the agent tasks with no name, and a worker name lists the tasks of that worker. `query` matches title, description, and link labels, and a task key such as K-12 also matches that one task. So a Linear ticket ID such as PRO-1256 finds every task linked to that ticket. A summary has no description, so call get_task to read the description, checklists, and comments.",
		func(ctx context.Context, in listTasksIn) (TaskList, error) {
			f := kanban.TaskFilter{View: in.View, Project: in.Project, Labels: in.Labels, Assignee: in.Assignee, AssigneeName: in.AssigneeName, Query: in.Query}
			for _, st := range in.Status {
				f.Status = append(f.Status, kanban.Status(st))
			}
			tasks, err := svc.ListTasks(ctx, f)
			if err != nil {
				return TaskList{}, err
			}
			out := TaskList{Tasks: make([]TaskSummary, len(tasks))}
			for i, t := range tasks {
				out.Tasks[i] = summarize(t)
			}
			return out, nil
		})

	addTool(ts, "get_task", true,
		"Read one task with its description, links, all checklists, and comments. `comments` is a list of threads, oldest first. Each thread has `replies`, and each comment has `author` (`user` or `agent`). Each checklist has `ordered` and `next_item_id`. Each item has `id`, `done`, and `blocked`. Call this before you edit a task or its checklists. For a task with a project, `project_context` has the project `description`, `pinned_notes` in full, and `other_notes` with the `id` and `title` of each other note. A note title states a fact. Call list_project_notes with `ids` to read the other notes that apply to your work. `role` is null, or has the `id`, `name` and `instructions` of the role of the task. A role with no text has no `instructions`. Follow the role when you do the task. The task description and the comments of the user override it. A `[name](/api/attachments/N)` reference in the text is a file that the user attached.",
		func(ctx context.Context, in taskRefIn) (kanban.Task, error) {
			return taskRef(in.Task, func(id int64) (kanban.Task, error) { return svc.GetTask(ctx, id) })
		})

	addTool(ts, "search_archive", true,
		"Find archived tasks. An archived task is not on the board, and list_tasks does not show it. The result has `tasks`, newest archived first, `total`, the count of all matches, and `next_cursor`; pass it as `cursor` to read the next page, and an empty `next_cursor` means the last page. Each row has `id`, `key`, `title`, `status`, `assignee`, `assignee_name`, `project`, `labels`, `comment_count`, `attachment_count`, `created_at`, `completed_at`, `archived_at`, `on_board`, true when the board also has a task with this key, and `match`, the first hit of `query` outside the title. Call get_archived_task to read one task.",
		func(ctx context.Context, in searchArchiveIn) (kanban.ArchivePage, error) {
			f, err := in.archiveFilter()
			if err != nil {
				return kanban.ArchivePage{}, err
			}
			return svc.SearchArchive(ctx, f)
		})

	addTool(ts, "get_archived_task", true,
		"Read one archived task with its description, links, checklists, comments and attachments, as get_task shows a live task, plus `archived_at` and `on_board`. `role` has the current `id` and `name` of the role with no instructions, or is null when the role was deleted. It is read only. Only the user can restore an archived task to the board.",
		func(ctx context.Context, in taskRefIn) (kanban.ArchivedTask, error) {
			id, err := kanban.ParseTaskRef(in.Task)
			if err != nil {
				return kanban.ArchivedTask{}, err
			}
			return svc.GetArchivedTask(ctx, id)
		})

	addTool(ts, "create_task", false,
		"Create a task at the bottom of a column. `status` defaults to `todo`. "+validStatuses+" `assignee` is `user` (default) or `agent`. `assignee_name` is the name of one worker agent and needs `assignee: agent`. `project` is an existing project name or id. `role` is the name or id of an existing role. An unknown role name fails, because only the user can create a role. `labels` are names, and a new name creates the label. `links` are pull request URLs, Linear ticket URLs, bare ticket IDs like PRO-1256, or other URLs. You can include checklists in the same call. Set `ordered` to true when the items must be done in sequence. To break a ticket into tasks, call this once per task and put the ticket ID in `links` of each. "+
			resultFields+", and `checklists` with the `id`, `title` and `item_ids` of each new checklist, with the items in the order you gave.",
		func(ctx context.Context, in createTaskIn) (CreateResult, error) {
			ct := kanban.CreateTaskInput{Title: in.Title, Description: in.Description, Status: kanban.Status(in.Status),
				Assignee: in.Assignee, AssigneeName: in.AssigneeName, Project: in.Project, Role: in.Role, Labels: in.Labels, Links: in.Links}
			for _, cl := range in.Checklists {
				items := make([]kanban.ItemInput, len(cl.Items))
				for i, text := range cl.Items {
					items[i] = kanban.ItemInput{Text: text}
				}
				ct.Checklists = append(ct.Checklists, kanban.ChecklistInput{Title: cl.Title, Ordered: cl.Ordered, Items: items})
			}
			t, err := svc.CreateTask(ctx, ct)
			return mapTask(t, err, func(t kanban.Task) CreateResult {
				out := CreateResult{TaskBrief: brief(t), Checklists: make([]NewChecklist, len(t.Checklists))}
				for i, cl := range t.Checklists {
					out.Checklists[i] = NewChecklist{ID: cl.ID, Title: cl.Title, ItemIDs: make([]int64, len(cl.Items))}
					for j, it := range cl.Items {
						out.Checklists[i].ItemIDs[j] = it.ID
					}
				}
				return out
			})
		})

	addTool(ts, "update_task", false,
		"Change fields of a task. Fields you omit do not change. `labels` and `links` replace the full list, so include the entries you want to keep. An empty `project` string removes the task from its project. `assignee` is `user` or `agent`. `assignee_name` is the name of one worker agent and needs `assignee: agent`. An empty `assignee_name` clears the name, and `assignee: user` also clears it. `role` is the name or id of an existing role. An empty `role`, `0`, or `none` removes the role. A move does not change the role. This tool does not change status. Use move_task for that. "+
			resultFields+". Call get_task to read the full task.",
		func(ctx context.Context, in updateTaskIn) (TaskBrief, error) {
			t, err := taskRef(in.Task, func(id int64) (kanban.Task, error) {
				return svc.UpdateTask(ctx, id, kanban.UpdateTaskInput{Title: in.Title, Description: in.Description,
					Project: in.Project, Role: in.Role, Assignee: in.Assignee, AssigneeName: in.AssigneeName, Labels: in.Labels, Links: in.Links})
			})
			return mapTask(t, err, brief)
		})

	addTool(ts, "move_task", false,
		"Change the status of a task, its position in the column, or both. "+validStatuses+" With no `before` or `after`, the task goes to the bottom of the target column. `before` and `after` are task keys in the target column. Give at most one. The done column sorts by completion time, so a move to done takes no `before` or `after`. A move to blocked, in_review, or done assigns the task to the user and clears `assignee_name`. "+
			resultFields+", and `above` and `below`, the keys of the tasks next to it in the column, or null at an end. `assignee` and `assignee_name` are the values after the move.",
		func(ctx context.Context, in moveTaskIn) (MoveResult, error) {
			t, err := taskRef(in.Task, func(id int64) (kanban.Task, error) {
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
			if err != nil {
				return MoveResult{}, err
			}
			out := MoveResult{TaskBrief: brief(t)}
			// A different writer can delete the task after the move. The move result stays valid.
			if out.Above, out.Below, err = svc.Neighbors(ctx, t.ID); kanban.CodeOf(err) == kanban.CodeNotFound {
				err = nil
			}
			return out, err
		})

	addTool(ts, "delete_task", false,
		"Permanently delete a task with its checklists, links, and comments. This cannot be undone. Move the task to `done` if the work is complete.",
		func(ctx context.Context, in deleteTaskIn) (Deleted, error) {
			id, err := kanban.ParseTaskRef(in.Task)
			if err == nil {
				err = svc.DeleteTask(ctx, id)
			}
			return Deleted{Deleted: kanban.TaskKey(id)}, err
		})

	addTool(ts, "save_checklist", false,
		"Create a checklist or change one. To create, give `task` and no `checklist_id`. To edit, give `checklist_id` and the fields to change. On edit, each of `title`, `ordered`, and `items` that you omit keeps its stored value. `items` is the complete item list in the order you want. An item with `id` is kept with its done state. An item with no `id` is added. An existing item you leave out of `items` is deleted, and `items: []` deletes all items. `ordered: true` means items must be completed from the top down. This tool does not mark items done. Use check_items for that. "+
			resultFields+", and `checklists` with only the saved checklist: `id`, `title`, `ordered`, `next_item_id`, and `items` with `id`, `done` and `blocked`, in order. A new item gets its id here.",
		func(ctx context.Context, in saveChecklistIn) (ChecklistResult, error) {
			var t kanban.Task
			var err error
			id := in.ChecklistID
			switch {
			case (in.Task == "") == (in.ChecklistID == 0):
				return ChecklistResult{}, &kanban.Error{Code: kanban.CodeInvalid, Message: "give exactly one of task and checklist_id"}
			case in.Task != "":
				cl := kanban.ChecklistInput{Title: deref(in.Title), Ordered: deref(in.Ordered), Items: deref(in.Items)}
				t, err = taskRef(in.Task, func(id int64) (kanban.Task, error) { return svc.CreateChecklist(ctx, id, cl) })
				id = newestChecklist(t)
			default:
				t, err = svc.SaveChecklist(ctx, in.ChecklistID, kanban.ChecklistUpdate{Title: in.Title, Ordered: in.Ordered, Items: in.Items})
			}
			return mapTask(t, err, func(t kanban.Task) ChecklistResult {
				return checklistResult(t, func(cl kanban.Checklist) bool { return cl.ID == id })
			})
		})

	addTool(ts, "delete_checklist", false,
		"Delete a checklist and all its items. This cannot be undone. "+resultFields+", and `deleted`, for example `checklist 5`.",
		func(ctx context.Context, in checklistRefIn) (TaskDeleted, error) {
			t, err := svc.DeleteChecklist(ctx, in.ChecklistID)
			return mapTask(t, err, deleted("checklist", in.ChecklistID))
		})

	addTool(ts, "check_items", false,
		"Mark checklist items done, or not done when `done` is false. `done` defaults to true. Item ids come from get_task, create_task or save_checklist. In an ordered checklist, an item is blocked until every item above it is done, and a call that marks a blocked item fails with a message that names the blocking item. To complete several items of an ordered checklist in one call, list the ids from the top down. If one item fails, no item changes. "+
			resultFields+", and `checklists` with each checklist that holds one of the items, in the same form as save_checklist: `id`, `title`, `ordered`, `next_item_id`, and `items` with `id`, `done` and `blocked`.",
		func(ctx context.Context, in checkItemsIn) (ChecklistResult, error) {
			t, err := svc.SetItemsDone(ctx, in.ItemIDs, in.Done == nil || *in.Done)
			return mapTask(t, err, func(t kanban.Task) ChecklistResult {
				return checklistResult(t, func(cl kanban.Checklist) bool {
					return slices.ContainsFunc(cl.Items, func(it kanban.Item) bool { return slices.Contains(in.ItemIDs, it.ID) })
				})
			})
		})

	addTool(ts, "add_comment", false,
		"Add a comment to a task as the agent. To reply, give `reply_to` with the id of a comment, from get_task or from an earlier result. A reply to a reply joins the same thread. Use comments for notes to the user, such as progress, questions, or the reason for a change. Call edit_comment or delete_comment to change or remove your own comments. A `[name](/api/attachments/N)` reference in a comment is a file that the user attached. "+commentFields,
		func(ctx context.Context, in addCommentIn) (CommentResult, error) {
			t, err := taskRef(in.Task, func(id int64) (kanban.Task, error) {
				return svc.AddComment(ctx, id, kanban.CommentInput{Body: in.Body, ParentID: in.ReplyTo})
			})
			return mapTask(t, err, func(t kanban.Task) CommentResult { return commentResult(t, newestComment(t)) })
		})

	addTool(ts, "edit_comment", false,
		"Replace the text of a comment and mark it edited. `comment_id` comes from get_task. You can edit only your own comments, which have `author` agent. "+commentFields,
		func(ctx context.Context, in editCommentIn) (CommentResult, error) {
			t, err := svc.EditComment(ctx, in.CommentID, in.Body)
			return mapTask(t, err, func(t kanban.Task) CommentResult { return commentResult(t, in.CommentID) })
		})

	addTool(ts, "delete_comment", false,
		"Permanently delete a comment. This cannot be undone. `comment_id` comes from get_task. You can delete only your own comments, which have `author` agent. The delete of a top-level comment also deletes all its replies, including replies by the user. "+resultFields+", and `deleted`, for example `comment 7`.",
		func(ctx context.Context, in commentRefIn) (TaskDeleted, error) {
			t, err := svc.DeleteComment(ctx, in.CommentID)
			return mapTask(t, err, deleted("comment", in.CommentID))
		})

	addTool(ts, "list_projects_and_labels", true,
		"List all projects with their descriptions and open task counts, all labels, the `id` and `name` of each role, and the valid statuses. Call this to find the exact project, label and role names before you create or filter tasks.",
		func(ctx context.Context, _ struct{}) (Catalog, error) {
			projects, err := svc.ListProjects(ctx)
			if err != nil {
				return Catalog{}, err
			}
			labels, err := svc.ListLabels(ctx)
			if err != nil {
				return Catalog{}, err
			}
			roles, err := svc.ListRoles(ctx)
			refs := make([]kanban.RoleRef, len(roles))
			for i, r := range roles {
				refs[i] = kanban.RoleRef{ID: r.ID, Name: r.Name}
			}
			return Catalog{Projects: projects, Labels: labels, Roles: refs, Statuses: kanban.StatusList()}, err
		})

	addTool(ts, "save_project", false,
		fmt.Sprintf("Create a project, or change one when `id` is given. `name` is required only on create. A project is a named collection of tasks. `description` gives the motivation and scope of the project, in at most %d characters, and get_task returns it with each task of the project. Omit `description` to keep it. `color` is a hex value like `#527bde`. The server picks a color when you omit it. Put facts that many tasks use in notes with save_project_note, not in the description.", kanban.ProjectDescriptionMax),
		func(ctx context.Context, in saveProjectIn) (kanban.Project, error) {
			return svc.SaveProject(ctx, kanban.ProjectInput{ID: in.ID, Name: in.Name, Color: in.Color, Description: in.Description})
		})

	addTool(ts, "get_project", true,
		"Read the description of a project, its pinned notes in full, and the `id` and `title` of each other note. It is the `project_context` block of get_task. Call it when you plan work for a project and have no task yet.",
		func(ctx context.Context, in projectRefIn) (kanban.ProjectContext, error) {
			return svc.GetProjectContext(ctx, in.Project)
		})

	addTool(ts, "list_project_notes", true,
		fmt.Sprintf("Read full notes of a project. Give `ids` or `query`, not both. `ids` are note ids from `other_notes` of get_task or get_project. `query` is a list of words. It matches whole words in the title or body, and a word of 4 or more letters also matches the start of a longer word. It returns at most %d notes, and notes that match more words come first. Read the note titles first, in get_task for a task or in get_project with no task, then fetch only the notes that apply. With neither `ids` nor `query`, it returns every note of the project in full; use that when you merge notes.", kanban.NoteSearchMax),
		func(ctx context.Context, in listNotesIn) (NoteList, error) {
			notes, err := svc.ListNotes(ctx, in.Project, kanban.NoteFilter{Query: in.Query, IDs: in.IDs})
			return NoteList{Notes: notes}, err
		}, param{"query", searchRule})

	addTool(ts, "save_project_note", false,
		fmt.Sprintf("Create a project note or change one. To create, give `project` and `title`. To edit, give `note_id` and the fields to change; fields you omit keep their stored value. A note holds one fact that many tasks of the project use, such as a constraint, a closed decision, or the path of a plan file. `title` is one line of at most %d characters and states the fact, for example \"Postgres 15 is the minimum version\", not \"Database version\". `body` has at most %d characters. Put the source link in `body`. Set `pinned` to true only if a task can cause damage without the note, because get_task returns each pinned note in full. A project has at most %d pinned notes. A write that goes over the limit fails; unpin or merge a note first. Before you add a note, check the titles in get_task or get_project and edit the note that has the fact.",
			kanban.NoteTitleMax, kanban.NoteBodyMax, kanban.PinnedNotesMax),
		func(ctx context.Context, in saveNoteIn) (kanban.Note, error) {
			note := kanban.NoteInput{Title: in.Title, Body: in.Body, Pinned: in.Pinned}
			switch {
			case (in.Project == "") == (in.NoteID == 0):
				return kanban.Note{}, &kanban.Error{Code: kanban.CodeInvalid, Message: "give exactly one of project and note_id"}
			case in.Project != "":
				return svc.CreateNote(ctx, in.Project, note)
			default:
				return svc.UpdateNote(ctx, in.NoteID, note)
			}
		})

	addTool(ts, "delete_project_note", false,
		"Permanently delete a project note. This cannot be undone. Delete a note when its fact is no longer true, or after you merge it into another note.",
		func(ctx context.Context, in noteRefIn) (Deleted, error) {
			return Deleted{Deleted: "note " + strconv.FormatInt(in.NoteID, 10)}, svc.DeleteNote(ctx, in.NoteID)
		})

	addTool(ts, "save_label", false,
		"Create a label, or rename or recolor one when `id` is given. `name` is required only on create. You do not need this before create_task, because an unknown label name there creates the label.",
		func(ctx context.Context, in saveEntityIn) (kanban.Label, error) {
			return svc.SaveLabel(ctx, kanban.LabelInput{ID: in.ID, Name: in.Name, Color: in.Color})
		})

	addTool(ts, "wait_for_events", true,
		fmt.Sprintf("Return the events of the board after `cursor`. When no event matches, wait until one matches or `timeout_ms` ends. Omit `cursor` to start at the head, which means from now, and give `0` to read from the oldest event. Each event has `seq`, `event_id`, `name`, `timestamp`, `tx`, `actor`, `task`, `project_id`, `prev_project_id` and `data`. The fields of `data` depend on the event name. Pass the returned `cursor` to the next call; the result has no events when the wait ends with no match. Give `task` or `project` to limit the scope, not both. The result returns the resolved `scope`; pass its id in later calls, because a name can change. `names` selects event names, and a name that ends in `*` matches by prefix. `exclude_actors` drops the events of these actor names; give only your own actor name, never the name of the connection. `timeout_ms` defaults to %d, and the server lowers a higher value to %d. `timeout_ms: 0` returns at once. If a call times out at your client, pass a lower `timeout_ms`. When `truncated` is true, events after your cursor are gone: call list_tasks once to learn the board, then continue from the returned cursor. When `has_more` is true, call again at once from the returned cursor.",
			min(ts.opts.waitDefault, ts.opts.maxWait).Milliseconds(), ts.opts.maxWait.Milliseconds()),
		func(ctx context.Context, in waitIn) (kanban.EventsResult, error) {
			return waitForEvents(ctx, svc, ts.opts, in)
		})
}
