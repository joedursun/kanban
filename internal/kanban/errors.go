package kanban

import (
	"errors"
	"fmt"
)

const (
	CodeInvalid     = "invalid"
	CodeNotFound    = "not_found"
	CodeConflict    = "conflict"
	CodeForbidden   = "forbidden"
	CodeUnavailable = "unavailable" // the archive cannot be used now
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

func forbidden(format string, args ...any) *Error {
	return &Error{Code: CodeForbidden, Message: fmt.Sprintf(format, args...)}
}

func unavailable(format string, args ...any) *Error {
	return &Error{Code: CodeUnavailable, Message: fmt.Sprintf(format, args...)}
}

// checkStatus returns an invalid error that lists the valid statuses when s is unknown.
func checkStatus(s Status) error {
	if s.Valid() {
		return nil
	}
	return invalid("status", "unknown status %q, valid statuses: %s", s, StatusNames())
}

// checkActor returns an invalid error for field that lists the valid actors when a is not one of them.
func checkActor(field string, a Author) error {
	if a != AuthorUser && a != AuthorAgent {
		return invalid(field, "unknown %s %q, valid %ss: %s, %s", field, a, field, AuthorUser, AuthorAgent)
	}
	return nil
}

// checkAssigneeName returns an invalid error for field assignee_name when name is not a valid worker name
// for the assignee. "" is always valid. A name needs assignee agent.
func checkAssigneeName(assignee Author, name string) error {
	if name == "" {
		return nil
	}
	if err := needsAgent(assignee, name); err != nil {
		return err
	}
	switch {
	case name == string(AuthorUser) || name == DefaultAgentName || name == noneRef:
		return invalid("assignee_name", "assignee_name %q is reserved, reserved values: %s, %s, %s", name, AuthorUser, DefaultAgentName, noneRef)
	case !actorName.MatchString(name):
		return invalid("assignee_name", "invalid assignee_name %q, a name must match %s", name, actorName)
	}
	return nil
}

// needsAgent returns an invalid error for field assignee_name when assignee is not agent.
func needsAgent(assignee Author, name string) error {
	if assignee != AuthorAgent {
		return invalid("assignee_name", "assignee_name %q needs assignee %s, not %q", name, AuthorAgent, assignee)
	}
	return nil
}
