package httpapi_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestHostCheck(t *testing.T) {
	e := newEnv(t)
	u, err := url.Parse(e.url)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()

	for _, path := range []string{"/api/tasks", "/mcp", "/"} {
		for _, host := range []string{"evil.example", "evil.example:" + port, "127.0.0.2:" + port, "localhost.evil.example"} {
			t.Run(fmt.Sprintf("%s %s", host, path), func(t *testing.T) {
				r := e.request("GET", path, nil, map[string]string{"Host": host})
				if path == "/api/tasks" {
					wantError(t, r, 403, "forbidden")
					return
				}
				r.want(t, 403)
			})
		}
	}

	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port, "[::1]:" + port} {
		t.Run("allowed "+host, func(t *testing.T) {
			e.request("GET", "/api/meta", nil, map[string]string{"Host": host}).want(t, 200)
		})
	}
}

func TestCrossOriginWrites(t *testing.T) {
	e := newEnv(t)
	project := func(name string) map[string]any { return map[string]any{"name": name} }

	denied := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
	}{
		{"sec-fetch-site cross-site", "POST", "/api/projects", map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"sec-fetch-site same-site", "POST", "/api/projects", map[string]string{"Sec-Fetch-Site": "same-site"}},
		{"foreign origin", "POST", "/api/projects", map[string]string{"Origin": "http://evil.example"}},
		{"cross-site PATCH", "PATCH", "/api/projects/1", map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"cross-site DELETE", "DELETE", "/api/projects/1", map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"cross-site MCP", "POST", "/mcp", map[string]string{"Sec-Fetch-Site": "cross-site"}},
	}
	e.do("POST", "/api/projects", project("Kanban")).want(t, 201)
	for _, tt := range denied {
		t.Run(tt.name, func(t *testing.T) {
			r := e.request(tt.method, tt.path, project("Evil"), mergeJSON(tt.headers))
			if tt.path == "/mcp" {
				r.want(t, 403)
				return
			}
			wantError(t, r, 403, "forbidden")
		})
	}
	if _, err := e.svc.FindProject(t.Context(), "Kanban"); err != nil {
		t.Fatalf("a denied request removed the project: %v", err)
	}
	if _, err := e.svc.FindProject(t.Context(), "Evil"); kanban.CodeOf(err) != kanban.CodeNotFound {
		t.Fatalf("a denied request created a project: %v", err)
	}

	allowed := []struct {
		name    string
		headers map[string]string
	}{
		{"no origin headers", nil},
		{"same-origin", map[string]string{"Sec-Fetch-Site": "same-origin"}},
		{"user typed", map[string]string{"Sec-Fetch-Site": "none"}},
		{"own origin", map[string]string{"Origin": e.url}},
	}
	for i, tt := range allowed {
		t.Run(tt.name, func(t *testing.T) {
			e.request("POST", "/api/projects", project(fmt.Sprintf("ok %d", i)), mergeJSON(tt.headers)).want(t, 201)
		})
	}
}

func TestNoCORSHeaders(t *testing.T) {
	e := newEnv(t)
	cross := map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"}
	responses := map[string]response{
		"GET meta":      e.request("GET", "/api/meta", nil, cross),
		"GET tasks":     e.request("GET", "/api/tasks", nil, cross),
		"GET index":     e.request("GET", "/", nil, cross),
		"OPTIONS tasks": e.request("OPTIONS", "/api/tasks", nil, map[string]string{"Origin": "http://evil.example", "Access-Control-Request-Method": "POST"}),
		"POST tasks":    e.request("POST", "/api/tasks", map[string]any{"title": "x"}, mergeJSON(cross)),
		"POST mcp":      e.request("POST", "/mcp", map[string]any{}, mergeJSON(cross)),
	}
	responses["GET meta"].want(t, 200)
	for name, r := range responses {
		for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Access-Control-Allow-Methods"} {
			if v := r.header.Get(h); v != "" {
				t.Errorf("%s: %s = %q, want none", name, h, v)
			}
		}
	}
}

// mergeJSON adds a JSON content type to headers.
func mergeJSON(headers map[string]string) map[string]string {
	out := map[string]string{"Content-Type": "application/json"}
	for k, v := range headers {
		out[k] = v
	}
	return out
}
