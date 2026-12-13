package kanban

import (
	"cmp"
	"context"
	"database/sql"
)

// setAssignee takes the args handBack, assignee, handBack. When handBack is true, it sets assignee and clears assignee_name.
const setAssignee = "assignee = CASE WHEN ? THEN ? ELSE assignee END, assignee_name = CASE WHEN ? THEN '' ELSE assignee_name END"

// MoveTask changes the status of a task, its position in the column, or both.
func (s *Service) MoveTask(ctx context.Context, id int64, in MoveInput) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		if in.BeforeID != nil && in.AfterID != nil {
			return 0, invalid("", "give at most one of before_id and after_id")
		}
		from, pos, completed, err := taskPlace(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		var assignee Author
		var name string
		if err := tx.QueryRowContext(ctx, "SELECT assignee, assignee_name FROM tasks WHERE id = ?", id).Scan(&assignee, &name); err != nil {
			return 0, err
		}
		to := cmp.Or(in.Status, from)
		if err := checkStatus(to); err != nil {
			return 0, err
		}
		// A status change into blocked, in_review or done assigns the task to the user.
		handBack := to != from && (to == Blocked || to == InReview || to == Done)
		now := s.stamp()
		if to == Done {
			if in.BeforeID != nil || in.AfterID != nil {
				return 0, invalid("", "done has no manual order, so a move to done takes no before or after task")
			}
			if from != Done {
				completed = sql.NullString{String: now, Valid: true}
			}
			if err := closeGap(ctx, tx, from, pos); err != nil {
				return 0, err
			}
			_, err := tx.ExecContext(ctx, "UPDATE tasks SET status = ?, position = 0, completed_at = ?, updated_at = ?, "+setAssignee+" WHERE id = ?",
				Done, completed, now, handBack, AuthorUser, handBack, id)
			if err != nil {
				return 0, err
			}
			emitMove(tx, id, from, pos, to, 0, handBack, assignee, name)
			return id, nil
		}

		anchor, after := in.BeforeID, false
		if in.AfterID != nil {
			anchor, after = in.AfterID, true
		}
		if anchor != nil {
			ast, _, _, err := taskPlace(ctx, tx, *anchor)
			if CodeOf(err) == CodeNotFound || (err == nil && (ast != to || *anchor == id)) {
				return 0, invalid("", "anchor %s must be a different task in status %s", TaskKey(*anchor), to)
			}
			if err != nil {
				return 0, err
			}
		}
		if err := closeGap(ctx, tx, from, pos); err != nil {
			return 0, err
		}

		var target int
		if anchor != nil {
			// Read the anchor again because closeGap can shift it.
			if _, target, _, err = taskPlace(ctx, tx, *anchor); err != nil {
				return 0, err
			}
			if after {
				target++
			}
		} else if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tasks WHERE status = ? AND id != ?", to, id).Scan(&target); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE tasks SET position = position + 1 WHERE status = ? AND position >= ? AND id != ?",
			to, target, id); err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE tasks SET status = ?, position = ?, completed_at = NULL, updated_at = ?, "+setAssignee+" WHERE id = ?",
			to, target, now, handBack, AuthorUser, handBack, id)
		if err != nil {
			return 0, err
		}
		emitMove(tx, id, from, pos, to, target, handBack, assignee, name)
		return id, nil
	})
}

// emitMove emits task.moved for a status change or task.reordered for a new position in the column.
// A hand-back from the agent adds task.assigned.
func emitMove(tx *txn, id int64, from Status, fromPos int, to Status, toPos int, handBack bool, assignee Author, name string) {
	switch {
	case from != to:
		tx.emit(EventTaskMoved, onTask(id), payload{
			"from": payload{"status": from, "position": fromPos},
			"to":   payload{"status": to, "position": toPos},
		})
	case fromPos != toPos:
		tx.emit(EventTaskReordered, onTask(id), payload{"status": to, "from_position": fromPos, "to_position": toPos})
	}
	if handBack && assignee != AuthorUser {
		emitAssigned(tx, id, assignee, AuthorUser, name, "", "hand_back")
	}
}

// emitAssigned emits task.assigned with the assignees and the assignee names. reason is "set" or "hand_back".
func emitAssigned(tx *txn, id int64, from, to Author, fromName, toName, reason string) {
	tx.emit(EventTaskAssigned, onTask(id), payload{"from": from, "to": to, "from_name": fromName, "to_name": toName, "reason": reason})
}

// taskPlace returns the status, the position, and completed_at of a task.
func taskPlace(ctx context.Context, tx *txn, id int64) (Status, int, sql.NullString, error) {
	var st Status
	var pos int
	var completed sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT status, position, completed_at FROM tasks WHERE id = ?", id).Scan(&st, &pos, &completed)
	if err == sql.ErrNoRows {
		err = taskNotFound(id)
	}
	return st, pos, completed, err
}

// closeGap shifts up the tasks below pos in a column. Done has no manual order.
func closeGap(ctx context.Context, tx *txn, st Status, pos int) error {
	if st == Done {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET position = position - 1 WHERE status = ? AND position > ?", st, pos)
	return err
}

// Neighbors returns the keys of the tasks directly above and below a task in its column, in board order. nil is an end of the column.
func (s *Service) Neighbors(ctx context.Context, id int64) (above, below *string, err error) {
	var a, b sql.NullInt64
	err = s.readTx(ctx, func(tx *txn) error {
		err := tx.QueryRowContext(ctx, `SELECT above, below FROM (
  SELECT t.id, lag(t.id) OVER w AS above, lead(t.id) OVER w AS below FROM tasks t
  WHERE t.status = (SELECT status FROM tasks WHERE id = ?) WINDOW w AS (`+taskOrder+`)) WHERE id = ?`, id, id).Scan(&a, &b)
		if err == sql.ErrNoRows {
			err = taskNotFound(id)
		}
		return err
	})
	return keyOf(a), keyOf(b), err
}

// keyOf returns the task key of a nullable id, or nil.
func keyOf(id sql.NullInt64) *string {
	if !id.Valid {
		return nil
	}
	k := TaskKey(id.Int64)
	return &k
}
