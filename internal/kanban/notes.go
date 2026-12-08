package kanban

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const noteSelect = "SELECT id, project_id, title, body, pinned, created_at, updated_at FROM project_notes "

// noteOrder is the standard order of notes: pinned first, then by id.
const noteOrder = " ORDER BY pinned DESC, id"

// ListNotes returns the notes of a project in standard order. A query returns at most
// NoteSearchMax notes that have one or more of its words, and notes that have more of
// the words come first. See matchNotes for the match rules. The slice is never nil.
func (s *Service) ListNotes(ctx context.Context, project string, f NoteFilter) ([]Note, error) {
	var out []Note
	err := s.readTx(ctx, func(tx *txn) error {
		p, err := findNoteProject(ctx, tx, project)
		if err != nil {
			return err
		}
		query := strings.TrimSpace(f.Query)
		if query != "" && len(f.IDs) > 0 {
			return invalid("query", "give query or ids, not both")
		}
		notes, err := loadNotes(ctx, tx, "WHERE project_id = ?", p.ID)
		if err != nil {
			return err
		}
		switch {
		case query != "":
			out = matchNotes(notes, query)
		case len(f.IDs) > 0:
			out, err = pickNotes(notes, f.IDs, p.Name)
		default:
			out = notes
		}
		return err
	})
	return out, err
}

func (s *Service) CreateNote(ctx context.Context, project string, in NoteInput) (Note, error) {
	var n Note
	err := s.inTx(ctx, func(tx *txn) error {
		p, err := findNoteProject(ctx, tx, project)
		if err != nil {
			return err
		}
		n.ProjectID = p.ID
		if err := applyNote(ctx, tx, &n, in); err != nil {
			return err
		}
		now := s.stamp()
		res, err := tx.ExecContext(ctx, "INSERT INTO project_notes (project_id, title, body, pinned, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
			n.ProjectID, n.Title, n.Body, n.Pinned, now, now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if n, err = getNote(ctx, tx, id); err != nil {
			return err
		}
		tx.emit(EventNoteCreated, onProject(n.ProjectID), notePayload(n))
		return nil
	})
	return n, err
}

// UpdateNote changes a note. Nil fields keep the stored value.
func (s *Service) UpdateNote(ctx context.Context, id int64, in NoteInput) (Note, error) {
	var n Note
	err := s.inTx(ctx, func(tx *txn) error {
		old, err := getNote(ctx, tx, id)
		if err != nil {
			return err
		}
		n = old
		if err := applyNote(ctx, tx, &n, in); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE project_notes SET title = ?, body = ?, pinned = ?, updated_at = ? WHERE id = ?",
			n.Title, n.Body, n.Pinned, s.stamp(), id); err != nil {
			return err
		}
		changes := payload{}
		if old.Title != n.Title {
			changes["title"] = change(old.Title, n.Title)
		}
		if old.Body != n.Body {
			changes["body"] = textChange(old.Body, n.Body)
		}
		if old.Pinned != n.Pinned {
			changes["pinned"] = change(old.Pinned, n.Pinned)
		}
		if len(changes) > 0 {
			tx.emit(EventNoteUpdated, onProject(n.ProjectID), payload{"note_id": id, "changes": changes})
		}
		n, err = getNote(ctx, tx, id)
		return err
	})
	return n, err
}

func (s *Service) DeleteNote(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *txn) error {
		n, err := getNote(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM project_notes WHERE id = ?", id); err != nil {
			return err
		}
		tx.emit(EventNoteDeleted, onProject(n.ProjectID), notePayload(n))
		return nil
	})
}

// notePayload is the snapshot of a note in note.created and note.deleted.
func notePayload(n Note) payload {
	p := payload{"note_id": n.ID, "title": n.Title, "pinned": n.Pinned}
	cutText(p, "body", n.Body)
	return p
}

// GetProjectContext returns the project block that GetTask returns for a task of the project.
func (s *Service) GetProjectContext(ctx context.Context, project string) (ProjectContext, error) {
	var pc *ProjectContext
	err := s.readTx(ctx, func(tx *txn) error {
		p, err := findNoteProject(ctx, tx, project)
		if err != nil {
			return err
		}
		pc, err = loadProjectContext(ctx, tx, p.ID)
		return err
	})
	if err != nil || pc == nil {
		return ProjectContext{}, err
	}
	return *pc, nil
}

// findNoteProject resolves a project name or id. An empty ref is invalid. It does not mean "no project".
func findNoteProject(ctx context.Context, tx *txn, ref string) (entity, error) {
	if ref = strings.TrimSpace(ref); ref == "" {
		return entity{}, invalid("project", "project is empty")
	}
	return projectTable.find(ctx, tx, ref)
}

// applyNote checks the fields of in and sets them on n. A note with id 0 must get a title.
func applyNote(ctx context.Context, tx *txn, n *Note, in NoteInput) error {
	if in.Title != nil || n.ID == 0 {
		var title string
		if in.Title != nil {
			title = strings.TrimSpace(*in.Title)
		}
		if title == "" {
			return invalid("title", "title is empty")
		}
		if strings.ContainsAny(title, "\r\n") {
			return invalid("title", "title must be one line")
		}
		if err := checkLength("title", title, NoteTitleMax, "; state the fact in one line and put the detail in body"); err != nil {
			return err
		}
		n.Title = title
	}
	if in.Body != nil {
		body := strings.TrimSpace(*in.Body)
		if err := checkLength("body", body, NoteBodyMax, "; keep the fact and the source link, and link to the detail"); err != nil {
			return err
		}
		n.Body = body
	}
	if in.Pinned != nil && *in.Pinned && !n.Pinned {
		if err := checkPinnedLimit(ctx, tx, n.ProjectID); err != nil {
			return err
		}
	}
	if in.Pinned != nil {
		n.Pinned = *in.Pinned
	}
	return nil
}

// checkLength returns an invalid error for field when v has more than limit characters.
// hint is added to the end of the message.
func checkLength(field, v string, limit int, hint string) error {
	if n := utf8.RuneCountInString(v); n > limit {
		return invalid(field, "%s has %d characters, the limit is %d%s", field, n, limit, hint)
	}
	return nil
}

// checkPinnedLimit returns a conflict when the project has PinnedNotesMax or more pinned notes.
func checkPinnedLimit(ctx context.Context, tx *txn, projectID int64) error {
	var n int
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM project_notes WHERE project_id = p.id AND pinned = 1), p.name FROM projects p WHERE p.id = ?",
		projectID).Scan(&n, &name); err != nil {
		return err
	}
	if n >= PinnedNotesMax {
		return conflict("project %q has %d pinned notes, the limit is %d; unpin or merge a note before you pin this one", name, n, PinnedNotesMax)
	}
	return nil
}

func getNote(ctx context.Context, tx *txn, id int64) (Note, error) {
	notes, err := loadNotes(ctx, tx, "WHERE id = ?", id)
	if err != nil {
		return Note{}, err
	}
	if len(notes) == 0 {
		return Note{}, notFound("note %d not found", id)
	}
	return notes[0], nil
}

// loadNotes returns the notes that match where, in standard order. The slice is never nil.
func loadNotes(ctx context.Context, tx *txn, where string, arg any) ([]Note, error) {
	out := []Note{}
	err := eachRow(ctx, tx, noteSelect+where+noteOrder, []any{arg}, func(rows *sql.Rows) error {
		var n Note
		var created, updated string
		if err := rows.Scan(&n.ID, &n.ProjectID, &n.Title, &n.Body, &n.Pinned, &created, &updated); err != nil {
			return err
		}
		var err error
		if n.CreatedAt, err = parseTime(created); err != nil {
			return err
		}
		n.UpdatedAt, err = parseTime(updated)
		out = append(out, n)
		return err
	})
	return out, err
}

// pickNotes returns the notes with the given ids in the order of notes. Duplicate ids count once.
func pickNotes(notes []Note, ids []int64, project string) ([]Note, error) {
	for _, id := range ids {
		if !slices.ContainsFunc(notes, func(n Note) bool { return n.ID == id }) {
			return nil, notFound("note %d not found in project %q", id, project)
		}
	}
	out := []Note{}
	for _, n := range notes {
		if slices.Contains(ids, n.ID) {
			out = append(out, n)
		}
	}
	return out, nil
}

// words splits text into lower-case words at each rune that is not a letter or a digit.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// matchNotes returns at most NoteSearchMax notes that have one or more words of query.
// A query word of one character is dropped. A word of 2 or 3 characters matches an equal
// word. A longer word also matches the start of a word. Notes with more matched words
// come first, and ties keep the order of notes.
func matchNotes(notes []Note, query string) []Note {
	var qs []string
	for _, w := range words(query) {
		if utf8.RuneCountInString(w) > 1 && !slices.Contains(qs, w) {
			qs = append(qs, w)
		}
	}
	type scored struct {
		note  Note
		score int
	}
	var hits []scored
	for _, n := range notes {
		text := words(n.Title + " " + n.Body)
		score := 0
		for _, q := range qs {
			long := utf8.RuneCountInString(q) >= 4
			if slices.ContainsFunc(text, func(w string) bool { return w == q || long && strings.HasPrefix(w, q) }) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, scored{n, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b scored) int { return b.score - a.score })
	out := []Note{}
	for _, h := range hits[:min(len(hits), NoteSearchMax)] {
		out = append(out, h.note)
	}
	return out
}

// loadProjectContext returns the project block of a task.
func loadProjectContext(ctx context.Context, tx *txn, projectID int64) (*ProjectContext, error) {
	p, ok, err := projectTable.get(ctx, tx, "WHERE e.id = ?", projectID)
	if err != nil || !ok {
		return nil, err
	}
	notes, err := loadNotes(ctx, tx, "WHERE project_id = ?", projectID)
	if err != nil {
		return nil, err
	}
	pc := &ProjectContext{Description: p.Description, PinnedNotes: []Note{}, OtherNotes: []NoteRef{}}
	for _, n := range notes {
		if n.Pinned {
			pc.PinnedNotes = append(pc.PinnedNotes, n)
		} else {
			pc.OtherNotes = append(pc.OtherNotes, NoteRef{ID: n.ID, Title: n.Title})
		}
	}
	return pc, nil
}
