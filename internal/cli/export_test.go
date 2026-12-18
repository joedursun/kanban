package cli

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// Env replaces the dependencies of the CLI runs of one test. The zero value is the Env of Run.
type Env struct {
	OpenOptions []kanban.Option // added to each kanban.Open
	Transport   mcp.Transport   // "kanban mcp" serves on it; nil means stdio
}

// Run is Run with the dependencies of e.
func (e Env) Run(args []string, stdout, stderr io.Writer) int {
	d := deps{openOptions: e.OpenOptions, transport: stdioTransport}
	if e.Transport != nil {
		d.transport = func() mcp.Transport { return e.Transport }
	}
	return run(d, args, stdout, stderr)
}

// Serve runs the HTTP server of "kanban serve" on ln with h until ctx ends.
func Serve(ctx context.Context, ln net.Listener, h interface {
	http.Handler
	Close()
}) error {
	return serve(ctx, ln, h, slog.New(slog.DiscardHandler), "", false)
}
