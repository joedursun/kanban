// Package web holds the embedded frontend files.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"regexp"
)

//go:embed static
var embedded embed.FS

// FS returns the static files with index.html at the root.
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "static")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory
	}
	return sub
}

// DirFS returns the static files from disk, for --dev.
func DirFS(dir string) fs.FS { return os.DirFS(dir) }

var importMapRE = regexp.MustCompile(`(?s)<script type="importmap">(.*?)</script>`)

// ImportMapHash returns "sha256-<base64>" of the text inside <script type="importmap"> in index.html.
func ImportMapHash(fsys fs.FS) (string, error) {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return "", err
	}
	m := importMapRE.FindSubmatch(index)
	if m == nil {
		return "", errors.New("index.html has no import map")
	}
	sum := sha256.Sum256(m[1])
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:]), nil
}
