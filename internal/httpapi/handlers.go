package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/joedursun/kanban/internal/kanban"
)

// handlerFunc returns the response body, or nil for 204 No Content.
type handlerFunc func(r *http.Request) (any, error)

// handle is handleLimit with the JSON body limit.
func (s *Server) handle(status int, fn handlerFunc) http.Handler {
	return s.handleLimit(status, maxBody, fn)
}

// handleLimit limits the body to limit bytes, calls fn, and writes the result with status.
func (s *Server) handleLimit(status int, limit int64, fn handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		v, err := fn(r)
		switch {
		case err != nil:
			s.fail(w, r, err)
		case v == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, status, v)
		}
	})
}

type idFunc func(ctx context.Context, r *http.Request, id int64) (any, error)

// withID parses the {id} path value with parse and calls fn.
func (s *Server) withID(status int, parse func(string) (int64, error), fn idFunc) http.Handler {
	return s.handle(status, idHandler(parse, fn))
}

// idHandler returns a handlerFunc that parses the {id} path value with parse and calls fn.
func idHandler(parse func(string) (int64, error), fn idFunc) handlerFunc {
	return func(r *http.Request) (any, error) {
		id, err := parse(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return fn(r.Context(), r, id)
	}
}

func (s *Server) task(status int, fn idFunc) http.Handler {
	return s.withID(status, kanban.ParseTaskRef, fn)
}

func (s *Server) byID(status int, fn idFunc) http.Handler { return s.withID(status, parseID, fn) }

func parseID(v string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, badRequest("invalid id %q", v)
	}
	return id, nil
}

type meta struct {
	Version   string              `json:"version"`
	KeyPrefix string              `json:"key_prefix"`
	Statuses  []kanban.StatusInfo `json:"statuses"`
	Views     []string            `json:"views"`
	Palette   []string            `json:"palette"`
	Limits    limits              `json:"limits"`
}

// limits are the limits of projects, notes, attachments, the archive and roles, so the web UI does not repeat them.
type limits struct {
	ProjectDescription int `json:"project_description"`
	NoteTitle          int `json:"note_title"`
	NoteBody           int `json:"note_body"`
	PinnedNotes        int `json:"pinned_notes"`
	Attachment         int `json:"attachment"`   // bytes
	BulkIDs            int `json:"bulk_ids"`     // ids in one archive, restore or delete call
	ArchivePage        int `json:"archive_page"` // rows in one archive page
	RoleName           int `json:"role_name"`
	RoleInstructions   int `json:"role_instructions"`
}

type commentEditInput struct {
	Body string `json:"body"`
}

type itemsDoneInput struct {
	ItemIDs []int64 `json:"item_ids"`
	Done    bool    `json:"done"`
}

func taskFilter(r *http.Request) kanban.TaskFilter {
	q := r.URL.Query()
	f := kanban.TaskFilter{View: q.Get("view"), Project: q.Get("project"), Labels: q["label"], Assignee: q.Get("assignee"),
		AssigneeName: q.Get("assignee_name"),
		Query:        q.Get("q")}
	for _, st := range q["status"] {
		f.Status = append(f.Status, kanban.Status(st))
	}
	return f
}

// noteFilter reads q and the repeated id parameters of a notes list.
func noteFilter(r *http.Request) (kanban.NoteFilter, error) {
	q := r.URL.Query()
	f := kanban.NoteFilter{Query: q.Get("q")}
	for _, v := range q["id"] {
		id, err := parseID(v)
		if err != nil {
			return f, err
		}
		f.IDs = append(f.IDs, id)
	}
	return f, nil
}

func (s *Server) routes(mux *http.ServeMux) {
	svc := s.svc
	mux.Handle("GET /api/meta", s.handle(http.StatusOK, func(*http.Request) (any, error) {
		return meta{Version: kanban.Version, KeyPrefix: kanban.KeyPrefix, Statuses: kanban.StatusList(), Views: kanban.Views,
			Palette: kanban.Palette, Limits: limits{kanban.ProjectDescriptionMax, kanban.NoteTitleMax, kanban.NoteBodyMax,
				kanban.PinnedNotesMax, kanban.AttachmentMax, kanban.MaxBulkIDs, kanban.MaxArchivePage, kanban.RoleNameMax,
				kanban.RoleInstructionsMax}}, nil
	}))
	mux.HandleFunc("GET /api/events", s.events)

	mux.Handle("GET /api/tasks", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		tasks, err := svc.ListTasks(r.Context(), taskFilter(r))
		return map[string][]kanban.Task{"tasks": tasks}, err
	}))
	mux.Handle("POST /api/tasks", s.handle(http.StatusCreated, func(r *http.Request) (any, error) {
		return body(r, func(in kanban.CreateTaskInput) (kanban.Task, error) { return svc.CreateTask(r.Context(), in) })
	}))
	mux.Handle("GET /api/tasks/{id}", s.task(http.StatusOK, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return svc.GetTask(ctx, id)
	}))
	mux.Handle("PATCH /api/tasks/{id}", s.task(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.UpdateTaskInput) (kanban.Task, error) { return svc.UpdateTask(ctx, id, in) })
	}))
	mux.Handle("POST /api/tasks/{id}/move", s.task(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.MoveInput) (kanban.Task, error) { return svc.MoveTask(ctx, id, in) })
	}))
	mux.Handle("DELETE /api/tasks/{id}", s.task(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, svc.DeleteTask(ctx, id)
	}))
	mux.Handle("POST /api/tasks/{id}/checklists", s.task(http.StatusCreated, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.ChecklistInput) (kanban.Task, error) { return svc.CreateChecklist(ctx, id, in) })
	}))
	mux.Handle("POST /api/tasks/{id}/comments", s.task(http.StatusCreated, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		// CommentInput has no JSON author, so a body with "author" fails. The author is the kind of the request actor, user.
		return body(r, func(in kanban.CommentInput) (kanban.Task, error) { return svc.AddComment(ctx, id, in) })
	}))

	mux.Handle("POST /api/tasks/{id}/attachments", s.handleLimit(http.StatusCreated, kanban.AttachmentMax, idHandler(kanban.ParseTaskRef, s.upload)))
	mux.HandleFunc("GET /api/attachments/{id}", s.serveAttachment)

	mux.Handle("PUT /api/checklists/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.ChecklistUpdate) (kanban.Task, error) { return svc.SaveChecklist(ctx, id, in) })
	}))
	mux.Handle("DELETE /api/checklists/{id}", s.byID(http.StatusOK, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return svc.DeleteChecklist(ctx, id)
	}))
	mux.Handle("POST /api/checklist-items/done", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		return body(r, func(in itemsDoneInput) (kanban.Task, error) {
			return svc.SetItemsDone(r.Context(), in.ItemIDs, in.Done)
		})
	}))

	mux.Handle("PATCH /api/comments/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in commentEditInput) (kanban.Task, error) {
			return svc.EditComment(ctx, id, in.Body)
		})
	}))
	mux.Handle("DELETE /api/comments/{id}", s.byID(http.StatusOK, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return svc.DeleteComment(ctx, id)
	}))

	mux.Handle("GET /api/projects", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		projects, err := svc.ListProjects(r.Context())
		return map[string][]kanban.Project{"projects": projects}, err
	}))
	mux.Handle("POST /api/projects", s.handle(http.StatusCreated, func(r *http.Request) (any, error) {
		return body(r, func(in kanban.ProjectInput) (kanban.Project, error) { return svc.SaveProject(r.Context(), in) })
	}))
	mux.Handle("PATCH /api/projects/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.ProjectInput) (kanban.Project, error) {
			in.ID = id
			return svc.SaveProject(ctx, in)
		})
	}))
	mux.Handle("DELETE /api/projects/{id}", s.byID(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, svc.DeleteProject(ctx, id)
	}))

	mux.Handle("GET /api/projects/{id}/notes", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		f, err := noteFilter(r)
		if err != nil {
			return nil, err
		}
		notes, err := svc.ListNotes(ctx, strconv.FormatInt(id, 10), f)
		return map[string][]kanban.Note{"notes": notes}, err
	}))
	mux.Handle("POST /api/projects/{id}/notes", s.byID(http.StatusCreated, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.NoteInput) (kanban.Note, error) {
			return svc.CreateNote(ctx, strconv.FormatInt(id, 10), in)
		})
	}))
	mux.Handle("PATCH /api/notes/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.NoteInput) (kanban.Note, error) { return svc.UpdateNote(ctx, id, in) })
	}))
	mux.Handle("DELETE /api/notes/{id}", s.byID(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, svc.DeleteNote(ctx, id)
	}))

	mux.Handle("GET /api/labels", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		labels, err := svc.ListLabels(r.Context())
		return map[string][]kanban.Label{"labels": labels}, err
	}))
	mux.Handle("POST /api/labels", s.handle(http.StatusCreated, func(r *http.Request) (any, error) {
		return body(r, func(in kanban.LabelInput) (kanban.Label, error) { return svc.SaveLabel(r.Context(), in) })
	}))
	mux.Handle("PATCH /api/labels/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.LabelInput) (kanban.Label, error) {
			in.ID = id
			return svc.SaveLabel(ctx, in)
		})
	}))
	mux.Handle("DELETE /api/labels/{id}", s.byID(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, svc.DeleteLabel(ctx, id)
	}))

	mux.Handle("GET /api/roles", s.handle(http.StatusOK, func(r *http.Request) (any, error) {
		roles, err := svc.ListRoles(r.Context())
		return map[string][]kanban.Role{"roles": roles}, err
	}))
	mux.Handle("POST /api/roles", s.handle(http.StatusCreated, func(r *http.Request) (any, error) {
		return body(r, func(in kanban.RoleInput) (kanban.Role, error) { return svc.SaveRole(r.Context(), in) })
	}))
	mux.Handle("PATCH /api/roles/{id}", s.byID(http.StatusOK, func(ctx context.Context, r *http.Request, id int64) (any, error) {
		return body(r, func(in kanban.RoleInput) (kanban.Role, error) {
			in.ID = id
			return svc.SaveRole(ctx, in)
		})
	}))
	mux.Handle("DELETE /api/roles/{id}", s.byID(0, func(ctx context.Context, _ *http.Request, id int64) (any, error) {
		return nil, svc.DeleteRole(ctx, id)
	}))

	s.archiveRoutes(mux)

	mux.Handle("/api/", s.handle(0, func(r *http.Request) (any, error) {
		return nil, &kanban.Error{Code: kanban.CodeNotFound, Message: "no route for " + r.Method + " " + r.URL.Path}
	}))
}
