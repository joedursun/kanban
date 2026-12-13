// Package httpapi serves the REST API, the SSE stream, the MCP endpoint, and the static UI.
package httpapi

import (
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
	"github.com/joedursun/kanban/internal/web"
)

type Options struct {
	PollInterval time.Duration      // 0 means kanban.DefaultPollInterval
	Keepalive    time.Duration      // 0 means 25s
	Static       fs.FS              // nil means web.FS()
	Logger       *slog.Logger       // nil means slog.Default()
	MCP          []mcpserver.Option // options of /mcp; the server adds its waiter
}

type Server struct {
	svc       *kanban.Service
	log       *slog.Logger
	static    fs.FS
	csp       string
	keepalive time.Duration
	waiter    *kanban.Waiter
	handler   http.Handler
}

// New starts the waiter and computes the CSP hash.
func New(svc *kanban.Service, opts Options) (*Server, error) {
	s := &Server{svc: svc, log: opts.Logger, static: opts.Static, keepalive: opts.Keepalive}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.static == nil {
		s.static = web.FS()
	}
	if s.keepalive == 0 {
		s.keepalive = 25 * time.Second
	}
	hash, err := web.ImportMapHash(s.static)
	if err != nil {
		return nil, err
	}
	s.csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' '" + hash + "'; frame-ancestors 'none'; base-uri 'none'"

	s.waiter = kanban.NewWaiter(svc, opts.PollInterval)
	if err := s.waiter.Start(); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	s.routes(mux)
	mux.Handle("/mcp", mcpserver.NewHandler(svc, kanban.Version, append(opts.MCP, mcpserver.WithWaiter(s.waiter))...))
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /static/", staticFiles(s.static))
	s.handler = hostCheck(crossOrigin(asUser(mux)))
	return s, nil
}

// asUser sets the user actor on each request. REST has no auth, so the actor is always user/user.
// Each /mcp write tool replaces it with an agent actor.
func asUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(kanban.WithActor(r.Context(), kanban.UserActor())))
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Close stops the waiter. It ends the SSE streams and the blocked /mcp waits. It is safe to call twice.
func (s *Server) Close() { s.waiter.Close() }
