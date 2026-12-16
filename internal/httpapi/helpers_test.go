package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

// env is a test server with a real service on a new database.
type env struct {
	t    *testing.T
	path string
	svc  *kanban.Service
	api  *httpapi.Server
	url  string
}

func newEnv(t *testing.T) *env { return newEnvWith(t, httpapi.Options{}) }

// newEnvWith starts a server. A zero PollInterval becomes 10ms.
func newEnvWith(t *testing.T, opts httpapi.Options) *env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "k.db")
	svc := openService(t, path)
	if opts.PollInterval == 0 {
		opts.PollInterval = 10 * time.Millisecond
	}
	api, err := httpapi.New(svc, opts)
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	t.Cleanup(api.Close)
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	return &env{t: t, path: path, svc: svc, api: api, url: ts.URL}
}

func openService(t *testing.T, path string) *kanban.Service {
	t.Helper()
	svc, err := kanban.Open(path)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc
}

// response is a read HTTP response.
type response struct {
	status int
	header http.Header
	body   []byte
}

// request sends a request. headers override the defaults. A body that is not
// a string or []byte is encoded as JSON, and the request then has a JSON content type.
func (e *env) request(method, path string, body any, headers map[string]string) response {
	e.t.Helper()
	var r io.Reader
	isJSON := false
	switch b := body.(type) {
	case nil:
	case string:
		r = bytes.NewBufferString(b)
	case []byte:
		r = bytes.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(data)
		isJSON = true
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.url+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	if isJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return response{status: resp.StatusCode, header: resp.Header, body: data}
}

// do sends a JSON request with default headers.
func (e *env) do(method, path string, body any) response {
	e.t.Helper()
	return e.request(method, path, body, nil)
}

func (r response) String() string { return string(r.body) }

// want fails the test when the status differs.
func (r response) want(t *testing.T, status int) response {
	t.Helper()
	if r.status != status {
		t.Fatalf("status = %d, want %d, body %s", r.status, status, r.body)
	}
	return r
}

// decodeStrict decodes JSON into T and rejects unknown fields.
func decodeStrict[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %T from %s: %v", v, data, err)
	}
	return v
}

// object decodes a JSON object into a map.
func object(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode object from %s: %v", data, err)
	}
	return m
}

// wantKeys fails the test when m does not have exactly the given keys.
func wantKeys(t *testing.T, m map[string]any, keys ...string) {
	t.Helper()
	if len(m) != len(keys) {
		t.Fatalf("object %v has %d keys, want %v", m, len(m), keys)
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Fatalf("object %v has no key %q", m, k)
		}
	}
}

var taskKeys = []string{
	"id", "key", "title", "description", "status", "assignee", "assignee_name", "position", "project", "role", "labels", "links",
	"checklist_progress", "comment_count", "created_at", "updated_at", "completed_at",
}

var (
	projectKeys = []string{"id", "name", "color", "description", "open_tasks"}
	roleKeys    = []string{"id", "name", "instructions"}
	noteKeys    = []string{"id", "project_id", "title", "body", "pinned", "created_at", "updated_at"}
)

// wantTask checks that data is a task. detail says whether checklists and comments must be present.
// The keys exclude project_context, which only the GET of a task with a project has.
func wantTask(t *testing.T, data []byte, detail bool) kanban.Task {
	t.Helper()
	if detail {
		return wantTaskKeys(t, data, "checklists", "comments")
	}
	return wantTaskKeys(t, data)
}

// wantTaskWithProject checks the GET body of a task with a project.
func wantTaskWithProject(t *testing.T, data []byte) kanban.Task {
	t.Helper()
	task := wantTaskKeys(t, data, "checklists", "comments", "project_context")
	pc, ok := object(t, data)["project_context"].(map[string]any)
	if !ok {
		t.Fatalf("project_context is not an object: %s", data)
	}
	wantKeys(t, pc, "description", "pinned_notes", "other_notes")
	for _, n := range pc["pinned_notes"].([]any) {
		wantKeys(t, n.(map[string]any), noteKeys...)
	}
	for _, n := range pc["other_notes"].([]any) {
		wantKeys(t, n.(map[string]any), "id", "title")
	}
	return task
}

// wantTaskKeys checks that data is a task with the base keys and extra.
func wantTaskKeys(t *testing.T, data []byte, extra ...string) kanban.Task {
	t.Helper()
	wantKeys(t, object(t, data), append(slices.Clone(taskKeys), extra...)...)
	return decodeStrict[kanban.Task](t, data)
}

// wantNoteList checks a {"notes": [...]} body and returns the note ids.
func wantNoteList(t *testing.T, data []byte) []int64 {
	t.Helper()
	m := object(t, data)
	wantKeys(t, m, "notes")
	raw, ok := m["notes"].([]any)
	if !ok {
		t.Fatalf("notes is not an array: %s", data)
	}
	for _, n := range raw {
		wantKeys(t, n.(map[string]any), noteKeys...)
	}
	list := decodeStrict[struct {
		Notes []kanban.Note `json:"notes"`
	}](t, data)
	ids := make([]int64, len(list.Notes))
	for i, n := range list.Notes {
		ids[i] = n.ID
	}
	return ids
}

// apiError is the wire error body.
type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Field   string `json:"field"`
	} `json:"error"`
}

// wantError checks the status and the error body.
func wantError(t *testing.T, r response, status int, code string) apiError {
	t.Helper()
	r.want(t, status)
	m := object(t, r.body)
	wantKeys(t, m, "error")
	inner, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("error is not an object: %s", r.body)
	}
	wantKeys(t, inner, "code", "message", "field")
	e := decodeStrict[apiError](t, r.body)
	if e.Error.Code != code {
		t.Fatalf("error code = %q, want %q, body %s", e.Error.Code, code, r.body)
	}
	if e.Error.Message == "" {
		t.Fatalf("error message is empty: %s", r.body)
	}
	return e
}
