package kanban_test

import (
	"slices"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

var linkCases = []struct {
	in   string
	want kanban.Link
}{
	{"https://github.com/acme/api/pull/238",
		kanban.Link{Kind: kanban.LinkPR, Label: "#238", URL: "https://github.com/acme/api/pull/238"}},
	{"https://github.com/acme/api/pull/238/files?w=1#diff",
		kanban.Link{Kind: kanban.LinkPR, Label: "#238", URL: "https://github.com/acme/api/pull/238/files?w=1#diff"}},
	{"https://linear.app/acme/issue/PRO-1256/some-title",
		kanban.Link{Kind: kanban.LinkTicket, Label: "PRO-1256", URL: "https://linear.app/acme/issue/PRO-1256/some-title"}},
	{"https://linear.app/acme/issue/PRO-1256",
		kanban.Link{Kind: kanban.LinkTicket, Label: "PRO-1256", URL: "https://linear.app/acme/issue/PRO-1256"}},
	{"PRO-1256",
		kanban.Link{Kind: kanban.LinkTicket, Label: "PRO-1256", URL: ""}},
	{"  A1B-7  ",
		kanban.Link{Kind: kanban.LinkTicket, Label: "A1B-7", URL: ""}},
	{"https://example.com/a/b?c=d",
		kanban.Link{Kind: kanban.LinkURL, Label: "example.com", URL: "https://example.com/a/b?c=d"}},
	{"http://docs.example.com:8080/x",
		kanban.Link{Kind: kanban.LinkURL, Label: "docs.example.com", URL: "http://docs.example.com:8080/x"}},
	{"https://github.com/acme/api/issues/3",
		kanban.Link{Kind: kanban.LinkURL, Label: "github.com", URL: "https://github.com/acme/api/issues/3"}},
	{"https://linear.app/acme/project/x",
		kanban.Link{Kind: kanban.LinkURL, Label: "linear.app", URL: "https://linear.app/acme/project/x"}},
}

func TestParseLink(t *testing.T) {
	for _, tt := range linkCases {
		t.Run(tt.in, func(t *testing.T) {
			got, err := kanban.ParseLink(tt.in)
			if err != nil {
				t.Fatalf("ParseLink(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ParseLink(%q) = %+v, want %+v", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseLinkInvalid(t *testing.T) {
	for _, in := range []string{
		"",
		"   ",
		"pro-1256",
		"PRO-",
		"-12",
		"1PRO-2",
		"not a link",
		"ftp://example.com/file",
		"mailto:a@example.com",
		"example.com/path",
	} {
		t.Run(in, func(t *testing.T) {
			_, err := kanban.ParseLink(in)
			wantCode(t, err, kanban.CodeInvalid)
		})
	}
}

func TestLinksRoundTrip(t *testing.T) {
	s := newService(t)
	inputs := make([]string, len(linkCases))
	want := make([]kanban.Link, len(linkCases))
	for i, c := range linkCases {
		inputs[i] = c.in
		want[i] = c.want
	}
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "links", Links: inputs})
	if !slices.Equal(task.Links, want) {
		t.Fatalf("CreateTask links = %+v, want %+v", task.Links, want)
	}
	if got := mustGet(t, s, task.ID).Links; !slices.Equal(got, want) {
		t.Fatalf("GetTask links = %+v, want %+v", got, want)
	}
	list := mustList(t, s, kanban.TaskFilter{})
	if len(list) != 1 || !slices.Equal(list[0].Links, want) {
		t.Fatalf("ListTasks links = %+v, want %+v", list, want)
	}
}
