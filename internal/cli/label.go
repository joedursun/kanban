package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) labelCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "label", Short: "List and remove labels"}
	cmd.AddCommand(a.entityCmds("labels",
		func(ctx context.Context, svc *kanban.Service) (any, []string, error) {
			ls, err := svc.ListLabels(ctx)
			lines := make([]string, len(ls))
			for i, l := range ls {
				lines[i] = fmt.Sprintf("%d\t%s\t%s", l.ID, l.Name, l.Color)
			}
			return ls, lines, err
		},
		func(ctx context.Context, svc *kanban.Service, ref string) (int64, string, error) {
			l, err := svc.FindLabel(ctx, ref)
			return l.ID, l.Name, err
		},
		(*kanban.Service).DeleteLabel)...)
	return cmd
}
