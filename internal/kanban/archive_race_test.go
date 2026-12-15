package kanban_test

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S2 crash and concurrency tests. Two services on one file act as two processes.
// Each test checks where the ticket is in both files and its content.

// blockWait is how long a test waits to show that a call is blocked.
const blockWait = 200 * time.Millisecond

// stepDeadline stops a test that waits for a hook that never runs.
const stepDeadline = 10 * time.Second

// pauseAt sets a hook on s that stops at stage. reached closes when the hook runs. The hook
// continues when the caller closes the returned release channel.
func pauseAt(t *testing.T, s *kanban.Service, stage string) (reached <-chan struct{}, release chan<- struct{}) {
	t.Helper()
	r, rel := make(chan struct{}), make(chan struct{})
	var once sync.Once
	kanban.SetArchiveHook(s, func(got string) error {
		if got == stage {
			once.Do(func() { close(r) })
			<-rel
		}
		return nil
	})
	return r, rel
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(stepDeadline):
		t.Fatalf("timeout: %s", what)
	}
}

type bulkOut struct {
	res kanban.BulkResult
	err error
}

func goBulk(fn func() (kanban.BulkResult, error)) <-chan bulkOut {
	ch := make(chan bulkOut, 1)
	go func() {
		res, err := fn()
		ch <- bulkOut{res, err}
	}()
	return ch
}

func recvBulk(t *testing.T, ch <-chan bulkOut, what string) bulkOut {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(stepDeadline):
		t.Fatalf("timeout: %s", what)
	}
	return bulkOut{}
}

// wantRestoredContent restores id on s and checks the full content and the attachments.
func wantRestoredContent(t *testing.T, s *kanban.Service, rt richTask) {
	t.Helper()
	kanban.SetArchiveHook(s, nil)
	mustRestore(t, s, rt.task.ID)
	wantContent(t, s, rt.task)
	wantRichAttachments(t, s, rt)
}

// A holds the live lock between its archive commit and its live delete. B's cleanup waits for it.
func TestCleanupWaitsForArchive(t *testing.T) {
	e := newArcEnv(t)
	b := e.open(t)
	rich := seedRich(t, e.s, e.clk)
	id := rich.task.ID
	reached, release := pauseAt(t, e.s, "archive.committed")
	a := goBulk(func() (kanban.BulkResult, error) { return e.s.ArchiveTasks(t.Context(), []int64{id}) })
	waitFor(t, reached, "A did not reach archive.committed")

	// A is between its two commits, so X is in both files.
	if n := liveCount(t, b, id); n != 1 {
		t.Fatalf("live rows while A waits = %d, want 1", n)
	}
	wantArchived(t, e.path, id, rich.task.Title, richDescription)

	type settled struct {
		rep kanban.SettleReport
		err error
	}
	bDone := make(chan settled, 1)
	go func() {
		rep, err := b.SettleArchive(t.Context())
		bDone <- settled{rep, err}
	}()
	select {
	case out := <-bDone:
		close(release)
		t.Fatalf("B's cleanup finished while A holds the live lock: %+v, %v", out.rep, out.err)
	case <-time.After(blockWait):
	}
	close(release)

	out := recvBulk(t, a, "A did not finish")
	if out.err != nil {
		t.Fatalf("A ArchiveTasks: %v", out.err)
	}
	wantBulk(t, "A ArchiveTasks", out.res, keysOf(id))
	var bOut settled
	select {
	case bOut = <-bDone:
	case <-time.After(stepDeadline):
		t.Fatal("B's cleanup did not finish")
	}
	if bOut.err != nil || len(bOut.rep.Removed) != 0 || len(bOut.rep.Conflicts) != 0 {
		t.Fatalf("B SettleArchive = %+v, %v, want nothing removed and no conflict", bOut.rep, bOut.err)
	}

	wantNotLive(t, e.s, id)
	wantNotLive(t, b, id)
	wantArchived(t, e.path, id, rich.task.Title, richDescription, "re: 日本 reply")
	wantRestoredContent(t, e.s, rich)
}

// A restores X and stops after step 1. B archives X. A then runs step 2, which removes nothing.
func TestArchiveBetweenRestoreSteps(t *testing.T) {
	e := newArcEnv(t)
	b := e.open(t)
	rich := seedRich(t, e.s, e.clk)
	id := rich.task.ID
	mustArchive(t, e.s, id)
	e.clk.Advance(time.Hour)
	restoredAt := e.clk.Now()
	reached, release := pauseAt(t, e.s, "restore.committed")
	a := goBulk(func() (kanban.BulkResult, error) { return e.s.RestoreTasks(t.Context(), []int64{id}) })
	waitFor(t, reached, "A did not reach restore.committed")

	wantContent(t, b, rich.task)
	wantArchived(t, e.path, id, rich.task.Title)
	e.clk.Advance(time.Hour)
	bAt := e.clk.Now()
	mustArchive(t, b, id)
	close(release)

	out := recvBulk(t, a, "A did not finish")
	if out.err != nil {
		t.Fatalf("A RestoreTasks: %v", out.err)
	}
	wantBulk(t, "A RestoreTasks", out.res, keysOf(id))
	wantNotLive(t, e.s, id)
	row := wantArchived(t, e.path, id, rich.task.Title, richDescription, "re: 日本 reply")
	if row.ArchivedAt != stampOf(bAt) || row.UpdatedAt != stampOf(restoredAt) {
		t.Fatalf("archive row archived_at %s, updated_at %s, want B's row: %s, %s", row.ArchivedAt, row.UpdatedAt, stampOf(bAt), stampOf(restoredAt))
	}
	wantRestoredContent(t, e.s, rich)
}

// A restores X and stops after step 1. B deletes the archive copy of X. X stays live.
func TestDeleteBetweenRestoreSteps(t *testing.T) {
	e := newArcEnv(t)
	b := e.open(t)
	rich := seedRich(t, e.s, e.clk)
	id := rich.task.ID
	mustArchive(t, e.s, id)
	e.clk.Advance(time.Hour)
	reached, release := pauseAt(t, e.s, "restore.committed")
	a := goBulk(func() (kanban.BulkResult, error) { return e.s.RestoreTasks(t.Context(), []int64{id}) })
	waitFor(t, reached, "A did not reach restore.committed")

	res, err := b.DeleteArchived(t.Context(), []int64{id})
	if err != nil {
		close(release)
		t.Fatalf("B DeleteArchived: %v", err)
	}
	wantBulk(t, "B DeleteArchived", res, keysOf(id))
	close(release)

	out := recvBulk(t, a, "A did not finish")
	if out.err != nil {
		t.Fatalf("A RestoreTasks: %v", out.err)
	}
	wantBulk(t, "A RestoreTasks", out.res, keysOf(id))
	wantNotArchived(t, e.path, id)
	for _, s := range []*kanban.Service{e.s, b} {
		wantContent(t, s, rich.task)
		wantRichAttachments(t, s, rich)
	}
}

// Two services archive the same 100 ids at once. Each id is archived once.
func TestTwoServicesArchiveSameIDs(t *testing.T) {
	e := newArcEnv(t)
	b := e.open(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"same"}, 100)...)
	ids := taskIDs(tasks)
	start := eventHead(t, e.s)

	gate := make(chan struct{})
	var outs [2]bulkOut
	var wg sync.WaitGroup
	for i, s := range []*kanban.Service{e.s, b} {
		wg.Go(func() {
			<-gate
			outs[i].res, outs[i].err = s.ArchiveTasks(t.Context(), ids)
		})
	}
	close(gate)
	wg.Wait()

	done := map[string]int{}
	for i, out := range outs {
		if out.err != nil {
			t.Fatalf("service %d ArchiveTasks: %v", i, out.err)
		}
		for _, k := range out.res.Keys {
			done[k]++
		}
		for _, skip := range out.res.Skipped {
			if skip.Code != kanban.CodeNotFound {
				t.Fatalf("service %d skipped %s with %q, want not_found", i, skip.Key, skip.Code)
			}
		}
		if n := len(out.res.Keys) + len(out.res.Skipped); n != len(ids) {
			t.Fatalf("service %d: %d keys plus skips, want %d", i, n, len(ids))
		}
	}
	for _, k := range keysOf(ids...) {
		if done[k] != 1 {
			t.Fatalf("%s archived %d times, want 1", k, done[k])
		}
	}
	evs := eventsAfter(t, e.s, start)
	seen := map[int64]bool{}
	for _, ev := range evs {
		if ev.Name != kanban.EventTaskArchived || seen[*ev.TaskID] {
			t.Fatalf("event %d = %s of %d, want one task.archived per id", ev.Seq, ev.Name, *ev.TaskID)
		}
		seen[*ev.TaskID] = true
	}
	if len(evs) != len(ids) {
		t.Fatalf("events = %d, want %d", len(evs), len(ids))
	}
	for _, id := range ids {
		wantNotLive(t, e.s, id)
		wantArchived(t, e.path, id, "same")
	}
}

// The child process of TestCrashInSubprocess reads these.
const (
	crashStageEnv = "KANBAN_TEST_CRASH_STAGE"
	crashPathEnv  = "KANBAN_TEST_CRASH_PATH"
	crashIDEnv    = "KANBAN_TEST_CRASH_ID"
	crashTimeEnv  = "KANBAN_TEST_CRASH_TIME"
	crashExit     = 3
)

// A process ends at a stage between two commits. The next start finds the ticket live.
func TestCrashInSubprocess(t *testing.T) {
	if stage := os.Getenv(crashStageEnv); stage != "" {
		crashChild(t, stage)
		return
	}
	for _, stage := range []string{"archive.committed", "restore.committed"} {
		t.Run(stage, func(t *testing.T) {
			e := newArcEnv(t)
			rich := seedRich(t, e.s, e.clk)
			id := rich.task.ID
			if stage == "restore.committed" {
				mustArchive(t, e.s, id)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrashInSubprocess$", "-test.count=1")
			cmd.Env = append(os.Environ(), crashStageEnv+"="+stage, crashPathEnv+"="+e.path,
				crashIDEnv+"="+strconv.FormatInt(id, 10), crashTimeEnv+"="+e.clk.Now().Add(time.Hour).Format(time.RFC3339))
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
				t.Fatalf("child = %v, want exit code %d\n%s", err, crashExit, out)
			}

			// The ticket is in both files.
			if n := liveCount(t, e.s, id); n != 1 {
				t.Fatalf("live rows after the crash = %d, want 1", n)
			}
			wantArchived(t, e.path, id, rich.task.Title, richDescription)

			// The next start settles.
			s := e.open(t)
			mustSettle(t, s, keysOf(id), nil)
			wantContent(t, s, rich.task)
			wantRichAttachments(t, s, rich)
			wantNotArchived(t, e.path, id)
		})
	}
}

// crashChild runs in the child process. It ends the process with crashExit at stage.
func crashChild(t *testing.T, stage string) {
	id, err := strconv.ParseInt(os.Getenv(crashIDEnv), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, os.Getenv(crashTimeEnv))
	if err != nil {
		t.Fatal(err)
	}
	s, err := kanban.Open(os.Getenv(crashPathEnv), kanban.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	kanban.SetArchiveHook(s, func(got string) error {
		if got == stage {
			os.Exit(crashExit)
		}
		return nil
	})
	if stage == "archive.committed" {
		_, err = s.ArchiveTasks(t.Context(), []int64{id})
	} else {
		_, err = s.RestoreTasks(t.Context(), []int64{id})
	}
	t.Fatalf("the call returned %v before stage %s", err, stage)
}
