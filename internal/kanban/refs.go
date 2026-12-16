package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
)

// KeyPrefix is the prefix of a task key, as in "K-12".
const KeyPrefix = "K"

// TaskKey returns the display key of a task id, for example "K-12".
func TaskKey(id int64) string { return KeyPrefix + "-" + strconv.FormatInt(id, 10) }

var taskRefRE = regexp.MustCompile(`(?i)^(?:` + KeyPrefix + `-)?([0-9]+)$`)

// ParseTaskRef accepts "K-12", "k-12" or "12" and returns 12.
// It returns an *Error with code invalid on failure.
func ParseTaskRef(ref string) (int64, error) {
	if m := taskRefRE.FindStringSubmatch(strings.TrimSpace(ref)); m != nil {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 {
			return id, nil
		}
	}
	return 0, invalid("task", "invalid task reference %q, want a key such as %s or a number", ref, TaskKey(12))
}

// entity is the shared shape of a project, a label and a role.
type entity struct {
	ID          int64
	Name        string
	Color       string // "" for a role
	Description string // the instructions of a role; "" for a label
	Count       int    // open tasks for a project, 0 for a label and a role
}

// entityTable describes a table of named entities.
type entityTable struct {
	kind    string // "project", "label" or "role"
	table   string
	count   string // SQL expression for entity.Count, with the row aliased as e
	desc    string // SQL expression for entity.Description
	colored bool   // the table has a color column
}

var (
	projectTable = entityTable{"project", "projects",
		"(SELECT count(*) FROM tasks t WHERE t.project_id = e.id AND t.status != 'done')", "e.description", true}
	labelTable = entityTable{"label", "labels", "0", "''", true}
	roleTable  = entityTable{"role", "roles", "0", "e.instructions", false}
)

var hexColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// noneRef is the ref that means no project or no role. In a task filter it also means the agent tasks with no worker name.
const noneRef = "none"

// isNoneRef reports whether ref means no entity: "", "0" or "none".
func isNoneRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return ref == "" || ref == "0" || strings.EqualFold(ref, noneRef)
}

func (et entityTable) selectSQL() string {
	color := "''"
	if et.colored {
		color = "e.color"
	}
	return "SELECT e.id, e.name, " + color + ", " + et.desc + ", " + et.count + " FROM " + et.table + " e "
}

func scanEntity(row interface{ Scan(...any) error }) (entity, error) {
	var e entity
	err := row.Scan(&e.ID, &e.Name, &e.Color, &e.Description, &e.Count)
	return e, err
}

func (et entityTable) list(ctx context.Context, db *sql.DB) ([]entity, error) {
	rows, err := db.QueryContext(ctx, et.selectSQL()+"ORDER BY e.name, e.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []entity{}
	for rows.Next() {
		e, err := scanEntity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (et entityTable) get(ctx context.Context, tx *txn, where string, arg any) (entity, bool, error) {
	e, err := scanEntity(tx.QueryRowContext(ctx, et.selectSQL()+where, arg))
	if err == sql.ErrNoRows {
		return e, false, nil
	}
	return e, err == nil, err
}

// byName looks up an entity by name, ignoring case.
func (et entityTable) byName(ctx context.Context, tx *txn, name string) (entity, bool, error) {
	return et.get(ctx, tx, "WHERE e.name = ?", strings.TrimSpace(name))
}

// find resolves a reference. An all-digit ref that is an existing id wins over a name.
func (et entityTable) find(ctx context.Context, tx *txn, ref string) (entity, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		if e, ok, err := et.get(ctx, tx, "WHERE e.id = ?", id); ok || err != nil {
			return e, err
		}
	}
	e, ok, err := et.byName(ctx, tx, ref)
	if !ok && err == nil {
		err = notFound("%s %q not found", et.kind, ref)
	}
	return e, err
}

// save creates an entity when id is 0 and updates it otherwise. An empty name or color keeps the old value.
// A table with no color ignores color.
// It returns the entity before and after the write. old is the zero entity for a create.
func (et entityTable) save(ctx context.Context, tx *txn, now string, id int64, name, color string) (old, e entity, err error) {
	name = strings.TrimSpace(name)
	if digitsRE.MatchString(name) || strings.EqualFold(name, noneRef) {
		return old, e, invalid("name", "%s name %q is not allowed, because it reads as an id or as %q", et.kind, name, noneRef)
	}
	if id != 0 {
		var ok bool
		if old, ok, err = et.get(ctx, tx, "WHERE e.id = ?", id); err != nil {
			return old, e, err
		} else if !ok {
			return old, e, notFound("%s %d not found", et.kind, id)
		}
		name, color = cmp.Or(name, old.Name), cmp.Or(color, old.Color)
	}
	if name == "" {
		return old, e, invalid("name", "%s name is empty", et.kind)
	}
	if !et.colored {
		color = ""
	} else if color == "" {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+et.table).Scan(&n); err != nil {
			return old, e, err
		}
		color = Palette[n%len(Palette)]
	}
	if et.colored && !hexColorRE.MatchString(color) {
		return old, e, invalid("color", "invalid color %q, want #rrggbb", color)
	}
	if dup, ok, err := et.byName(ctx, tx, name); err != nil {
		return old, e, err
	} else if ok && dup.ID != id {
		return old, e, conflict("a %s named %q already exists", et.kind, dup.Name)
	}
	cols, sets, args := "name", "name = ?", []any{name}
	if et.colored {
		cols, sets, args = "name, color", "name = ?, color = ?", append(args, color)
	}
	if id == 0 {
		res, err := tx.ExecContext(ctx, "INSERT INTO "+et.table+" ("+cols+", created_at) VALUES ("+placeholders(len(args)+1)+")",
			append(args, now)...)
		if err != nil {
			return old, e, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return old, e, err
		}
	} else if _, err := tx.ExecContext(ctx, "UPDATE "+et.table+" SET "+sets+" WHERE id = ?",
		append(args, id)...); err != nil {
		return old, e, err
	}
	e, _, err = et.get(ctx, tx, "WHERE e.id = ?", id)
	return old, e, err
}

// delete deletes an entity and returns it as it was before the delete.
func (et entityTable) delete(ctx context.Context, tx *txn, id int64) (entity, error) {
	e, ok, err := et.get(ctx, tx, "WHERE e.id = ?", id)
	if err != nil {
		return e, err
	} else if !ok {
		return e, notFound("%s %d not found", et.kind, id)
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM "+et.table+" WHERE id = ?", id)
	return e, err
}

// entityChanges returns the {from, to} diff of each field that differs between old and e.
func entityChanges(old, e entity) payload {
	changes := payload{}
	if old.Name != e.Name {
		changes["name"] = change(old.Name, e.Name)
	}
	if old.Color != e.Color {
		changes["color"] = change(old.Color, e.Color)
	}
	if old.Description != e.Description {
		changes["description"] = textChange(old.Description, e.Description)
	}
	return changes
}
