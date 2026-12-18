package kanban

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Limits of one hold of the live write lock.
const (
	archiveBatch      = 50       // tasks per archive or restore batch
	archiveBatchBytes = 32 << 20 // attachment bytes per archive batch
	deleteBatch       = 200      // tasks per delete batch
	settleChunk       = 500      // ids per IN list in the cleanup
	bulkCopyAt        = 20       // a manual archive of this many tasks starts the copy of the loop
)

// arcAttachment is one attachment with its bytes and their SHA-256.
type arcAttachment struct {
	ID          int64
	Name        string
	ContentType string
	Size        int64
	Data        []byte
	CreatedAt   string
	Sum         []byte
}

// arcSnap is one live task, ready for the archive.
type arcSnap struct {
	doc       archiveDoc
	atts      []arcAttachment
	zdoc, sum []byte
}

func newBulk() BulkResult { return BulkResult{Keys: []string{}, Skipped: []BulkSkip{}} }

func (r *BulkResult) skip(id int64, err error) {
	r.Skipped = append(r.Skipped, BulkSkip{Key: TaskKey(id), Code: CodeOf(err), Message: err.Error()})
}

func (r *BulkResult) add(o BulkResult) {
	r.Keys = append(r.Keys, o.Keys...)
	r.Skipped = append(r.Skipped, o.Skipped...)
}

// checkBulk checks the actor and the ids of a bulk write and drops duplicate ids.
func checkBulk(ctx context.Context, ids []int64) ([]int64, error) {
	if ActorFrom(ctx).Kind != AuthorUser {
		return nil, forbidden("only the user can archive, restore or delete archived tasks")
	}
	if len(ids) == 0 {
		return nil, invalid("ids", "ids is empty")
	}
	if len(ids) > MaxBulkIDs {
		return nil, invalid("ids", "%d ids, the limit is %d", len(ids), MaxBulkIDs)
	}
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func conflictCopy(id int64) error {
	return conflict("%s is also on the board. The archive copy is newer. Delete one copy.", TaskKey(id))
}

func conflictOther(id int64) error {
	return conflict("A different ticket on the board has the key %s. Both stay. Delete one of them to archive or restore the other.", TaskKey(id))
}

func archivedNotFound(id int64) error { return notFound("archived task %s not found", TaskKey(id)) }

// hook runs the archive test hook at stage.
func (s *Service) hook(stage string) error {
	if s.archiveHook == nil {
		return nil
	}
	if err := s.archiveHook(stage); err != nil {
		return fmt.Errorf("archive hook at %s: %w", stage, err)
	}
	return nil
}

// arcTx runs fn in one write transaction of the archive. It first checks in that transaction that
// the archive is bound to this board, so an old handle never writes the archive of another board (12.19).
func (s *Service) arcTx(ctx context.Context, arc *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := arc.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.checkBound(ctx, tx); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func int64Args(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// ArchiveTasks moves tasks from the live file to the archive (5.1). It makes the archive when there is none.
// With only, a task whose status is not in only is skipped with conflict (12.30).
func (s *Service) ArchiveTasks(ctx context.Context, ids []int64, only ...Status) (BulkResult, error) {
	return s.archiveTasks(ctx, ids, archiveOpts{only: only})
}

// archiveOpts are the options of archiveTasks. auto goes into the event. A task whose status is not in
// only, or whose clock is not before before, is skipped with conflict. The check runs under the live lock (12.30).
type archiveOpts struct {
	auto   bool
	only   []Status
	before string
}

// recheck returns a conflict error when task t is no longer in the scope of the call.
func (o archiveOpts) recheck(t docTask) error {
	if len(o.only) > 0 && !slices.Contains(o.only, t.Status) {
		return conflict("%s is %s now, so it stays on the board", TaskKey(t.ID), t.Status)
	}
	if o.before == "" {
		return nil
	}
	clock := ""
	if t.CompletedAt != nil {
		clock = *t.CompletedAt
	}
	if t.RestoredAt != nil {
		clock = max(clock, *t.RestoredAt)
	}
	if clock == "" || clock >= o.before {
		return conflict("%s changed after the auto-archive chose it, so it stays on the board", TaskKey(t.ID))
	}
	return nil
}

// archiveTasks archives ids in batches. Each batch holds the live write lock from the read of the
// tasks to the live delete.
func (s *Service) archiveTasks(ctx context.Context, ids []int64, opts archiveOpts) (BulkResult, error) {
	ids, err := checkBulk(ctx, ids)
	if err != nil {
		return BulkResult{}, err
	}
	// The migration and quick_check of the open do not run under the live lock.
	if _, err := s.archive(ctx, true); err != nil {
		return BulkResult{}, err
	}
	res := newBulk()
	for len(ids) > 0 {
		var part BulkResult
		var n int
		err := s.inTx(ctx, func(tx *txn) (err error) {
			part = newBulk()
			n, err = s.archiveBatch(ctx, tx, ids, opts, &part)
			return err
		})
		if err != nil {
			return res, s.arcFail(ctx, err)
		}
		res.add(part)
		ids = ids[n:]
	}
	if !opts.auto && len(res.Keys) >= bulkCopyAt {
		s.refreshCopy(ctx)
	}
	return res, nil
}

// refreshCopy starts the copy in the loop of this process, or runs it here when there is no loop.
// It drops the error, because the next run copies again while a copy is due (12.4, 12.27).
func (s *Service) refreshCopy(ctx context.Context) {
	if !s.kickArchive() {
		s.CopyArchive(ctx)
	}
}

// archiveBatch archives the first ids of a batch in the live transaction tx and returns the number of ids it used.
// Order: archive commit (FULL), read back, then the live delete in tx.
func (s *Service) archiveBatch(ctx context.Context, tx *txn, ids []int64, opts archiveOpts, res *BulkResult) (int, error) {
	arc, err := s.archive(ctx, true)
	if err != nil {
		return 0, err
	}
	limit := cmp.Or(s.arcBatchBytes, archiveBatchBytes)
	var snaps []arcSnap
	var size int64
	n := 0
	for ; n < len(ids) && n < archiveBatch; n++ {
		id := ids[n]
		var sz int64
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(size), 0) FROM attachments WHERE task_id = ?", id).Scan(&sz); err != nil {
			return 0, err
		}
		if len(snaps) > 0 && size+sz > limit {
			break
		}
		sn, err := snapshot(ctx, tx, id)
		if err == nil {
			err = opts.recheck(sn.doc.Task)
		}
		if c := CodeOf(err); c == CodeNotFound || c == CodeConflict {
			res.skip(id, err)
			continue
		} else if err != nil {
			return 0, err
		}
		var arcCreated, arcUpdated string
		switch err := arc.QueryRowContext(ctx, "SELECT created_at, updated_at FROM archived_tasks WHERE id = ?", id).Scan(&arcCreated, &arcUpdated); {
		case err == nil:
			_, keep, err := compareLive(ctx, tx, arc, id, arcCreated, arcUpdated)
			if err != nil {
				return 0, err
			}
			if keep != nil {
				res.skip(id, keep)
				continue
			}
		case err != sql.ErrNoRows:
			return 0, err
		}
		size += sz
		snaps = append(snaps, sn)
	}
	if len(snaps) == 0 {
		return n, nil
	}

	now := s.stamp()
	if err := s.arcTx(ctx, arc, func(atx *sql.Tx) error {
		for _, sn := range snaps {
			if err := insertArcRow(ctx, atx, sn, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if err := s.hook("archive.committed"); err != nil {
		return 0, err
	}

	// Read each row back. A bad row goes; its live task stays.
	var bad []int64
	good := snaps[:0:0]
	for _, sn := range snaps {
		if err := checkArcRow(ctx, arc, sn); err != nil {
			id := sn.doc.Task.ID
			bad = append(bad, id)
			res.skip(id, fmt.Errorf("the archive copy of %s failed its check: %w", TaskKey(id), err))
			continue
		}
		good = append(good, sn)
	}
	if len(bad) > 0 {
		if err := s.arcTx(ctx, arc, func(atx *sql.Tx) error {
			for _, id := range bad {
				if _, err := deleteArcRow(ctx, atx, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return 0, err
		}
	}

	for _, sn := range good {
		task, err := taskRow(ctx, tx, sn.doc.Task.ID)
		if err != nil {
			return 0, err
		}
		p, err := taskCounts(ctx, tx, task)
		if err != nil {
			return 0, err
		}
		p["auto"] = opts.auto
		if err := deleteTaskRow(ctx, tx, task); err != nil {
			return 0, err
		}
		tx.emit(EventTaskArchived, onDeletedTask(task), p)
		res.Keys = append(res.Keys, task.Key)
	}
	if len(good) > 0 {
		if err := setSetting(ctx, tx, "archive_changed_at", now, false); err != nil {
			return 0, err
		}
		if err := setSetting(ctx, tx, "archive_created_at", now, true); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// snapshot reads the full live task id with its stored text, and encodes the doc.
func snapshot(ctx context.Context, tx *txn, id int64) (arcSnap, error) {
	d := archiveDoc{Format: docFormat, Labels: []ArchivedLabel{}, Checklists: []docChecklist{}, Comments: []docComment{}, Attachments: []docAttachment{}}
	t := &d.Task
	var projectID, roleID sql.NullInt64
	var roleCreated sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT t.id, t.title, t.description, t.status, t.assignee, t.assignee_name, t.position, t.created_at,
  t.updated_at, t.completed_at, t.restored_at, t.project_id, r.id, r.created_at FROM tasks t LEFT JOIN roles r ON r.id = t.role_id
  WHERE t.id = ?`, id).Scan(&t.ID, &t.Title, &t.Description, &t.Status, &t.Assignee, &t.AssigneeName, &t.Position, &t.CreatedAt,
		&t.UpdatedAt, &t.CompletedAt, &t.RestoredAt, &projectID, &roleID, &roleCreated)
	if err == sql.ErrNoRows {
		return arcSnap{}, taskNotFound(id)
	}
	if err != nil {
		return arcSnap{}, err
	}
	if projectID.Valid {
		p := &docProject{}
		if err := tx.QueryRowContext(ctx, "SELECT id, name, color, description, created_at FROM projects WHERE id = ?", projectID.Int64).
			Scan(&p.ID, &p.Name, &p.Color, &p.Description, &p.CreatedAt); err != nil {
			return arcSnap{}, err
		}
		d.Project = p
	}
	if roleID.Valid {
		d.Role = &docRole{ID: roleID.Int64, CreatedAt: roleCreated.String}
	}
	if err := eachRow(ctx, tx, "SELECT l.name, l.color FROM task_labels tl JOIN labels l ON l.id = tl.label_id WHERE tl.task_id = ? ORDER BY l.name, l.id",
		[]any{id}, func(rows *sql.Rows) error {
			var l ArchivedLabel
			err := rows.Scan(&l.Name, &l.Color)
			d.Labels = append(d.Labels, l)
			return err
		}); err != nil {
		return arcSnap{}, err
	}
	if d.Links, err = taskLinks(ctx, tx, id); err != nil {
		return arcSnap{}, err
	}
	if err := eachRow(ctx, tx, "SELECT id, title, ordered, created_at FROM checklists WHERE task_id = ? ORDER BY id", []any{id},
		func(rows *sql.Rows) error {
			cl := docChecklist{Items: []docItem{}}
			err := rows.Scan(&cl.ID, &cl.Title, &cl.Ordered, &cl.CreatedAt)
			d.Checklists = append(d.Checklists, cl)
			return err
		}); err != nil {
		return arcSnap{}, err
	}
	for i := range d.Checklists {
		items, err := readItems(ctx, tx, d.Checklists[i].ID)
		if err != nil {
			return arcSnap{}, err
		}
		for _, it := range items {
			d.Checklists[i].Items = append(d.Checklists[i].Items, docItem{ID: it.ID, Text: it.Text, Done: it.Done})
		}
	}
	if err := eachRow(ctx, tx, "SELECT id, parent_id, author, body, created_at, edited_at FROM comments WHERE task_id = ? ORDER BY id", []any{id},
		func(rows *sql.Rows) error {
			var c docComment
			err := rows.Scan(&c.ID, &c.ParentID, &c.Author, &c.Body, &c.CreatedAt, &c.EditedAt)
			d.Comments = append(d.Comments, c)
			return err
		}); err != nil {
		return arcSnap{}, err
	}
	sn := arcSnap{doc: d}
	if err := eachRow(ctx, tx, "SELECT id, name, content_type, size, data, created_at FROM attachments WHERE task_id = ? ORDER BY id", []any{id},
		func(rows *sql.Rows) error {
			var a arcAttachment
			if err := rows.Scan(&a.ID, &a.Name, &a.ContentType, &a.Size, &a.Data, &a.CreatedAt); err != nil {
				return err
			}
			h := sha256.Sum256(a.Data)
			a.Sum = h[:]
			sn.atts = append(sn.atts, a)
			sn.doc.Attachments = append(sn.doc.Attachments, docAttachment{ID: a.ID, Name: a.Name, ContentType: a.ContentType,
				Size: a.Size, CreatedAt: a.CreatedAt, SHA256: hex.EncodeToString(a.Sum)})
			return nil
		}); err != nil {
		return arcSnap{}, err
	}
	sn.zdoc, sn.sum, err = encodeDoc(sn.doc)
	return sn, err
}

// ftsBody is the body column of the search index: description, comments, checklist titles and items, link labels.
func ftsBody(d archiveDoc) string {
	parts := []string{d.Task.Description}
	for _, c := range d.Comments {
		parts = append(parts, c.Body)
	}
	for _, cl := range d.Checklists {
		parts = append(parts, cl.Title)
		for _, it := range cl.Items {
			parts = append(parts, it.Text)
		}
	}
	for _, l := range d.Links {
		parts = append(parts, l.Label)
	}
	return strings.Join(parts, "\n")
}

// insertArcRow writes one archive row with its labels, attachments, search entry and id floors.
// It first deletes an older row of the same ticket.
func insertArcRow(ctx context.Context, atx *sql.Tx, sn arcSnap, archivedAt string) error {
	d, t := sn.doc, sn.doc.Task
	if _, err := deleteArcRow(ctx, atx, t.ID); err != nil {
		return err
	}
	var pID, pName, pColor, pCreated any
	if p := d.Project; p != nil {
		pID, pName, pColor, pCreated = p.ID, p.Name, p.Color, p.CreatedAt
	}
	if _, err := atx.ExecContext(ctx, `INSERT INTO archived_tasks (id, title, status, assignee, assignee_name, project_id, project_name,
  project_color, project_created_at, comment_count, attachment_count, created_at, updated_at, completed_at, archived_at, format, sha256, doc)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Status, t.Assignee, t.AssigneeName, pID, pName, pColor, pCreated, len(d.Comments), len(sn.atts),
		t.CreatedAt, t.UpdatedAt, t.CompletedAt, archivedAt, d.Format, sn.sum, sn.zdoc); err != nil {
		return err
	}
	for _, l := range d.Labels {
		if _, err := atx.ExecContext(ctx, "INSERT OR IGNORE INTO archived_labels (task_id, name, color) VALUES (?, ?, ?)", t.ID, l.Name, l.Color); err != nil {
			return err
		}
	}
	for _, a := range sn.atts {
		if _, err := atx.ExecContext(ctx, `INSERT INTO archived_attachments (id, task_id, name, content_type, size, data, created_at, sha256)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, t.ID, a.Name, a.ContentType, a.Size, a.Data, a.CreatedAt, a.Sum); err != nil {
			return err
		}
	}
	if _, err := atx.ExecContext(ctx, "INSERT INTO archive_fts (rowid, title, body) VALUES (?, ?, ?)", t.ID, t.Title, ftsBody(d)); err != nil {
		return err
	}
	floors := map[string]int64{"tasks": t.ID}
	for _, c := range d.Comments {
		floors["comments"] = max(floors["comments"], c.ID)
	}
	for _, a := range sn.atts {
		floors["attachments"] = max(floors["attachments"], a.ID)
	}
	for name, seq := range floors {
		if _, err := atx.ExecContext(ctx, `INSERT INTO id_floor (name, seq) VALUES (?, ?)
  ON CONFLICT(name) DO UPDATE SET seq = max(seq, excluded.seq)`, name, seq); err != nil {
			return err
		}
	}
	return nil
}

// deleteArcRow deletes the archive row of id and its search entry. The cascade deletes labels and attachments.
func deleteArcRow(ctx context.Context, atx *sql.Tx, id int64) (bool, error) {
	res, err := atx.ExecContext(ctx, "DELETE FROM archived_tasks WHERE id = ?", id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if _, err := atx.ExecContext(ctx, "DELETE FROM archive_fts WHERE rowid = ?", id); err != nil {
		return false, err
	}
	return n > 0, nil
}

// readArcAttachments returns the archived attachments of task id in id order.
func readArcAttachments(ctx context.Context, arc querier, id int64) ([]arcAttachment, error) {
	var out []arcAttachment
	err := eachRow(ctx, arc, "SELECT id, name, content_type, size, data, created_at, sha256 FROM archived_attachments WHERE task_id = ? ORDER BY id",
		[]any{id}, func(rows *sql.Rows) error {
			var a arcAttachment
			err := rows.Scan(&a.ID, &a.Name, &a.ContentType, &a.Size, &a.Data, &a.CreatedAt, &a.Sum)
			out = append(out, a)
			return err
		})
	return out, err
}

// checkAttachments returns errBadDoc when got does not match the attachments of the doc byte for byte.
func checkAttachments(want []docAttachment, got []arcAttachment) error {
	if len(want) != len(got) {
		return fmt.Errorf("%w: %d attachments, want %d", errBadDoc, len(got), len(want))
	}
	for i, a := range got {
		h := sha256.Sum256(a.Data)
		if a.ID != want[i].ID || !bytes.Equal(h[:], a.Sum) || hex.EncodeToString(a.Sum) != want[i].SHA256 {
			return fmt.Errorf("%w: attachment %d", errBadDoc, a.ID)
		}
	}
	return nil
}

// checkArcRow reads the archive row of sn back and checks the doc and the attachments.
func checkArcRow(ctx context.Context, arc *sql.DB, sn arcSnap) error {
	var sum, doc []byte
	if err := arc.QueryRowContext(ctx, "SELECT sha256, doc FROM archived_tasks WHERE id = ?", sn.doc.Task.ID).Scan(&sum, &doc); err != nil {
		return err
	}
	if !bytes.Equal(sum, sn.sum) {
		return errBadDoc
	}
	if _, err := decodeDoc(doc, sum); err != nil {
		return err
	}
	atts, err := readArcAttachments(ctx, arc, sn.doc.Task.ID)
	if err != nil {
		return err
	}
	return checkAttachments(sn.doc.Attachments, atts)
}

// arcNewer reports whether the archive copy of id is newer than the live task (5.4, 12.3).
// A later updated_at is newer. With equal updated_at, an archive attachment that the live task does not have is newer.
func arcNewer(ctx context.Context, tx *txn, arc *sql.DB, id int64, arcUpdated, liveUpdated string) (bool, error) {
	if arcUpdated != liveUpdated {
		return arcUpdated > liveUpdated, nil
	}
	arcAtts, err := queryIDs(ctx, arc, "SELECT id FROM archived_attachments WHERE task_id = ?", id)
	if err != nil {
		return false, err
	}
	liveAtts, err := queryIDs(ctx, tx, "SELECT id FROM attachments WHERE task_id = ?", id)
	if err != nil {
		return false, err
	}
	for _, a := range arcAtts {
		if !slices.Contains(liveAtts, a) {
			return true, nil
		}
	}
	return false, nil
}

// compareLive compares the archive copy of id with the live row of id (12.3, 12.13). live is false
// when the live file has no row of id. keep is a conflict error when both copies must stay: the
// live row is a different ticket (another created_at), or the archive copy is newer.
func compareLive(ctx context.Context, tx *txn, arc *sql.DB, id int64, arcCreated, arcUpdated string) (live bool, keep, err error) {
	var created, updated string
	err = tx.QueryRowContext(ctx, "SELECT created_at, updated_at FROM tasks WHERE id = ?", id).Scan(&created, &updated)
	if err == sql.ErrNoRows {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if created != arcCreated {
		return true, conflictOther(id), nil
	}
	newer, err := arcNewer(ctx, tx, arc, id, arcUpdated, updated)
	if newer {
		keep = conflictCopy(id)
	}
	return true, keep, err
}

// RestoreTasks moves tasks from the archive back to the board (5.2).
func (s *Service) RestoreTasks(ctx context.Context, ids []int64) (BulkResult, error) {
	ids, err := checkBulk(ctx, ids)
	if err != nil {
		return BulkResult{}, err
	}
	if _, err := s.archive(ctx, false); err == errNoArchive {
		return noneSkips(ids), nil
	} else if err != nil {
		return BulkResult{}, err
	}
	res := newBulk()
	for batch := range slices.Chunk(ids, archiveBatch) {
		part, err := s.restoreBatch(ctx, batch)
		if err != nil {
			return res, s.arcFail(ctx, err)
		}
		res.add(part)
	}
	return res, nil
}

// restoreBatch runs the two restore steps for one batch.
func (s *Service) restoreBatch(ctx context.Context, batch []int64) (BulkResult, error) {
	if err := s.checkWrite(ctx); err != nil {
		return BulkResult{}, err
	}
	var part BulkResult
	var live []int64
	// Step 1: insert the live tasks and commit with synchronous=FULL on one pinned connection (6.2).
	err := pinned(ctx, s.db, "synchronous", 2, 1, func(conn *sql.Conn) error {
		return s.runTxOn(ctx, conn, nil, func(tx *txn) error {
			part, live = newBulk(), nil
			arc, err := s.archive(ctx, false)
			if err != nil {
				return err
			}
			if s.syncHook != nil {
				var level int
				if err := tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&level); err != nil {
					return err
				}
				s.syncHook(level)
			}
			now := s.stamp()
			for _, id := range batch {
				skip, err := s.restoreOne(ctx, tx, arc, id, now)
				if err != nil {
					return err
				}
				if skip != nil {
					part.skip(id, skip)
					continue
				}
				live = append(live, id)
				part.Keys = append(part.Keys, TaskKey(id))
			}
			// A row read from an archive that is bound to this board now was written by this board,
			// because the binding never changes after the first row (12.19).
			return s.checkBound(ctx, arc)
		})
	})
	if err == nil {
		err = s.hook("restore.committed")
	}
	if err != nil || len(live) == 0 {
		return part, err
	}
	// Step 2: remove the archive copies of the tasks that are live now.
	err = s.inTx(ctx, func(tx *txn) error {
		arc, err := s.archive(ctx, false)
		if err != nil {
			return err
		}
		_, err = s.settle(ctx, tx, arc, live)
		return err
	})
	return part, err
}

// restoreOne inserts the archived task id into the live file in a savepoint. It returns a skip
// error for an id that it does not restore. An id that is live as the same ticket and not older
// than the archive copy needs only step 2, so it gives no skip.
func (s *Service) restoreOne(ctx context.Context, tx *txn, arc *sql.DB, id int64, now string) (skip, err error) {
	var arcCreated, arcUpdated, archivedAt string
	var sum, zdoc []byte
	err = arc.QueryRowContext(ctx, "SELECT created_at, updated_at, archived_at, sha256, doc FROM archived_tasks WHERE id = ?", id).
		Scan(&arcCreated, &arcUpdated, &archivedAt, &sum, &zdoc)
	if err == sql.ErrNoRows {
		return archivedNotFound(id), nil
	}
	if err != nil {
		return nil, err
	}
	live, keep, err := compareLive(ctx, tx, arc, id, arcCreated, arcUpdated)
	if err != nil || live {
		return keep, err
	}
	d, err := decodeDoc(zdoc, sum)
	if err != nil {
		return err, nil
	}
	atts, err := readArcAttachments(ctx, arc, id)
	if err != nil {
		return nil, err
	}
	if err := checkAttachments(d.Attachments, atts); err != nil {
		return err, nil
	}

	if _, err := tx.ExecContext(ctx, "SAVEPOINT restore_task"); err != nil {
		return nil, err
	}
	mark := len(tx.events)
	err = s.insertRestored(ctx, tx, d, atts, archivedAt, now)
	if err == nil {
		_, err = tx.ExecContext(ctx, "RELEASE restore_task")
		return nil, err
	}
	// One bad task does not stop the batch: undo its rows and events, and skip it.
	tx.events = tx.events[:mark]
	if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO restore_task"); rbErr != nil {
		return nil, errors.Join(err, rbErr)
	}
	if _, relErr := tx.ExecContext(ctx, "RELEASE restore_task"); relErr != nil {
		return nil, errors.Join(err, relErr)
	}
	if CodeOf(err) == CodeConflict || sqliteCode(err) == sqliteConstraint {
		return conflict("%s cannot be restored: %v", TaskKey(id), err), nil
	}
	return nil, err
}

// insertRestored writes the task of d into the live file with its ids, and emits the events (5.2 steps 4 to 8).
func (s *Service) insertRestored(ctx context.Context, tx *txn, d archiveDoc, atts []arcAttachment, archivedAt, now string) error {
	t := d.Task
	var projectID, createdProject any
	if p := d.Project; p != nil {
		// The same project wins, also after a rename. Then a project with the same name. Else make it again.
		var id int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = ? AND created_at = ?", p.ID, p.CreatedAt).Scan(&id)
		if err == sql.ErrNoRows {
			e, ok, err := projectTable.byName(ctx, tx, p.Name)
			if err != nil {
				return err
			}
			if !ok {
				_, e, err = projectTable.save(ctx, tx, now, 0, p.Name, p.Color)
				if CodeOf(err) != CodeInvalid && err != nil {
					return err
				}
				if err == nil {
					if _, err := tx.ExecContext(ctx, "UPDATE projects SET description = ? WHERE id = ?", p.Description, e.ID); err != nil {
						return err
					}
					e.Description = p.Description
					emitProjectCreated(tx, e)
					createdProject = e.Name
				}
			}
			id = e.ID
		} else if err != nil {
			return err
		}
		if id != 0 {
			projectID = id
		}
	}
	// A role is never made again. A deleted role gives no role.
	role, err := liveRole(ctx, tx, d.Role)
	if err != nil {
		return err
	}
	createdLabels := []string{}
	var labelIDs []int64
	for _, l := range d.Labels {
		e, ok, err := labelTable.byName(ctx, tx, l.Name)
		if err != nil {
			return err
		}
		if !ok {
			_, e, err = labelTable.save(ctx, tx, now, 0, l.Name, l.Color)
			if CodeOf(err) == CodeInvalid {
				continue
			}
			if err != nil {
				return err
			}
			emitLabelCreated(tx, e)
			createdLabels = append(createdLabels, e.Name)
		}
		labelIDs = append(labelIDs, e.ID)
	}

	// Done sorts by completed_at, so its position is 0. Other columns get the end.
	pos := 0
	if t.Status != Done {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tasks WHERE status = ?", t.Status).Scan(&pos); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO tasks (id, title, description, status, assignee, assignee_name, position, project_id,
  role_id, created_at, updated_at, completed_at, restored_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Description, t.Status, t.Assignee, t.AssigneeName, pos, projectID, roleID(role), t.CreatedAt, now, t.CompletedAt, now); err != nil {
		return err
	}
	for _, lid := range labelIDs {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO task_labels (task_id, label_id) VALUES (?, ?)", t.ID, lid); err != nil {
			return err
		}
	}
	for i, l := range d.Links {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_links (task_id, kind, label, url, position) VALUES (?, ?, ?, ?, ?)",
			t.ID, l.Kind, l.Label, l.URL, i); err != nil {
			return err
		}
	}
	// Checklists and items get new ids, because SQLite can give their old ids to other rows.
	for _, cl := range d.Checklists {
		res, err := tx.ExecContext(ctx, "INSERT INTO checklists (task_id, title, ordered, created_at) VALUES (?, ?, ?, ?)",
			t.ID, cl.Title, cl.Ordered, cl.CreatedAt)
		if err != nil {
			return err
		}
		clID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i, it := range cl.Items {
			if _, err := tx.ExecContext(ctx, "INSERT INTO checklist_items (checklist_id, text, done, position) VALUES (?, ?, ?, ?)",
				clID, it.Text, it.Done, i); err != nil {
				return err
			}
		}
	}
	// Comments keep their ids. Id order puts a parent before its replies.
	for _, c := range d.Comments {
		if _, err := tx.ExecContext(ctx, "INSERT INTO comments (id, task_id, parent_id, author, body, created_at, edited_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			c.ID, t.ID, c.ParentID, c.Author, c.Body, c.CreatedAt, c.EditedAt); err != nil {
			return err
		}
	}
	for _, a := range atts {
		if _, err := tx.ExecContext(ctx, "INSERT INTO attachments (id, task_id, name, content_type, size, data, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			a.ID, t.ID, a.Name, a.ContentType, a.Size, a.Data, a.CreatedAt); err != nil {
			return err
		}
	}
	p := payload{"status": t.Status, "position": pos, "assignee": t.Assignee, "assignee_name": t.AssigneeName,
		"archived_at": archivedAt, "created_project": createdProject}
	cutList(p, "created_labels", createdLabels)
	tx.emit(EventTaskRestored, onTask(t.ID), p)
	return nil
}

// RestoreTask restores one task and returns it as GetTask does. A skip becomes its error.
func (s *Service) RestoreTask(ctx context.Context, id int64) (Task, error) {
	res, err := s.RestoreTasks(ctx, []int64{id})
	if err != nil {
		return Task{}, err
	}
	if len(res.Skipped) > 0 {
		sk := res.Skipped[0]
		return Task{}, &Error{Code: sk.Code, Message: sk.Message}
	}
	return s.GetTask(ctx, id)
}

// DeleteArchived deletes archived tasks for good (5.8).
func (s *Service) DeleteArchived(ctx context.Context, ids []int64) (BulkResult, error) {
	ids, err := checkBulk(ctx, ids)
	if err != nil {
		return BulkResult{}, err
	}
	if _, err := s.archive(ctx, false); err == errNoArchive {
		return noneSkips(ids), nil
	} else if err != nil {
		return BulkResult{}, err
	}
	res := newBulk()
	for batch := range slices.Chunk(ids, deleteBatch) {
		var part BulkResult
		err := s.inTx(ctx, func(tx *txn) error {
			part = newBulk()
			arc, err := s.archive(ctx, false)
			if err != nil {
				return err
			}
			type gone struct {
				id                 int64
				title              string
				status             Status
				comments, attaches int
			}
			var done []gone
			if err := s.arcTx(ctx, arc, func(atx *sql.Tx) error {
				for _, id := range batch {
					g := gone{id: id}
					err := atx.QueryRowContext(ctx, "SELECT title, status, comment_count, attachment_count FROM archived_tasks WHERE id = ?", id).
						Scan(&g.title, &g.status, &g.comments, &g.attaches)
					if err == sql.ErrNoRows {
						part.skip(id, archivedNotFound(id))
						continue
					}
					if err != nil {
						return err
					}
					if _, err := deleteArcRow(ctx, atx, id); err != nil {
						return err
					}
					done = append(done, g)
				}
				return nil
			}); err != nil {
				return err
			}
			// The event changes the live file, so every Watch fires.
			for _, g := range done {
				tx.emit(EventTaskArchiveDeleted, eventRef{TaskID: g.id, Title: g.title},
					payload{"status": g.status, "counts": payload{"comments": g.comments, "attachments": g.attaches}})
				part.Keys = append(part.Keys, TaskKey(g.id))
			}
			if len(done) == 0 {
				return nil
			}
			// Each delete gets a new mark, so a copy that started before it keeps it (12.33).
			return setSetting(ctx, tx, "archive_delete_at", s.stamp()+"|"+rand.Text(), false)
		})
		if err != nil {
			return res, s.arcFail(ctx, err)
		}
		res.add(part)
	}
	if len(res.Keys) == 0 {
		return res, nil
	}
	if err := s.hook("delete.committed"); err != nil {
		return res, err
	}
	// No row changes, so this runs without the live lock. A failure here is not a failure of the
	// committed delete (12.33).
	if arc, err := s.archive(ctx, false); err == nil {
		s.arcFail(ctx, compactArchive(ctx, arc))
	}
	s.refreshCopy(ctx) // the copy must lose the deleted tickets
	return res, nil
}

// compactArchive returns free pages to the file system and merges the search index.
func compactArchive(ctx context.Context, arc *sql.DB) error {
	if _, err := arc.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
		return err
	}
	_, err := arc.ExecContext(ctx, "INSERT INTO archive_fts (archive_fts) VALUES ('optimize')")
	return err
}

// classify compares the archive rows of ids with the live rows. gone has the ids whose archive copy can go.
// conflicts has the keys that must stay in both files: the archive copy is newer, or the live row is a different ticket (5.4, 12.13).
func classify(ctx context.Context, tx *txn, arc *sql.DB, ids []int64) (gone []int64, conflicts []string, err error) {
	conflicts = []string{}
	for chunk := range slices.Chunk(ids, settleChunk) {
		type row struct {
			id               int64
			created, updated string
		}
		var both []row
		if err := eachRow(ctx, arc, "SELECT id, created_at, updated_at FROM archived_tasks WHERE id IN ("+placeholders(len(chunk))+") ORDER BY id",
			int64Args(chunk), func(rows *sql.Rows) error {
				var r row
				err := rows.Scan(&r.id, &r.created, &r.updated)
				both = append(both, r)
				return err
			}); err != nil {
			return nil, nil, err
		}
		for _, r := range both {
			live, keep, err := compareLive(ctx, tx, arc, r.id, r.created, r.updated)
			switch {
			case err != nil:
				return nil, nil, err
			case !live:
			case keep != nil:
				conflicts = append(conflicts, TaskKey(r.id))
			default:
				gone = append(gone, r.id)
			}
		}
	}
	return gone, conflicts, nil
}

// settle runs in a live write transaction. For each id in both files, it deletes the archive copy.
// When the archive copy is newer or the live row is a different ticket, it keeps both and reports a conflict (5.4, 12.13).
func (s *Service) settle(ctx context.Context, tx *txn, arc *sql.DB, ids []int64) (SettleReport, error) {
	rep := SettleReport{Removed: []string{}, Conflicts: []string{}}
	gone, conflicts, err := classify(ctx, tx, arc, ids)
	if err != nil || len(gone) == 0 {
		rep.Conflicts = conflicts
		return rep, err
	}
	err = s.arcTx(ctx, arc, func(atx *sql.Tx) error {
		for _, id := range gone {
			if _, err := deleteArcRow(ctx, atx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	rep.Conflicts = conflicts
	for _, id := range gone {
		rep.Removed = append(rep.Removed, TaskKey(id))
	}
	return rep, nil
}

// reserveIDs raises sqlite_sequence of the live file to the id floors of the archive (5.5).
func reserveIDs(ctx context.Context, tx *txn, arc *sql.DB) error {
	floors := map[string]int64{}
	if err := eachRow(ctx, arc, "SELECT name, seq FROM id_floor", nil, func(rows *sql.Rows) error {
		var name string
		var seq int64
		err := rows.Scan(&name, &seq)
		floors[name] = seq
		return err
	}); err != nil {
		return err
	}
	for name, seq := range floors {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) SELECT ?1, ?2
  WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = ?1)`, name, seq); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq = ?2 WHERE name = ?1 AND seq < ?2", name, seq); err != nil {
			return err
		}
	}
	return nil
}

// SettleArchive runs the cleanup on all live tasks, then the id reservation. With no archive it does nothing.
func (s *Service) SettleArchive(ctx context.Context) (SettleReport, error) {
	rep := SettleReport{Removed: []string{}, Conflicts: []string{}}
	if _, err := s.archive(ctx, false); err == errNoArchive {
		return rep, nil
	} else if err != nil {
		return rep, err
	}
	err := s.runTx(ctx, nil, func(tx *txn) error {
		arc, err := s.archive(ctx, false)
		if err != nil {
			return err
		}
		if err := s.checkBound(ctx, arc); err != nil {
			return err
		}
		ids, err := queryIDs(ctx, tx, "SELECT id FROM tasks ORDER BY id")
		if err != nil {
			return err
		}
		if rep, err = s.settle(ctx, tx, arc, ids); err != nil {
			return err
		}
		return reserveIDs(ctx, tx, arc)
	})
	return rep, s.arcFail(ctx, err)
}
