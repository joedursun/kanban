package cli_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

// waitResult is the result of one wait_for_events call.
type waitResult struct {
	res *mcp.CallToolResult
	err error
}

// startWait calls wait_for_events with a long timeout in a goroutine.
func startWait(cs *mcp.ClientSession) <-chan waitResult {
	out := make(chan waitResult, 1)
	go func() {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "wait_for_events",
			Arguments: map[string]any{"timeout_ms": 600000}})
		out <- waitResult{res, err}
	}()
	return out
}

// checkWaitReturns fails the test when the wait does not return in 5 seconds.
// With result, it also fails when the wait gives no result.
func checkWaitReturns(t *testing.T, wait <-chan waitResult, result bool) {
	t.Helper()
	select {
	case r := <-wait:
		if result && (r.err != nil || r.res.IsError) {
			t.Fatalf("wait_for_events: err %v, result %+v", r.err, r.res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked wait did not return")
	}
}

// The end of the process context of "kanban mcp" stops the waiter, so a blocked wait returns and the command exits with 0.
// The SDK drops the responses of a session that closes, so the client can get a closed connection in place of the result.
func TestMCPSignalEndsWait(t *testing.T) {
	cmd := exec.Command(os.Args[0], "--db", filepath.Join(t.TempDir(), "k.db"), "mcp")
	cmd.Env = append(os.Environ(), runAsCLI+"=1")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	wait := startWait(cs)
	// The server reads requests in order, so this reply shows that the wait is in flight.
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_tasks", Arguments: map[string]any{}}); err != nil {
		t.Fatalf("list_tasks: %v", err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	checkWaitReturns(t, wait, false)
	cs.Close()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 0 {
		t.Fatalf("kanban mcp exit state = %v, want exit 0", cmd.ProcessState)
	}
}

// enterSignal sends on entered at the start of each request.
type enterSignal struct {
	*httpapi.Server
	entered chan struct{}
}

func (e enterSignal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case e.entered <- struct{}{}:
	default:
	}
	e.Server.ServeHTTP(w, r)
}

// The shutdown of "kanban serve" returns a blocked /mcp wait inside its 5-second limit.
func TestServeShutdownEndsWait(t *testing.T) {
	svc, err := kanban.Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	api, err := httpapi.New(svc, httpapi.Options{PollInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	h := enterSignal{api, make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- cli.Serve(ctx, ln, h) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: "http://" + ln.Addr().String() + "/mcp", DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()
	select {
	case <-h.entered:
	default:
	}
	wait := startWait(cs)
	<-h.entered
	cancel()
	checkWaitReturns(t, wait, true)
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}
