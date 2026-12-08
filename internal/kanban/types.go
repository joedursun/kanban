package kanban

import (
	"strings"
	"time"
)

// Version is set at build time with -ldflags -X.
var Version = "dev"

// DoneWindow is how long a done task stays in the active view.
const DoneWindow = 14 * 24 * time.Hour

// Status is the column of a task.
type Status string

const (
	Backlog    Status = "backlog"
	Todo       Status = "todo"
	InProgress Status = "in_progress"
	Blocked    Status = "blocked"
	InReview   Status = "in_review"
	Done       Status = "done"
)

// Statuses is the board order of all statuses.
var Statuses = []Status{Backlog, Todo, InProgress, Blocked, InReview, Done}

var statusNames = map[Status]string{
	Backlog:    "Backlog",
	Todo:       "Todo",
	InProgress: "In Progress",
	Blocked:    "Blocked",
	InReview:   "In Review",
	Done:       "Done",
}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	_, ok := statusNames[s]
	return ok
}

// Name returns the display name of s.
func (s Status) Name() string { return statusNames[s] }

// StatusInfo is a status with its display name.
type StatusInfo struct {
	ID   Status `json:"id"`
	Name string `json:"name"`
}

// StatusList returns all statuses in board order.
func StatusList() []StatusInfo {
	out := make([]StatusInfo, len(Statuses))
	for i, s := range Statuses {
		out[i] = StatusInfo{ID: s, Name: s.Name()}
	}
	return out
}

// StatusNames returns the status ids in board order, separated by ", ".
func StatusNames() string {
	names := make([]string, len(Statuses))
	for i, st := range Statuses {
		names[i] = string(st)
	}
	return strings.Join(names, ", ")
}

// Views are the valid TaskFilter.View values.
var Views = []string{"active", "backlog", "all"}

// Palette holds the colors that new projects and labels get when the caller gives none.
var Palette = []string{
	"#527bde", "#26b5ce", "#4cb782", "#f2c94c",
	"#f2994a", "#eb5757", "#bb87fc", "#95a2b3",
}

type ProjectRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type Project struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
	OpenTasks   int    `json:"open_tasks"`
}

const (
	ProjectDescriptionMax = 2000 // characters
	NoteTitleMax          = 80   // characters
	NoteBodyMax           = 500  // characters
	PinnedNotesMax        = 10   // pinned notes per project
	NoteSearchMax         = 10   // notes that a query returns
)

// Note is one fact that many tasks of a project use.
type Note struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"project_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Pinned    bool      `json:"pinned"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type NoteRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// ProjectContext is the project block of GetTask.
type ProjectContext struct {
	Description string    `json:"description"`
	PinnedNotes []Note    `json:"pinned_notes"` // never nil
	OtherNotes  []NoteRef `json:"other_notes"`  // never nil
}

// NoteInput fields that are nil keep the stored value. On create, nil is the zero value.
type NoteInput struct {
	Title  *string `json:"title"`
	Body   *string `json:"body"`
	Pinned *bool   `json:"pinned"`
}

// NoteFilter selects notes. An empty filter selects all notes of the project.
type NoteFilter struct {
	Query string  // words; see ListNotes
	IDs   []int64 // exact notes of the project
}

type Label struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type LinkKind string

const (
	LinkTicket LinkKind = "ticket"
	LinkPR     LinkKind = "pr"
	LinkURL    LinkKind = "url"
)

type Link struct {
	Kind  LinkKind `json:"kind"`
	Label string   `json:"label"`
	URL   string   `json:"url"`
}

type Progress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type Item struct {
	ID      int64  `json:"id"`
	Text    string `json:"text"`
	Done    bool   `json:"done"`
	Blocked bool   `json:"blocked"`
}

type Checklist struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Ordered    bool   `json:"ordered"`
	NextItemID *int64 `json:"next_item_id"`
	Items      []Item `json:"items"` // never nil
}

type Task struct {
	ID                int64           `json:"id"`
	Key               string          `json:"key"`
	Title             string          `json:"title"`
	Description       string          `json:"description"`
	Status            Status          `json:"status"`
	Assignee          Author          `json:"assignee"`
	AssigneeName      string          `json:"assignee_name"` // worker name; "" means no name
	Position          int             `json:"position"`
	Project           *ProjectRef     `json:"project"`
	Labels            []Label         `json:"labels"` // never nil, sorted by name
	Links             []Link          `json:"links"`  // never nil, stored order
	ChecklistProgress Progress        `json:"checklist_progress"`
	CommentCount      int             `json:"comment_count"` // comments plus replies
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	CompletedAt       *time.Time      `json:"completed_at"`
	Checklists        []Checklist     `json:"checklists,omitzero"`      // nil in ListTasks, non-nil elsewhere
	Comments          []Thread        `json:"comments,omitzero"`        // nil in ListTasks, non-nil elsewhere
	ProjectContext    *ProjectContext `json:"project_context,omitzero"` // set only by GetTask, for a task with a project
}

// Author is the user or the agent. It is the writer of a comment and the assignee of a task.
type Author string

const (
	AuthorUser  Author = "user"
	AuthorAgent Author = "agent"
)

type Comment struct {
	ID        int64      `json:"id"`
	Author    Author     `json:"author"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at"`
}

// Thread is a top-level comment with its replies. It is not recursive, so the MCP schema has no cycle.
type Thread struct {
	Comment
	Replies []Comment `json:"replies"` // never nil, oldest first
}

type CommentInput struct {
	Body     string `json:"body"`
	ParentID int64  `json:"parent_id,omitempty"`
}

type TaskFilter struct {
	View         string   // "" or "active", "backlog", "all"; other values are invalid (field "view")
	Status       []Status // narrows the view
	Project      string   // "" any; "0" or "none" no project; else id or name
	Labels       []string // ids or names; the task must have all of them
	Assignee     string   // "" any; else "user" or "agent"
	AssigneeName string   // "" any; "none" agent tasks with no name; else a worker name
	Query        string
}

type ItemInput struct {
	ID   int64  `json:"id,omitempty"`
	Text string `json:"text"`
}

type ChecklistInput struct {
	Title   string      `json:"title"`
	Ordered bool        `json:"ordered"`
	Items   []ItemInput `json:"items"`
}

// ChecklistUpdate fields that are nil keep the stored value. An empty Items list removes all items.
type ChecklistUpdate struct {
	Title   *string      `json:"title"`
	Ordered *bool        `json:"ordered"`
	Items   *[]ItemInput `json:"items"`
}

type CreateTaskInput struct {
	Title        string           `json:"title"`
	Description  string           `json:"description"`
	Status       Status           `json:"status"`
	Assignee     Author           `json:"assignee"` // "" means user
	AssigneeName string           `json:"assignee_name"`
	Project      string           `json:"project"`
	Labels       []string         `json:"labels"`
	Links        []string         `json:"links"`
	Checklists   []ChecklistInput `json:"checklists"`
}

// UpdateTaskInput fields that are nil do not change.
type UpdateTaskInput struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	Project      *string   `json:"project"`
	Assignee     *Author   `json:"assignee"`
	AssigneeName *string   `json:"assignee_name"` // "" clears the name
	Labels       *[]string `json:"labels"`
	Links        *[]string `json:"links"`
}

type MoveInput struct {
	Status   Status `json:"status"`
	BeforeID *int64 `json:"before_id"`
	AfterID  *int64 `json:"after_id"`
}

type ProjectInput struct {
	ID          int64   `json:"-"`
	Name        string  `json:"name"`
	Color       string  `json:"color"`
	Description *string `json:"description"` // nil keeps the stored value
}

type LabelInput struct {
	ID    int64  `json:"-"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// Attachment is a file that the user attached to a task. URL is the path that serves the bytes.
type Attachment struct {
	ID          int64     `json:"id"`
	TaskID      int64     `json:"task_id"`
	Name        string    `json:"name"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
}
