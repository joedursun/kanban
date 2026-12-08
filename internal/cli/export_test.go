package cli

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/kanban"
)

// SetOpenOptions adds opts to each kanban.Open of the CLI until the end of the test.
func SetOpenOptions(t *testing.T, opts ...kanban.Option) {
	old := openOptions
	openOptions = opts
	t.Cleanup(func() { openOptions = old })
}

// SetMCPTransport makes "kanban mcp" serve on tr until the end of the test.
func SetMCPTransport(t *testing.T, tr mcp.Transport) {
	old := mcpTransport
	mcpTransport = func() mcp.Transport { return tr }
	t.Cleanup(func() { mcpTransport = old })
}

// Serve runs the HTTP server of "kanban serve" on ln with h until ctx ends.
func Serve(ctx context.Context, ln net.Listener, h interface {
	http.Handler
	Close()
}) error {
	return serve(ctx, ln, h, slog.New(slog.DiscardHandler), "", false)
}
