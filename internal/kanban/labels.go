package kanban

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

func toLabel(e entity) Label { return Label{ID: e.ID, Name: e.Name, Color: e.Color} }

// ListLabels returns all labels sorted by name. The slice is never nil.
func (s *Service) ListLabels(ctx context.Context) ([]Label, error) {
	es, err := labelTable.list(ctx, s.db)
	out := make([]Label, len(es))
	for i, e := range es {
		out[i] = toLabel(e)
	}
	return out, err
}

// SaveLabel creates a label when in.ID is 0 and updates it otherwise.
func (s *Service) SaveLabel(ctx context.Context, in LabelInput) (Label, error) {
	var l Label
	err := s.inTx(ctx, func(tx *txn) error {
		old, e, err := labelTable.save(ctx, tx, s.stamp(), in.ID, in.Name, in.Color)
		if err != nil {
			return err
		}
		if in.ID == 0 {
			emitLabelCreated(tx, e)
		} else if changes := entityChanges(old, e); len(changes) > 0 {
			tx.emit(EventLabelUpdated, onBoard(), payload{"label_id": e.ID, "changes": changes})
		}
		l = toLabel(e)
		return nil
	})
	return l, err
}

// DeleteLabel deletes a label. It emits label.deleted, then task.labels_changed for each
// task that had the label in ascending id.
func (s *Service) DeleteLabel(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *txn) error {
		taskIDs, err := queryIDs(ctx, tx, "SELECT task_id FROM task_labels WHERE label_id = ? ORDER BY task_id", id)
		if err != nil {
			return err
		}
		e, err := labelTable.delete(ctx, tx, id)
		if err != nil {
			return err
		}
		p := payload{"label_id": e.ID, "name": e.Name}
		cutList(p, "task_ids", taskIDs)
		tx.emit(EventLabelDeleted, onBoard(), p)
		for _, taskID := range taskIDs {
			emitLabelsChanged(tx, taskID, nil, []string{e.Name})
		}
		return nil
	})
}

func emitLabelCreated(tx *txn, e entity) {
	tx.emit(EventLabelCreated, onBoard(), payload{"label_id": e.ID, "name": e.Name, "color": e.Color})
}

// emitLabelsChanged emits task.labels_changed with the added and removed label names.
func emitLabelsChanged(tx *txn, taskID int64, added, removed []string) {
	p := payload{}
	cutList(p, "added", added)
	cutList(p, "removed", removed)
	tx.emit(EventTaskLabelsChanged, onTask(taskID), p)
}

// FindLabel resolves an id or a name.
func (s *Service) FindLabel(ctx context.Context, ref string) (Label, error) {
	var l Label
	err := s.readTx(ctx, func(tx *txn) error {
		e, err := labelTable.find(ctx, tx, ref)
		l = toLabel(e)
		return err
	})
	return l, err
}

// setTaskLabels replaces the labels of a task and emits task.labels_changed when the set changes.
func (s *Service) setTaskLabels(ctx context.Context, tx *txn, taskID int64, names []string) error {
	before, err := taskLabelNames(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if err := s.writeTaskLabels(ctx, tx, taskID, names); err != nil {
		return err
	}
	after, err := taskLabelNames(ctx, tx, taskID)
	if err != nil {
		return err
	}
	added, removed := setDiff(after, before), setDiff(before, after)
	if len(added) == 0 && len(removed) == 0 {
		return nil
	}
	emitLabelsChanged(tx, taskID, added, removed)
	return nil
}

// taskLabelNames returns the label names of a task, sorted by name.
func taskLabelNames(ctx context.Context, tx *txn, taskID int64) ([]string, error) {
	names := []string{}
	err := eachRow(ctx, tx, "SELECT l.name FROM task_labels tl JOIN labels l ON l.id = tl.label_id WHERE tl.task_id = ? ORDER BY l.name, l.id",
		[]any{taskID}, func(rows *sql.Rows) error {
			var n string
			err := rows.Scan(&n)
			names = append(names, n)
			return err
		})
	return names, err
}

// setDiff returns the entries of a that are not in b, in the order of a.
func setDiff(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// writeTaskLabels replaces the labels of a task. It creates each label that does not exist
// and emits label.created for it.
func (s *Service) writeTaskLabels(ctx context.Context, tx *txn, taskID int64, names []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM task_labels WHERE task_id = ?", taskID); err != nil {
		return err
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return invalid("labels", "label name is empty")
		}
		e, ok, err := labelTable.byName(ctx, tx, name)
		if err != nil {
			return err
		}
		if !ok {
			if _, e, err = labelTable.save(ctx, tx, s.stamp(), 0, name, ""); err != nil {
				return err
			}
			emitLabelCreated(tx, e)
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO task_labels (task_id, label_id) VALUES (?, ?)", taskID, e.ID); err != nil {
			return err
		}
	}
	return nil
}
