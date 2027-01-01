package webui

import (
	"embed"
	"io/fs"
	"strings"
)

// FS embeds the pre-compressed web client (see pack_embed.go) so the single
// executable stays small: text assets are stored as .gz, binaries verbatim.
//
//go:embed all:emb
var FS embed.FS

// ReadAsset returns the embedded asset for a URL-relative path such as
// "assets/js/app.js" or "index.html". gz reports whether the returned bytes
// are gzip-compressed and should be served with Content-Encoding: gzip.
func ReadAsset(name string) (data []byte, gz bool, err error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if name == "" || strings.Contains(name, "..") {
		return nil, false, fs.ErrNotExist
	}
	if b, err := fs.ReadFile(FS, "emb/"+name+".gz"); err == nil {
		return b, true, nil
	}
	b, err := fs.ReadFile(FS, "emb/"+name)
	if err != nil {
		return nil, false, err
	}
	return b, false, nil
}
