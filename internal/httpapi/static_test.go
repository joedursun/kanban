package httpapi_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/web"
)

var importMapRE = regexp.MustCompile(`(?s)<script type="importmap">(.*?)</script>`)

func TestIndex(t *testing.T) {
	e := newEnv(t)
	r := e.do("GET", "/", nil).want(t, 200)

	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q, want text/html", ct)
	}
	hash, err := web.ImportMapHash(web.FS())
	if err != nil {
		t.Fatalf("ImportMapHash: %v", err)
	}
	wantCSP := "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' '" + hash + "'; frame-ancestors 'none'; base-uri 'none'"
	if got := r.header.Get("Content-Security-Policy"); got != wantCSP {
		t.Fatalf("CSP = %q, want %q", got, wantCSP)
	}
	if got := r.header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := r.header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}

	m := importMapRE.FindSubmatch(r.body)
	if m == nil {
		t.Fatalf("index has no import map: %s", r.body)
	}
	var importMap struct {
		Imports map[string]string `json:"imports"`
	}
	if err := json.Unmarshal(m[1], &importMap); err != nil {
		t.Fatalf("decode import map: %v", err)
	}
	if len(importMap.Imports) != 3 {
		t.Fatalf("import map = %v, want 3 entries", importMap.Imports)
	}
	for name, path := range importMap.Imports {
		t.Run(name, func(t *testing.T) {
			r := e.do("GET", path, nil).want(t, 200)
			if ct := r.header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
				t.Fatalf("%s content type = %q, want javascript", path, ct)
			}
			if got := r.header.Get("Cache-Control"); got != "no-cache" {
				t.Fatalf("%s Cache-Control = %q, want no-cache", path, got)
			}
			if len(r.body) == 0 {
				t.Fatalf("%s is empty", path)
			}
		})
	}
}

func TestStaticNotFound(t *testing.T) {
	e := newEnv(t)
	e.do("GET", "/static/nope.js", nil).want(t, 404)
}
