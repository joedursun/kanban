package kanban

import (
	"context"
	"database/sql"
	"strings"
)

func (s *Service) CreateChecklist(ctx context.Context, taskID int64, in ChecklistInput) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		if err := s.touch(ctx, tx, taskID); err != nil {
			return 0, err
		}
		return taskID, s.insertChecklist(ctx, tx, taskID, in)
	})
}

// SaveChecklist changes the title, the ordered flag, and the item list of a checklist.
// A nil field keeps the stored value.
func (s *Service) SaveChecklist(ctx context.Context, checklistID int64, in ChecklistUpdate) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		taskID, err := s.touchChecklist(ctx, tx, checklistID)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE checklists SET title = coalesce(?, title), ordered = coalesce(?, ordered) WHERE id = ?",
			in.Title, in.Ordered, checklistID); err != nil {
			return 0, err
		}
		if in.Items == nil {
			return taskID, nil
		}
		return taskID, replaceItems(ctx, tx, checklistID, *in.Items)
	})
}

// replaceItems makes items the item list of a checklist. Existing items that items leaves out are deleted.
func replaceItems(ctx context.Context, tx *sql.Tx, checklistID int64, items []ItemInput) error {
	existing := map[int64]bool{}
	if err := eachRow(ctx, tx, "SELECT id FROM checklist_items WHERE checklist_id = ?", []any{checklistID}, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		existing[id] = false
		return err
	}); err != nil {
		return err
	}
	for _, it := range items {
		if it.ID == 0 {
			continue
		}
		kept, ok := existing[it.ID]
		if !ok {
			return invalid("items", "item %d is not in checklist %d", it.ID, checklistID)
		}
		if kept {
			return invalid("items", "item %d appears twice", it.ID)
		}
		existing[it.ID] = true
	}
	for id, kept := range existing {
		if !kept {
			if _, err := tx.ExecContext(ctx, "DELETE FROM checklist_items WHERE id = ?", id); err != nil {
				return err
			}
		}
	}
	return saveItems(ctx, tx, checklistID, items)
}

func (s *Service) DeleteChecklist(ctx context.Context, checklistID int64) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		taskID, err := s.touchChecklist(ctx, tx, checklistID)
		if err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM checklists WHERE id = ?", checklistID)
		return taskID, err
	})
}

// SetItemsDone is the only path that changes the done flag of an item.
// It applies the ids in order, and one failure rolls back all of them.
func (s *Service) SetItemsDone(ctx context.Context, itemIDs []int64, done bool) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		if len(itemIDs) == 0 {
			return 0, invalid("item_ids", "item_ids is empty")
		}
		var taskID int64
		for _, id := range itemIDs {
			var tid, clID int64
			var ordered, wasDone bool
			err := tx.QueryRowContext(ctx, `SELECT c.task_id, c.id, c.ordered, i.done FROM checklist_items i
JOIN checklists c ON c.id = i.checklist_id WHERE i.id = ?`, id).Scan(&tid, &clID, &ordered, &wasDone)
			if err == sql.ErrNoRows {
				return 0, notFound("item %d not found", id)
			}
			if err != nil {
				return 0, err
			}
			if taskID != 0 && tid != taskID {
				return 0, invalid("item_ids", "items %d and %d belong to different tasks", itemIDs[0], id)
			}
			taskID = tid
			if wasDone == done {
				continue
			}
			if done && ordered {
				var blocker int64
				var text string
				err := tx.QueryRowContext(ctx, `SELECT id, text FROM checklist_items WHERE checklist_id = ? AND done = 0
AND position < (SELECT position FROM checklist_items WHERE id = ?) ORDER BY position LIMIT 1`, clID, id).Scan(&blocker, &text)
				if err == nil {
					return 0, conflict("item %d is blocked by item %d %q", id, blocker, text)
				}
				if err != sql.ErrNoRows {
					return 0, err
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE checklist_items SET done = ? WHERE id = ?", done, id); err != nil {
				return 0, err
			}
		}
		return taskID, s.touch(ctx, tx, taskID)
	})
}

// touchChecklist returns the task id of a checklist and sets the task's updated_at.
func (s *Service) touchChecklist(ctx context.Context, tx *sql.Tx, checklistID int64) (int64, error) {
	var taskID int64
	err := tx.QueryRowContext(ctx, "SELECT task_id FROM checklists WHERE id = ?", checklistID).Scan(&taskID)
	if err == sql.ErrNoRows {
		return 0, notFound("checklist %d not found", checklistID)
	}
	if err != nil {
		return 0, err
	}
	return taskID, s.touch(ctx, tx, taskID)
}

func (s *Service) insertChecklist(ctx context.Context, tx *sql.Tx, taskID int64, in ChecklistInput) error {
	res, err := tx.ExecContext(ctx, "INSERT INTO checklists (task_id, title, ordered, created_at) VALUES (?, ?, ?, ?)",
		taskID, in.Title, in.Ordered, s.stamp())
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	items := make([]ItemInput, len(in.Items))
	for i, it := range in.Items {
		items[i] = ItemInput{Text: it.Text}
	}
	return saveItems(ctx, tx, id, items)
}

// saveItems updates the text and position of items with an id and inserts items with no id, in array order.
func saveItems(ctx context.Context, tx *sql.Tx, checklistID int64, items []ItemInput) error {
	for pos, it := range items {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			return invalid("items", "item text is empty")
		}
		var err error
		if it.ID == 0 {
			_, err = tx.ExecContext(ctx, "INSERT INTO checklist_items (checklist_id, text, position) VALUES (?, ?, ?)", checklistID, text, pos)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE checklist_items SET text = ?, position = ? WHERE id = ?", text, pos, it.ID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// loadChecklists returns the checklists of a task in creation order, with blocked and next_item_id computed.
func loadChecklists(ctx context.Context, tx *sql.Tx, taskID int64) ([]Checklist, error) {
	out := []Checklist{}
	err := eachRow(ctx, tx, `SELECT c.id, c.title, c.ordered, i.id, i.text, i.done FROM checklists c
LEFT JOIN checklist_items i ON i.checklist_id = c.id WHERE c.task_id = ? ORDER BY c.id, i.position`, []any{taskID},
		func(rows *sql.Rows) error {
			var cl Checklist
			var itemID sql.NullInt64
			var text sql.NullString
			var done sql.NullBool
			if err := rows.Scan(&cl.ID, &cl.Title, &cl.Ordered, &itemID, &text, &done); err != nil {
				return err
			}
			if n := len(out); n == 0 || out[n-1].ID != cl.ID {
				cl.Items = []Item{}
				out = append(out, cl)
			}
			if itemID.Valid {
				last := &out[len(out)-1]
				last.Items = append(last.Items, Item{ID: itemID.Int64, Text: text.String, Done: done.Bool})
			}
			return nil
		})
	for i := range out {
		cl := &out[i]
		for j := range cl.Items {
			it := &cl.Items[j]
			it.Blocked = cl.Ordered && !it.Done && cl.NextItemID != nil
			if !it.Done && cl.NextItemID == nil {
				cl.NextItemID = &it.ID
			}
		}
	}
	return out, err
}
