package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
)

// mcpTransport returns the transport of "kanban mcp". Tests replace it.
var mcpTransport = func() mcp.Transport { return &mcp.StdioTransport{} }

func (a *app) mcpCmd() *cobra.Command {
	var actorFlag string
	var keep retention
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdin and stdout",
		Long: "Run the MCP server on stdin and stdout. It has the same tools as the /mcp endpoint of \"kanban serve\"\n" +
			"and does not need a running server.\n\n" +
			"  claude mcp add --scope user kanban -- kanban mcp",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			actor, err := a.mcpActor(actorFlag)
			if err != nil {
				return err
			}
			return a.runService(func(ctx context.Context, svc *kanban.Service, _ []string) error {
				ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
				defer stop()
				defer startPrune(cmd, svc, keep)()
				waiter := kanban.NewWaiter(svc, 0)
				defer waiter.Close()
				context.AfterFunc(ctx, waiter.Close)
				srv := mcpserver.New(svc, kanban.Version, mcpserver.WithDefaultActor(actor.Name), mcpserver.WithWaiter(waiter),
					mcpserver.WithWaitDefault(mcpserver.DefaultStdioWait), mcpserver.WithMaxWait(mcpserver.MaxStdioWait))
				err := srv.Run(ctx, mcpTransport())
				if ctx.Err() != nil {
					return nil
				}
				return err
			})(cmd, args)
		},
	}
	retentionFlag(cmd, &keep)
	cmd.Flags().StringVar(&actorFlag, "actor", "", "agent name of writes with no actor argument (default --as, then $KANBAN_ACTOR, then agent)")
	return cmd
}

// mcpActor returns the agent actor of "kanban mcp" from --actor, --as, $KANBAN_ACTOR, then agent.
// Each source takes NAME, agent or agent:NAME. Kind user gives an invalid error.
func (a *app) mcpActor(flag string) (kanban.Actor, error) {
	actor, err := kanban.ParseActor(cmp.Or(flag, a.as, os.Getenv("KANBAN_ACTOR"), kanban.DefaultAgentName))
	if err != nil {
		return kanban.Actor{}, err
	}
	if actor.Kind != kanban.AuthorAgent {
		return kanban.Actor{}, &kanban.Error{Code: kanban.CodeInvalid, Field: "actor", Message: "kanban mcp writes as an agent, so its actor cannot be user"}
	}
	if flag != "" && a.as != "" {
		if as, err := kanban.ParseActor(a.as); err != nil || as != actor {
			return kanban.Actor{}, &kanban.Error{Code: kanban.CodeInvalid, Field: "actor",
				Message: fmt.Sprintf("--as %q and --actor %q name different actors", a.as, flag)}
		}
	}
	return actor, nil
}
