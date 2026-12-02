package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"

	"github.com/joedursun/kanban/internal/kanban"
)

// upload stores the raw request body as an attachment of task id. The ?name parameter is the file name.
// The request Content-Type is ignored, because the service sniffs the type.
func (s *Server) upload(ctx context.Context, r *http.Request, id int64) (any, error) {
	data, err := io.ReadAll(r.Body)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, errFileTooLarge
	}
	if err != nil {
		return nil, err
	}
	return s.svc.AddAttachment(ctx, id, r.URL.Query().Get("name"), data)
}

// serveAttachment sends the bytes of an attachment with headers that stop the browser from running them.
func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	a, data, err := s.svc.GetAttachment(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	disposition, csp := "attachment", "default-src 'none'; sandbox"
	if slices.Contains(kanban.InlineTypes, a.ContentType) {
		disposition = "inline"
	}
	// The PDF viewer of the browser does not work in a sandbox.
	if a.ContentType == "application/pdf" {
		csp = "default-src 'none'"
	}
	h := w.Header()
	h.Set("Content-Type", a.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", csp)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": a.Name}))
	http.ServeContent(w, r, "", a.CreatedAt, bytes.NewReader(data))
}
