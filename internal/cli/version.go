package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			_, err := fmt.Fprintf(a.out, "kanban %s\n", kanban.Version)
			return err
		},
	}
}
