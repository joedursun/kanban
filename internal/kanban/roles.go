package kanban

import (
	"context"
	"database/sql"
	"strings"
)

func toRole(e entity) Role { return Role{ID: e.ID, Name: e.Name, Instructions: e.Description} }

// ListRoles returns all roles sorted by name. The slice is never nil.
func (s *Service) ListRoles(ctx context.Context) ([]Role, error) {
	es, err := roleTable.list(ctx, s.db)
	out := make([]Role, len(es))
	for i, e := range es {
		out[i] = toRole(e)
	}
	return out, err
}

// checkRoleWriter returns a forbidden error when the actor is an agent.
func checkRoleWriter(ctx context.Context) error {
	if ActorFrom(ctx).Kind != AuthorUser {
		return forbidden("only the user can create, edit or delete a role")
	}
	return nil
}

// SaveRole creates a role when in.ID is 0 and updates it otherwise. Only the user can save a role.
func (s *Service) SaveRole(ctx context.Context, in RoleInput) (Role, error) {
	if err := checkRoleWriter(ctx); err != nil {
		return Role{}, err
	}
	if err := checkLength("name", strings.TrimSpace(in.Name), RoleNameMax, ""); err != nil {
		return Role{}, err
	}
	var steps string
	if in.Instructions != nil {
		steps = strings.TrimSpace(*in.Instructions)
		if err := checkLength("instructions", steps, RoleInstructionsMax,
			"; put a longer procedure in a repo file or a skill, and name it in the role"); err != nil {
			return Role{}, err
		}
	}
	var r Role
	err := s.inTx(ctx, func(tx *txn) error {
		old, e, err := roleTable.save(ctx, tx, s.stamp(), in.ID, in.Name, "")
		if err != nil {
			return err
		}
		if in.Instructions != nil && steps != e.Description {
			if _, err := tx.ExecContext(ctx, "UPDATE roles SET instructions = ? WHERE id = ?", steps, e.ID); err != nil {
				return err
			}
			e.Description = steps
		}
		r = toRole(e)
		if in.ID == 0 {
			p := payload{"role_id": r.ID, "name": r.Name}
			cutText(p, "instructions", r.Instructions)
			tx.emit(EventRoleCreated, onBoard(), p)
			return nil
		}
		changes := payload{}
		if old.Name != e.Name {
			changes["name"] = change(old.Name, e.Name)
		}
		if old.Description != e.Description {
			changes["instructions"] = textChange(old.Description, e.Description)
		}
		if len(changes) > 0 {
			tx.emit(EventRoleUpdated, onBoard(), payload{"role_id": r.ID, "changes": changes})
		}
		return nil
	})
	return r, err
}

// DeleteRole deletes a role and clears it from each task that has it. It emits role.deleted,
// then task.updated for each task in ascending id. Only the user can delete a role.
func (s *Service) DeleteRole(ctx context.Context, id int64) error {
	if err := checkRoleWriter(ctx); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *txn) error {
		taskIDs, err := queryIDs(ctx, tx, "SELECT id FROM tasks WHERE role_id = ? ORDER BY id", id)
		if err != nil {
			return err
		}
		// ON DELETE SET NULL clears tasks.role_id.
		e, err := roleTable.delete(ctx, tx, id)
		if err != nil {
			return err
		}
		p := payload{"role_id": e.ID, "name": e.Name}
		cutList(p, "task_ids", taskIDs)
		tx.emit(EventRoleDeleted, onBoard(), p)
		changes := payload{"role": change(eventRole(&RoleRef{ID: e.ID, Name: e.Name}), nil)}
		for _, taskID := range taskIDs {
			tx.emit(EventTaskUpdated, onTask(taskID), payload{"changes": changes})
		}
		return nil
	})
}

// FindRole resolves an id or a name.
func (s *Service) FindRole(ctx context.Context, ref string) (Role, error) {
	var r Role
	err := s.readTx(ctx, func(tx *txn) error {
		e, err := roleTable.find(ctx, tx, strings.TrimSpace(ref))
		r = toRole(e)
		return err
	})
	return r, err
}

// lookupRole returns the role for a ref, or nil for a ref that means no role. It never creates a role.
func lookupRole(ctx context.Context, tx *txn, ref string) (*RoleRef, error) {
	if isNoneRef(ref) {
		return nil, nil
	}
	e, err := roleTable.find(ctx, tx, strings.TrimSpace(ref))
	if CodeOf(err) == CodeNotFound {
		return nil, notFound("role %q not found; only the user can create a role", ref)
	}
	if err != nil {
		return nil, err
	}
	return &RoleRef{ID: e.ID, Name: e.Name}, nil
}

// roleID returns the id of r, or nil for no role.
func roleID(r *RoleRef) *int64 {
	if r == nil {
		return nil
	}
	return &r.ID
}

// loadRoleInstructions sets the instructions of the role of task.
func loadRoleInstructions(ctx context.Context, tx *txn, task *Task) error {
	if task.Role == nil {
		return nil
	}
	return tx.QueryRowContext(ctx, "SELECT instructions FROM roles WHERE id = ?", task.Role.ID).Scan(&task.Role.Instructions)
}

// liveRole returns the live role that matches the role of an archive doc, or nil when there is none.
// The id and created_at must both match, so a new role that got the same id does not attach.
func liveRole(ctx context.Context, q rowQuerier, d *docRole) (*RoleRef, error) {
	if d == nil {
		return nil, nil
	}
	var r RoleRef
	err := q.QueryRowContext(ctx, "SELECT id, name FROM roles WHERE id = ? AND created_at = ?", d.ID, d.CreatedAt).Scan(&r.ID, &r.Name)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// eventRole is the {id, name} form of a role in a payload, or nil for no role.
func eventRole(r *RoleRef) any {
	if r == nil {
		return nil
	}
	return payload{"id": r.ID, "name": r.Name}
}
