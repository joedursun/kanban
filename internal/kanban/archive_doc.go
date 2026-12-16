package kanban

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// docFormat is the row format that this binary writes and reads.
const docFormat = 1

// archiveDoc is the content of one archived task. A row stores the gzip of its JSON.
type archiveDoc struct {
	Format      int             `json:"format"`
	Task        docTask         `json:"task"`
	Project     *docProject     `json:"project"`
	Role        *docRole        `json:"role,omitempty"` // nil: no role
	Labels      []ArchivedLabel `json:"labels"`
	Links       []Link          `json:"links"`
	Checklists  []docChecklist  `json:"checklists"`
	Comments    []docComment    `json:"comments"`    // id order; parent_id null for a thread
	Attachments []docAttachment `json:"attachments"` // metadata and sha256 hex; bytes in archived_attachments
}

// Times are the stored RFC3339 text.
type docTask struct {
	ID           int64   `json:"id"`
	Title        string  `json:"title"`
	Description  string  `json:"description"`
	Status       Status  `json:"status"`
	Assignee     Author  `json:"assignee"`
	AssigneeName string  `json:"assignee_name"`
	Position     int     `json:"position"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	CompletedAt  *string `json:"completed_at"`
	RestoredAt   *string `json:"restored_at"`
}

type docProject struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
}

// docRole names a live role. Reads and restores use the live role with the same id and created_at.
type docRole struct {
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
}

type docChecklist struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Ordered   bool      `json:"ordered"`
	CreatedAt string    `json:"created_at"`
	Items     []docItem `json:"items"`
}

type docItem struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type docComment struct {
	ID        int64   `json:"id"`
	ParentID  *int64  `json:"parent_id"`
	Author    Author  `json:"author"`
	Body      string  `json:"body"`
	CreatedAt string  `json:"created_at"`
	EditedAt  *string `json:"edited_at"`
}

type docAttachment struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	CreatedAt   string `json:"created_at"`
	SHA256      string `json:"sha256"`
}

// encodeDoc returns the gzip of the JSON of d and the SHA-256 of the JSON.
func encodeDoc(d archiveDoc) (doc, sum []byte, err error) {
	js, err := json.Marshal(d)
	if err != nil {
		return nil, nil, err
	}
	h := sha256.Sum256(js)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(js); err != nil {
		return nil, nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), h[:], nil
}

// errBadDoc is in the error of decodeDoc when the bytes do not match the checksum.
var errBadDoc = errors.New("archive row fails its checksum")

// decodeDoc reads a doc and checks it against sum. A format above docFormat gives unavailable.
func decodeDoc(doc, sum []byte) (archiveDoc, error) {
	var d archiveDoc
	zr, err := gzip.NewReader(bytes.NewReader(doc))
	if err != nil {
		return d, fmt.Errorf("%w: %v", errBadDoc, err)
	}
	js, err := io.ReadAll(zr)
	if err != nil {
		return d, fmt.Errorf("%w: %v", errBadDoc, err)
	}
	if h := sha256.Sum256(js); !bytes.Equal(h[:], sum) {
		return d, errBadDoc
	}
	// A newer format can change any field, so read the format first.
	var head struct {
		Format int `json:"format"`
		Task   struct {
			ID int64 `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(js, &head); err == nil && head.Format > docFormat {
		return d, unavailable("archive row %s has format %d, upgrade kanban", TaskKey(head.Task.ID), head.Format)
	}
	if err := json.Unmarshal(js, &d); err != nil {
		return archiveDoc{}, fmt.Errorf("%w: %v", errBadDoc, err)
	}
	return d, nil
}
