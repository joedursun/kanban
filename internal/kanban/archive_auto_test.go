package kanban_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

// This file has the S4 tests: settings, auto-archive and the StartArchive loop (plan 5.12, 12.4, 12.5, 12.22).

func mustSaveDays(t *testing.T, s *kanban.Service, days int) {
	t.Helper()
	got, err := s.SaveSettings(t.Context(), kanban.SettingsInput{AutoArchiveDays: &days})
	if err != nil || got.AutoArchiveDays != days {
		t.Fatalf("SaveSettings(%d) = %+v, %v", days, got, err)
	}
}

func wantDays(t *testing.T, s *kanban.Service, want int) {
	t.Helper()
	got, err := s.GetSettings(t.Context())
	if err != nil || got.AutoArchiveDays != want {
		t.Fatalf("GetSettings = %+v, %v, want auto_archive_days %d", got, err, want)
	}
}

// mustAuto runs AutoArchive and checks the number of archived tasks.
func mustAuto(t *testing.T, s *kanban.Service, want int) {
	t.Helper()
	n, err := s.AutoArchive(t.Context())
	if err != nil || n != want {
		t.Fatalf("AutoArchive = %d, %v, want %d, nil", n, err, want)
	}
}

func TestSettings(t *testing.T) {
	e := newArcEnv(t)
	ctx := t.Context()
	wantDays(t, e.s, kanban.DefaultAutoArchiveDays)
	if kanban.DefaultAutoArchiveDays != 14 {
		t.Fatalf("DefaultAutoArchiveDays = %d, want 14", kanban.DefaultAutoArchiveDays)
	}

	start := eventHead(t, e.s)
	from := 14
	for _, days := range []int{0, 30, kanban.AutoArchiveDaysMax} {
		mustSaveDays(t, e.s, days)
		wantDays(t, e.s, days)
		evs := eventsAfter(t, e.s, start)
		wantEventNames(t, evs, kanban.EventSettingsUpdated)
		if evs[0].TaskID != nil || evs[0].ProjectID != nil {
			t.Fatalf("settings.updated ref = task %v, project %v, want none", evs[0].TaskID, evs[0].ProjectID)
		}
		wantEventData(t, evs[0], map[string]any{"changes": map[string]any{"auto_archive_days": map[string]any{"from": from, "to": days}}})
		start, from = evs[0].Seq, days
	}
	if kanban.AutoArchiveDaysMax != 3650 {
		t.Fatalf("AutoArchiveDaysMax = %d, want 3650", kanban.AutoArchiveDaysMax)
	}

	for _, days := range []int{-1, 3651} {
		_, err := e.s.SaveSettings(ctx, kanban.SettingsInput{AutoArchiveDays: &days})
		wantInvalidField(t, err, "auto_archive_days")
	}
	agent := kanban.WithActor(ctx, kanban.AgentActor("worker"))
	days := 5
	_, err := e.s.SaveSettings(agent, kanban.SettingsInput{AutoArchiveDays: &days})
	wantCode(t, err, kanban.CodeForbidden)
	if got, err := e.s.SaveSettings(ctx, kanban.SettingsInput{}); err != nil || got.AutoArchiveDays != 3650 {
		t.Fatalf("SaveSettings with no field = %+v, %v, want 3650 kept", got, err)
	}
	if evs := eventsAfter(t, e.s, start); len(evs) != 0 {
		t.Fatalf("events after the failed and empty saves = %v, want none", evs)
	}
	// Another process reads the stored value.
	wantDays(t, e.open(t), 3650)
}

// The clock of a Done task is completed_at. The task goes in the first second after the period.
func TestAutoArchiveBoundary(t *testing.T) {
	e := newArcEnv(t)
	done := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done})
	others := []kanban.Task{
		mustCreate(t, e.s, kanban.CreateTaskInput{Title: "todo"}),
		mustCreate(t, e.s, kanban.CreateTaskInput{Title: "backlog", Status: kanban.Backlog}),
		mustCreate(t, e.s, kanban.CreateTaskInput{Title: "review", Status: kanban.InReview}),
	}
	e.clk.Advance(13 * day)
	mustAuto(t, e.s, 0)
	e.clk.Advance(day)
	mustAuto(t, e.s, 0)
	if n := liveCount(t, e.s, done.ID); n != 1 {
		t.Fatalf("live rows of a task done exactly 14 days ago = %d, want 1", n)
	}

	e.clk.Advance(time.Second)
	start := eventHead(t, e.s)
	mustAuto(t, e.s, 1)
	wantNotLive(t, e.s, done.ID)
	wantArchived(t, e.path, done.ID, "done")
	for _, task := range others {
		wantContent(t, e.s, task)
	}
	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, kanban.EventTaskArchived)
	if evs[0].Actor != kanban.UserActor() || evs[0].Data["auto"] != true {
		t.Fatalf("task.archived actor %v, auto %v, want the user and true", evs[0].Actor, evs[0].Data["auto"])
	}
	mustAuto(t, e.s, 0)
}

// A restore starts a new period: the clock is the later of completed_at and restored_at.
func TestAutoArchiveAfterRestore(t *testing.T) {
	e := newArcEnv(t)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done})
	e.clk.Advance(20 * day)
	mustAuto(t, e.s, 1)
	e.clk.Advance(day)
	mustRestore(t, e.s, task.ID)
	if got := mustGet(t, e.s, task.ID); got.Status != kanban.Done || got.CompletedAt == nil || !got.CompletedAt.Equal(task.CompletedAt.UTC()) {
		t.Fatalf("restored task = status %s, completed_at %v, want done and %v", got.Status, got.CompletedAt, task.CompletedAt)
	}
	e.clk.Advance(14 * day)
	mustAuto(t, e.s, 0)
	if n := liveCount(t, e.s, task.ID); n != 1 {
		t.Fatalf("live rows 14 days after the restore = %d, want 1", n)
	}
	e.clk.Advance(time.Second)
	mustAuto(t, e.s, 1)
	wantNotLive(t, e.s, task.ID)
}

// Each run reads the setting, also a value that another process saved. 0 archives nothing and makes no file.
func TestAutoArchiveReadsSettingEachRun(t *testing.T) {
	e := newArcEnv(t)
	other := e.open(t)
	mustSaveDays(t, e.s, 0)
	task := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "done", Status: kanban.Done})
	e.clk.Advance(20 * day)
	mustAuto(t, e.s, 0)
	if fileExists(t, arcFile(e.path)) {
		t.Fatal("AutoArchive with 0 days made archive.db")
	}
	mustSaveDays(t, other, 30)
	mustAuto(t, e.s, 0)
	mustSaveDays(t, other, 14)
	mustAuto(t, e.s, 1)
	wantNotLive(t, e.s, task.ID)
}

// 120 old tasks go in 3 batches of at most 50.
func TestAutoArchiveBatches(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"old"}, 120)...)
	e.clk.Advance(15 * day)
	var batches int
	kanban.SetArchiveHook(e.s, countStage("archive.committed", &batches))
	mustAuto(t, e.s, 120)
	if batches != 3 {
		t.Fatalf("archive batches = %d, want 3", batches)
	}
	for _, task := range tasks {
		wantNotLive(t, e.s, task.ID)
	}
}

// Two processes run the auto-archive at once. Each task goes once.
func TestAutoArchiveTwoProcesses(t *testing.T) {
	e := newArcEnv(t)
	tasks := mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"old"}, 100)...)
	e.clk.Advance(15 * day)
	start := eventHead(t, e.s)
	svcs := []*kanban.Service{e.s, e.open(t)}
	ns := make([]int, len(svcs))
	errs := make([]error, len(svcs))
	var wg sync.WaitGroup
	for i, s := range svcs {
		wg.Go(func() { ns[i], errs[i] = s.AutoArchive(t.Context()) })
	}
	wg.Wait()
	for i := range svcs {
		if errs[i] != nil {
			t.Fatalf("AutoArchive in process %d: %v", i, errs[i])
		}
	}
	if ns[0]+ns[1] != 100 {
		t.Fatalf("AutoArchive counts = %v, want a sum of 100", ns)
	}
	evs := eventsAfter(t, e.s, start)
	wantEventNames(t, evs, slices.Repeat([]kanban.EventName{kanban.EventTaskArchived}, 100)...)
	for _, task := range tasks {
		wantNotLive(t, e.s, task.ID)
		wantArchived(t, e.path, task.ID, "old")
	}
}

// insertDoneCopy puts a live Done row of task into the live file with raw SQL, older than its archive copy.
func insertDoneCopy(t *testing.T, s *kanban.Service, task kanban.Task) {
	t.Helper()
	if _, err := kanban.DB(s).ExecContext(t.Context(), `INSERT INTO tasks (id, title, status, position, created_at, updated_at, completed_at)
		VALUES (?, ?, 'done', 0, ?, ?, ?)`, task.ID, task.Title, stampOf(task.CreatedAt), stampOf(task.UpdatedAt.Add(-time.Hour)), stampOf(*task.CompletedAt)); err != nil {
		t.Fatalf("insert done copy of %s: %v", task.Key, err)
	}
}

// conflictEnv makes 60 old Done tasks that are in both files with a newer archive copy, then one old
// Done task that is only live. It returns the env, the conflict tasks and the last task.
func conflictEnv(t *testing.T) (arcEnv, []kanban.Task, kanban.Task) {
	t.Helper()
	e := newArcEnv(t)
	olds := mustCreateTitles(t, e.s, kanban.Done, slices.Repeat([]string{"conflict"}, 60)...)
	mustArchive(t, e.s, taskIDs(olds)...)
	for _, task := range olds {
		insertDoneCopy(t, e.s, task)
	}
	e.clk.Advance(time.Hour)
	last := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "last", Status: kanban.Done})
	e.clk.Advance(15 * day)
	return e, olds, last
}

// 12.5 and 12.22: more than one batch of skipped tasks does not stop the tasks after them,
// and a conflict is no error. ArchiveStatus lists the conflicts.
func TestAutoArchiveSkipsConflicts(t *testing.T) {
	e, olds, last := conflictEnv(t)
	mustAuto(t, e.s, 1)
	wantNotLive(t, e.s, last.ID)
	wantArchived(t, e.path, last.ID, "last")
	for _, task := range olds {
		if n := liveCount(t, e.s, task.ID); n != 1 {
			t.Fatalf("live rows of %s = %d, want 1", task.Key, n)
		}
		if readArcRow(t, e.path, task.ID) == nil {
			t.Fatalf("archive row of %s is gone", task.Key)
		}
	}
	if got := e.s.ArchiveStatus(t.Context()).Conflicts; !slices.Equal(got, keysOf(taskIDs(olds)...)) {
		t.Fatalf("ArchiveStatus conflicts = %v, want %v", got, keysOf(taskIDs(olds)...))
	}
	mustAuto(t, e.s, 0)
}

// arcLoop drives the StartArchive loop of one service with a tick channel.
type arcLoop struct {
	tick chan time.Time
	runs chan struct{}
	errs chan error
}

// startArcLoop starts StartArchive on s. onStage, when not nil, runs at each hook stage.
// The test stops the loop at the end.
func startArcLoop(t *testing.T, s *kanban.Service, onStage func(string) error) *arcLoop {
	t.Helper()
	l := &arcLoop{tick: make(chan time.Time), runs: make(chan struct{}, 64), errs: make(chan error, 64)}
	kanban.SetArchiveTick(s, l.tick)
	kanban.SetArchiveHook(s, func(stage string) error {
		var err error
		if onStage != nil {
			err = onStage(stage)
		}
		if stage == "auto.done" {
			l.runs <- struct{}{}
		}
		return err
	})
	stop := s.StartArchive(t.Context(), func(err error) { l.errs <- err })
	t.Cleanup(stop)
	return l
}

// wait waits for the end of one run.
func (l *arcLoop) wait(t *testing.T) {
	t.Helper()
	select {
	case <-l.runs:
	case <-time.After(stepDeadline):
		t.Fatal("the archive loop did not finish a run")
	}
}

// next starts one more run and waits for its end.
func (l *arcLoop) next(t *testing.T) {
	t.Helper()
	select {
	case l.tick <- time.Now():
	case <-time.After(stepDeadline):
		t.Fatal("the archive loop did not take the tick")
	}
	l.wait(t)
}

// drain returns the errors that the loop sent so far.
func (l *arcLoop) drain() []error {
	var out []error
	for {
		select {
		case err := <-l.errs:
			out = append(out, err)
		default:
			return out
		}
	}
}

// StartArchive settles at start, archives on each run and makes the first copy.
func TestStartArchive(t *testing.T) {
	e := newArcEnv(t)
	tie := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "tie"})
	mustArchive(t, e.s, tie.ID)
	insertLiveCopy(t, e.s, tie, "", tie.UpdatedAt)
	first := mustCreateTitles(t, e.s, kanban.Done, "a", "b")
	e.clk.Advance(15 * day)

	l := startArcLoop(t, e.s, nil)
	l.wait(t)
	if errs := l.drain(); len(errs) != 0 {
		t.Fatalf("errors of the first run = %v", errs)
	}
	wantNotArchived(t, e.path, tie.ID)
	wantContent(t, e.s, tie)
	for _, task := range first {
		wantNotLive(t, e.s, task.ID)
	}
	if got := rowSums(t, openRO(t, arcCopyFile(e.path))); len(got) != 2 {
		t.Fatalf("copy rows after the first run = %v, want 2", got)
	}

	later := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "later", Status: kanban.Done})
	l.next(t)
	if n := liveCount(t, e.s, later.ID); n != 1 {
		t.Fatalf("a task done now went at the next run")
	}
	e.clk.Advance(15 * day)
	l.next(t)
	wantNotLive(t, e.s, later.ID)
	if errs := l.drain(); len(errs) != 0 {
		t.Fatalf("errors of the later runs = %v", errs)
	}
}

// StartArchive returns before its first run ends, so a large archive does not delay the board.
func TestStartArchiveDoesNotBlock(t *testing.T) {
	e := newArcEnv(t)
	mustCreateTitles(t, e.s, kanban.Done, "a")
	e.clk.Advance(15 * day)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	started := make(chan *arcLoop, 1)
	go func() {
		started <- startArcLoop(t, e.s, func(stage string) error {
			if stage == "auto.done" {
				<-release
			}
			return nil
		})
	}()
	var l *arcLoop
	select {
	case l = <-started:
	case <-time.After(stepDeadline):
		free()
		t.Fatal("StartArchive did not return while its first run waits")
	}
	free()
	l.wait(t)
}

// A damaged or foreign archive does not stop the loop, the board or the event prune. Each later run
// sends one error, and the loop writes no archive file.
func TestStartArchiveBadArchive(t *testing.T) {
	cases := map[string]func(t *testing.T, e arcEnv) *kanban.Service{
		"damaged": func(t *testing.T, e arcEnv) *kanban.Service {
			if err := e.s.Close(); err != nil {
				t.Fatal(err)
			}
			junkIndexPage(t, e.path)
			return e.open(t)
		},
		"foreign": func(t *testing.T, e arcEnv) *kanban.Service {
			return openAt(t, filepath.Join(filepath.Dir(e.path), "other.db"), kanban.WithClock(e.clk.Now))
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newArcEnv(t)
			a := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "a"})
			mustArchive(t, e.s, a.ID)
			mustCopy(t, e.s)
			s := setup(t, e)
			old := mustCreate(t, s, kanban.CreateTaskInput{Title: "old", Status: kanban.Done})
			emitN(t, s, 7, 2)
			e.clk.Advance(31 * day)
			withRawArc(t, e.path, func(db *sql.DB) { checkpoint(t, db) })
			wantArcState(t, s, false, kanban.ArchiveState(name))
			arcBytes, copyBytes := readFile(t, arcFile(e.path)), readFile(t, arcCopyFile(e.path))

			l := startArcLoop(t, s, nil)
			l.wait(t)
			if errs := l.drain(); len(errs) == 0 {
				t.Fatal("the first run sent no error")
			}
			for range 2 {
				l.next(t)
				errs := l.drain()
				if len(errs) != 1 {
					t.Fatalf("errors of one run = %v, want 1", errs)
				}
				wantCode(t, errs[0], kanban.CodeUnavailable)
			}
			wantContent(t, s, old)
			wantBoardWorks(t, s)
			stopPrune := s.StartPrune(t.Context(), 30*day, nil)
			stopPrune()
			if n := queryInt(t, kanban.DB(s), "SELECT count(*) FROM events WHERE created_at < ?", stampOf(e.clk.Now().Add(-30*day))); n != 0 {
				t.Fatalf("old events after the prune = %d, want 0", n)
			}
			wantSameBytes(t, arcFile(e.path), arcBytes, "the loop on a bad archive")
			wantSameBytes(t, arcCopyFile(e.path), copyBytes, "the loop on a bad archive")
			wantNoTemp(t, e.path)
		})
	}
}

// With no archive and nothing to archive, the loop sends no error and makes no file.
func TestStartArchiveNoArchive(t *testing.T) {
	e := newArcEnv(t)
	mustCreate(t, e.s, kanban.CreateTaskInput{Title: "todo"})
	l := startArcLoop(t, e.s, nil)
	l.wait(t)
	l.next(t)
	if errs := l.drain(); len(errs) != 0 {
		t.Fatalf("errors with no archive = %v", errs)
	}
	if fileExists(t, filepath.Dir(arcFile(e.path))) {
		t.Fatal("the loop made the archive folder")
	}
}

// 12.22: the loop does not send the same conflict each hour.
func TestStartArchiveConflictsAreSilent(t *testing.T) {
	e, olds, last := conflictEnv(t)
	l := startArcLoop(t, e.s, nil)
	l.wait(t)
	l.next(t)
	l.next(t)
	if errs := l.drain(); len(errs) != 0 {
		t.Fatalf("errors with conflicts = %v, want none", errs)
	}
	wantNotLive(t, e.s, last.ID)
	if got := e.s.ArchiveStatus(t.Context()).Conflicts; len(got) != len(olds) {
		t.Fatalf("ArchiveStatus conflicts = %v, want %d keys", got, len(olds))
	}
}

// 12.4: with the loop in this process, DeleteArchived returns before the copy, and the loop then copies.
func TestDeleteSignalsLoopCopy(t *testing.T) {
	e := newArcEnv(t)
	const word = "pangolinword"
	gone := mustCreate(t, e.s, kanban.CreateTaskInput{Title: "the " + word + " ticket"})
	mustArchive(t, e.s, gone.ID)
	e.clk.Advance(time.Minute)
	mustCopy(t, e.s)

	var mu sync.Mutex
	armed := false
	checked, renamed := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	var onceChecked, onceRenamed, onceRelease sync.Once
	free := func() { onceRelease.Do(func() { close(release) }) }
	t.Cleanup(free)
	l := startArcLoop(t, e.s, func(stage string) error {
		mu.Lock()
		on := armed
		mu.Unlock()
		switch {
		case !on:
		case stage == "copy.checked":
			onceChecked.Do(func() { close(checked) })
			<-release
		case stage == "copy.renamed":
			onceRenamed.Do(func() { close(renamed) })
		}
		return nil
	})
	l.wait(t)
	mu.Lock()
	armed = true
	mu.Unlock()

	ch := goBulk(func() (kanban.BulkResult, error) { return e.s.DeleteArchived(t.Context(), []int64{gone.ID}) })
	out := recvBulk(t, ch, "DeleteArchived waited for the copy")
	if out.err != nil {
		t.Fatalf("DeleteArchived: %v", out.err)
	}
	wantBulk(t, "DeleteArchived", out.res, keysOf(gone.ID))
	waitFor(t, checked, "the loop did not start the copy after the delete")
	if !containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("precondition: the copy changed before the loop copied")
	}
	free()
	waitFor(t, renamed, "the loop did not finish the copy")
	if containsWord(t, arcCopyFile(e.path), word) {
		t.Fatal("the copy still holds the deleted ticket")
	}
	if errs := l.drain(); len(errs) != 0 {
		t.Fatalf("loop errors = %v", errs)
	}
}
