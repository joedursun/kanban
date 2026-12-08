package kanban

import (
	"cmp"
	"context"
	"database/sql"
	"strings"
)

// AddComment adds a comment to a task. A reply to a reply joins the thread of its parent.
func (s *Service) AddComment(ctx context.Context, taskID int64, in CommentInput) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		if err := s.touch(ctx, tx, taskID); err != nil {
			return 0, err
		}
		body, err := checkBody(in.Body)
		if err != nil {
			return 0, err
		}
		author := cmp.Or(in.Author, AuthorUser)
		if err := checkActor("author", author); err != nil {
			return 0, err
		}
		var parent any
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
			parent = cmp.Or(top.Int64, in.ParentID)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO comments (task_id, parent_id, author, body, created_at) VALUES (?, ?, ?, ?, ?)",
			taskID, parent, author, body, s.stamp())
		return taskID, err
	})
}

// EditComment changes the body of a comment and sets edited_at. The agent can edit only its own comments.
func (s *Service) EditComment(ctx context.Context, commentID int64, body string, actor Author) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		taskID, err := s.touchComment(ctx, tx, commentID, actor)
		if err != nil {
			return 0, err
		}
		if body, err = checkBody(body); err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE comments SET body = ?, edited_at = ? WHERE id = ?", body, s.stamp(), commentID)
		return taskID, err
	})
}

// DeleteComment deletes a comment. The delete of a top-level comment also deletes its replies.
// The agent can delete only its own comments.
func (s *Service) DeleteComment(ctx context.Context, commentID int64, actor Author) (Task, error) {
	return s.taskTx(ctx, func(tx *sql.Tx) (int64, error) {
		taskID, err := s.touchComment(ctx, tx, commentID, actor)
		if err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM comments WHERE id = ?", commentID)
		return taskID, err
	})
}

// touchComment touches the task of a comment and returns the task id.
// It returns a forbidden error when the actor is the agent and the comment is not by the agent.
func (s *Service) touchComment(ctx context.Context, tx *sql.Tx, commentID int64, actor Author) (int64, error) {
	var taskID int64
	var author Author
	err := tx.QueryRowContext(ctx, "SELECT task_id, author FROM comments WHERE id = ?", commentID).Scan(&taskID, &author)
	if err == sql.ErrNoRows {
		return 0, notFound("comment %d not found", commentID)
	}
	if err != nil {
		return 0, err
	}
	if actor == AuthorAgent && author != AuthorAgent {
		return 0, forbidden("comment %d is by the %s; the agent can edit or delete only its own comments", commentID, author)
	}
	return taskID, s.touch(ctx, tx, taskID)
}

func checkBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", invalid("body", "body is empty")
	}
	return body, nil
}

// loadComments returns the threads of a task, oldest first.
func loadComments(ctx context.Context, tx *sql.Tx, taskID int64) ([]Thread, error) {
	out := []Thread{}
	index := map[int64]int{}
	err := eachRow(ctx, tx, "SELECT id, parent_id, author, body, created_at, edited_at FROM comments WHERE task_id = ? ORDER BY id",
		[]any{taskID}, func(rows *sql.Rows) error {
			var c Comment
			var parent sql.NullInt64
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
			// index holds only top-level comments. A row whose parent is missing or is a reply shows as its own thread.
			if i, ok := index[parent.Int64]; parent.Valid && ok {
				out[i].Replies = append(out[i].Replies, c)
				return nil
			}
			index[c.ID] = len(out)
			out = append(out, Thread{Comment: c, Replies: []Comment{}})
			return nil
		})
	return out, err
}
