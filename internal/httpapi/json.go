package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/joedursun/kanban/internal/kanban"
)

// maxBody is the size limit of a REST request body.
const maxBody = 1 << 20

const codeForbidden = kanban.CodeForbidden

var (
	errTooLarge     = &kanban.Error{Code: kanban.CodeInvalid, Message: "request body is larger than 1 MB"}
	errFileTooLarge = &kanban.Error{Code: kanban.CodeInvalid, Field: "file", Message: fmt.Sprintf("file is larger than %d MB", kanban.AttachmentMax>>20)}
)

var statusOf = map[string]int{
	kanban.CodeInvalid:     http.StatusBadRequest,
	kanban.CodeNotFound:    http.StatusNotFound,
	kanban.CodeConflict:    http.StatusConflict,
	kanban.CodeForbidden:   http.StatusForbidden,
	kanban.CodeUnavailable: http.StatusServiceUnavailable,
}

func badRequest(format string, args ...any) error {
	return &kanban.Error{Code: kanban.CodeInvalid, Message: fmt.Sprintf(format, args...)}
}

// decode reads one JSON value of type T from a request with a JSON content type.
// Unknown fields are an error. The body is already limited by handle.
func decode[T any](r *http.Request) (T, error) {
	var v T
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return v, badRequest("Content-Type must be application/json")
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(&v)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("the body must hold one JSON value")
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return v, errTooLarge
	case err != nil:
		return v, badRequest("invalid JSON body: %v", err)
	}
	return v, nil
}

// body decodes the request body into T and calls fn with it.
func body[T, Out any](r *http.Request, fn func(T) (Out, error)) (any, error) {
	in, err := decode[T](r)
	if err != nil {
		return nil, err
	}
	return fn(in)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Field   string `json:"field"`
	} `json:"error"`
}

func writeErrorBody(w http.ResponseWriter, status int, code, message, field string) {
	var b errorBody
	b.Error.Code, b.Error.Message, b.Error.Field = code, message, field
	writeJSON(w, status, b)
}

// fail writes err as a JSON error. An error that is not a *kanban.Error is logged and hidden.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *kanban.Error
	if !errors.As(err, &e) {
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeErrorBody(w, http.StatusInternalServerError, "internal", "internal error", "")
		return
	}
	status, ok := statusOf[e.Code]
	if e == errTooLarge || e == errFileTooLarge {
		status = http.StatusRequestEntityTooLarge
	} else if !ok {
		status = http.StatusInternalServerError
	}
	writeErrorBody(w, status, e.Code, e.Message, e.Field)
}
