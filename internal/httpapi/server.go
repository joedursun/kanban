// Package httpapi serves the REST API, the SSE stream, the MCP endpoint, and the static UI.
package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
	"github.com/joedursun/kanban/internal/mcpserver"
	"github.com/joedursun/kanban/internal/web"
)

type Options struct {
	PollInterval time.Duration // 0 means 250ms
	Keepalive    time.Duration // 0 means 25s
	Static       fs.FS         // nil means web.FS()
	Logger       *slog.Logger  // nil means slog.Default()
}

type Server struct {
	svc       *kanban.Service
	log       *slog.Logger
	static    fs.FS
	csp       string
	keepalive time.Duration
	hub       *hub
	handler   http.Handler
}

// New starts the event hub and computes the CSP hash.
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
	poll := opts.PollInterval
	if poll == 0 {
		poll = 250 * time.Millisecond
	}
	hash, err := web.ImportMapHash(s.static)
	if err != nil {
		return nil, err
	}
	s.csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' '" + hash + "'; frame-ancestors 'none'; base-uri 'none'"

	ctx, cancel := context.WithCancel(context.Background())
	changes, err := svc.Watch(ctx, poll)
	if err != nil {
		cancel()
		return nil, err
	}
	s.hub = newHub(changes, cancel)

	mux := http.NewServeMux()
	s.routes(mux)
	mux.Handle("/mcp", mcpserver.NewHandler(mcpserver.New(svc, kanban.Version)))
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /static/", staticFiles(s.static))
	s.handler = hostCheck(crossOrigin(asUser(mux)))
	return s, nil
}

// asUser sets the user actor on each request. REST has no auth, so the actor is always user/user.
// An MCP tool that needs an agent actor sets it on its own context.
func asUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(kanban.WithActor(r.Context(), kanban.UserActor())))
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Close stops the hub and ends SSE streams. It is safe to call twice.
func (s *Server) Close() { s.hub.stop() }
