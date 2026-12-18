package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// snippetMax is the most characters of Match.Before+Hit+After.
const snippetMax = 160

// maxQuery is the most characters of a search query (12.48).
const maxQuery = 500

// ParseTimeParam parses an optional time parameter of an archive search: an RFC3339 time, or YYYY-MM-DD
// as a UTC day. REST and MCP use it. "" gives nil.
func ParseTimeParam(field, v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t, nil
		}
	}
	return nil, invalid(field, "invalid %s %q; want an RFC3339 time or YYYY-MM-DD", field, v)
}

// noneSkips is the result of a restore or delete in state none: each id is not found (12.36).
func noneSkips(ids []int64) BulkResult {
	res := newBulk()
	for _, id := range ids {
		res.skip(id, archivedNotFound(id))
	}
	return res
}

// tokenRune reports whether r is part of a search token, as in the unicode61 tokenizer of FTS5.
func tokenRune(r rune) bool { return unicode.In(r, unicode.L, unicode.N, unicode.Mn, unicode.Co) }

// queryTerms splits q on white space. Each term is the lower case tokens of one word. A word with no token is dropped.
func queryTerms(q string) [][]string {
	var terms [][]string
	for _, w := range strings.Fields(q) {
		if toks := strings.FieldsFunc(strings.ToLower(w), func(r rune) bool { return !tokenRune(r) }); len(toks) > 0 {
			terms = append(terms, toks)
		}
	}
	return terms
}

// ftsQuery returns the MATCH text of terms. Each term is a prefix phrase, and all terms must match.
// The tokens hold only letters and digits, so user text never becomes FTS5 syntax.
func ftsQuery(terms [][]string) string {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = `"` + strings.Join(t, " ") + `"*`
	}
	return strings.Join(parts, " ")
}

// latinBase holds the base letter of each rune from U+00C0 to U+024F, or '.' when the rune has no diacritic to remove.
const latinBase = "AAAAAA.CEEEEIIII.NOOOOO..UUUUY..aaaaaa.ceeeeiiii.nooooo..uuuuy.y" +
	"AaAaAaCcCcCcCcDd..EeEeEeEeEeGgGgGgGgHh..IiIiIiIiI...JjKk.LlLlLl." +
	"...NnNnNn...OoOoOo..RrRrRrSsSsSsSsTtTt..UuUuUuUuUuUuWwYyYZzZzZz." +
	"................................Oo.............Uu..............." +
	".............AaIiOoUuUuUuUuUu.AaAa....GgKkOoOo..j...Gg..NnAa...." +
	"AaAaEeEeIiIiOoOoRrRrUuUuSsTt..Hh......AaEeOoOoOoOoYy............" +
	"................"

// fold returns s in lower case with no diacritics on Latin letters, as the search index compares words (12.48).
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if i := int(r) - 0xC0; i >= 0 && i < len(latinBase) && latinBase[i] != '.' {
			return rune(latinBase[i])
		}
		return r
	}, strings.ToLower(s))
}

// matchSnippet finds the first word of text that starts with one of toks. It returns the line of the hit
// cut to snippetMax characters around it, or nil.
func matchSnippet(field, text string, toks []string) *Match {
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		rs := []rune(line)
		for i := 0; i < len(rs); i++ {
			if !tokenRune(rs[i]) || i > 0 && tokenRune(rs[i-1]) {
				continue
			}
			for _, tok := range toks {
				n := utf8.RuneCountInString(tok)
				if i+n <= len(rs) && fold(string(rs[i:i+n])) == fold(tok) {
					room := max(snippetMax-n, 0)
					before := min(i, max(room/2, room-(len(rs)-i-n)))
					after := min(len(rs)-i-n, room-before)
					return &Match{Field: field, Before: string(rs[i-before : i]), Hit: string(rs[i : i+n]), After: string(rs[i+n : i+n+after])}
				}
			}
		}
	}
	return nil
}

// docMatch returns the first hit of toks in d outside the title, in the order description, comments,
// checklists, link labels. It returns nil when the title has a hit.
func docMatch(d archiveDoc, toks []string) *Match {
	if matchSnippet("title", d.Task.Title, toks) != nil {
		return nil
	}
	if m := matchSnippet("description", d.Task.Description, toks); m != nil {
		return m
	}
	for _, c := range d.Comments {
		if m := matchSnippet("comment", c.Body, toks); m != nil {
			return m
		}
	}
	for _, cl := range d.Checklists {
		if m := matchSnippet("checklist", cl.Title, toks); m != nil {
			return m
		}
		for _, it := range cl.Items {
			if m := matchSnippet("checklist", it.Text, toks); m != nil {
				return m
			}
		}
	}
	for _, l := range d.Links {
		if m := matchSnippet("link", l.Label, toks); m != nil {
			return m
		}
	}
	return nil
}

// sqlStamp returns t as stored text, rounded up to the next second. Stored times have whole seconds,
// so a stored time s is at or after t when s >= sqlStamp(t).
func sqlStamp(t time.Time) string {
	if t.Truncate(time.Second).Before(t) {
		t = t.Add(time.Second)
	}
	return formatTime(t)
}

// parsePageCursor reads a next_cursor: the archived_at text and the id of the last row of a page.
func parsePageCursor(c string) (string, int64, error) {
	at, idText, ok := strings.Cut(c, ",")
	t, tErr := parseTime(at)
	id, idErr := strconv.ParseInt(idText, 10, 64)
	if !ok || tErr != nil || idErr != nil || id <= 0 {
		return "", 0, invalid("cursor", "invalid cursor %q; pass the next_cursor of the earlier page", c)
	}
	return formatTime(t), id, nil
}

// archiveWhere turns f into a WHERE expression on archived_tasks a. It reads the live file for project and label refs.
func (s *Service) archiveWhere(ctx context.Context, f ArchiveFilter) (string, []any, [][]string, error) {
	conds := []string{"1"}
	var args []any
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	var terms [][]string
	if q := strings.TrimSpace(f.Query); q != "" {
		terms = queryTerms(q)
		cond := "a.id IN (SELECT rowid FROM archive_fts WHERE archive_fts MATCH ?)"
		a := []any{ftsQuery(terms)}
		if len(terms) == 0 {
			cond, a = "0", nil // 12.39: text with no letter or digit matches nothing
		}
		if id, err := ParseTaskRef(q); err == nil {
			cond, a = "(a.id = ? OR "+cond+")", append([]any{id}, a...)
		}
		add(cond, a...)
	}
	for _, r := range []struct {
		col, op string
		t       *time.Time
	}{
		{"created_at", ">=", f.CreatedFrom}, {"created_at", "<", f.CreatedTo},
		{"archived_at", ">=", f.ArchivedFrom}, {"archived_at", "<", f.ArchivedTo},
	} {
		if r.t != nil {
			add("a."+r.col+" "+r.op+" ?", sqlStamp(*r.t))
		}
	}
	if strings.TrimSpace(f.Project) == "" && len(f.Labels) == 0 {
		return strings.Join(conds, " AND "), args, terms, nil
	}
	err := s.readTx(ctx, func(tx *txn) error {
		if ref := strings.TrimSpace(f.Project); ref != "" {
			// A live project matches its archived rows by id and created_at, also after a rename, and by its name.
			// A ref that is not a live project matches the archived name.
			p, err := lookupProject(ctx, tx, ref)
			switch {
			case p != nil:
				var created string
				if err := tx.QueryRowContext(ctx, "SELECT created_at FROM projects WHERE id = ?", p.ID).Scan(&created); err != nil {
					return err
				}
				add("((a.project_id = ? AND a.project_created_at = ?) OR a.project_name = ? COLLATE NOCASE)", p.ID, created, p.Name)
			case CodeOf(err) == CodeNotFound:
				add("a.project_name = ? COLLATE NOCASE", ref)
			case err != nil:
				return err
			default:
				add("a.project_name IS NULL")
			}
		}
		for _, ref := range f.Labels {
			name := strings.TrimSpace(ref)
			l, err := labelTable.find(ctx, tx, name)
			if err == nil {
				name = l.Name
			} else if CodeOf(err) != CodeNotFound {
				return err
			}
			add("EXISTS (SELECT 1 FROM archived_labels l WHERE l.task_id = a.id AND l.name = ?)", name)
		}
		return nil
	})
	return strings.Join(conds, " AND "), args, terms, err
}

// SearchArchive returns one page of archived tasks that match f (5.3). Any actor can read.
// With no archive yet, the page is empty.
func (s *Service) SearchArchive(ctx context.Context, f ArchiveFilter) (ArchivePage, error) {
	page := ArchivePage{Tasks: []ArchivedSummary{}}
	if n := utf8.RuneCountInString(f.Query); n > maxQuery {
		return page, invalid("q", "the query has %d characters; the limit is %d", n, maxQuery)
	}
	if f.Limit < 0 || f.Limit > MaxArchivePage {
		return page, invalid("limit", "limit must be 0 to %d", MaxArchivePage)
	}
	limit := cmp.Or(f.Limit, DefaultArchivePage)
	var curAt string
	var curID int64
	if f.Cursor != "" {
		var err error
		if curAt, curID, err = parsePageCursor(f.Cursor); err != nil {
			return page, err
		}
	}
	where, args, terms, err := s.archiveWhere(ctx, f)
	if err != nil {
		return page, err
	}
	arc, err := s.archive(ctx, false)
	if err == errNoArchive {
		return page, nil
	} else if err != nil {
		return page, err
	}

	var toks []string
	for _, t := range terms {
		toks = append(toks, t...)
	}
	docCols := "NULL, NULL"
	if len(toks) > 0 {
		docCols = "a.sha256, a.doc"
	}
	pageWhere, pageArgs := where, args
	if f.Cursor != "" {
		pageWhere, pageArgs = where+" AND (a.archived_at, a.id) < (?, ?)", append(append([]any{}, args...), curAt, curID)
	}
	var stamps []string
	err = s.arcRead(ctx, arc, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM archived_tasks a WHERE "+where, args...).Scan(&page.Total); err != nil {
			return err
		}
		return eachRow(ctx, tx, `SELECT a.id, a.title, a.status, a.assignee, a.assignee_name, a.project_id, a.project_name, a.project_color,
  a.comment_count, a.attachment_count, a.created_at, a.completed_at, a.archived_at, `+docCols+`
FROM archived_tasks a WHERE `+pageWhere+" ORDER BY a.archived_at DESC, a.id DESC LIMIT "+strconv.Itoa(limit+1), pageArgs,
			func(rows *sql.Rows) error {
				var r ArchivedSummary
				var pID sql.NullInt64
				var pName, pColor, completed sql.NullString
				var created, archived string
				var sum, doc []byte
				if err := rows.Scan(&r.ID, &r.Title, &r.Status, &r.Assignee, &r.AssigneeName, &pID, &pName, &pColor,
					&r.CommentCount, &r.AttachmentCount, &created, &completed, &archived, &sum, &doc); err != nil {
					return err
				}
				r.Key, r.Labels = TaskKey(r.ID), []ArchivedLabel{}
				if pName.Valid {
					r.Project = &ProjectRef{ID: pID.Int64, Name: pName.String, Color: pColor.String}
				}
				var err error
				if r.CreatedAt, r.CompletedAt, r.ArchivedAt, err = arcTimes(created, completed, archived); err != nil {
					return err
				}
				// A row that fails its check still shows. It only has no snippet.
				if len(toks) > 0 {
					if d, err := decodeDoc(doc, sum); err == nil {
						r.Match = docMatch(d, toks)
					}
				}
				page.Tasks = append(page.Tasks, r)
				stamps = append(stamps, archived)
				return nil
			})
	})
	if err != nil {
		return page, s.arcFail(ctx, err)
	}
	if len(page.Tasks) > limit {
		page.Tasks, stamps = page.Tasks[:limit], stamps[:limit]
		last := page.Tasks[limit-1]
		page.NextCursor = stamps[limit-1] + "," + strconv.FormatInt(last.ID, 10)
	}
	if len(page.Tasks) == 0 {
		return page, nil
	}
	ids := make([]any, len(page.Tasks))
	index := map[int64]int{}
	for i, r := range page.Tasks {
		ids[i], index[r.ID] = r.ID, i
	}
	if err := s.arcRead(ctx, arc, func(tx *sql.Tx) error {
		return eachRow(ctx, tx, "SELECT task_id, name, color FROM archived_labels WHERE task_id IN ("+placeholders(len(ids))+") ORDER BY task_id, name",
			ids, func(rows *sql.Rows) error {
				var id int64
				var l ArchivedLabel
				if err := rows.Scan(&id, &l.Name, &l.Color); err != nil {
					return err
				}
				r := &page.Tasks[index[id]]
				r.Labels = append(r.Labels, l)
				return nil
			})
	}); err != nil {
		return page, s.arcFail(ctx, err)
	}
	live, err := queryIDs(ctx, s.db, "SELECT id FROM tasks WHERE id IN ("+placeholders(len(ids))+")", ids...)
	for _, id := range live {
		page.Tasks[index[id]].OnBoard = true
	}
	return page, err
}

// arcRead runs fn in one read transaction of the archive, so the count and the page agree.
func (s *Service) arcRead(ctx context.Context, arc *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := arc.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}

// arcTimes parses the stored created_at, completed_at and archived_at of an archive row.
func arcTimes(created string, completed sql.NullString, archived string) (time.Time, *time.Time, time.Time, error) {
	c, cErr := parseTime(created)
	a, aErr := parseTime(archived)
	var done *string
	if completed.Valid {
		done = &completed.String
	}
	d, dErr := optTime(done)
	return c, d, a, errors.Join(cErr, aErr, dErr)
}

// optTime parses an optional stored time.
func optTime(v *string) (*time.Time, error) {
	if v == nil {
		return nil, nil
	}
	t, err := parseTime(*v)
	return &t, err
}

// GetArchivedTask returns one archived task with its content (plan 2). Any actor can read.
func (s *Service) GetArchivedTask(ctx context.Context, id int64) (ArchivedTask, error) {
	arc, err := s.archive(ctx, false)
	if err == errNoArchive {
		return ArchivedTask{}, archivedNotFound(id)
	} else if err != nil {
		return ArchivedTask{}, err
	}
	var archivedAt string
	var sum, doc []byte
	err = arc.QueryRowContext(ctx, "SELECT archived_at, sha256, doc FROM archived_tasks WHERE id = ?", id).Scan(&archivedAt, &sum, &doc)
	if err == sql.ErrNoRows {
		return ArchivedTask{}, archivedNotFound(id)
	} else if err != nil {
		return ArchivedTask{}, s.arcFail(ctx, err)
	}
	d, err := decodeDoc(doc, sum)
	if err != nil {
		return ArchivedTask{}, err
	}
	at, err := archivedTask(d)
	if err != nil {
		return at, err
	}
	if at.ArchivedAt, err = parseTime(archivedAt); err != nil {
		return at, err
	}
	// The role shows its current name with no instructions.
	if at.Role, err = liveRole(ctx, s.db, d.Role); err != nil {
		return at, err
	}
	live, err := queryIDs(ctx, s.db, "SELECT id FROM tasks WHERE id = ?", id)
	at.OnBoard = len(live) > 0
	return at, err
}

// archivedTask builds the task of a doc as GetTask shows a live task.
func archivedTask(d archiveDoc) (ArchivedTask, error) {
	t := d.Task
	at := ArchivedTask{Labels: d.Labels, Attachments: []Attachment{}}
	if at.Labels == nil {
		at.Labels = []ArchivedLabel{}
	}
	task := &at.Task
	*task = Task{ID: t.ID, Key: TaskKey(t.ID), Title: t.Title, Description: t.Description, Status: t.Status, Assignee: t.Assignee,
		AssigneeName: t.AssigneeName, Links: d.Links, CommentCount: len(d.Comments), Checklists: []Checklist{}, Comments: []Thread{}}
	if task.Links == nil {
		task.Links = []Link{}
	}
	if p := d.Project; p != nil {
		task.Project = &ProjectRef{ID: p.ID, Name: p.Name, Color: p.Color}
	}
	var err error
	if task.CreatedAt, err = parseTime(t.CreatedAt); err != nil {
		return at, err
	}
	if task.UpdatedAt, err = parseTime(t.UpdatedAt); err != nil {
		return at, err
	}
	if task.CompletedAt, err = optTime(t.CompletedAt); err != nil {
		return at, err
	}
	for _, dc := range d.Checklists {
		cl := Checklist{ID: dc.ID, Title: dc.Title, Ordered: dc.Ordered, Items: make([]Item, len(dc.Items))}
		for i, it := range dc.Items {
			cl.Items[i] = Item{ID: it.ID, Text: it.Text, Done: it.Done}
			task.ChecklistProgress.Total++
			if it.Done {
				task.ChecklistProgress.Done++
			}
		}
		markNext(&cl)
		task.Checklists = append(task.Checklists, cl)
	}
	index := map[int64]int{}
	for _, dc := range d.Comments {
		c := Comment{ID: dc.ID, Author: dc.Author, Body: dc.Body}
		if c.CreatedAt, err = parseTime(dc.CreatedAt); err != nil {
			return at, err
		}
		if c.EditedAt, err = optTime(dc.EditedAt); err != nil {
			return at, err
		}
		task.Comments = addToThread(task.Comments, index, c, dc.ParentID)
	}
	for _, a := range d.Attachments {
		created, err := parseTime(a.CreatedAt)
		if err != nil {
			return at, err
		}
		at.Attachments = append(at.Attachments, Attachment{ID: a.ID, TaskID: t.ID, Name: a.Name, ContentType: a.ContentType,
			Size: a.Size, URL: attachmentURL(a.ID), CreatedAt: created})
	}
	return at, nil
}

// ArchivePreview counts the live tasks of one column that a bulk archive takes, with the board filters
// and an age limit (plan 2, 12.38). It reads only the live file. Any actor can read.
func (s *Service) ArchivePreview(ctx context.Context, in ArchivePreviewInput) (ArchivePreview, error) {
	clock := map[Status]string{Done: "t.completed_at", Backlog: "t.updated_at"}[in.Status]
	if clock == "" {
		return ArchivePreview{}, invalid("status", "status must be %s or %s", Done, Backlog)
	}
	if in.OlderThanDays < 0 || in.OlderThanDays > AutoArchiveDaysMax {
		return ArchivePreview{}, invalid("older_than_days", "older_than_days must be 0 to %d", AutoArchiveDaysMax)
	}
	p := ArchivePreview{Status: in.Status, IDs: []int64{}}
	err := s.readTx(ctx, func(tx *txn) error {
		f := in.Filter
		f.View, f.Status = "all", []Status{in.Status}
		where, args, err := s.filterSQL(ctx, tx, f)
		if err != nil {
			return err
		}
		// Strict: a task exactly N days old stays.
		if days := in.OlderThanDays; days > 0 {
			where += " AND " + clock + " < ?"
			args = append(args, formatTime(s.now().Add(-time.Duration(days)*24*time.Hour)))
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tasks t WHERE "+where, args...).Scan(&p.Count); err != nil {
			return err
		}
		sel := " FROM tasks t WHERE " + where + " ORDER BY " + clock + ", t.id LIMIT " + strconv.Itoa(MaxBulkIDs)
		projects := map[int64]bool{}
		var from, to string
		if err := eachRow(ctx, tx, "SELECT t.id, t.project_id, coalesce("+clock+", '')"+sel, args, func(rows *sql.Rows) error {
			var id int64
			var project sql.NullInt64
			var at string
			if err := rows.Scan(&id, &project, &at); err != nil {
				return err
			}
			p.IDs = append(p.IDs, id)
			if project.Valid {
				projects[project.Int64] = true
			}
			if at != "" && (from == "" || at < from) {
				from = at
			}
			to = max(to, at)
			return nil
		}); err != nil {
			return err
		}
		p.Projects, p.Truncated = len(projects), p.Count > len(p.IDs)
		if p.From, err = optTime(nonEmpty(from)); err != nil {
			return err
		}
		if p.To, err = optTime(nonEmpty(to)); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "WITH sel AS (SELECT t.id"+sel+`)
SELECT (SELECT count(*) FROM comments WHERE task_id IN sel), (SELECT count(*) FROM attachments WHERE task_id IN sel)`, args...).
			Scan(&p.Comments, &p.Attachments)
	})
	return p, err
}

// nonEmpty returns &v, or nil for "".
func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
