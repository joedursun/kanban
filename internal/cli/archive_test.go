package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/cli"
	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S6 tests of "kanban archive" and "kanban settings" (plan section 7), and the
// read parity of REST, CLI and MCP.

// withSvc opens the database of c, calls fn, and closes it. The CLI has no attachment or comment commands.
func (c *cliEnv) withSvc(fn func(svc *kanban.Service)) {
	c.t.Helper()
	svc, err := kanban.Open(c.db)
	if err != nil {
		c.t.Fatalf("kanban.Open: %v", err)
	}
	defer svc.Close()
	fn(svc)
}

// fail runs the CLI and checks exit 1, no stdout and an error that contains each part.
func (c *cliEnv) fail(parts []string, args ...string) string {
	c.t.Helper()
	code, stdout, stderr := c.run(args...)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "error: ") {
		c.t.Fatalf("kanban %s: exit %d, stdout %q, stderr %q, want exit 1 with an error", strings.Join(args, " "), code, stdout, stderr)
	}
	for _, p := range parts {
		if !strings.Contains(stderr, p) {
			c.t.Fatalf("kanban %s: stderr %q does not contain %q", strings.Join(args, " "), stderr, p)
		}
	}
	return stderr
}

// wantBulkKeys checks the keys and the skips of a BulkResult. A skip is "K-12 code".
func wantBulkKeys(t *testing.T, res kanban.BulkResult, keys []string, skips ...string) {
	t.Helper()
	got := make([]string, len(res.Skipped))
	for i, s := range res.Skipped {
		got[i] = s.Key + " " + s.Code
	}
	if res.Keys == nil || res.Skipped == nil || !slices.Equal(res.Keys, keys) || !slices.Equal(got, skips) {
		t.Fatalf("bulk result = %+v, want keys %v, skipped %v", res, keys, skips)
	}
}

// listKeys runs "archive list" with args and returns the keys of the page.
func (c *cliEnv) listKeys(args ...string) []string {
	c.t.Helper()
	p := runJSON[kanban.ArchivePage](c, append([]string{"archive", "list"}, args...)...)
	keys := []string{}
	for _, s := range p.Tasks {
		keys = append(keys, s.Key)
	}
	return keys
}

func wantKeyList(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// archiveCLI makes K-1 (Done, project Kanban, label backend, link, attachment), K-2 (Done) and K-3 (Todo).
func archiveCLI(t *testing.T) *cliEnv {
	t.Helper()
	c := newCLI(t)
	c.ok("project", "add", "Kanban")
	c.ok("task", "add", "First", "-s", "done", "-p", "Kanban", "-l", "backend", "--link", "PRO-1256", "-d", "keep me")
	c.ok("task", "add", "Second", "-s", "done")
	c.ok("task", "add", "Third")
	c.withSvc(func(svc *kanban.Service) {
		if _, err := svc.AddAttachment(t.Context(), 1, "notes.txt", []byte("notes")); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AddComment(t.Context(), 1, kanban.CommentInput{Body: "a comment"}); err != nil {
			t.Fatal(err)
		}
	})
	return c
}

func TestArchiveCommands(t *testing.T) {
	c := archiveCLI(t)

	wantBulkKeys(t, runJSON[kanban.BulkResult](c, "archive", "add", "K-1", "2"), []string{"K-1", "K-2"})
	out := c.ok("archive", "add", "K-3", "K-99")
	if !strings.Contains(out, "archived K-3\n") || !strings.Contains(out, "skipped K-99: ") {
		t.Fatalf("archive add text:\n%s", out)
	}
	c.fail(nil, "task", "show", "K-3")

	wantKeyList(t, "archive list", c.listKeys(), "K-3", "K-2", "K-1")
	wantKeyList(t, "archive list -q", c.listKeys("-q", "pro-1256"), "K-1")
	wantKeyList(t, "archive list -p", c.listKeys("-p", "Kanban"), "K-1")
	wantKeyList(t, "archive list -l", c.listKeys("-l", "backend"), "K-1")
	wantKeyList(t, "archive list -p none", c.listKeys("-p", "none"), "K-3", "K-2")
	p := runJSON[kanban.ArchivePage](c, "archive", "list", "--limit", "2")
	if len(p.Tasks) != 2 || p.Total != 3 || p.NextCursor == "" {
		t.Fatalf("archive list --limit 2 = %+v", p)
	}
	wantKeyList(t, "archive list --cursor", c.listKeys("--limit", "2", "--cursor", p.NextCursor), "K-1")
	out = c.ok("archive", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !slices.Equal(strings.Fields(lines[0]), []string{"KEY", "STATUS", "PROJECT", "ARCHIVED", "TITLE"}) ||
		!strings.Contains(out, "First") || !strings.Contains(out, "3 of 3") {
		t.Fatalf("archive list text:\n%s", out)
	}
	if out := c.ok("archive", "list", "--limit", "2"); !strings.Contains(out, "2 of 3; next: --cursor "+p.NextCursor) {
		t.Fatalf("archive list --limit 2 text:\n%s", out)
	}
	c.fail(nil, "archive", "list", "--cursor", "junk")

	at := runJSON[kanban.ArchivedTask](c, "archive", "show", "K-1")
	if at.Key != "K-1" || at.Description != "keep me" || len(at.Attachments) != 1 || len(at.Comments) != 1 || len(at.Labels) != 1 {
		t.Fatalf("archive show = %+v", at)
	}
	out = c.ok("archive", "show", "k-1")
	for _, want := range []string{"K-1", "First", "status: done", "project: Kanban", "labels: backend", "keep me", "a comment", "archived: ", "attachments:", "notes.txt"} {
		if !strings.Contains(out, want) {
			t.Fatalf("archive show text does not contain %q:\n%s", want, out)
		}
	}
	c.fail(nil, "archive", "show", "K-99")

	wantBulkKeys(t, runJSON[kanban.BulkResult](c, "archive", "restore", "K-2"), []string{"K-2"})
	if out := c.ok("archive", "restore", "K-3"); !strings.Contains(out, "restored K-3") {
		t.Fatalf("archive restore text:\n%s", out)
	}
	if got := runJSON[kanban.Task](c, "task", "show", "K-3"); got.Title != "Third" {
		t.Fatalf("restored task = %+v", got)
	}

	c.fail([]string{"add --yes to delete for good"}, "archive", "rm", "K-1")
	wantKeyList(t, "archive list after rm without --yes", c.listKeys(), "K-1")
	wantBulkKeys(t, runJSON[kanban.BulkResult](c, "archive", "rm", "K-1", "--yes"), []string{"K-1"})
	c.ok("archive", "add", "K-2")
	if out := c.ok("archive", "rm", "K-2", "--yes"); !strings.Contains(out, "deleted K-2 from the archive") {
		t.Fatalf("archive rm text:\n%s", out)
	}
	wantKeyList(t, "archive list after rm", c.listKeys())

	st := runJSON[kanban.ArchiveStatus](c, "archive", "status")
	if st.State != kanban.ArchiveOK || st.Tasks != 0 || st.Conflicts == nil {
		t.Fatalf("archive status = %+v", st)
	}
	if out := c.ok("archive", "status"); !strings.Contains(out, "ok") || !strings.Contains(out, "archive.db") {
		t.Fatalf("archive status text:\n%s", out)
	}
	if rep := runJSON[kanban.VerifyReport](c, "archive", "verify"); !slices.Equal(rep.Integrity, []string{"ok"}) || !rep.IndexOK {
		t.Fatalf("archive verify = %+v", rep)
	}
	c.ok("archive", "verify")

	// 12.1, 12.2: no adopt, reindex or copy command.
	if got, want := subcommands(t, c.ok("archive", "--help")), []string{"add", "list", "recover", "restore", "rm", "show", "status", "verify"}; !slices.Equal(got, want) {
		t.Fatalf("archive subcommands = %v, want %v", got, want)
	}
	// Recover refuses a sound archive.
	c.fail(nil, "archive", "recover")
}

// subcommands returns the sorted names under "Available Commands:" of a help text, without help and completion.
func subcommands(t *testing.T, help string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(help, "Available Commands:\n")
	if !ok {
		t.Fatalf("help has no command list:\n%s", help)
	}
	var out []string
	for line := range strings.Lines(rest) {
		if strings.TrimSpace(line) == "" {
			break
		}
		if name := strings.Fields(line)[0]; name != "help" && name != "completion" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func TestSettingsCommand(t *testing.T) {
	c := newCLI(t)
	if s := runJSON[kanban.Settings](c, "settings"); s.AutoArchiveDays != kanban.DefaultAutoArchiveDays {
		t.Fatalf("settings = %+v", s)
	}
	if s := runJSON[kanban.Settings](c, "settings", "--auto-archive-days", "30"); s.AutoArchiveDays != 30 {
		t.Fatalf("settings --auto-archive-days 30 = %+v", s)
	}
	if out := c.ok("settings"); !strings.Contains(out, "auto_archive_days: 30") {
		t.Fatalf("settings text:\n%s", out)
	}
	c.fail(nil, "settings", "--auto-archive-days", "-1")
	c.fail(nil, "settings", "--auto-archive-days", "3651")
	if s := runJSON[kanban.Settings](c, "settings", "--auto-archive-days", "0"); s.AutoArchiveDays != 0 {
		t.Fatalf("settings --auto-archive-days 0 = %+v", s)
	}
}

// 2 and 7: an agent actor cannot archive, restore, delete or change settings. It can read.
func TestArchiveCommandsRefuseAgent(t *testing.T) {
	c := archiveCLI(t)
	c.ok("archive", "add", "K-1")
	writes := [][]string{
		{"archive", "add", "K-2"},
		{"archive", "restore", "K-1"},
		{"archive", "rm", "K-1", "--yes"},
		{"settings", "--auto-archive-days", "5"},
	}
	for _, w := range writes {
		c.fail([]string{"only the user"}, append([]string{"--as", "agent"}, w...)...)
		c.fail(nil, append([]string{"--as", "agent:worker-1"}, w...)...)
		c.fail(nil, append([]string{"--json", "--as", "worker-1"}, w...)...)
	}
	t.Setenv("KANBAN_ACTOR", "agent:worker-2")
	for _, w := range append(writes, []string{"archive", "recover", "--empty"}, []string{"archive", "verify"}) {
		c.fail([]string{"only the user"}, w...)
	}
	// Reads work for the agent.
	wantKeyList(t, "archive list as agent", c.listKeys(), "K-1")
	runJSON[kanban.ArchivedTask](c, "archive", "show", "K-1")
	runJSON[kanban.ArchiveStatus](c, "archive", "status")
	if s := runJSON[kanban.Settings](c, "settings"); s.AutoArchiveDays != kanban.DefaultAutoArchiveDays {
		t.Fatalf("settings = %+v, want the default", s)
	}
	t.Setenv("KANBAN_ACTOR", "")
	if got := runJSON[kanban.Task](c, "task", "show", "K-2"); got.Status != kanban.Done {
		t.Fatalf("K-2 = %+v, want it live", got)
	}
}

// garbageArchive replaces archive.db next to the live file with bytes that are not a database.
func garbageArchive(t *testing.T, db string) {
	t.Helper()
	path := filepath.Join(filepath.Dir(db), "archive", "archive.db")
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(path + suffix)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("not a database "), 600), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveVerifyDamaged(t *testing.T) {
	c := archiveCLI(t)
	c.ok("archive", "add", "K-1")
	garbageArchive(t, c.db)

	if code, _, _ := c.run("archive", "verify"); code != 1 {
		t.Fatalf("archive verify of a damaged file: exit %d, want 1", code)
	}
	if code, _, _ := c.run("archive", "verify", "--json"); code != 1 {
		t.Fatalf("archive verify --json of a damaged file: exit %d, want 1", code)
	}
	if st := runJSON[kanban.ArchiveStatus](c, "archive", "status"); st.State != kanban.ArchiveDamaged || !strings.Contains(st.Message, "kanban archive recover") {
		t.Fatalf("archive status = %+v", st)
	}
	c.fail([]string{"kanban archive recover"}, "archive", "list")
	c.fail([]string{"kanban archive recover"}, "archive", "show", "K-1")
	c.fail([]string{"kanban archive recover"}, "archive", "add", "K-2")
	runJSON[taskList](c, "task", "list")

	// No copy exists, so only --empty recovers.
	c.fail(nil, "archive", "recover")
	rep := runJSON[kanban.RecoverReport](c, "archive", "recover", "--empty")
	if rep.MovedTo == "" {
		t.Fatalf("archive recover --empty = %+v, want the damaged file moved", rep)
	}
	if st := runJSON[kanban.ArchiveStatus](c, "archive", "status"); st.State != kanban.ArchiveOK {
		t.Fatalf("archive status after recover = %+v", st)
	}
}

// 7: dates are local days, and --*-to includes its day.
func TestArchiveListDates(t *testing.T) {
	day1 := time.Date(2026, 7, 10, 0, 0, 0, 0, time.Local)
	now := day1
	cli.SetOpenOptions(t, kanban.WithClock(func() time.Time { return now }))
	c := newCLI(t)
	c.ok("task", "add", "first")
	c.ok("archive", "add", "K-1")
	now = day1.Add(24*time.Hour - time.Second)
	c.ok("task", "add", "second")
	c.ok("archive", "add", "K-2")
	now = day1.Add(24 * time.Hour)
	c.ok("task", "add", "third")
	c.ok("archive", "add", "K-3")

	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"--archived-from", "2026-07-10", "--archived-to", "2026-07-10"}, []string{"K-2", "K-1"}},
		{[]string{"--archived-to", "2026-07-10"}, []string{"K-2", "K-1"}},
		{[]string{"--archived-from", "2026-07-11"}, []string{"K-3"}},
		{[]string{"--archived-to", "2026-07-09"}, nil},
		{[]string{"--archived-to", "2026-07-11"}, []string{"K-3", "K-2", "K-1"}},
		{[]string{"--created-from", "2026-07-11"}, []string{"K-3"}},
		{[]string{"--created-to", "2026-07-10"}, []string{"K-2", "K-1"}},
		{[]string{"--created-from", "2026-07-10", "--created-to", "2026-07-10", "--archived-from", "2026-07-10"}, []string{"K-2", "K-1"}},
	}
	for _, tt := range cases {
		wantKeyList(t, "archive list "+strings.Join(tt.args, " "), c.listKeys(tt.args...), tt.want...)
	}
	for _, bad := range []string{"07/10/2026", "2026-7-10", "yesterday", "2026-07-10T00:00:00Z"} {
		c.fail(nil, "archive", "list", "--archived-from", bad)
	}
}

// 9 S6: REST, CLI and MCP give the same JSON for the same archive read.
func TestArchiveReadParity(t *testing.T) {
	c := archiveCLI(t)
	c.ok("archive", "add", "K-1", "K-2")
	rest := restClient(t, openDB(t, c.db))
	call := mcpCaller(t, mcpConnect(t, openDB(t, c.db)))

	reads := []struct {
		name string
		rest string
		cli  []string
		tool string
		args map[string]any
	}{
		{"show", "/api/archive/K-1", []string{"archive", "show", "K-1"}, "get_archived_task", map[string]any{"task": "K-1"}},
		{"list", "/api/archive", []string{"archive", "list"}, "search_archive", map[string]any{}},
		{"list with a query", "/api/archive?q=keep", []string{"archive", "list", "-q", "keep"}, "search_archive", map[string]any{"query": "keep"}},
		{"list page", "/api/archive?limit=1", []string{"archive", "list", "--limit", "1"}, "search_archive", map[string]any{"limit": 1}},
	}
	// The helpers fail the test itself, so the reads run in one loop with no subtests.
	for _, r := range reads {
		want := decodeMap(t, "REST "+r.name, rest("GET", r.rest, nil, 200))
		wantSame(t, "CLI "+r.name, decodeMap(t, "CLI "+r.name, []byte(c.ok(append(r.cli, "--json")...))), want)
		wantSame(t, "MCP "+r.name, decodeMap(t, "MCP "+r.name, call(r.tool, r.args)), want)
	}
}
