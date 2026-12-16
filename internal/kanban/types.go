package kanban

import (
	"strings"
	"time"
)

// Version is set at build time with -ldflags -X.
var Version = "dev"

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

const (
	RoleNameMax         = 40   // characters
	RoleInstructionsMax = 4000 // characters
)

// Role tells the agent that does a task how to work.
type Role struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

// RoleRef is the role of a task. Instructions is set only by GetTask.
type RoleRef struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
}

// RoleInput fields: an empty Name or a nil Instructions keeps the stored value. On create, nil is "".
type RoleInput struct {
	ID           int64   `json:"-"`
	Name         string  `json:"name"`
	Instructions *string `json:"instructions"`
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
	Role              *RoleRef        `json:"role"`   // nil means no role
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
	Role         string           `json:"role"` // role id or name; "", "0" or "none" means no role
	Labels       []string         `json:"labels"`
	Links        []string         `json:"links"`
	Checklists   []ChecklistInput `json:"checklists"`
}

// UpdateTaskInput fields that are nil do not change.
type UpdateTaskInput struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	Project      *string   `json:"project"`
	Role         *string   `json:"role"` // role id or name; "", "0" or "none" clears the role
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

// MaxBulkIDs is the limit of ids in one archive, restore or delete call.
const MaxBulkIDs = 1000

// ArchiveState is the state of the archive file.
type ArchiveState string

const (
	ArchiveOK      ArchiveState = "ok"
	ArchiveNone    ArchiveState = "none"    // no archive yet; the first archive call makes it
	ArchiveMissing ArchiveState = "missing" // the board had an archive and the file is gone; run recover
	ArchiveDamaged ArchiveState = "damaged" // open, schema read or integrity check failed
	ArchiveTooNew  ArchiveState = "too_new" // user_version above this binary
	ArchiveForeign ArchiveState = "foreign" // bound to another live file
)

// BulkResult is the result of an archive, restore or delete call.
type BulkResult struct {
	Keys    []string   `json:"keys"`    // done, in input order; never nil
	Skipped []BulkSkip `json:"skipped"` // never nil
}

// BulkSkip is one id that a bulk call did not change.
type BulkSkip struct {
	Key     string `json:"key"`
	Code    string `json:"code"` // not_found, conflict, internal
	Message string `json:"message"`
}

// ArchivedLabel is a label of an archived task. It has no live id.
type ArchivedLabel struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// Archive limits and periods.
const (
	DefaultAutoArchiveDays = 14   // auto_archive_days of a new board
	AutoArchiveDaysMax     = 3650 // the highest auto_archive_days
	ArchiveCheckInterval   = time.Hour
)

// ArchiveStatus is the state of the archive and its rolling copy.
type ArchiveStatus struct {
	State     ArchiveState `json:"state"`
	Message   string       `json:"message"` // "" for ok and none; else the reason and the command to run
	Path      string       `json:"path"`
	CopyPath  string       `json:"copy_path"`
	CopyAt    *time.Time   `json:"copy_at"`    // start time of the snapshot in the copy
	CheckedAt *time.Time   `json:"checked_at"` // last full integrity check in this process
	Tasks     int          `json:"tasks"`
	Bytes     int64        `json:"bytes"`     // size of archive.db plus its WAL file
	Conflicts []string     `json:"conflicts"` // keys in both files that both stay; never nil
}

// Settings are the board settings that all processes share.
type Settings struct {
	AutoArchiveDays int `json:"auto_archive_days"` // 0 turns auto-archive off
}

// SettingsInput changes settings. A nil field keeps the value.
type SettingsInput struct {
	AutoArchiveDays *int `json:"auto_archive_days"`
}

// VerifyReport is the result of the full check of the archive.
type VerifyReport struct {
	Status       ArchiveStatus `json:"status"`
	Integrity    []string      `json:"integrity"`     // rows of PRAGMA integrity_check; ["ok"] when clean
	IndexOK      bool          `json:"index_ok"`      // the search index matched the rows
	IndexRebuilt bool          `json:"index_rebuilt"` // the check rebuilt the search index
	BadRows      []string      `json:"bad_rows"`      // keys whose doc or attachments fail the check; never nil
	Settle       SettleReport  `json:"settle"`
}

// RecoverReport is the result of a recover of the archive.
type RecoverReport struct {
	MovedTo  string     `json:"moved_to"`  // new name of the damaged file, "" when it was missing
	CopyAt   *time.Time `json:"copy_at"`   // start time of the snapshot in the copy; nil with no copy
	FromCopy int        `json:"from_copy"` // rows from archive-copy.db
	Salvaged []string   `json:"salvaged"`  // keys read from the damaged file that the copy did not have or had older
	Lost     []string   `json:"lost"`      // keys of the damaged file that recover did not take
	Notes    []string   `json:"notes"`     // one line for each part of a damaged file that did not read; never nil
}

// SettleReport is the result of the cleanup of tickets that are in both files.
type SettleReport struct {
	Removed   []string `json:"removed"`   // keys whose archive copy the cleanup deleted
	Conflicts []string `json:"conflicts"` // keys kept in both files
}

// Limits of an archive search page.
const (
	DefaultArchivePage = 50
	MaxArchivePage     = 200
)

// ArchivePreviewInput selects the live tasks that a bulk archive of one column takes.
type ArchivePreviewInput struct {
	Status        Status     // done or backlog
	Filter        TaskFilter // the board filters; View and Status are ignored
	OlderThanDays int        // 0: no age limit; else 1 to AutoArchiveDaysMax
}

// ArchivePreview is the count and the ids that a bulk archive takes.
type ArchivePreview struct {
	Status      Status     `json:"status"`
	Count       int        `json:"count"`     // all matching tasks
	IDs         []int64    `json:"ids"`       // oldest first, at most MaxBulkIDs; never nil
	Truncated   bool       `json:"truncated"` // Count > len(IDs)
	From        *time.Time `json:"from"`      // oldest completed_at (done) or updated_at (backlog) in IDs
	To          *time.Time `json:"to"`        // newest in IDs
	Projects    int        `json:"projects"`  // distinct projects in IDs; no project does not count
	Comments    int        `json:"comments"`
	Attachments int        `json:"attachments"`
}

// ArchiveFilter selects archived tasks. Each field that is set must match.
type ArchiveFilter struct {
	Query        string   // words; each word must match the start of a word in the task
	Project      string   // "" any; "0" or "none" no project; else live id or name
	Labels       []string // live ids or names; the task must have all
	CreatedFrom  *time.Time
	CreatedTo    *time.Time // exclusive
	ArchivedFrom *time.Time
	ArchivedTo   *time.Time // exclusive
	Limit        int        // 0: DefaultArchivePage; above MaxArchivePage: MaxArchivePage
	Cursor       string     // "" or next_cursor of the earlier page
}

// ArchivePage is one page of archived tasks, newest archived first.
type ArchivePage struct {
	Tasks      []ArchivedSummary `json:"tasks"` // never nil; archived_at DESC, id DESC
	Total      int               `json:"total"` // all matching tasks
	NextCursor string            `json:"next_cursor"`
}

// ArchivedSummary is a row of an archive search.
type ArchivedSummary struct {
	ID              int64           `json:"id"`
	Key             string          `json:"key"`
	Title           string          `json:"title"`
	Status          Status          `json:"status"`
	Assignee        Author          `json:"assignee"`
	AssigneeName    string          `json:"assignee_name"`
	Project         *ProjectRef     `json:"project"` // archived id, name and color
	Labels          []ArchivedLabel `json:"labels"`  // never nil, sorted by name
	CommentCount    int             `json:"comment_count"`
	AttachmentCount int             `json:"attachment_count"`
	CreatedAt       time.Time       `json:"created_at"`
	CompletedAt     *time.Time      `json:"completed_at"`
	ArchivedAt      time.Time       `json:"archived_at"`
	OnBoard         bool            `json:"on_board"` // the live file has a task with this id
	Match           *Match          `json:"match"`    // nil with no query or when the title matches
}

// Match is the first query hit outside the title. Before+Hit+After is at most 160 characters of one line.
type Match struct {
	Field  string `json:"field"` // description, comment, checklist, link
	Before string `json:"before"`
	Hit    string `json:"hit"`
	After  string `json:"after"`
}

// ArchivedTask is an archived task with its content.
type ArchivedTask struct {
	Task                        // Checklists and Comments set; ProjectContext nil; Position 0
	Labels      []ArchivedLabel `json:"labels"` // never nil; replaces Task.Labels
	ArchivedAt  time.Time       `json:"archived_at"`
	OnBoard     bool            `json:"on_board"`
	Attachments []Attachment    `json:"attachments"` // never nil
}
