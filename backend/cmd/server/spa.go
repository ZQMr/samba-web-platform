package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// spaFileServer wraps http.FileServer with SPA fallback:
// if the requested path does not exist as a file, serve index.html.
func spaFileServer(staticDir string) http.Handler {
	fs := http.FileServer(http.Dir(staticDir))
	indexFile := filepath.Join(staticDir, "index.html")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upath := filepath.Clean(r.URL.Path)
		if !strings.HasPrefix(upath, "/") {
			upath = "/" + upath
		}

		fpath := filepath.Join(staticDir, upath)

		if fi, err := os.Stat(fpath); err == nil && !fi.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}

		http.ServeFile(w, r, indexFile)
	})
}
