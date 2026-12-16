package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) roleCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "role", Short: "List, add, change, and remove roles"}
	var steps string
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a role",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			r, err := svc.SaveRole(ctx, kanban.RoleInput{Name: args[0], Instructions: &steps})
			if err != nil {
				return err
			}
			return a.print(r, func(w io.Writer) { fmt.Fprintf(w, "added role %s\n", r.Name) })
		}),
	}
	add.Flags().StringVarP(&steps, "instructions", "i", "", "how the agent that does the task works")
	cmd.AddCommand(add, a.roleSetCmd())
	cmd.AddCommand(a.entityCmds("roles",
		func(ctx context.Context, svc *kanban.Service) (any, []string, error) {
			rs, err := svc.ListRoles(ctx)
			lines := make([]string, len(rs))
			for i, r := range rs {
				lines[i] = fmt.Sprintf("%d\t%s", r.ID, r.Name)
			}
			return rs, lines, err
		},
		func(ctx context.Context, svc *kanban.Service, ref string) (int64, string, error) {
			r, err := svc.FindRole(ctx, ref)
			return r.ID, r.Name, err
		},
		(*kanban.Service).DeleteRole)...)
	return cmd
}

func (a *app) roleSetCmd() *cobra.Command {
	var in kanban.RoleInput
	var steps string
	cmd := &cobra.Command{
		Use:   "set <name-or-id>",
		Short: "Change a role; flags you omit keep their value",
		Args:  cobra.ExactArgs(1),
	}
	cmd.RunE = a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
		r, err := svc.FindRole(ctx, args[0])
		if err != nil {
			return err
		}
		in.ID, in.Instructions = r.ID, changed(cmd.Flags().Changed("instructions"), &steps)
		if r, err = svc.SaveRole(ctx, in); err != nil {
			return err
		}
		return a.print(r, func(w io.Writer) { fmt.Fprintf(w, "changed role %s\n", r.Name) })
	})
	cmd.Flags().StringVar(&in.Name, "name", "", "new name")
	cmd.Flags().StringVarP(&steps, "instructions", "i", "", "new instructions; an empty value clears them")
	return cmd
}
