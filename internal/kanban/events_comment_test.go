package kanban_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestCommentAddedEvent(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	agent := kanban.WithActor(t.Context(), kanban.AgentActor("worker-1"))

	start := eventHead(t, s)
	added, err := s.AddComment(agent, task.ID, kanban.CommentInput{Body: "  top  "})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	top := newestComment(t, added)
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentAdded)
	if e := evs[0]; e.TaskID == nil || *e.TaskID != task.ID || e.Actor != kanban.AgentActor("worker-1") {
		t.Fatalf("event = %+v, want task %d and actor worker-1", e, task.ID)
	}
	wantEventData(t, evs[0], map[string]any{
		"comment_id": top, "thread_id": top, "is_reply": false, "reply_to": nil, "author": "agent", "body": "top",
	})

	// A reply to a reply joins the thread and keeps the raw reply_to.
	reply := addComment(t, s, task.ID, kanban.CommentInput{Body: "reply", ParentID: top})
	start = eventHead(t, s)
	nested := addComment(t, s, task.ID, kanban.CommentInput{Body: "nested", ParentID: reply})
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentAdded)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": nested, "thread_id": top, "is_reply": true, "reply_to": reply, "author": "user", "body": "nested",
	})
}

func TestCommentEditedEvent(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	top := addComment(t, s, task.ID, kanban.CommentInput{Body: "old"})
	reply := addComment(t, s, task.ID, kanban.CommentInput{Body: "reply", ParentID: top})

	start := eventHead(t, s)
	if _, err := s.EditComment(t.Context(), top, "new"); err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentEdited)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": top, "thread_id": top, "is_reply": false, "from": "old", "to": "new",
	})

	start = eventHead(t, s)
	if _, err := s.EditComment(t.Context(), reply, "reply 2"); err != nil {
		t.Fatalf("EditComment reply: %v", err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentEdited)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": reply, "thread_id": top, "is_reply": true, "from": "reply", "to": "reply 2",
	})

	// The same body after the trim changes nothing.
	start = eventHead(t, s)
	got, err := s.EditComment(t.Context(), top, "  new ")
	if err != nil {
		t.Fatalf("EditComment same body: %v", err)
	}
	wantEventNames(t, eventsAfter(t, s, start))
	if got.Comments[0].Body != "new" {
		t.Fatalf("body = %q, want new", got.Comments[0].Body)
	}
}

func TestCommentDeletedEvent(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	top := addComment(t, s, task.ID, kanban.CommentInput{Body: "top"})
	r1 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r1", ParentID: top})
	r2 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r2", ParentID: top})
	r3 := addComment(t, s, task.ID, kanban.CommentInput{Body: "r3", ParentID: r1})

	start := eventHead(t, s)
	if _, err := s.DeleteComment(t.Context(), r2); err != nil {
		t.Fatalf("DeleteComment reply: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentDeleted)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": r2, "thread_id": top, "is_reply": true, "author": "user", "body": "r2", "reply_ids": []int64{},
	})

	// The delete of a top-level comment emits one event that lists the removed replies.
	start = eventHead(t, s)
	if _, err := s.DeleteComment(t.Context(), top); err != nil {
		t.Fatalf("DeleteComment top: %v", err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentDeleted)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": top, "thread_id": top, "is_reply": false, "author": "user", "body": "top", "reply_ids": []int64{r1, r3},
	})
}

func TestCommentEventsCutText(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	long := strings.Repeat("é", 1001)
	cut := strings.Repeat("é", 1000)

	start := eventHead(t, s)
	id := addComment(t, s, task.ID, kanban.CommentInput{Body: long})
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentAdded)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": id, "thread_id": id, "is_reply": false, "reply_to": nil, "author": "user",
		"body": cut, "body_truncated": true,
	})

	long2 := long + "x"
	start = eventHead(t, s)
	if _, err := s.EditComment(t.Context(), id, long2); err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentEdited)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": id, "thread_id": id, "is_reply": false,
		"from": cut, "from_truncated": true, "to": cut, "to_truncated": true,
	})

	start = eventHead(t, s)
	if _, err := s.DeleteComment(t.Context(), id); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	evs = eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentDeleted)
	wantEventData(t, evs[0], map[string]any{
		"comment_id": id, "thread_id": id, "is_reply": false, "author": "user",
		"body": cut, "body_truncated": true, "reply_ids": []int64{},
	})
}

func TestCommentFailedWriteEmitsNothing(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	user := addComment(t, s, task.ID, kanban.CommentInput{Body: "user"})
	agent := kanban.WithActor(t.Context(), kanban.AgentActor(kanban.DefaultAgentName))

	start := eventHead(t, s)
	_, err := s.EditComment(agent, user, "x")
	wantCode(t, err, kanban.CodeForbidden)
	_, err = s.DeleteComment(agent, user)
	wantCode(t, err, kanban.CodeForbidden)
	_, err = s.AddComment(t.Context(), task.ID, kanban.CommentInput{Body: "x", ParentID: 999})
	wantCode(t, err, kanban.CodeNotFound)
	wantEventNames(t, eventsAfter(t, s, start))
}

// Each comment event has the task, its title and its project.
func TestCommentEventsEnvelope(t *testing.T) {
	s := newService(t)
	p := mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x", Project: "Kanban"})
	start := eventHead(t, s)
	id := addComment(t, s, task.ID, kanban.CommentInput{Body: "a"})
	if _, err := s.EditComment(t.Context(), id, "b"); err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	if _, err := s.DeleteComment(t.Context(), id); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentAdded, kanban.EventCommentEdited, kanban.EventCommentDeleted)
	for _, e := range evs {
		wantEventRef(t, e, task.ID, "x", &p.ID, nil)
	}
}

// The delete of a thread with 201 replies lists 200 reply ids and sets reply_ids_truncated.
func TestCommentDeletedEventTruncatesReplyIDs(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	top := addComment(t, s, task.ID, kanban.CommentInput{Body: "top"})
	for i := range 201 {
		mustComment(t, s, task.ID, kanban.CommentInput{Body: fmt.Sprint(i), ParentID: top})
	}
	start := eventHead(t, s)
	if _, err := s.DeleteComment(t.Context(), top); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	evs := eventsAfter(t, s, start)
	wantEventNames(t, evs, kanban.EventCommentDeleted)
	if ids := evs[0].Data["reply_ids"].([]any); len(ids) != 200 || evs[0].Data["reply_ids_truncated"] != true {
		t.Fatalf("reply_ids has %d entries, truncated %v; want 200, true", len(ids), evs[0].Data["reply_ids_truncated"])
	}
}
