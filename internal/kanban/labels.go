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
		e, err := labelTable.save(ctx, tx, s.stamp(), in.ID, in.Name, in.Color)
		l = toLabel(e)
		return err
	})
	return l, err
}

func (s *Service) DeleteLabel(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *txn) error { return labelTable.delete(ctx, tx, id) })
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
	p := payload{}
	cutList(p, "added", added)
	cutList(p, "removed", removed)
	tx.emit(EventTaskLabelsChanged, onTask(taskID), p)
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

// writeTaskLabels replaces the labels of a task. Names that do not exist are created.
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
			if e, err = labelTable.save(ctx, tx, s.stamp(), 0, name, ""); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO task_labels (task_id, label_id) VALUES (?, ?)", taskID, e.ID); err != nil {
			return err
		}
	}
	return nil
}
