package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// idsInput is the body of a bulk archive, restore or delete.
type idsInput struct {
	IDs []int64 `json:"ids"`
}

// archiveInput is the body of POST /api/archive. With Status, a task that is not in that column stays on the board.
type archiveInput struct {
	idsInput
	Status kanban.Status `json:"status"`
}

// invalidParam is the error of a query parameter that does not parse.
func invalidParam(field, v, want string) error {
	return &kanban.Error{Code: kanban.CodeInvalid, Field: field, Message: "invalid " + field + " " + strconv.Quote(v) + "; want " + want}
}

// archiveFilter reads the query parameters of GET /api/archive. Times are RFC3339 or YYYY-MM-DD.
func archiveFilter(r *http.Request) (kanban.ArchiveFilter, error) {
	q := r.URL.Query()
	f := kanban.ArchiveFilter{Query: q.Get("q"), Project: q.Get("project"), Labels: q["label"], Cursor: q.Get("cursor")}
	var err error
	for name, dst := range map[string]**time.Time{
		"created_from": &f.CreatedFrom, "created_to": &f.CreatedTo, "archived_from": &f.ArchivedFrom, "archived_to": &f.ArchivedTo,
	} {
		if *dst, err = kanban.ParseTimeParam(name, q.Get(name)); err != nil {
			return f, err
		}
	}
	if f.Limit, err = intParam(q.Get("limit"), "limit"); err != nil {
		return f, err
	}
	return f, nil
}

// intParam parses an optional integer query parameter. "" is 0.
func intParam(v, field string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, invalidParam(field, v, "an integer")
	}
	return n, nil
}

// skipErr returns the skip of a one-id bulk result as an error, so REST gives 404 or 409.
func skipErr(res kanban.BulkResult, err error) error {
	if err == nil && len(res.Skipped) > 0 {
		return &kanban.Error{Code: res.Skipped[0].Code, Message: res.Skipped[0].Message}
	}
	return err
}

// archiveRoutes adds the archive and settings routes (plan 4). The literal routes win over /api/archive/{id}.
func (s *Server) archiveRoutes(mux *http.ServeMux) {
	svc := s.svc
	bulk := func(fn func(context.Context, []int64) (kanban.BulkResult, error)) http.Handler {
		return s.handle(http.StatusOK, func(r *http.Request) (any, error) {
			return body(r, func(in idsInput) (kanban.BulkResult, error) { return fn(r.Context(), in.IDs) })
		})
	}

	mux.Handle("GET /api/settings", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		return svc.GetSettings(r.Context())
	}))
	mux.Handle("PATCH /api/settings", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		return body(r, func(in kanban.SettingsInput) (kanban.Settings, error) { return svc.SaveSettings(r.Context(), in) })
	}))

	mux.Handle("GET /api/archive/status", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		return svc.ArchiveStatus(r.Context()), nil
	}))
	mux.Handle("GET /api/archive/preview", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		days, err := intParam(r.URL.Query().Get("older_than_days"), "older_than_days")
		if err != nil {
			return nil, err
		}
		return svc.ArchivePreview(r.Context(), kanban.ArchivePreviewInput{
			Status: kanban.Status(r.URL.Query().Get("status")), Filter: taskFilter(r), OlderThanDays: days})
	}))
	mux.Handle("GET /api/archive", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		f, err := archiveFilter(r)
		if err != nil {
			return nil, err
		}
		return svc.SearchArchive(r.Context(), f)
	}))
	mux.Handle("POST /api/archive", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		return body(r, func(in archiveInput) (kanban.BulkResult, error) {
			var only []kanban.Status
			if in.Status != "" {
				if !in.Status.Valid() {
					return kanban.BulkResult{}, invalidParam("status", string(in.Status), "a task status")
				}
				only = append(only, in.Status)
			}
			return svc.ArchiveTasks(r.Context(), in.IDs, only...)
		})
	}))
	mux.Handle("POST /api/archive/restore", bulk(svc.RestoreTasks))
	mux.Handle("POST /api/archive/delete", bulk(svc.DeleteArchived))

	mux.Handle("GET /api/archive/{id}", s.task(http.StatusOK, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return svc.GetArchivedTask(ctx, id)
	}))
	mux.Handle("POST /api/archive/{id}/restore", s.task(http.StatusOK, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return svc.RestoreTask(ctx, id)
	}))
	mux.Handle("DELETE /api/archive/{id}", s.task(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, skipErr(svc.DeleteArchived(ctx, []int64{id}))
	}))
}
