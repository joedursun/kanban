package cli

import (
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// SetOpenOptions adds opts to each kanban.Open of the CLI until the end of the test.
func SetOpenOptions(t *testing.T, opts ...kanban.Option) {
	old := openOptions
	openOptions = opts
	t.Cleanup(func() { openOptions = old })
}
