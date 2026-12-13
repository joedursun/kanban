package cli_test

import (
	"strings"
	"testing"
)

func TestServeRejectsMCPMaxWait(t *testing.T) {
	c := newCLI(t)
	for _, v := range []string{"0s", "-1s"} {
		code, _, stderr := c.run("serve", "--port", "0", "--mcp-max-wait", v)
		if code == 0 || !strings.Contains(stderr, "--mcp-max-wait must be positive") {
			t.Fatalf("serve --mcp-max-wait %s: exit %d, stderr %q, want an error that names the flag", v, code, stderr)
		}
	}
}
