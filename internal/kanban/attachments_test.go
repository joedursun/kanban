package kanban_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/joedursun/kanban/internal/kanban"
)

// pngData is a 1x1 PNG image.
var pngData = encodePNG()

func encodePNG() []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func mustAttach(t *testing.T, s *kanban.Service, taskID int64, name string, data []byte) kanban.Attachment {
	t.Helper()
	a, err := s.AddAttachment(t.Context(), taskID, name, data)
	if err != nil {
		t.Fatalf("AddAttachment(%d, %q): %v", taskID, name, err)
	}
	return a
}

// sameAttachment compares two attachments with time.Equal for CreatedAt.
func sameAttachment(a, b kanban.Attachment) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return false
	}
	a.CreatedAt = b.CreatedAt
	return a == b
}

// wantAttachment fails the test when GetAttachment does not return want and data.
func wantAttachment(t *testing.T, s *kanban.Service, want kanban.Attachment, data []byte) {
	t.Helper()
	got, gotData, err := s.GetAttachment(t.Context(), want.ID)
	if err != nil {
		t.Fatalf("GetAttachment(%d): %v", want.ID, err)
	}
	if !sameAttachment(got, want) {
		t.Fatalf("GetAttachment(%d) = %+v, want %+v", want.ID, got, want)
	}
	if !bytes.Equal(gotData, data) {
		t.Fatalf("GetAttachment(%d) data has %d bytes, want %d", want.ID, len(gotData), len(data))
	}
}

// wantNoAttachment fails the test when GetAttachment finds id.
func wantNoAttachment(t *testing.T, s *kanban.Service, id int64) {
	t.Helper()
	_, _, err := s.GetAttachment(t.Context(), id)
	wantCode(t, err, kanban.CodeNotFound)
}

func TestAddAttachmentRoundTrip(t *testing.T) {
	s, clk := newClockService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	clk.Advance(time.Hour)

	a := mustAttach(t, s, task.ID, "shot.png", pngData)
	want := kanban.Attachment{
		ID:          a.ID,
		TaskID:      task.ID,
		Name:        "shot.png",
		ContentType: "image/png",
		Size:        int64(len(pngData)),
		URL:         fmt.Sprintf("/api/attachments/%d", a.ID),
		CreatedAt:   clk.Now(),
	}
	if a.ID <= 0 || !sameAttachment(a, want) {
		t.Fatalf("AddAttachment = %+v, want %+v", a, want)
	}
	wantAttachment(t, s, want, pngData)

	// An attachment does not change the task.
	if got := mustGet(t, s, task.ID); !got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatalf("task updated_at = %v, want %v", got.UpdatedAt, task.UpdatedAt)
	}
	wantNoAttachment(t, s, a.ID+1)
}

func TestAddAttachmentUnknownTask(t *testing.T) {
	s := newService(t)
	_, err := s.AddAttachment(t.Context(), 999, "x.png", pngData)
	wantCode(t, err, kanban.CodeNotFound)
	wantNoAttachment(t, s, 1)
}

func TestAddAttachmentEmptyAndTooLarge(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})

	for name, data := range map[string][]byte{
		"nil":       nil,
		"empty":     {},
		"too large": make([]byte, kanban.AttachmentMax+1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.AddAttachment(t.Context(), task.ID, "x.bin", data)
			wantInvalidField(t, err, "file")
		})
	}

	a := mustAttach(t, s, task.ID, "max.bin", make([]byte, kanban.AttachmentMax))
	if a.Size != kanban.AttachmentMax {
		t.Fatalf("size = %d, want %d", a.Size, kanban.AttachmentMax)
	}
	_, data, err := s.GetAttachment(t.Context(), a.ID)
	if err != nil || len(data) != kanban.AttachmentMax {
		t.Fatalf("GetAttachment = %d bytes, %v, want %d bytes", len(data), err, kanban.AttachmentMax)
	}
}

func TestAttachmentTypeIsSniffed(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})

	tests := []struct {
		name string
		file string
		data []byte
		want string // "" means only the not list applies
		not  []string
	}{
		{"png named txt", "x.txt", pngData, "image/png", nil},
		{"html named png", "x.png", []byte("<html><script>alert(1)</script></html>"), "application/octet-stream", nil},
		{"svg with onload", "x.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`), "", []string{"image/svg+xml", "text/html"}},
		{"xml svg with onload", "x.svg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`), "", []string{"image/svg+xml", "text/html"}},
		{"pdf", "x.bin", []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"), "application/pdf", nil},
		{"plain text", "notes", []byte("hello world\n"), "text/plain; charset=utf-8", nil},
		{"random binary", "x.png", []byte{0x00, 0x01, 0x02, 0x03, 0x80, 0x90, 0xa0, 0xb0}, "application/octet-stream", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := mustAttach(t, s, task.ID, tt.file, tt.data)
			if tt.want != "" && a.ContentType != tt.want {
				t.Fatalf("content type = %q, want %q", a.ContentType, tt.want)
			}
			for _, bad := range tt.not {
				if strings.HasPrefix(a.ContentType, bad) {
					t.Fatalf("content type = %q, want not %q", a.ContentType, bad)
				}
			}
		})
	}
}

func TestAttachmentNameCleaned(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"unix path", "../../etc/passwd", "passwd"},
		{"windows path", `a\b.png`, "b.png"},
		{"empty", "", "file"},
		{"line breaks and quote", "a\r\nb\".png", "ab.png"},
		{"control characters", "a\x00b\tc\x7f.png", "abc.png"},
		{"brackets and parentheses", "[x](y).png", "xy.png"},
		{"backticks", "a`b`.txt", "ab.txt"},
		{"spaces and dots trimmed", "  report.pdf. ", "report.pdf"},
		{"only dots", "...", "file"},
		{"only a slash", "dir/", "file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mustAttach(t, s, task.ID, tt.in, pngData).Name; got != tt.want {
				t.Fatalf("name of %q = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	t.Run("long UTF-8", func(t *testing.T) {
		long := strings.Repeat("é", 250)
		got := mustAttach(t, s, task.ID, long, pngData).Name
		if len(got) == 0 || len(got) > 200 || !utf8.ValidString(got) || !strings.HasPrefix(long, got) {
			t.Fatalf("name of a %d-byte name = %q (%d bytes), want a valid prefix of at most 200 bytes", len(long), got, len(got))
		}
	})
}

func TestDeleteTaskDeletesAttachments(t *testing.T) {
	s := newService(t)
	gone := mustCreate(t, s, kanban.CreateTaskInput{Title: "gone"})
	kept := mustCreate(t, s, kanban.CreateTaskInput{Title: "kept"})
	a := mustAttach(t, s, gone.ID, "a.png", pngData)
	b := mustAttach(t, s, kept.ID, "b.png", pngData)

	if err := s.DeleteTask(t.Context(), gone.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	wantNoAttachment(t, s, a.ID)
	wantAttachment(t, s, b, pngData)
}

func TestDeleteCommentKeepsAttachments(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "x"})
	a := mustAttach(t, s, task.ID, "a.png", pngData)
	ref := fmt.Sprintf("![a.png](%s)", a.URL)

	id := addComment(t, s, task.ID, kanban.CommentInput{Body: "see " + ref})
	if _, err := s.EditComment(t.Context(), id, "no file", kanban.AuthorUser); err != nil {
		t.Fatalf("EditComment: %v", err)
	}
	wantAttachment(t, s, a, pngData)
	if _, err := s.DeleteComment(t.Context(), id, kanban.AuthorUser); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	wantAttachment(t, s, a, pngData)

	// Text edits of the description also keep the file.
	if _, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Description: ptr(ref)}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if _, err := s.UpdateTask(t.Context(), task.ID, kanban.UpdateTaskInput{Description: ptr("")}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	wantAttachment(t, s, a, pngData)
}

func TestAttachmentIDNotReused(t *testing.T) {
	s := newService(t)
	first := mustCreate(t, s, kanban.CreateTaskInput{Title: "first"})
	a := mustAttach(t, s, first.ID, "a.png", pngData)
	if err := s.DeleteTask(t.Context(), first.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}

	// The deleted attachment had the top id, so a plain rowid would use it again.
	second := mustCreate(t, s, kanban.CreateTaskInput{Title: "second"})
	b := mustAttach(t, s, second.ID, "b.png", pngData)
	if b.ID <= a.ID {
		t.Fatalf("new attachment id = %d, want above the deleted id %d", b.ID, a.ID)
	}
	wantNoAttachment(t, s, a.ID)
}
