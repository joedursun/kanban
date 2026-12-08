package kanban

import (
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"slices"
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

// setTaskLinks replaces the links of a task and emits task.links_changed when the list changes.
func setTaskLinks(ctx context.Context, tx *txn, taskID int64, inputs []string) error {
	before, err := taskLinks(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if err := writeTaskLinks(ctx, tx, taskID, inputs); err != nil {
		return err
	}
	after, err := taskLinks(ctx, tx, taskID)
	if err != nil || slices.Equal(before, after) {
		return err
	}
	p := payload{}
	cutList(p, "from", before)
	cutList(p, "to", after)
	tx.emit(EventTaskLinksChanged, onTask(taskID), p)
	return nil
}

// taskLinks returns the links of a task in stored order.
func taskLinks(ctx context.Context, tx *txn, taskID int64) ([]Link, error) {
	links := []Link{}
	err := eachRow(ctx, tx, "SELECT kind, label, url FROM task_links WHERE task_id = ? ORDER BY position", []any{taskID},
		func(rows *sql.Rows) error {
			var l Link
			err := rows.Scan(&l.Kind, &l.Label, &l.URL)
			links = append(links, l)
			return err
		})
	return links, err
}

// writeTaskLinks replaces the links of a task.
func writeTaskLinks(ctx context.Context, tx *txn, taskID int64, inputs []string) error {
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
