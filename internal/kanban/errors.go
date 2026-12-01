package kanban

import (
	"errors"
	"fmt"
)

const (
	CodeInvalid  = "invalid"
	CodeNotFound = "not_found"
	CodeConflict = "conflict"
)

// Error is an error that callers can show to the user.
type Error struct {
	Code    string
	Message string
	Field   string
}

func (e *Error) Error() string { return e.Message }

// CodeOf returns "" for nil, the code of an *Error, and "internal" otherwise.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return "internal"
}

func invalid(field, format string, args ...any) *Error {
	return &Error{Code: CodeInvalid, Message: fmt.Sprintf(format, args...), Field: field}
}

func notFound(format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) *Error {
	return &Error{Code: CodeConflict, Message: fmt.Sprintf(format, args...)}
}

// checkStatus returns an invalid error that lists the valid statuses when s is unknown.
func checkStatus(s Status) error {
	if s.Valid() {
		return nil
	}
	return invalid("status", "unknown status %q, valid statuses: %s", s, StatusNames())
}
