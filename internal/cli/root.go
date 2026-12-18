// Package cli holds the Cobra commands. Each command is a thin call to kanban.Service.
package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

// app holds the persistent flags, the output stream and the dependencies of one run.
type app struct {
	db     string
	asJSON bool
	as     string
	out    io.Writer
	deps
}

// deps are the dependencies of a run that tests replace.
type deps struct {
	openOptions []kanban.Option      // options of each kanban.Open
	transport   func() mcp.Transport // transport of "kanban mcp"
}

func stdioTransport() mcp.Transport { return &mcp.StdioTransport{} }

// defaultDB returns $KANBAN_DB, or ~/.kanban/kanban.db.
func defaultDB() string {
	if v := os.Getenv("KANBAN_DB"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".kanban", "kanban.db")
	}
	return filepath.Join(home, ".kanban", "kanban.db")
}

// Run runs the CLI with args and returns the process exit code.
// On error it prints "error: <message>" to stderr and returns 1.
func Run(args []string, stdout, stderr io.Writer) int {
	return run(deps{transport: stdioTransport}, args, stdout, stderr)
}

// run is Run with the dependencies d.
func run(d deps, args []string, stdout, stderr io.Writer) int {
	a := &app{out: stdout, deps: d}
	root := &cobra.Command{
		Use:           "kanban",
		Short:         "A local kanban board with a web UI, a REST API, and an MCP endpoint",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&a.db, "db", defaultDB(), "database file (default $KANBAN_DB, then ~/.kanban/kanban.db)")
	root.PersistentFlags().BoolVar(&a.asJSON, "json", false, "print JSON in place of text")
	root.PersistentFlags().StringVar(&a.as, "as", "", "actor of writes: user, agent, agent:NAME or NAME (default $KANBAN_ACTOR, then user)")
	root.AddCommand(a.serveCmd(), a.mcpCmd(), a.taskCmd(), a.projectCmd(), a.noteCmd(), a.labelCmd(), a.roleCmd(), a.archiveCmd(), a.settingsCmd(),
		a.versionCmd())
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(context.Background()); err != nil {
		fmt.Fprintf(stderr, "error: %s\n", err)
		return 1
	}
	return 0
}

// withService opens the database, calls fn, and closes the database.
func (a *app) withService(fn func(svc *kanban.Service) error) error {
	svc, err := kanban.Open(a.db, a.openOptions...)
	if err != nil {
		return err
	}
	defer svc.Close()
	return fn(svc)
}

// run returns a RunE that opens the service and calls fn with the actor from --as or $KANBAN_ACTOR.
func (a *app) run(fn func(ctx context.Context, svc *kanban.Service, args []string) error) func(*cobra.Command, []string) error {
	return a.runService(func(ctx context.Context, svc *kanban.Service, args []string) error {
		actor, err := kanban.ParseActor(cmp.Or(a.as, os.Getenv("KANBAN_ACTOR"), string(kanban.AuthorUser)))
		if err != nil {
			return err
		}
		return fn(kanban.WithActor(ctx, actor), svc, args)
	})
}

// runService returns a RunE that opens the service and calls fn with the command context.
func (a *app) runService(fn func(ctx context.Context, svc *kanban.Service, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		return a.withService(func(svc *kanban.Service) error { return fn(cmd.Context(), svc, args) })
	}
}

// print writes v as JSON with --json, and calls text otherwise.
func (a *app) print(v any, text func(w io.Writer)) error {
	if a.asJSON {
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	text(a.out)
	return nil
}

// entityCmds returns "list" and "rm" commands for projects, labels or roles.
func (a *app) entityCmds(plural string, list func(context.Context, *kanban.Service) (any, []string, error),
	find func(context.Context, *kanban.Service, string) (int64, string, error),
	del func(*kanban.Service, context.Context, int64) error) []*cobra.Command {
	return []*cobra.Command{
		{
			Use:   "list",
			Short: "List " + plural,
			Args:  cobra.NoArgs,
			RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
				v, lines, err := list(ctx, svc)
				if err != nil {
					return err
				}
				return a.print(map[string]any{plural: v}, func(w io.Writer) {
					for _, l := range lines {
						fmt.Fprintln(w, l)
					}
				})
			}),
		},
		{
			Use:   "rm <name-or-id>",
			Short: "Remove a " + plural[:len(plural)-1] + " from all tasks and delete it",
			Args:  cobra.ExactArgs(1),
			RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
				id, name, err := find(ctx, svc, args[0])
				if err != nil {
					return err
				}
				if err := del(svc, ctx, id); err != nil {
					return err
				}
				return a.print(map[string]string{"deleted": name}, func(w io.Writer) { fmt.Fprintf(w, "deleted %s\n", name) })
			}),
		},
	}
}
