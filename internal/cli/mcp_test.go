package cli_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/cli"
)

// runAsCLI makes the test binary act as the kanban binary.
const runAsCLI = "KANBAN_TEST_RUN_AS_CLI"

func TestMain(m *testing.M) {
	if os.Getenv(runAsCLI) != "" {
		os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// The mcp command serves the tools on stdin and stdout, and its writes land in the database file.
func TestMCPStdio(t *testing.T) {
	c := newCLI(t)
	cmd := exec.Command(os.Args[0], "--db", c.db, "mcp")
	cmd.Env = append(os.Environ(), runAsCLI+"=1")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) == 0 {
		t.Fatal("ListTools returned no tools")
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_task", Arguments: map[string]any{"title": "from stdio"}})
	if err != nil || res.IsError {
		t.Fatalf("create_task: err %v, result %+v", err, res)
	}
	if err := cs.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got := runJSON[taskList](c, "task", "list")
	if len(got.Tasks) != 1 || got.Tasks[0].Title != "from stdio" {
		t.Fatalf("task list after stdio create_task = %+v", got.Tasks)
	}
}
