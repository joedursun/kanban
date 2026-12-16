package kanban

import (
	"context"
	"strings"
)

func toProject(e entity) Project {
	return Project{ID: e.ID, Name: e.Name, Color: e.Color, Description: e.Description, OpenTasks: e.Count}
}

// ListProjects returns all projects sorted by name. The slice is never nil.
func (s *Service) ListProjects(ctx context.Context) ([]Project, error) {
	es, err := projectTable.list(ctx, s.db)
	out := make([]Project, len(es))
	for i, e := range es {
		out[i] = toProject(e)
	}
	return out, err
}

// SaveProject creates a project when in.ID is 0 and updates it otherwise.
// The description is stored without leading and trailing space. A nil description keeps the stored value.
func (s *Service) SaveProject(ctx context.Context, in ProjectInput) (Project, error) {
	var p Project
	err := s.inTx(ctx, func(tx *txn) error {
		var desc string
		if in.Description != nil {
			desc = strings.TrimSpace(*in.Description)
			if err := checkLength("description", desc, ProjectDescriptionMax, ""); err != nil {
				return err
			}
		}
		old, e, err := projectTable.save(ctx, tx, s.stamp(), in.ID, in.Name, in.Color)
		if err != nil {
			return err
		}
		if in.Description != nil {
			if _, err := tx.ExecContext(ctx, "UPDATE projects SET description = ? WHERE id = ?", desc, e.ID); err != nil {
				return err
			}
			e.Description = desc
		}
		if in.ID == 0 {
			emitProjectCreated(tx, e)
		} else if changes := entityChanges(old, e); len(changes) > 0 {
			tx.emit(EventProjectUpdated, onProject(e.ID), payload{"changes": changes})
		}
		p = toProject(e)
		return nil
	})
	return p, err
}

func emitProjectCreated(tx *txn, e entity) {
	d := payload{"name": e.Name, "color": e.Color}
	cutText(d, "description", e.Description)
	tx.emit(EventProjectCreated, onProject(e.ID), d)
}

// DeleteProject keeps the tasks and clears their project. It emits project.deleted,
// then task.updated for each task of the project in ascending id.
func (s *Service) DeleteProject(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *txn) error {
		taskIDs, err := queryIDs(ctx, tx, "SELECT id FROM tasks WHERE project_id = ? ORDER BY id", id)
		if err != nil {
			return err
		}
		var notes int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM project_notes WHERE project_id = ?", id).Scan(&notes); err != nil {
			return err
		}
		e, err := projectTable.delete(ctx, tx, id)
		if err != nil {
			return err
		}
		p := payload{"name": e.Name, "note_count": notes}
		cutList(p, "task_ids", taskIDs)
		tx.emit(EventProjectDeleted, onProject(id), p)
		changes := payload{"project": change(eventProject(&ProjectRef{ID: e.ID, Name: e.Name}), nil)}
		for _, taskID := range taskIDs {
			ref := onTask(taskID)
			ref.PrevProjectID = &id
			tx.emit(EventTaskUpdated, ref, payload{"changes": changes})
		}
		return nil
	})
}

// FindProject resolves an id or a name.
func (s *Service) FindProject(ctx context.Context, ref string) (Project, error) {
	var p Project
	err := s.readTx(ctx, func(tx *txn) error {
		e, err := projectTable.find(ctx, tx, ref)
		p = toProject(e)
		return err
	})
	return p, err
}
