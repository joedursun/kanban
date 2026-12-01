package kanban

import (
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"strings"
)

var (
	ticketRE = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)
	digitsRE = regexp.MustCompile(`^[0-9]+$`)
)

// ParseLink derives the kind and the label of a link from a URL or a bare ticket key.
// It returns an *Error with code invalid on failure.
func ParseLink(s string) (Link, error) {
	s = strings.TrimSpace(s)
	if ticketRE.MatchString(s) {
		return Link{Kind: LinkTicket, Label: s}, nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return Link{}, invalid("links", "invalid link %q, want a URL or a ticket key such as PRO-1256", s)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch host := u.Hostname(); {
	case host == "github.com" && len(parts) >= 4 && parts[2] == "pull" && digitsRE.MatchString(parts[3]):
		return Link{Kind: LinkPR, Label: "#" + parts[3], URL: s}, nil
	case host == "linear.app" && len(parts) >= 3 && parts[1] == "issue" && ticketRE.MatchString(parts[2]):
		return Link{Kind: LinkTicket, Label: parts[2], URL: s}, nil
	default:
		return Link{Kind: LinkURL, Label: host, URL: s}, nil
	}
}

// setTaskLinks replaces the links of a task.
func setTaskLinks(ctx context.Context, tx *sql.Tx, taskID int64, inputs []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM task_links WHERE task_id = ?", taskID); err != nil {
		return err
	}
	for i, in := range inputs {
		l, err := ParseLink(in)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_links (task_id, kind, label, url, position) VALUES (?, ?, ?, ?, ?)",
			taskID, l.Kind, l.Label, l.URL, i); err != nil {
			return err
		}
	}
	return nil
}
