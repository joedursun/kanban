package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) projectCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "project", Short: "List, add, and remove projects"}
	var color string
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a project",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			p, err := svc.SaveProject(ctx, kanban.ProjectInput{Name: args[0], Color: color})
			if err != nil {
				return err
			}
			return a.print(p, func(w io.Writer) { fmt.Fprintf(w, "added project %s\n", p.Name) })
		}),
	}
	add.Flags().StringVar(&color, "color", "", "hex color such as #5e6ad2 (default: from the palette)")
	cmd.AddCommand(add)
	cmd.AddCommand(a.entityCmds("projects",
		func(ctx context.Context, svc *kanban.Service) (any, []string, error) {
			ps, err := svc.ListProjects(ctx)
			lines := make([]string, len(ps))
			for i, p := range ps {
				lines[i] = fmt.Sprintf("%d\t%s\t%s\t%d open", p.ID, p.Name, p.Color, p.OpenTasks)
			}
			return ps, lines, err
		},
		func(ctx context.Context, svc *kanban.Service, ref string) (int64, string, error) {
			p, err := svc.FindProject(ctx, ref)
			return p.ID, p.Name, err
		},
		(*kanban.Service).DeleteProject)...)
	return cmd
}
