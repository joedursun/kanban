package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"strconv"
	"strings"
)

// statusRank is a SQL expression for the board order of t.status.
var statusRank = func() string {
	var b strings.Builder
	b.WriteString("CASE t.status")
	for i, st := range Statuses {
		b.WriteString(" WHEN '" + string(st) + "' THEN " + strconv.Itoa(i))
	}
	return b.String() + " END"
}()

const taskSelect = `SELECT t.id, t.title, t.description, t.status, t.assignee, t.assignee_name, t.position, t.created_at, t.updated_at,
  t.completed_at, p.id, p.name, p.color, r.id, r.name
FROM tasks t LEFT JOIN projects p ON p.id = t.project_id LEFT JOIN roles r ON r.id = t.role_id`

// taskOrder sorts by status, then position. Done sorts by completed_at, newest first.
var taskOrder = " ORDER BY " + statusRank +
	", CASE WHEN t.status = 'done' THEN t.completed_at END DESC, t.position, t.id DESC"

// ListTasks returns tasks with no checklists or comments, sorted by status order, then position.
func (s *Service) ListTasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	var tasks []Task
	err := s.readTx(ctx, func(tx *txn) error {
		where, args, err := s.filterSQL(ctx, tx, f)
		if err != nil {
			return err
		}
		tasks, err = queryTasks(ctx, tx, " WHERE "+where+taskOrder, args...)
		return err
	})
	return tasks, err
}

// filterSQL turns a filter into a WHERE expression on tasks t.
func (s *Service) filterSQL(ctx context.Context, tx *txn, f TaskFilter) (string, []any, error) {
	conds := []string{"1"}
	var args []any
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	switch f.View {
	case "", "active":
		add("t.status != ?", Backlog)
	case "backlog":
		add("t.status = ?", Backlog)
	case "all":
	default:
		return "", nil, invalid("view", "unknown view %q, valid views: %s", f.View, strings.Join(Views, ", "))
	}
	if len(f.Status) > 0 {
		var a []any
		for _, st := range f.Status {
			if err := checkStatus(st); err != nil {
				return "", nil, err
			}
			a = append(a, st)
		}
		add("t.status IN ("+placeholders(len(a))+")", a...)
	}
	if f.Assignee != "" {
		if err := checkActor("assignee", Author(f.Assignee)); err != nil {
			return "", nil, err
		}
		add("t.assignee = ?", f.Assignee)
	}
	// The filter value none is not a valid name. It selects the agent tasks with no name.
	if name := f.AssigneeName; name != "" {
		assignee := cmp.Or(Author(f.Assignee), AuthorAgent)
		if name == noneRef {
			if err := needsAgent(assignee, name); err != nil {
				return "", nil, err
			}
			add("t.assignee = ? AND t.assignee_name = ''", AuthorAgent)
		} else {
			if err := checkAssigneeName(assignee, name); err != nil {
				return "", nil, err
			}
			add("t.assignee_name = ?", name)
		}
	}
	if f.Project != "" {
		id, err := resolveProject(ctx, tx, f.Project)
		if err != nil {
			return "", nil, err
		}
		if id == nil {
			add("t.project_id IS NULL")
		} else {
			add("t.project_id = ?", id)
		}
	}
	for _, ref := range f.Labels {
		l, err := labelTable.find(ctx, tx, ref)
		if err != nil {
			return "", nil, err
		}
		add("EXISTS (SELECT 1 FROM task_labels tl WHERE tl.task_id = t.id AND tl.label_id = ?)", l.ID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		cond := `t.title LIKE ? ESCAPE '\' OR t.description LIKE ? ESCAPE '\'
  OR EXISTS (SELECT 1 FROM task_links l WHERE l.task_id = t.id AND l.label LIKE ? ESCAPE '\')`
		a := []any{like, like, like}
		// A query that is a task ref also matches that one key.
		if id, err := ParseTaskRef(q); err == nil {
			cond, a = "t.id = ? OR "+cond, append([]any{id}, a...)
		}
		add("("+cond+")", a...)
	}
	return strings.Join(conds, " AND "), args, nil
}

// GetTask returns one task with its checklists, comments, role instructions and, for a task with a project, the project block.
func (s *Service) GetTask(ctx context.Context, id int64) (Task, error) {
	var task Task
	err := s.readTx(ctx, func(tx *txn) (err error) {
		if task, err = loadTask(ctx, tx, id); err != nil {
			return err
		}
		if err = loadRoleInstructions(ctx, tx, &task); err != nil || task.Project == nil {
			return err
		}
		task.ProjectContext, err = loadProjectContext(ctx, tx, task.Project.ID)
		return err
	})
	if CodeOf(err) == CodeNotFound {
		err = s.archivedHint(ctx, id, err)
	}
	return task, err
}

func (s *Service) CreateTask(ctx context.Context, in CreateTaskInput) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		title, err := checkTitle(in.Title)
		if err != nil {
			return 0, err
		}
		st := cmp.Or(in.Status, Todo)
		if err := checkStatus(st); err != nil {
			return 0, err
		}
		assignee := cmp.Or(in.Assignee, AuthorUser)
		if err := checkActor("assignee", assignee); err != nil {
			return 0, err
		}
		if err := checkAssigneeName(assignee, in.AssigneeName); err != nil {
			return 0, err
		}
		projectID, err := resolveProject(ctx, tx, in.Project)
		if err != nil {
			return 0, err
		}
		role, err := lookupRole(ctx, tx, in.Role)
		if err != nil {
			return 0, err
		}
		now := s.stamp()
		var completed any
		pos := 0
		if st == Done {
			completed = now
		} else if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tasks WHERE status = ?", st).Scan(&pos); err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO tasks (title, description, status, assignee, assignee_name, position, project_id, role_id, created_at, updated_at, completed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, title, in.Description, st, assignee, in.AssigneeName, pos, projectID, roleID(role), now, now, completed)
		if err != nil {
			return 0, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if err := s.writeTaskLabels(ctx, tx, id, in.Labels); err != nil {
			return 0, err
		}
		if err := writeTaskLinks(ctx, tx, id, in.Links); err != nil {
			return 0, err
		}
		for _, cl := range in.Checklists {
			if err := s.insertChecklist(ctx, tx, id, cl); err != nil {
				return 0, err
			}
		}
		return id, emitCreated(ctx, tx, id, st, pos, assignee, in.AssigneeName, in.Description, role)
	})
}

func (s *Service) UpdateTask(ctx context.Context, id int64, in UpdateTaskInput) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		if err := s.touch(ctx, tx, id); err != nil {
			return 0, err
		}
		old, err := taskRow(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		set := func(col string, v any) error {
			_, err := tx.ExecContext(ctx, "UPDATE tasks SET "+col+" = ? WHERE id = ?", v, id)
			return err
		}
		changes, ref := payload{}, onTask(id)
		if in.Title != nil {
			title, err := checkTitle(*in.Title)
			if err != nil {
				return 0, err
			}
			if title != old.Title {
				if err := set("title", title); err != nil {
					return 0, err
				}
				changes["title"] = change(old.Title, title)
			}
		}
		if in.Description != nil && *in.Description != old.Description {
			if err := set("description", *in.Description); err != nil {
				return 0, err
			}
			changes["description"] = textChange(old.Description, *in.Description)
		}
		if in.Project != nil {
			p, err := lookupProject(ctx, tx, *in.Project)
			if err != nil {
				return 0, err
			}
			if from, to := projectID(old.Project), projectID(p); !sameID(from, to) {
				if err := set("project_id", to); err != nil {
					return 0, err
				}
				changes["project"] = change(eventProject(old.Project), eventProject(p))
				ref.PrevProjectID = from
			}
		}
		if in.Role != nil {
			r, err := lookupRole(ctx, tx, *in.Role)
			if err != nil {
				return 0, err
			}
			if to := roleID(r); !sameID(roleID(old.Role), to) {
				if err := set("role_id", to); err != nil {
					return 0, err
				}
				changes["role"] = change(eventRole(old.Role), eventRole(r))
			}
		}
		if len(changes) > 0 {
			tx.emit(EventTaskUpdated, ref, payload{"changes": changes})
		}
		if in.Assignee != nil || in.AssigneeName != nil {
			assignee, name := old.Assignee, old.AssigneeName
			if in.Assignee != nil {
				if err := checkActor("assignee", *in.Assignee); err != nil {
					return 0, err
				}
				assignee = *in.Assignee
			}
			// An omitted name stays, except that a task of the user has no name.
			if in.AssigneeName != nil {
				name = *in.AssigneeName
			} else if assignee == AuthorUser {
				name = ""
			}
			if err := checkAssigneeName(assignee, name); err != nil {
				return 0, err
			}
			if assignee != old.Assignee || name != old.AssigneeName {
				if _, err := tx.ExecContext(ctx, "UPDATE tasks SET assignee = ?, assignee_name = ? WHERE id = ?", assignee, name, id); err != nil {
					return 0, err
				}
				emitAssigned(tx, id, old.Assignee, assignee, old.AssigneeName, name, "set")
			}
		}
		if in.Labels != nil {
			if err := s.setTaskLabels(ctx, tx, id, *in.Labels); err != nil {
				return 0, err
			}
		}
		if in.Links != nil {
			if err := setTaskLinks(ctx, tx, id, *in.Links); err != nil {
				return 0, err
			}
		}
		return id, nil
	})
}

// DeleteTask deletes a task and emits task.deleted with a snapshot of the task.
func (s *Service) DeleteTask(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *txn) error {
		task, err := taskRow(ctx, tx, id)
		if err != nil {
			return err
		}
		p, err := taskCounts(ctx, tx, task)
		if err != nil {
			return err
		}
		if err := deleteTaskRow(ctx, tx, task); err != nil {
			return err
		}
		tx.emit(EventTaskDeleted, onDeletedTask(task), p)
		return nil
	})
}

// taskCounts returns the event payload of a task that leaves the board: status, assignee, labels and counts.
func taskCounts(ctx context.Context, tx *txn, task Task) (payload, error) {
	var checklists, attachments int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM checklists WHERE task_id = ?),
  (SELECT count(*) FROM attachments WHERE task_id = ?)`, task.ID, task.ID).Scan(&checklists, &attachments); err != nil {
		return nil, err
	}
	p := payload{"status": task.Status, "assignee": task.Assignee, "assignee_name": task.AssigneeName, "counts": payload{
		"comments": task.CommentCount, "checklists": checklists, "items": task.ChecklistProgress.Total, "attachments": attachments,
	}}
	cutList(p, "labels", labelNamesOf(task.Labels))
	return p, nil
}

// deleteTaskRow deletes the live row of task and closes the gap in its column.
func deleteTaskRow(ctx context.Context, tx *txn, task Task) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM tasks WHERE id = ?", task.ID); err != nil {
		return err
	}
	return closeGap(ctx, tx, task.Status, task.Position)
}

// emitCreated emits task.created with a snapshot of the new task. It emits no child events.
func emitCreated(ctx context.Context, tx *txn, id int64, st Status, pos int, assignee Author, name, description string, role *RoleRef) error {
	labels, err := taskLabelNames(ctx, tx, id)
	if err != nil {
		return err
	}
	links, err := taskLinks(ctx, tx, id)
	if err != nil {
		return err
	}
	cls, err := loadChecklists(ctx, tx, id)
	if err != nil {
		return err
	}
	snap := make([]payload, len(cls))
	for i, cl := range cls {
		items := make([]payload, len(cl.Items))
		for j, it := range cl.Items {
			items[j] = payload{"id": it.ID, "text": it.Text}
		}
		snap[i] = payload{"id": cl.ID, "title": cl.Title, "ordered": cl.Ordered}
		cutList(snap[i], "items", items)
	}
	p := payload{"status": st, "position": pos, "assignee": assignee, "assignee_name": name, "role": eventRole(role)}
	cutText(p, "description", description)
	cutList(p, "labels", labels)
	cutList(p, "links", links)
	cutList(p, "checklists", snap)
	tx.emit(EventTaskCreated, onTask(id), p)
	return nil
}

func labelNamesOf(labels []Label) []string {
	out := make([]string, len(labels))
	for i, l := range labels {
		out[i] = l.Name
	}
	return out
}

func projectID(p *ProjectRef) *int64 {
	if p == nil {
		return nil
	}
	return &p.ID
}

func sameID(a, b *int64) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

// eventProject is the {id, name} form of a project in a payload, or nil for no project.
func eventProject(p *ProjectRef) any {
	if p == nil {
		return nil
	}
	return payload{"id": p.ID, "name": p.Name}
}

// touch sets updated_at of a task and returns not_found when it does not exist.
func (s *Service) touch(ctx context.Context, tx *txn, id int64) error {
	res, err := tx.ExecContext(ctx, "UPDATE tasks SET updated_at = ? WHERE id = ?", s.stamp(), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return taskNotFound(id)
	}
	return nil
}

// touchOwner reads the task id of row id in table, and sets the task's updated_at.
// what names the row in the not_found error.
func (s *Service) touchOwner(ctx context.Context, tx *txn, table, what string, id int64) (int64, error) {
	var taskID int64
	err := tx.QueryRowContext(ctx, "SELECT task_id FROM "+table+" WHERE id = ?", id).Scan(&taskID)
	if err == sql.ErrNoRows {
		return 0, notFound("%s %d not found", what, id)
	}
	if err != nil {
		return 0, err
	}
	return taskID, s.touch(ctx, tx, taskID)
}

func taskNotFound(id int64) error { return notFound("task %s not found", TaskKey(id)) }

func checkTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", invalid("title", "title is empty")
	}
	return title, nil
}

// resolveProject returns the project id for a ref, or nil for a ref that means no project.
func resolveProject(ctx context.Context, tx *txn, ref string) (any, error) {
	p, err := lookupProject(ctx, tx, ref)
	if p == nil {
		return nil, err
	}
	return p.ID, nil
}

// lookupProject returns the project for a ref, or nil for a ref that means no project.
func lookupProject(ctx context.Context, tx *txn, ref string) (*ProjectRef, error) {
	if isNoneRef(ref) {
		return nil, nil
	}
	e, err := projectTable.find(ctx, tx, strings.TrimSpace(ref))
	if err != nil {
		return nil, err
	}
	return &ProjectRef{ID: e.ID, Name: e.Name, Color: e.Color}, nil
}

// taskRow returns one task with no checklists and no comments.
func taskRow(ctx context.Context, tx *txn, id int64) (Task, error) {
	tasks, err := queryTasks(ctx, tx, " WHERE t.id = ?", id)
	if err != nil {
		return Task{}, err
	}
	if len(tasks) == 0 {
		return Task{}, taskNotFound(id)
	}
	return tasks[0], nil
}

// loadTask returns one task with its checklists and comments.
func loadTask(ctx context.Context, tx *txn, id int64) (Task, error) {
	task, err := taskRow(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if task.Checklists, err = loadChecklists(ctx, tx, id); err != nil {
		return Task{}, err
	}
	task.Comments, err = loadComments(ctx, tx, id)
	return task, err
}

// queryTasks runs taskSelect with a suffix and fills labels, links, checklist progress, and comment counts.
func queryTasks(ctx context.Context, tx *txn, suffix string, args ...any) ([]Task, error) {
	rows, err := tx.QueryContext(ctx, taskSelect+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	index := map[int64]int{}
	for rows.Next() {
		var t Task
		var created, updated string
		var completed, pName, pColor, rName sql.NullString
		var pID, rID sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Title, &t.Description, &t.Status, &t.Assignee, &t.AssigneeName, &t.Position, &created, &updated,
			&completed, &pID, &pName, &pColor, &rID, &rName); err != nil {
			return nil, err
		}
		t.Key = TaskKey(t.ID)
		if t.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		if t.UpdatedAt, err = parseTime(updated); err != nil {
			return nil, err
		}
		if completed.Valid {
			c, err := parseTime(completed.String)
			if err != nil {
				return nil, err
			}
			t.CompletedAt = &c
		}
		if pID.Valid {
			t.Project = &ProjectRef{ID: pID.Int64, Name: pName.String, Color: pColor.String}
		}
		if rID.Valid {
			t.Role = &RoleRef{ID: rID.Int64, Name: rName.String}
		}
		t.Labels, t.Links = []Label{}, []Link{}
		index[t.ID] = len(tasks)
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil || len(tasks) == 0 {
		return tasks, err
	}
	rows.Close()

	ids := make([]any, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	in := " IN (" + placeholders(len(ids)) + ")"
	if err := eachRow(ctx, tx, "SELECT tl.task_id, l.id, l.name, l.color FROM task_labels tl JOIN labels l ON l.id = tl.label_id WHERE tl.task_id"+in+" ORDER BY l.name, l.id", ids,
		func(rows *sql.Rows) error {
			var tid int64
			var l Label
			if err := rows.Scan(&tid, &l.ID, &l.Name, &l.Color); err != nil {
				return err
			}
			t := &tasks[index[tid]]
			t.Labels = append(t.Labels, l)
			return nil
		}); err != nil {
		return nil, err
	}
	if err := eachRow(ctx, tx, "SELECT task_id, kind, label, url FROM task_links WHERE task_id"+in+" ORDER BY position", ids,
		func(rows *sql.Rows) error {
			var tid int64
			var l Link
			if err := rows.Scan(&tid, &l.Kind, &l.Label, &l.URL); err != nil {
				return err
			}
			t := &tasks[index[tid]]
			t.Links = append(t.Links, l)
			return nil
		}); err != nil {
		return nil, err
	}
	err = eachRow(ctx, tx, `SELECT c.task_id, count(*), coalesce(sum(i.done), 0) FROM checklists c
JOIN checklist_items i ON i.checklist_id = c.id WHERE c.task_id`+in+" GROUP BY c.task_id", ids,
		func(rows *sql.Rows) error {
			var tid int64
			var p Progress
			if err := rows.Scan(&tid, &p.Total, &p.Done); err != nil {
				return err
			}
			tasks[index[tid]].ChecklistProgress = p
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = eachRow(ctx, tx, "SELECT task_id, count(*) FROM comments WHERE task_id"+in+" GROUP BY task_id", ids,
		func(rows *sql.Rows) error {
			var tid int64
			var n int
			if err := rows.Scan(&tid, &n); err != nil {
				return err
			}
			tasks[index[tid]].CommentCount = n
			return nil
		})
	return tasks, err
}

// eachRow runs query and calls fn for each row.
func eachRow(ctx context.Context, tx querier, query string, args []any, fn func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// queryIDs runs query and returns the ids in its first column. The slice is never nil.
func queryIDs(ctx context.Context, tx querier, query string, args ...any) ([]int64, error) {
	ids := []int64{}
	err := eachRow(ctx, tx, query, args, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		ids = append(ids, id)
		return err
	})
	return ids, err
}
