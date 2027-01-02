//go:build ignore

// pack_embed compresses the web UI into desktop/webui/emb before `go build`.
// Text assets (html/css/js/svg/json/map) are stored gzip-compressed as
// <name>.gz and served with Content-Encoding: gzip; already-compressed files
// are copied verbatim. Running it keeps the embedded payload ~65% smaller.
//
// Usage (from desktop/webui): go run pack_embed.go
package main

import (
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var compressible = map[string]bool{
	".html": true, ".htm": true, ".css": true, ".js": true, ".mjs": true,
	".svg": true, ".json": true, ".map": true, ".txt": true, ".xml": true,
}

func main() {
	srcRoots := []string{"index.html", "assets"}
	out := "emb"
	if err := os.RemoveAll(out); err != nil {
		panic(err)
	}
	rawTotal, outTotal, files := 0, 0, 0
	for _, root := range srcRoots {
		err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			rel := filepath.ToSlash(p)
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			// Use the esbuild-minified twin (scripts/minify-web.mjs writes it
			// under min/) when one exists; the readable source stays the source
			// of truth for development.
			if compressible[strings.ToLower(filepath.Ext(p))] {
				if m, merr := os.ReadFile(filepath.Join("min", filepath.FromSlash(rel))); merr == nil && len(m) > 0 {
					data = m
				}
			}
			rawTotal += len(data)
			dst := filepath.Join(out, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if compressible[strings.ToLower(filepath.Ext(p))] {
				dst += ".gz"
				f, err := os.Create(dst)
				if err != nil {
					return err
				}
				zw, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
				zw.Name = ""
				if _, werr := zw.Write(data); werr != nil {
					f.Close()
					return werr
				}
				if cerr := zw.Close(); cerr != nil {
					f.Close()
					return cerr
				}
				if cerr := f.Close(); cerr != nil {
					return cerr
				}
				if st, serr := os.Stat(dst); serr == nil {
					outTotal += int(st.Size())
				}
			} else {
				if werr := os.WriteFile(dst, data, 0o644); werr != nil {
					return werr
				}
				outTotal += len(data)
			}
			files++
			return nil
		})
		if err != nil {
			panic(err)
		}
	}
	fmt.Printf("pack_embed: %d files, %d KB -> %d KB embedded (%.0f%% smaller)\n",
		files, rawTotal/1024, outTotal/1024, 100*(1-float64(outTotal)/float64(rawTotal)))
}
