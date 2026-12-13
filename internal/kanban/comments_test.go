package kanban_test

import (
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/kanban"
)

func mustComment(t *testing.T, s *kanban.Service, taskID int64, in kanban.CommentInput) kanban.Task {
	t.Helper()
	task, err := s.AddComment(t.Context(), taskID, in)
	if err != nil {
		t.Fatalf("AddComment(%d, %+v): %v", taskID, in, err)
	}
	return task
}

// newestComment returns the id of the newest comment or reply of a task.
func newestComment(t *testing.T, task kanban.Task) int64 {
	t.Helper()
	var id int64
	for _, th := range task.Comments {
		id = max(id, th.ID)
		for _, r := range th.Replies {
			id = max(id, r.ID)
		}
	}
	if id == 0 {
		t.Fatalf("task %d has no comments", task.ID)
	}
	return id
}

// addComment adds a comment and returns its id.
func addComment(t *testing.T, s *kanban.Service, taskID int64, in kanban.CommentInput) int64 {
	t.Helper()
	return newestComment(t, mustComment(t, s, taskID, in))
}

func threadIDs(task kanban.Task) []int64 {
	out := make([]int64, len(task.Comments))
	for i, th := range task.Comments {
		out[i] = th.ID
	}
	return out
}

func replyIDs(th kanban.Thread) []int64 {
	out := make([]int64, len(th.Replies))
	for i, r := range th.Replies {
		out[i] = r.ID
	}
	return out
}

func TestAddComment(t *testing.T) {
	s, clk := newClockService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	if task.Comments == nil || len(task.Comments) != 0 || task.CommentCount != 0 {
		t.Fatalf("new task comments, count = %#v, %d, want empty and 0", task.Comments, task.CommentCount)
	}
	clk.Advance(time.Minute)

	got := mustComment(t, s, task.ID, kanban.CommentInput{Body: "  hello\nworld  "})
	if len(got.Comments) != 1 || got.CommentCount != 1 {
		t.Fatalf("comments, count = %+v, %d, want one", got.Comments, got.CommentCount)
	}
	th := got.Comments[0]
	if th.ID == 0 || th.Body != "hello\nworld" || th.Author != kanban.AuthorUser {
		t.Fatalf("comment = %+v, want trimmed body and author user", th)
	}
	if !th.CreatedAt.Equal(clk.Now()) || th.EditedAt != nil {
		t.Fatalf("created_at, edited_at = %v, %v, want %v, nil", th.CreatedAt, th.EditedAt, clk.Now())
	}
	if th.Replies == nil || len(th.Replies) != 0 {
		t.Fatalf("replies = %#v, want empty and non-nil", th.Replies)
	}
	if again := mustGet(t, s, task.ID); len(again.Comments) != 1 || again.Comments[0].Body != th.Body || again.CommentCount != 1 {
		t.Fatalf("GetTask comments, count = %+v, %d", again.Comments, again.CommentCount)
	}
}

func TestCommentAuthor(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	agentCtx := kanban.WithActor(t.Context(), kanban.AgentActor("worker-1"))
	got, err := s.AddComment(agentCtx, task.ID, kanban.CommentInput{Body: "from agent"})
	if err != nil || got.Comments[0].Author != kanban.AuthorAgent {
		t.Fatalf("agent comment = %+v, %v, want author agent", got.Comments, err)
	}
	userCtx := kanban.WithActor(t.Context(), kanban.UserActor())
	got, err = s.AddComment(userCtx, task.ID, kanban.CommentInput{Body: "from user", ParentID: got.Comments[0].ID})
	if err != nil || got.Comments[0].Replies[0].Author != kanban.AuthorUser {
		t.Fatalf("user comment = %+v, %v, want author user", got.Comments, err)
	}

	_, err = s.AddComment(kanban.WithActor(t.Context(), kanban.Actor{Kind: "bot", Name: "bot"}), task.ID, kanban.CommentInput{Body: "x"})
	wantInvalidField(t, err, "actor")
	if n := mustGet(t, s, task.ID).CommentCount; n != 2 {
		t.Fatalf("comment count after a failed add = %d, want 2", n)
	}
}

func TestCommentEmptyBody(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	for _, body := range []string{"", " \t\n "} {
		_, err := s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: body})
		wantInvalidField(t, err, "body")
	}
	id := addComment(t, s, task.ID, kanban.CommentInput{Body: "keep"})
	for _, body := range []string{"", " \t\n "} {
		_, err := s.EditComment(t.Context(), id, body)
		wantInvalidField(t, err, "body")
	}
	got := mustGet(t, s, task.ID)
	if got.CommentCount != 1 || got.Comments[0].Body != "keep" || got.Comments[0].EditedAt != nil {
		t.Fatalf("comments after failed writes = %+v", got.Comments)
	}
}

func TestAddCommentMissingTask(t *testing.T) {
	s := newService(t)
	_, err := s.AddComment(t.Context(), 99, kanban.CommentInput{Body: "x"})
	wantCode(t, err, kanban.CodeNotFound)
}

func TestCommentReplies(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	a := addComment(t, s, task.ID, kanban.CommentInput{Body: "a"})
	b := addComment(t, s, task.ID, kanban.CommentInput{Body: "b"})
	a1 := addComment(t, s, task.ID, kanban.CommentInput{Body: "a1", ParentID: a})
	b1 := addComment(t, s, task.ID, kanban.CommentInput{Body: "b1", ParentID: b})
	a2 := addComment(t, s, task.ID, kanban.CommentInput{Body: "a2", ParentID: a})

	got := mustGet(t, s, task.ID)
	wantIDs(t, "threads", threadIDs(got), []int64{a, b})
	wantIDs(t, "replies of a", replyIDs(got.Comments[0]), []int64{a1, a2})
	wantIDs(t, "replies of b", replyIDs(got.Comments[1]), []int64{b1})
	if r := got.Comments[0].Replies[0]; r.Body != "a1" || r.Author != kanban.AuthorUser {
		t.Fatalf("reply = %+v", r)
	}
	if got.CommentCount != 5 {
		t.Fatalf("comment count = %d, want 5", got.CommentCount)
	}
}

func TestReplyToReplyJoinsThread(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	top := addComment(t, s, task.ID, kanban.CommentInput{Body: "top"})
	r1 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r1", ParentID: top})
	r2 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r2", ParentID: r1})

	got := mustGet(t, s, task.ID)
	wantIDs(t, "threads", threadIDs(got), []int64{top})
	wantIDs(t, "replies", replyIDs(got.Comments[0]), []int64{r1, r2})
	if got.CommentCount != 3 {
		t.Fatalf("comment count = %d, want 3", got.CommentCount)
	}
}

func TestReplyParentErrors(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	other := mustCreate(t, s, kanban.CreateTaskInput{Title: "other"})
	parent := addComment(t, s, other.ID, kanban.CommentInput{Body: "on other"})

	_, err := s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "x", ParentID: 999})
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "x", ParentID: parent})
	wantInvalidField(t, err, "parent_id")
	if n := mustGet(t, s, task.ID).CommentCount; n != 0 {
		t.Fatalf("comment count after failed replies = %d, want 0", n)
	}
}

func TestEditComment(t *testing.T) {
	s, clk := newClockService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	agent := kanban.WithActor(t.Context(), kanban.AgentActor(kanban.DefaultAgentName))
	commented, err := s.AddComment(agent, task.ID, kanban.CommentInput{Body: "old"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	top := newestComment(t, commented)
	reply := addComment(t, s, task.ID, kanban.CommentInput{Body: "reply", ParentID: top})
	created := clk.Now()
	clk.Advance(time.Hour)

	got, err := s.EditComment(t.Context(), top, "  new  ")
	if err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	th := got.Comments[0]
	if th.Body != "new" || th.Author != kanban.AuthorAgent || !th.CreatedAt.Equal(created) {
		t.Fatalf("comment = %+v, want new body with author and created_at kept", th)
	}
	if th.EditedAt == nil || !th.EditedAt.Equal(clk.Now()) {
		t.Fatalf("edited_at = %v, want %v", th.EditedAt, clk.Now())
	}

	// A reply can be edited too.
	got, err = s.EditComment(t.Context(), reply, "reply 2")
	if err != nil {
		t.Fatalf("EditComment reply: %v", err)
	}
	if r := got.Comments[0].Replies[0]; r.Body != "reply 2" || r.EditedAt == nil {
		t.Fatalf("reply = %+v", r)
	}

	_, err = s.EditComment(t.Context(), 999, "x")
	wantCode(t, err, kanban.CodeNotFound)
}

func TestDeleteComment(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	top := addComment(t, s, task.ID, kanban.CommentInput{Body: "top"})
	r1 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r1", ParentID: top})
	r2 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r2", ParentID: top})
	keep := addComment(t, s, task.ID, kanban.CommentInput{Body: "keep"})

	got, err := s.DeleteComment(t.Context(), r1)
	if err != nil {
		t.Fatalf("DeleteComment reply: %v", err)
	}
	wantIDs(t, "threads", threadIDs(got), []int64{top, keep})
	wantIDs(t, "replies", replyIDs(got.Comments[0]), []int64{r2})
	if got.CommentCount != 3 {
		t.Fatalf("comment count = %d, want 3", got.CommentCount)
	}

	// Deleting a top-level comment deletes its replies.
	got, err = s.DeleteComment(t.Context(), top)
	if err != nil {
		t.Fatalf("DeleteComment top: %v", err)
	}
	wantIDs(t, "threads", threadIDs(got), []int64{keep})
	if got.CommentCount != 1 {
		t.Fatalf("comment count = %d, want 1", got.CommentCount)
	}
	_, err = s.DeleteComment(t.Context(), r2)
	wantCode(t, err, kanban.CodeNotFound)
	_, err = s.DeleteComment(t.Context(), 999)
	wantCode(t, err, kanban.CodeNotFound)
}

func TestAgentChangesOnlyOwnComments(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	agent := kanban.WithActor(t.Context(), kanban.AgentActor(kanban.DefaultAgentName))
	mine0, err := s.AddComment(agent, task.ID, kanban.CommentInput{Body: "mine"})
	if err != nil {
		t.Fatalf("AddComment as agent: %v", err)
	}
	mine := newestComment(t, mine0)
	userReply := addComment(t, s, task.ID, kanban.CommentInput{Body: "user reply", ParentID: mine})
	user := addComment(t, s, task.ID, kanban.CommentInput{Body: "user"})

	_, err = s.EditComment(agent, user, "x")
	wantCode(t, err, kanban.CodeForbidden)
	_, err = s.DeleteComment(agent, userReply)
	wantCode(t, err, kanban.CodeForbidden)
	_, err = s.EditComment(agent, 999, "x")
	wantCode(t, err, kanban.CodeNotFound)

	got := mustGet(t, s, task.ID)
	if got.CommentCount != 3 || got.Comments[1].Body != "user" || got.Comments[1].EditedAt != nil {
		t.Fatalf("comments after denied writes = %+v", got.Comments)
	}

	got, err = s.EditComment(agent, mine, "mine 2")
	if err != nil {
		t.Fatalf("EditComment own: %v", err)
	}
	if got.Comments[0].Body != "mine 2" {
		t.Fatalf("comment = %+v", got.Comments[0])
	}

	// The delete of its own top-level comment also deletes the replies of the user.
	got, err = s.DeleteComment(agent, mine)
	if err != nil {
		t.Fatalf("DeleteComment own: %v", err)
	}
	wantIDs(t, "threads", threadIDs(got), []int64{user})
	if got.CommentCount != 1 {
		t.Fatalf("comment count = %d, want 1", got.CommentCount)
	}
}

func TestCommentWritesTouchTask(t *testing.T) {
	s, clk := newClockService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	var id int64
	steps := []struct {
		name string
		fn   func() (kanban.Task, error)
	}{
		{"add", func() (kanban.Task, error) {
			got, err := s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "a"})
			if err == nil {
				id = newestComment(t, got)
			}
			return got, err
		}},
		{"edit", func() (kanban.Task, error) { return s.EditComment(t.Context(), id, "b") }},
		{"delete", func() (kanban.Task, error) { return s.DeleteComment(t.Context(), id) }},
	}
	for _, step := range steps {
		clk.Advance(time.Minute)
		got, err := step.fn()
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if !got.UpdatedAt.Equal(clk.Now()) {
			t.Fatalf("%s: updated_at = %v, want %v", step.name, got.UpdatedAt, clk.Now())
		}
		if again := mustGet(t, s, task.ID); !again.UpdatedAt.Equal(clk.Now()) {
			t.Fatalf("%s: stored updated_at = %v, want %v", step.name, again.UpdatedAt, clk.Now())
		}
	}
}

func TestCommentCount(t *testing.T) {
	s := newService(t)
	a := mustCreate(t, s, kanban.CreateTaskInput{Title: "a"})
	b := mustCreate(t, s, kanban.CreateTaskInput{Title: "b"})
	top := addComment(t, s, a.ID, kanban.CommentInput{Body: "1"})
	addComment(t, s, a.ID, kanban.CommentInput{Body: "2"})
	addComment(t, s, a.ID, kanban.CommentInput{Body: "1.1", ParentID: top})

	want := map[int64]int{a.ID: 3, b.ID: 0}
	for _, task := range mustList(t, s, kanban.TaskFilter{View: "all"}) {
		if task.CommentCount != want[task.ID] {
			t.Fatalf("ListTasks task %d comment count = %d, want %d", task.ID, task.CommentCount, want[task.ID])
		}
		if task.Comments != nil {
			t.Fatalf("ListTasks task %d has comments %+v, want nil", task.ID, task.Comments)
		}
	}
	for id, n := range want {
		got := mustGet(t, s, id)
		if got.CommentCount != n || got.Comments == nil {
			t.Fatalf("GetTask(%d) comment count, comments = %d, %#v, want %d and non-nil", id, got.CommentCount, got.Comments, n)
		}
	}
}
