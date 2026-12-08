package kanban

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Limits of one event read.
const (
	DefaultEventLimit = 50
	MaxEventLimit     = 200
)

// EventScope is the resolved scope of an event read. Exactly one field is set.
type EventScope struct {
	TaskID    int64 `json:"task_id,omitempty"`
	ProjectID int64 `json:"project_id,omitempty"`
	Board     bool  `json:"board,omitempty"`
}

// EventsInput selects the events of one read.
type EventsInput struct {
	// Cursor is "" for the head, "0" for the oldest retained event, or "<epoch>.<seq>".
	Cursor string
	// After is a scan start from an earlier result of the same database. It replaces Cursor.
	After *int64
	// Task is a task key or id. Project is a project name or id. Scope is a resolved scope.
	// Give at most one of them. None gives the board scope.
	Task, Project string
	Scope         *EventScope
	// Names are event names. A name that ends in "*" matches by prefix. Empty matches all.
	Names []string
	// ExcludeActors are actor names to drop, of any kind.
	ExcludeActors []string
	// Limit is 0 for DefaultEventLimit. A value above MaxEventLimit gives MaxEventLimit.
	Limit int
	// Last returns the last Limit matching events up to the head. It ignores Cursor and After.
	Last bool
}

// EventsResult is the result of one event read. The head and the events come from one snapshot.
type EventsResult struct {
	Events    []Event    `json:"events"`
	Scope     EventScope `json:"scope"`
	Cursor    string     `json:"cursor"`
	Head      string     `json:"head"`
	Truncated bool       `json:"truncated"`
	HasMore   bool       `json:"has_more"`
	// HeadSeq is the seq of Head. A later read passes it as After.
	HeadSeq int64  `json:"-"`
	Epoch   string `json:"-"`
}

// formatCursor returns the cursor "<epoch>.<seq>".
func formatCursor(epoch string, seq int64) string { return epoch + "." + strconv.FormatInt(seq, 10) }

// parseCursor parses "<epoch>.<seq>".
func parseCursor(c string) (epoch string, seq int64, err error) {
	epoch, num, ok := strings.Cut(c, ".")
	if ok && epoch != "" && digitsRE.MatchString(num) {
		if seq, err := strconv.ParseInt(num, 10, 64); err == nil {
			return epoch, seq, nil
		}
	}
	return "", 0, invalid("cursor", "invalid cursor %q, want a cursor from an earlier result or \"0\"", c)
}

// EventHead returns the epoch and the head seq of the event log.
func (s *Service) EventHead(ctx context.Context) (epoch string, head int64, err error) {
	err = s.readTx(ctx, func(tx *txn) error {
		epoch, head, _, err = eventBounds(ctx, tx)
		return err
	})
	return epoch, head, err
}

// eventBounds returns the epoch, the head and the floor of the event log.
// The head is the sqlite_sequence value, so it keeps its value when the table is empty.
// The floor is the oldest retained seq minus 1, or the head when the table is empty.
func eventBounds(ctx context.Context, tx *txn) (epoch string, head, floor int64, err error) {
	var oldest sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT (SELECT epoch FROM event_log),
		COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'events'), 0),
		(SELECT MIN(seq) FROM events)`).Scan(&epoch, &head, &oldest)
	floor = head
	if oldest.Valid {
		floor = oldest.Int64 - 1
	}
	return epoch, head, floor, err
}

// Events reads the events that match in. It does not wait.
func (s *Service) Events(ctx context.Context, in EventsInput) (EventsResult, error) {
	limit, err := eventLimit(in.Limit)
	if err != nil {
		return EventsResult{}, err
	}
	where, args, err := eventFilter(in.Names, in.ExcludeActors)
	if err != nil {
		return EventsResult{}, err
	}
	var res EventsResult
	err = s.readTx(ctx, func(tx *txn) error {
		if res.Scope, err = resolveEventScope(ctx, tx, in); err != nil {
			return err
		}
		var head, floor int64
		if res.Epoch, head, floor, err = eventBounds(ctx, tx); err != nil {
			return err
		}
		res.HeadSeq = head
		if s.eventsHook != nil {
			s.eventsHook()
		}
		res.Head = formatCursor(res.Epoch, head)
		start := head
		switch {
		case in.Last:
			start = floor
		case in.After != nil:
			start = *in.After
		case in.Cursor == "0":
			start = floor
		case in.Cursor != "":
			epoch, seq, err := parseCursor(in.Cursor)
			if err != nil {
				return err
			}
			start = seq
			if epoch != res.Epoch {
				start = -1
			}
		}
		if start < floor || start > head {
			res.Truncated, start = true, floor
		}
		w, a := scopeFilter(res.Scope)
		q := "SELECT seq, tx_seq, name, created_at, actor_kind, actor_name, task_id, task_title, project_id, prev_project_id, data " +
			"FROM events WHERE seq > ? AND seq <= ?" + w + where
		order := " ORDER BY seq"
		if in.Last {
			order = " ORDER BY seq DESC"
		}
		args := append(append([]any{start, head}, a...), args...)
		res.Events, err = scanEvents(ctx, tx, res.Epoch, q+order+" LIMIT ?", append(args, limit+1))
		return err
	})
	if err != nil {
		return EventsResult{}, err
	}
	if res.HasMore = len(res.Events) > limit; res.HasMore {
		res.Events = res.Events[:limit]
	}
	res.Cursor = res.Head
	if in.Last {
		slices.Reverse(res.Events)
	} else if res.HasMore {
		res.Cursor = res.Events[len(res.Events)-1].EventID
	}
	return res, nil
}

func eventLimit(n int) (int, error) {
	switch {
	case n < 0:
		return 0, invalid("limit", "limit %d is negative", n)
	case n == 0:
		return DefaultEventLimit, nil
	}
	return min(n, MaxEventLimit), nil
}

// eventFilter returns the SQL condition and the args for the name and actor filters.
func eventFilter(names, excludeActors []string) (string, []any, error) {
	var where string
	var args []any
	if len(names) > 0 {
		var ors []string
		for _, n := range names {
			if prefix, ok := strings.CutSuffix(n, "*"); ok {
				if !hasEventPrefix(prefix) {
					return "", nil, invalid("names", "no event name starts with %q", prefix)
				}
				ors = append(ors, "substr(name, 1, ?) = ?")
				args = append(args, len(prefix), prefix)
				continue
			}
			if !IsEventName(n) {
				return "", nil, invalid("names", "unknown event name %q", n)
			}
			ors = append(ors, "name = ?")
			args = append(args, n)
		}
		where += " AND (" + strings.Join(ors, " OR ") + ")"
	}
	if len(excludeActors) > 0 {
		where += " AND actor_name NOT IN (" + placeholders(len(excludeActors)) + ")"
		for _, a := range excludeActors {
			args = append(args, a)
		}
	}
	return where, args, nil
}

// hasEventPrefix reports whether a name in the catalogue starts with prefix.
func hasEventPrefix(prefix string) bool {
	for n := range eventNames {
		if strings.HasPrefix(string(n), prefix) {
			return true
		}
	}
	return false
}

// resolveEventScope resolves the task, project or scope of in. It does not check that the id exists.
func resolveEventScope(ctx context.Context, tx *txn, in EventsInput) (EventScope, error) {
	task, project := strings.TrimSpace(in.Task), strings.TrimSpace(in.Project)
	switch {
	case countTrue(task != "", project != "", in.Scope != nil) > 1:
		return EventScope{}, invalid("", "give at most one of task, project and scope")
	case in.Scope != nil:
		sc := *in.Scope
		if countTrue(sc.TaskID != 0, sc.ProjectID != 0, sc.Board) != 1 || sc.TaskID < 0 || sc.ProjectID < 0 {
			return EventScope{}, invalid("scope", "scope must have exactly one of task_id, project_id and board")
		}
		return sc, nil
	case task != "":
		id, err := ParseTaskRef(task)
		return EventScope{TaskID: id}, err
	case project != "":
		if digitsRE.MatchString(project) {
			id, err := strconv.ParseInt(project, 10, 64)
			if err != nil || id < 1 {
				return EventScope{}, invalid("project", "invalid project id %q", project)
			}
			return EventScope{ProjectID: id}, nil
		}
		p, ok, err := projectTable.byName(ctx, tx, project)
		if err == nil && !ok {
			err = notFound("project %q not found", project)
		}
		return EventScope{ProjectID: p.ID}, err
	}
	return EventScope{Board: true}, nil
}

func countTrue(vs ...bool) int {
	n := 0
	for _, v := range vs {
		if v {
			n++
		}
	}
	return n
}

// scopeFilter returns the SQL condition and the args for sc.
func scopeFilter(sc EventScope) (string, []any) {
	switch {
	case sc.TaskID != 0:
		return " AND task_id = ?", []any{sc.TaskID}
	case sc.ProjectID != 0:
		return " AND (project_id = ? OR prev_project_id = ?)", []any{sc.ProjectID, sc.ProjectID}
	}
	return "", nil
}

// scanEvents runs query and returns the events. events is [] and not nil when no row matches.
func scanEvents(ctx context.Context, tx *txn, epoch, query string, args []any) ([]Event, error) {
	out := []Event{}
	err := eachRow(ctx, tx, query, args, func(rows *sql.Rows) error {
		var e Event
		var created, data string
		var taskID sql.NullInt64
		var title sql.NullString
		if err := rows.Scan(&e.Seq, &e.Tx, &e.Name, &created, &e.Actor.Kind, &e.Actor.Name,
			&taskID, &title, &e.ProjectID, &e.PrevProjectID, &data); err != nil {
			return err
		}
		var err error
		if e.Timestamp, err = parseTime(created); err != nil {
			return err
		}
		e.EventID = formatCursor(epoch, e.Seq)
		if taskID.Valid {
			e.Task = &EventTask{ID: taskID.Int64, Key: TaskKey(taskID.Int64), Title: title.String}
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
		return nil
	})
	return out, err
}
