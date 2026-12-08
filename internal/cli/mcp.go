package cli

import (
	"context"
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
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdin and stdout",
		Long: "Run the MCP server on stdin and stdout. It has the same tools as the /mcp endpoint of \"kanban serve\"\n" +
			"and does not need a running server.\n\n" +
			"  claude mcp add --scope user kanban -- kanban mcp",
		Args: cobra.NoArgs,
		RunE: a.runService(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			err := mcpserver.New(svc, kanban.Version).Run(ctx, mcpTransport())
			if ctx.Err() != nil {
				return nil
			}
			return err
		}),
	}
}
