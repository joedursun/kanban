package cli

import (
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
