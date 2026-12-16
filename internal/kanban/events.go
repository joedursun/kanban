package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// EventName is the type of an event, for example "task.moved".
type EventName string

// The event catalogue. eventNames below lists each name.
const (
	EventTaskCreated       EventName = "task.created"
	EventTaskUpdated       EventName = "task.updated"
	EventTaskAssigned      EventName = "task.assigned"
	EventTaskMoved         EventName = "task.moved"
	EventTaskReordered     EventName = "task.reordered"
	EventTaskDeleted       EventName = "task.deleted"
	EventTaskLabelsChanged EventName = "task.labels_changed"
	EventTaskLinksChanged  EventName = "task.links_changed"

	EventCommentAdded   EventName = "comment.added"
	EventCommentEdited  EventName = "comment.edited"
	EventCommentDeleted EventName = "comment.deleted"

	EventChecklistAdded            EventName = "checklist.added"
	EventChecklistUpdated          EventName = "checklist.updated"
	EventChecklistDeleted          EventName = "checklist.deleted"
	EventChecklistItemAdded        EventName = "checklist.item_added"
	EventChecklistItemRemoved      EventName = "checklist.item_removed"
	EventChecklistItemTextChanged  EventName = "checklist.item_text_changed"
	EventChecklistItemOrderChanged EventName = "checklist.item_order_changed"
	EventChecklistItemChecked      EventName = "checklist.item_checked"
	EventChecklistItemUnchecked    EventName = "checklist.item_unchecked"

	EventProjectCreated EventName = "project.created"
	EventProjectUpdated EventName = "project.updated"
	EventProjectDeleted EventName = "project.deleted"

	EventNoteCreated EventName = "note.created"
	EventNoteUpdated EventName = "note.updated"
	EventNoteDeleted EventName = "note.deleted"

	EventAttachmentAdded EventName = "attachment.added"

	EventLabelCreated EventName = "label.created"
	EventLabelUpdated EventName = "label.updated"
	EventLabelDeleted EventName = "label.deleted"

	EventRoleCreated EventName = "role.created"
	EventRoleUpdated EventName = "role.updated"
	EventRoleDeleted EventName = "role.deleted"

	EventTaskArchived       EventName = "task.archived"
	EventTaskRestored       EventName = "task.restored"
	EventTaskArchiveDeleted EventName = "task.archive_deleted"
	EventSettingsUpdated    EventName = "settings.updated"
)

var eventNames = setOf(
	EventTaskCreated, EventTaskUpdated, EventTaskAssigned, EventTaskMoved, EventTaskReordered,
	EventTaskDeleted, EventTaskLabelsChanged, EventTaskLinksChanged,
	EventCommentAdded, EventCommentEdited, EventCommentDeleted,
	EventChecklistAdded, EventChecklistUpdated, EventChecklistDeleted, EventChecklistItemAdded,
	EventChecklistItemRemoved, EventChecklistItemTextChanged, EventChecklistItemOrderChanged,
	EventChecklistItemChecked, EventChecklistItemUnchecked,
	EventProjectCreated, EventProjectUpdated, EventProjectDeleted,
	EventNoteCreated, EventNoteUpdated, EventNoteDeleted,
	EventAttachmentAdded,
	EventLabelCreated, EventLabelUpdated, EventLabelDeleted,
	EventRoleCreated, EventRoleUpdated, EventRoleDeleted,
	EventTaskArchived, EventTaskRestored, EventTaskArchiveDeleted, EventSettingsUpdated,
)

func setOf[T comparable](vs ...T) map[T]bool {
	m := make(map[T]bool, len(vs))
	for _, v := range vs {
		m[v] = true
	}
	return m
}

// IsEventName reports whether name is in the event catalogue.
func IsEventName(name string) bool { return eventNames[EventName(name)] }

// Event is one entry of the event log.
type Event struct {
	Seq           int64           `json:"seq"`
	EventID       string          `json:"event_id"` // "<epoch>.<seq>"
	Name          EventName       `json:"name"`
	Timestamp     time.Time       `json:"timestamp"`
	Tx            int64           `json:"tx"` // seq of the first event of the same transaction
	Actor         Actor           `json:"actor"`
	Task          *EventTask      `json:"task"` // nil for an event that does not belong to a task
	ProjectID     *int64          `json:"project_id"`
	PrevProjectID *int64          `json:"prev_project_id"`
	Data          json.RawMessage `json:"data"`
}

// EventTask is the task of an event. Title is the title after the change, or the last title for a delete.
type EventTask struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
}

// eventRef names the task and the projects of an event.
//
// For an event with TaskID set, the flush reads title and project_id from the task row at
// the end of the transaction. When the row does not exist, as after a delete, the flush
// uses Title and ProjectID. PrevProjectID always comes from the caller.
type eventRef struct {
	TaskID        int64 // 0: the event has no task
	Title         string
	ProjectID     *int64
	PrevProjectID *int64
}

// onTask is the ref of an event of a task that exists at the end of the transaction.
func onTask(id int64) eventRef { return eventRef{TaskID: id} }

// onDeletedTask is the ref of an event of task t that has no row at the end of the transaction.
func onDeletedTask(t Task) eventRef {
	r := eventRef{TaskID: t.ID, Title: t.Title}
	if t.Project != nil {
		r.ProjectID = &t.Project.ID
	}
	return r
}

// onProject is the ref of a project or note event.
func onProject(id int64) eventRef { return eventRef{ProjectID: &id} }

// onBoard is the ref of an event with no task and no project, such as a label event.
func onBoard() eventRef { return eventRef{} }

type pendingEvent struct {
	name EventName
	ref  eventRef
	data any
}

// txn is a transaction that collects events. runTx writes them before the commit.
type txn struct {
	*sql.Tx
	events []pendingEvent
}

// emit adds an event to the transaction. data marshals to a JSON object, and nil gives {}.
// The flush rejects a name that is not in the catalogue and fails the transaction.
func (t *txn) emit(name EventName, ref eventRef, data any) {
	t.events = append(t.events, pendingEvent{name, ref, data})
}

// flush writes the collected events with the actor of ctx. tx_seq is the seq of the first event.
func (s *Service) flush(ctx context.Context, t *txn) error {
	if len(t.events) == 0 {
		return nil
	}
	actor, now := ActorFrom(ctx), s.stamp()
	var first int64
	for i, e := range t.events {
		if !eventNames[e.name] {
			return fmt.Errorf("unknown event name %q", e.name)
		}
		data := []byte("{}")
		if e.data != nil {
			var err error
			if data, err = json.Marshal(e.data); err != nil {
				return fmt.Errorf("event %s data: %w", e.name, err)
			}
		}
		var taskID, title, projectID any = nil, nil, e.ref.ProjectID
		if e.ref.TaskID != 0 {
			taskID = e.ref.TaskID
			var rowTitle string
			var rowProject sql.NullInt64
			err := t.QueryRowContext(ctx, "SELECT title, project_id FROM tasks WHERE id = ?", e.ref.TaskID).Scan(&rowTitle, &rowProject)
			switch {
			case err == sql.ErrNoRows:
				title = e.ref.Title
			case err != nil:
				return err
			default:
				title, projectID = rowTitle, rowProject
			}
		}
		res, err := t.ExecContext(ctx, `INSERT INTO events (tx_seq, name, created_at, actor_kind, actor_name,
			task_id, task_title, project_id, prev_project_id, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			first, e.name, now, actor.Kind, actor.Name, taskID, title, projectID, e.ref.PrevProjectID, string(data))
		if err != nil {
			return err
		}
		if i == 0 {
			if first, err = res.LastInsertId(); err != nil {
				return err
			}
			if _, err := t.ExecContext(ctx, "UPDATE events SET tx_seq = seq WHERE seq = ?", first); err != nil {
				return err
			}
		}
	}
	return nil
}
