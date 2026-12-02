package web_test

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"regexp"
	"testing"
	"testing/fstest"

	"github.com/joedursun/kanban/internal/web"
)

var staticFiles = []string{"index.html", "vendor/preact.mjs", "vendor/hooks.mjs", "vendor/htm.mjs", "vendor/VERSIONS", "components/ProjectPanel.js"}

func mustFS(t *testing.T, fsys fs.FS, name string) fs.FS {
	t.Helper()
	if fsys == nil {
		t.Fatalf("%s returned nil", name)
	}
	return fsys
}

func TestFSHasFiles(t *testing.T) {
	for name, fsys := range map[string]fs.FS{"FS()": web.FS(), "DirFS(static)": web.DirFS("static")} {
		t.Run(name, func(t *testing.T) {
			fsys := mustFS(t, fsys, name)
			for _, f := range staticFiles {
				data, err := fs.ReadFile(fsys, f)
				if err != nil {
					t.Fatalf("read %s: %v", f, err)
				}
				if len(data) == 0 {
					t.Fatalf("%s is empty", f)
				}
			}
		})
	}
}

func TestImportMapHash(t *testing.T) {
	fsys := mustFS(t, web.FS(), "FS()")
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)<script type="importmap">(.*?)</script>`).FindSubmatch(index)
	if m == nil {
		t.Fatal("index.html has no import map")
	}
	sum := sha256.Sum256(m[1])
	want := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])

	for range 2 {
		got, err := web.ImportMapHash(fsys)
		if err != nil {
			t.Fatalf("ImportMapHash: %v", err)
		}
		if got != want {
			t.Fatalf("ImportMapHash = %q, want %q", got, want)
		}
	}
}

func TestImportMapHashErrors(t *testing.T) {
	tests := map[string]fstest.MapFS{
		"no index":      {},
		"no import map": {"index.html": {Data: []byte(`<html><script type="module" src="/x.js"></script></html>`)}},
	}
	for name, fsys := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := web.ImportMapHash(fsys); err == nil {
				t.Fatalf("ImportMapHash = %q, want an error", got)
			}
		})
	}
}
