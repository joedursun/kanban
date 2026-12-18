package cli_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/kanban"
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

// mcpActor runs "kanban mcp" in the process with args and returns the store actor of one create_task.
func mcpActor(t *testing.T, args ...string) kanban.Actor {
	t.Helper()
	c := newCLI(t)
	last := lastWriteActor(c)
	cs, wait := startMCP(t, c, args...)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_task", Arguments: map[string]any{"title": "x"}})
	if err != nil || res.IsError {
		t.Fatalf("create_task: err %v, result %+v", err, res)
	}
	got := last()
	wait()
	return got
}

// startMCP runs "kanban mcp" in the process with args and connects a client.
// wait closes the client and fails the test when the command does not exit with 0.
func startMCP(t *testing.T, c *cliEnv, args ...string) (cs *mcp.ClientSession, wait func()) {
	t.Helper()
	clientT, serverT := mcp.NewInMemoryTransports()
	env := c.env
	env.Transport = serverT
	done := make(chan string, 1)
	go func() {
		code, _, stderr := runEnv(env, append([]string{"--db", c.db, "mcp"}, args...)...)
		done <- fmt.Sprintf("exit %d: %s", code, stderr)
	}()
	type session struct {
		cs  *mcp.ClientSession
		err error
	}
	connected := make(chan session, 1)
	go func() {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), clientT, nil)
		connected <- session{cs, err}
	}()
	select {
	case msg := <-done:
		t.Fatalf("kanban mcp stopped before the client connected: %s", msg)
	case s := <-connected:
		if s.err != nil {
			t.Fatalf("connect: %v", s.err)
		}
		cs = s.cs
	}
	return cs, func() {
		t.Helper()
		cs.Close()
		if msg := <-done; !strings.HasPrefix(msg, "exit 0:") {
			t.Fatalf("kanban mcp: %s", msg)
		}
	}
}

func TestMCPActor(t *testing.T) {
	worker1 := kanban.AgentActor("worker-1")
	worker2 := kanban.AgentActor("worker-2")
	tests := []struct {
		name string
		env  string
		args []string
		want kanban.Actor
	}{
		{"default", "", nil, kanban.AgentActor(kanban.DefaultAgentName)},
		{"flag", "", []string{"--actor", "worker-1"}, worker1},
		{"env", "worker-2", nil, worker2},
		{"env agent", "agent", nil, kanban.AgentActor(kanban.DefaultAgentName)},
		{"env agent:NAME", "agent:worker-2", nil, worker2},
		{"flag over env", "worker-2", []string{"--actor", "worker-1"}, worker1},
		{"as", "", []string{"--as", "agent:worker-1"}, worker1},
		{"as bare name", "", []string{"--as", "worker-1"}, worker1},
		{"as over env", "worker-2", []string{"--as", "agent:worker-1"}, worker1},
		{"as equal to flag", "", []string{"--as", "agent:worker-1", "--actor", "worker-1"}, worker1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KANBAN_ACTOR", tt.env)
			if got := mcpActor(t, tt.args...); got != tt.want {
				t.Fatalf("store actor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// "kanban mcp" refuses kind user, invalid names, and a --as that differs from --actor before it serves.
func TestMCPActorInvalid(t *testing.T) {
	c := newCLI(t)
	for _, tt := range []struct {
		env  string
		args []string
	}{
		{"", []string{"--actor", "user"}},
		{"user", nil},
		{"", []string{"--actor", "agent:user"}},
		{"", []string{"--actor", "Bad"}},
		{"worker-1", []string{"--actor", "agent:"}},
		{"", []string{"--as", "user"}},
		{"", []string{"--as", "agent:worker-1", "--actor", "worker-2"}},
	} {
		t.Setenv("KANBAN_ACTOR", tt.env)
		if code, _, stderr := c.run(append([]string{"mcp"}, tt.args...)...); code != 1 || !strings.Contains(stderr, "actor") {
			t.Errorf("env %q, args %q: exit %d, stderr %q, want exit 1 with an actor error", tt.env, tt.args, code, stderr)
		}
	}
}

// "kanban serve" writes only as the user through REST, so it refuses --as.
func TestServeRejectsAs(t *testing.T) {
	c := newCLI(t)
	if code, _, stderr := c.run("--as", "agent", "serve"); code != 1 || !strings.Contains(stderr, "--as") {
		t.Fatalf("serve --as: exit %d, stderr %q, want exit 1 with an error that names --as", code, stderr)
	}
}
