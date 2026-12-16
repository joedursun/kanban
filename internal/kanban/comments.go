package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"strings"
)

// AddComment adds a comment to a task. The author is the kind of the context actor. A reply to a reply joins the thread of its parent.
func (s *Service) AddComment(ctx context.Context, taskID int64, in CommentInput) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		if err := s.touch(ctx, tx, taskID); err != nil {
			return 0, err
		}
		body, err := checkBody(in.Body)
		if err != nil {
			return 0, err
		}
		c := commentRow{Author: ActorFrom(ctx).Kind, Body: body}
		var replyTo *int64
		if in.ParentID != 0 {
			var parentTask int64
			var top sql.NullInt64
			err := tx.QueryRowContext(ctx, "SELECT task_id, parent_id FROM comments WHERE id = ?", in.ParentID).Scan(&parentTask, &top)
			if err == sql.ErrNoRows {
				return 0, notFound("comment %d not found", in.ParentID)
			}
			if err != nil {
				return 0, err
			}
			if parentTask != taskID {
				return 0, invalid("parent_id", "comment %d belongs to task %s", in.ParentID, TaskKey(parentTask))
			}
			c.Parent = sql.NullInt64{Int64: cmp.Or(top.Int64, in.ParentID), Valid: true}
			replyTo = &in.ParentID
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO comments (task_id, parent_id, author, body, created_at) VALUES (?, ?, ?, ?, ?)",
			taskID, c.Parent, c.Author, body, s.stamp())
		if err != nil {
			return 0, err
		}
		if c.ID, err = res.LastInsertId(); err != nil {
			return 0, err
		}
		p := c.payload()
		p["reply_to"] = replyTo
		p["author"] = c.Author
		cutText(p, "body", body)
		tx.emit(EventCommentAdded, onTask(taskID), p)
		return taskID, nil
	})
}

// commentRow is a stored comment. Parent is the top-level comment of a reply.
type commentRow struct {
	ID, TaskID int64
	Parent     sql.NullInt64
	Author     Author
	Body       string
}

// payload returns the event fields that identify the comment and its thread.
func (c commentRow) payload() payload {
	return payload{"comment_id": c.ID, "thread_id": cmp.Or(c.Parent.Int64, c.ID), "is_reply": c.Parent.Valid}
}

// EditComment changes the body of a comment and sets edited_at. The agent can edit only its own comments.
func (s *Service) EditComment(ctx context.Context, commentID int64, body string) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		c, err := s.touchComment(ctx, tx, commentID)
		if err != nil {
			return 0, err
		}
		if body, err = checkBody(body); err != nil || body == c.Body {
			return c.TaskID, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE comments SET body = ?, edited_at = ? WHERE id = ?", body, s.stamp(), commentID); err != nil {
			return 0, err
		}
		p := c.payload()
		cutText(p, "from", c.Body)
		cutText(p, "to", body)
		tx.emit(EventCommentEdited, onTask(c.TaskID), p)
		return c.TaskID, nil
	})
}

// DeleteComment deletes a comment. The delete of a top-level comment also deletes its replies.
// The agent can delete only its own comments.
func (s *Service) DeleteComment(ctx context.Context, commentID int64) (Task, error) {
	return s.taskTx(ctx, func(tx *txn) (int64, error) {
		c, err := s.touchComment(ctx, tx, commentID)
		if err != nil {
			return 0, err
		}
		// The cascade removes the replies, so read their ids first.
		replies, err := queryIDs(ctx, tx, "SELECT id FROM comments WHERE parent_id = ? ORDER BY id", commentID)
		if err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM comments WHERE id = ?", commentID); err != nil {
			return 0, err
		}
		p := c.payload()
		p["author"] = c.Author
		cutText(p, "body", c.Body)
		cutList(p, "reply_ids", replies)
		tx.emit(EventCommentDeleted, onTask(c.TaskID), p)
		return c.TaskID, nil
	})
}

// touchComment touches the task of a comment and returns the comment.
// It returns a forbidden error when the actor is the agent and the comment is not by the agent.
func (s *Service) touchComment(ctx context.Context, tx *txn, commentID int64) (commentRow, error) {
	c := commentRow{ID: commentID}
	err := tx.QueryRowContext(ctx, "SELECT task_id, parent_id, author, body FROM comments WHERE id = ?", commentID).
		Scan(&c.TaskID, &c.Parent, &c.Author, &c.Body)
	if err == sql.ErrNoRows {
		return c, notFound("comment %d not found", commentID)
	}
	if err != nil {
		return c, err
	}
	if ActorFrom(ctx).Kind == AuthorAgent && c.Author != AuthorAgent {
		return c, forbidden("comment %d is by the %s; the agent can edit or delete only its own comments", commentID, c.Author)
	}
	return c, s.touch(ctx, tx, c.TaskID)
}

func checkBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", invalid("body", "body is empty")
	}
	return body, nil
}

// loadComments returns the threads of a task, oldest first.
func loadComments(ctx context.Context, tx *txn, taskID int64) ([]Thread, error) {
	out := []Thread{}
	index := map[int64]int{}
	err := eachRow(ctx, tx, "SELECT id, parent_id, author, body, created_at, edited_at FROM comments WHERE task_id = ? ORDER BY id",
		[]any{taskID}, func(rows *sql.Rows) error {
			var c Comment
			var parent *int64
			var created string
			var edited sql.NullString
			if err := rows.Scan(&c.ID, &parent, &c.Author, &c.Body, &created, &edited); err != nil {
				return err
			}
			var err error
			if c.CreatedAt, err = parseTime(created); err != nil {
				return err
			}
			if edited.Valid {
				e, err := parseTime(edited.String)
				if err != nil {
					return err
				}
				c.EditedAt = &e
			}
			out = addToThread(out, index, c, parent)
			return nil
		})
	return out, err
}

// addToThread adds c to out as a reply when parent is a thread in index, else as a new thread.
// index holds only top-level comments. A comment whose parent is missing or is a reply shows as its own thread.
func addToThread(out []Thread, index map[int64]int, c Comment, parent *int64) []Thread {
	if parent != nil {
		if i, ok := index[*parent]; ok {
			out[i].Replies = append(out[i].Replies, c)
			return out
		}
	}
	index[c.ID] = len(out)
	return append(out, Thread{Comment: c, Replies: []Comment{}})
}
