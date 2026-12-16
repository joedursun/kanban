package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
	"github.com/joedursun/kanban/internal/web"
)

// devStatic is the frontend source directory that --dev serves, relative to the repo root.
const devStatic = "internal/web/static"

func (a *app) serveCmd() *cobra.Command {
	var port int
	var open, dev bool
	var keep retention
	var maxWait time.Duration
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the web UI, REST API, and MCP endpoint",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.as != "" {
				return errors.New("serve does not take --as: REST writes as user, and /mcp takes the agent name from the Kanban-Actor header")
			}
			if maxWait <= 0 {
				return errors.New("--mcp-max-wait must be positive")
			}
			ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				return portError(port)
			}
			defer ln.Close()
			return a.withService(func(svc *kanban.Service) error {
				defer startPrune(cmd, svc, keep)()
				defer startArchive(cmd, svc)()
				log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
				opts := httpapi.Options{Logger: log, MCP: []mcpserver.Option{mcpserver.WithMaxWait(maxWait)}}
				if dev {
					opts.Static = web.DirFS(devStatic)
				}
				api, err := httpapi.New(svc, opts)
				if err != nil {
					return err
				}
				defer api.Close()
				return serve(cmd.Context(), ln, api, log, a.db, open)
			})
		},
	}
	f := cmd.Flags()
	f.IntVar(&port, "port", 4747, "port on 127.0.0.1")
	f.BoolVar(&open, "open", false, "open the UI in the default browser")
	retentionFlag(cmd, &keep)
	f.BoolVar(&dev, "dev", false, "serve "+devStatic+" from disk in place of the embedded files")
	f.DurationVar(&maxWait, "mcp-max-wait", mcpserver.MaxHTTPWait, "cap of the wait_for_events wait on /mcp; a cap above 50s needs a longer server timeout in the MCP client config")
	return cmd
}

// closeHandler is an HTTP handler whose Close ends its blocked requests.
type closeHandler interface {
	http.Handler
	Close()
}

// serve runs the HTTP server until SIGINT, SIGTERM or the end of ctx, then shuts it down.
func serve(ctx context.Context, ln net.Listener, api closeHandler, log *slog.Logger, db string, open bool) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	url := "http://" + ln.Addr().String()
	srv := &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError)}
	srv.RegisterOnShutdown(api.Close)
	log.Info("kanban is running", "url", url, "db", db,
		"mcp", "claude mcp add --transport http --scope user kanban "+url+"/mcp")

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	if open {
		if err := openBrowser(url); err != nil {
			log.Error("open browser", "err", err)
		}
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// portError tells whether a kanban server already uses the port.
func portError(port int) error {
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	client := http.Client{Timeout: time.Second}
	if resp, err := client.Get(base + "/api/meta"); err == nil {
		defer resp.Body.Close()
		var meta struct {
			KeyPrefix string `json:"key_prefix"`
		}
		if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&meta) == nil && meta.KeyPrefix != "" {
			return fmt.Errorf("kanban is already running at %s", base)
		}
	}
	return fmt.Errorf("port %d is in use, choose a different one with --port", port)
}

func openBrowser(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, url).Start()
}
