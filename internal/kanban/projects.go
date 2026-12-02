package kanban

import (
	"context"
	"database/sql"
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
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var desc string
		if in.Description != nil {
			desc = strings.TrimSpace(*in.Description)
			if err := checkLength("description", desc, ProjectDescriptionMax, ""); err != nil {
				return err
			}
		}
		e, err := projectTable.save(ctx, tx, s.stamp(), in.ID, in.Name, in.Color)
		if err != nil {
			return err
		}
		if in.Description != nil {
			if _, err := tx.ExecContext(ctx, "UPDATE projects SET description = ? WHERE id = ?", desc, e.ID); err != nil {
				return err
			}
			e.Description = desc
		}
		p = toProject(e)
		return nil
	})
	return p, err
}

// DeleteProject keeps the tasks and clears their project.
func (s *Service) DeleteProject(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return projectTable.delete(ctx, tx, id) })
}

// FindProject resolves an id or a name.
func (s *Service) FindProject(ctx context.Context, ref string) (Project, error) {
	var p Project
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		e, err := projectTable.find(ctx, tx, ref)
		p = toProject(e)
		return err
	})
	return p, err
}
