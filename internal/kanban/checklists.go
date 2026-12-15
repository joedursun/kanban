package kanban

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

func (s *Service) CreateChecklist(ctx context.Context, taskID int64, in ChecklistInput) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		if err := s.touch(ctx, tx, taskID); err != nil {
			return 0, err
		}
		id, err := s.newChecklist(ctx, tx, taskID, in)
		if err != nil {
			return 0, err
		}
		rows, err := readItems(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		items := make([]itemText, len(rows))
		for i, r := range rows {
			items[i] = r.itemText
		}
		p := payload{"checklist_id": id, "title": in.Title, "ordered": in.Ordered}
		cutList(p, "items", items)
		tx.emit(EventChecklistAdded, onTask(taskID), p)
		return taskID, nil
	})
}

// SaveChecklist changes the title, the ordered flag, and the item list of a checklist.
// A nil field keeps the stored value.
func (s *Service) SaveChecklist(ctx context.Context, checklistID int64, in ChecklistUpdate) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		taskID, err := s.touchOwner(ctx, tx, "checklists", "checklist", checklistID)
		if err != nil {
			return 0, err
		}
		var title string
		var ordered bool
		if err := tx.QueryRowContext(ctx, "SELECT title, ordered FROM checklists WHERE id = ?", checklistID).Scan(&title, &ordered); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE checklists SET title = coalesce(?, title), ordered = coalesce(?, ordered) WHERE id = ?",
			in.Title, in.Ordered, checklistID); err != nil {
			return 0, err
		}
		changes := payload{}
		if in.Title != nil && *in.Title != title {
			changes["title"] = change(title, *in.Title)
		}
		if in.Ordered != nil && *in.Ordered != ordered {
			changes["ordered"] = change(ordered, *in.Ordered)
		}
		if len(changes) > 0 {
			tx.emit(EventChecklistUpdated, onTask(taskID), payload{"checklist_id": checklistID, "changes": changes})
		}
		if in.Items == nil {
			return taskID, nil
		}
		return taskID, replaceItems(ctx, tx, taskID, checklistID, *in.Items)
	})
}

// replaceItems makes items the item list of a checklist. Existing items that items leaves out are deleted.
// It emits one event per removed, added or changed item, and one event when kept items change their order.
func replaceItems(ctx context.Context, tx *txn, taskID, checklistID int64, items []ItemInput) error {
	old, err := readItems(ctx, tx, checklistID)
	if err != nil {
		return err
	}
	oldText := make(map[int64]string, len(old))
	for _, it := range old {
		oldText[it.ID] = it.Text
	}
	kept := map[int64]bool{}
	for _, it := range items {
		if it.ID == 0 {
			continue
		}
		if _, ok := oldText[it.ID]; !ok {
			return invalid("items", "item %d is not in checklist %d", it.ID, checklistID)
		}
		if kept[it.ID] {
			return invalid("items", "item %d appears twice", it.ID)
		}
		kept[it.ID] = true
	}
	ref := onTask(taskID)
	var keptOld []int64
	for _, it := range old {
		if kept[it.ID] {
			keptOld = append(keptOld, it.ID)
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM checklist_items WHERE id = ?", it.ID); err != nil {
			return err
		}
		tx.emit(EventChecklistItemRemoved, ref, payload{"checklist_id": checklistID, "item_id": it.ID, "text": it.Text, "done": it.Done})
	}
	ids, err := saveItems(ctx, tx, checklistID, items)
	if err != nil {
		return err
	}
	var keptNew []int64
	for pos, it := range items {
		text := strings.TrimSpace(it.Text)
		switch {
		case it.ID == 0:
			tx.emit(EventChecklistItemAdded, ref, payload{"checklist_id": checklistID, "item_id": ids[pos], "text": text, "position": pos})
		case oldText[it.ID] != text:
			tx.emit(EventChecklistItemTextChanged, ref, payload{"checklist_id": checklistID, "item_id": it.ID, "from": oldText[it.ID], "to": text})
		}
		if it.ID != 0 {
			keptNew = append(keptNew, it.ID)
		}
	}
	if !slices.Equal(keptOld, keptNew) {
		p := payload{"checklist_id": checklistID}
		cutList(p, "from", keptOld)
		cutList(p, "to", keptNew)
		tx.emit(EventChecklistItemOrderChanged, ref, p)
	}
	return nil
}

func (s *Service) DeleteChecklist(ctx context.Context, checklistID int64) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		taskID, err := s.touchOwner(ctx, tx, "checklists", "checklist", checklistID)
		if err != nil {
			return 0, err
		}
		var title string
		if err := tx.QueryRowContext(ctx, "SELECT title FROM checklists WHERE id = ?", checklistID).Scan(&title); err != nil {
			return 0, err
		}
		items, err := readItems(ctx, tx, checklistID)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM checklists WHERE id = ?", checklistID); err != nil {
			return 0, err
		}
		p := payload{"checklist_id": checklistID, "title": title}
		cutList(p, "items", items)
		tx.emit(EventChecklistDeleted, onTask(taskID), p)
		return taskID, nil
	})
}

// SetItemsDone is the only path that changes the done flag of an item.
// It applies the ids in order, and one failure rolls back all of them.
func (s *Service) SetItemsDone(ctx context.Context, itemIDs []int64, done bool) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		if len(itemIDs) == 0 {
			return 0, invalid("item_ids", "item_ids is empty")
		}
		var taskID int64
		for _, id := range itemIDs {
			var tid, clID int64
			var ordered, wasDone bool
			var itemText string
			err := tx.QueryRowContext(ctx, `SELECT c.task_id, c.id, c.ordered, i.done, i.text FROM checklist_items i
JOIN checklists c ON c.id = i.checklist_id WHERE i.id = ?`, id).Scan(&tid, &clID, &ordered, &wasDone, &itemText)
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
			var remaining int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM checklist_items WHERE checklist_id = ? AND done = 0", clID).Scan(&remaining); err != nil {
				return 0, err
			}
			name := EventChecklistItemUnchecked
			if done {
				name = EventChecklistItemChecked
			}
			tx.emit(name, onTask(tid), payload{"checklist_id": clID, "item_id": id, "text": itemText,
				"checklist_done": remaining == 0, "remaining": remaining})
		}
		return taskID, s.touch(ctx, tx, taskID)
	})
}

// insertChecklist adds a checklist with its items to a task. It emits no event.
func (s *Service) insertChecklist(ctx context.Context, tx *txn, taskID int64, in ChecklistInput) error {
	_, err := s.newChecklist(ctx, tx, taskID, in)
	return err
}

// newChecklist adds a checklist with its items to a task and returns the checklist id. It emits no event.
func (s *Service) newChecklist(ctx context.Context, tx *txn, taskID int64, in ChecklistInput) (int64, error) {
	res, err := tx.ExecContext(ctx, "INSERT INTO checklists (task_id, title, ordered, created_at) VALUES (?, ?, ?, ?)",
		taskID, in.Title, in.Ordered, s.stamp())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	items := make([]ItemInput, len(in.Items))
	for i, it := range in.Items {
		items[i] = ItemInput{Text: it.Text}
	}
	_, err = saveItems(ctx, tx, id, items)
	return id, err
}

// saveItems updates the text and position of items with an id and inserts items with no id, in array order.
// It returns the id of each item in array order.
func saveItems(ctx context.Context, tx *txn, checklistID int64, items []ItemInput) ([]int64, error) {
	ids := make([]int64, len(items))
	for pos, it := range items {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			return nil, invalid("items", "item text is empty")
		}
		ids[pos] = it.ID
		if it.ID != 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE checklist_items SET text = ?, position = ? WHERE id = ?", text, pos, it.ID); err != nil {
				return nil, err
			}
			continue
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO checklist_items (checklist_id, text, position) VALUES (?, ?, ?)", checklistID, text, pos)
		if err != nil {
			return nil, err
		}
		if ids[pos], err = res.LastInsertId(); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// itemText is an item in a checklist.added snapshot.
type itemText struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

// itemRow is a stored item in an event payload.
type itemRow struct {
	itemText
	Done bool `json:"done"`
}

// readItems returns the items of a checklist in position order.
func readItems(ctx context.Context, tx *txn, checklistID int64) ([]itemRow, error) {
	var out []itemRow
	err := eachRow(ctx, tx, "SELECT id, text, done FROM checklist_items WHERE checklist_id = ? ORDER BY position", []any{checklistID},
		func(rows *sql.Rows) error {
			var it itemRow
			err := rows.Scan(&it.ID, &it.Text, &it.Done)
			out = append(out, it)
			return err
		})
	return out, err
}

// loadChecklists returns the checklists of a task in creation order, with blocked and next_item_id computed.
func loadChecklists(ctx context.Context, tx *txn, taskID int64) ([]Checklist, error) {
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
		markNext(&out[i])
	}
	return out, err
}

// markNext sets next_item_id of cl and the blocked flag of each item.
func markNext(cl *Checklist) {
	for j := range cl.Items {
		it := &cl.Items[j]
		it.Blocked = cl.Ordered && !it.Done && cl.NextItemID != nil
		if !it.Done && cl.NextItemID == nil {
			cl.NextItemID = &it.ID
		}
	}
}
