package kanban

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// AttachmentMax is the size limit of one attachment in bytes.
const AttachmentMax = 10 << 20

// attachmentNameMax is the length limit of an attachment name in bytes.
const attachmentNameMax = 200

// InlineTypes are the attachment types that a browser can show inline. Other files are stored as application/octet-stream.
var InlineTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain; charset=utf-8"}

// OctetStream is the stored type of a file that is not in InlineTypes.
const OctetStream = "application/octet-stream"

// AddAttachment stores a file for a task. It does not change the task.
func (s *Service) AddAttachment(ctx context.Context, taskID int64, name string, data []byte) (Attachment, error) {
	if len(data) == 0 {
		return Attachment{}, invalid("file", "file is empty")
	}
	if len(data) > AttachmentMax {
		return Attachment{}, invalid("file", "file is larger than %d MB", AttachmentMax>>20)
	}
	var a Attachment
	err := s.inTx(ctx, func(tx *txn) error {
		var one int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM tasks WHERE id = ?", taskID).Scan(&one); err == sql.ErrNoRows {
			return taskNotFound(taskID)
		} else if err != nil {
			return err
		}
		a = Attachment{TaskID: taskID, Name: cleanFileName(name), ContentType: attachmentType(data), Size: int64(len(data))}
		now := s.stamp()
		res, err := tx.ExecContext(ctx, "INSERT INTO attachments (task_id, name, content_type, size, data, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			taskID, a.Name, a.ContentType, a.Size, data, now)
		if err != nil {
			return err
		}
		if a.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		a.URL = attachmentURL(a.ID)
		if a.CreatedAt, err = parseTime(now); err != nil {
			return err
		}
		tx.emit(EventAttachmentAdded, onTask(taskID), payload{
			"attachment_id": a.ID, "name": a.Name, "content_type": a.ContentType, "size": a.Size, "url": a.URL,
		})
		return nil
	})
	return a, err
}

// GetAttachment returns an attachment and its bytes. It falls back to the archive.
func (s *Service) GetAttachment(ctx context.Context, id int64) (Attachment, []byte, error) {
	a := Attachment{ID: id, URL: attachmentURL(id)}
	var data []byte
	err := s.readTx(ctx, func(tx *txn) error {
		var created string
		err := tx.QueryRowContext(ctx, "SELECT task_id, name, content_type, size, data, created_at FROM attachments WHERE id = ?", id).
			Scan(&a.TaskID, &a.Name, &a.ContentType, &a.Size, &data, &created)
		if err == sql.ErrNoRows {
			return notFound("attachment %d not found", id)
		}
		if err != nil {
			return err
		}
		a.CreatedAt, err = parseTime(created)
		return err
	})
	if CodeOf(err) == CodeNotFound {
		// An attachment of an archived task still shows.
		if arcA, arcData, arcErr := s.archivedAttachment(ctx, id); arcErr == nil {
			return arcA, arcData, nil
		}
	}
	if err != nil {
		return Attachment{}, nil, err
	}
	return a, data, nil
}

func attachmentURL(id int64) string { return fmt.Sprintf("/api/attachments/%d", id) }

// cleanFileName keeps the base name and removes characters that break a header, a text reference or a code span.
func cleanFileName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune("\"[]()`", r) {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if len(name) > attachmentNameMax {
		name = name[:attachmentNameMax]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	if name == "" {
		return "file"
	}
	return name
}

// attachmentType sniffs the type of data. It ignores the name and the client type.
func attachmentType(data []byte) string {
	if t := http.DetectContentType(data); slices.Contains(InlineTypes, t) {
		return t
	}
	return OctetStream
}
