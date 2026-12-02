package httpapi_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"mime"
	"net/url"
	"strings"
	"testing"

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

var attachmentKeys = []string{"id", "task_id", "name", "content_type", "size", "url", "created_at"}

// newAttachEnv starts a server with one task, K-1.
func newAttachEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	if _, err := e.svc.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "x"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return e
}

// upload posts data as the raw body to the attachments route of task ref.
// An empty name sends no name parameter.
func (e *env) upload(ref, name string, data []byte, headers map[string]string) response {
	e.t.Helper()
	path := "/api/tasks/" + ref + "/attachments"
	if name != "" {
		path += "?name=" + url.QueryEscape(name)
	}
	return e.request("POST", path, data, headers)
}

// wantAttachmentBody checks that r is a 201 with an attachment body.
func wantAttachmentBody(t *testing.T, r response) kanban.Attachment {
	t.Helper()
	r.want(t, 201)
	wantKeys(t, object(t, r.body), attachmentKeys...)
	a := decodeStrict[kanban.Attachment](t, r.body)
	if a.ID <= 0 || a.URL != fmt.Sprintf("/api/attachments/%d", a.ID) {
		t.Fatalf("attachment = %+v", a)
	}
	return a
}

// mustUpload uploads data to K-1 and returns the attachment.
func (e *env) mustUpload(name string, data []byte) kanban.Attachment {
	e.t.Helper()
	return wantAttachmentBody(e.t, e.upload("K-1", name, data, nil))
}

// wantNoAttachment fails the test when the service finds attachment id.
func (e *env) wantNoAttachment(id int64) {
	e.t.Helper()
	if _, _, err := e.svc.GetAttachment(e.t.Context(), id); kanban.CodeOf(err) != kanban.CodeNotFound {
		e.t.Fatalf("GetAttachment(%d) err = %v, want not found", id, err)
	}
}

// served is the expected type and disposition of a served attachment.
type served struct {
	contentType string
	disposition string // inline or attachment
	name        string
	sandbox     bool
}

// wantServed checks the status, body and headers of a GET of an attachment.
func wantServed(t *testing.T, r response, want served, data []byte) {
	t.Helper()
	r.want(t, 200)
	if !bytes.Equal(r.body, data) {
		t.Fatalf("body has %d bytes, want %d", len(r.body), len(data))
	}
	h := r.header
	for k, v := range map[string]string{
		"Content-Type":                 want.contentType,
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "private, max-age=31536000, immutable",
	} {
		if got := h.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	csp := h.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("Content-Security-Policy = %q, want default-src 'none'", csp)
	}
	if strings.Contains(csp, "sandbox") != want.sandbox {
		t.Errorf("Content-Security-Policy = %q, want sandbox %v", csp, want.sandbox)
	}
	cd := h.Get("Content-Disposition")
	disp, params, err := mime.ParseMediaType(cd)
	if err != nil || disp != want.disposition || params["filename"] != want.name {
		t.Errorf("Content-Disposition = %q (%q, %v, %v), want %s with filename %q", cd, disp, params, err, want.disposition, want.name)
	}
}

func TestUploadAttachment(t *testing.T) {
	e := newAttachEnv(t)
	// The server sniffs the type and ignores the request Content-Type.
	r := e.upload("K-1", "shot.png", pngData, map[string]string{"Content-Type": "text/html"})
	a := wantAttachmentBody(t, r)
	if a.TaskID != 1 || a.Name != "shot.png" || a.ContentType != "image/png" || a.Size != int64(len(pngData)) {
		t.Fatalf("attachment = %+v", a)
	}
	_, data, err := e.svc.GetAttachment(t.Context(), a.ID)
	if err != nil || !bytes.Equal(data, pngData) {
		t.Fatalf("stored data = %d bytes, %v, want the PNG", len(data), err)
	}
}

func TestUploadLargerThanJSONLimit(t *testing.T) {
	e := newAttachEnv(t)
	a := e.mustUpload("big.bin", make([]byte, 2<<20))
	if a.Size != 2<<20 || a.ContentType != "application/octet-stream" {
		t.Fatalf("attachment = %+v", a)
	}
}

func TestUploadTooLarge(t *testing.T) {
	e := newAttachEnv(t)
	r := e.upload("K-1", "huge.bin", make([]byte, kanban.AttachmentMax+1), nil)
	wantError(t, r, 413, kanban.CodeInvalid)
	e.wantNoAttachment(1)
}

func TestUploadUnknownTask(t *testing.T) {
	e := newAttachEnv(t)
	wantError(t, e.upload("K-999", "x.png", pngData, nil), 404, kanban.CodeNotFound)
	e.wantNoAttachment(1)
}

func TestUploadNoName(t *testing.T) {
	e := newAttachEnv(t)
	// A numeric task id also works.
	a := wantAttachmentBody(t, e.upload("1", "", pngData, nil))
	if a.Name != "file" || a.TaskID != 1 {
		t.Fatalf("attachment = %+v, want name file on task 1", a)
	}
}

func TestUploadCrossOrigin(t *testing.T) {
	e := newAttachEnv(t)
	r := e.upload("K-1", "x.png", pngData, map[string]string{"Sec-Fetch-Site": "cross-site"})
	wantError(t, r, 403, "forbidden")
	e.wantNoAttachment(1)
}

func TestServeImageInline(t *testing.T) {
	e := newAttachEnv(t)
	a := e.mustUpload("shot.png", pngData)
	r := e.do("GET", a.URL, nil)
	wantServed(t, r, served{contentType: "image/png", disposition: "inline", name: "shot.png", sandbox: true}, pngData)
}

// A PDF has no CSP sandbox, so the PDF viewer of the browser can show it.
func TestServePDFInline(t *testing.T) {
	e := newAttachEnv(t)
	pdf := []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	a := e.mustUpload("report.pdf", pdf)
	r := e.do("GET", a.URL, nil)
	wantServed(t, r, served{contentType: "application/pdf", disposition: "inline", name: "report.pdf", sandbox: false}, pdf)
}

func TestServeHTMLAsDownload(t *testing.T) {
	e := newAttachEnv(t)
	html := []byte("<html><script>alert(1)</script></html>")
	a := e.mustUpload("page.html", html)
	if a.ContentType != "application/octet-stream" {
		t.Fatalf("content type = %q, want application/octet-stream", a.ContentType)
	}
	r := e.do("GET", a.URL, nil)
	wantServed(t, r, served{contentType: "application/octet-stream", disposition: "attachment", name: "page.html", sandbox: true}, html)
	if cd := r.header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("Content-Disposition = %q, want the attachment; prefix", cd)
	}
}

func TestServeNonASCIIName(t *testing.T) {
	e := newAttachEnv(t)
	text := []byte("hello\n")
	a := e.mustUpload("résumé 报告\r\n.txt", text)
	if a.Name != "résumé 报告.txt" {
		t.Fatalf("name = %q, want %q", a.Name, "résumé 报告.txt")
	}
	r := e.do("GET", a.URL, nil)
	wantServed(t, r, served{contentType: "text/plain; charset=utf-8", disposition: "inline", name: a.Name, sandbox: true}, text)
	cd := r.header.Get("Content-Disposition")
	if !strings.Contains(cd, "filename*=utf-8''") || strings.ContainsAny(cd, "\r\n") {
		t.Fatalf("Content-Disposition = %q, want an RFC 2231 filename and no CR or LF", cd)
	}
}

func TestServeUnknownAndBadID(t *testing.T) {
	e := newAttachEnv(t)
	wantError(t, e.do("GET", "/api/attachments/999", nil), 404, kanban.CodeNotFound)
	for _, id := range []string{"abc", "0", "-1", "K-1"} {
		t.Run(id, func(t *testing.T) {
			wantError(t, e.do("GET", "/api/attachments/"+id, nil), 400, kanban.CodeInvalid)
		})
	}
}

func TestServeRange(t *testing.T) {
	e := newAttachEnv(t)
	a := e.mustUpload("digits.txt", []byte("0123456789"))
	r := e.request("GET", a.URL, nil, map[string]string{"Range": "bytes=2-5"}).want(t, 206)
	if string(r.body) != "2345" || r.header.Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("range body, Content-Range = %q, %q, want 2345, bytes 2-5/10", r.body, r.header.Get("Content-Range"))
	}
}

func TestMetaAttachmentLimit(t *testing.T) {
	e := newEnv(t)
	limits, ok := object(t, e.do("GET", "/api/meta", nil).want(t, 200).body)["limits"].(map[string]any)
	if !ok {
		t.Fatal("meta has no limits object")
	}
	if got := limits["attachment"]; got != float64(kanban.AttachmentMax) || kanban.AttachmentMax != 10<<20 {
		t.Fatalf("limits.attachment = %v, want %d", got, 10<<20)
	}
}
