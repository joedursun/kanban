package httpapi

import (
	"io/fs"
	"net/http"
	"strings"
)

func noCache(h http.Header) {
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
}

// index serves index.html with the CSP header.
func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.static, "index.html")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	noCache(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", s.csp)
	w.Write(data)
}

// staticFiles serves the files under /static/ with no directory listings.
func staticFiles(fsys fs.FS) http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		noCache(w.Header())
		files.ServeHTTP(w, r)
	})
}
