package immich

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// noWebPage is what the root answers when no web client has been given:
// the API is being served, and a browser has arrived looking for a page.
const noWebPage = `<!doctype html><meta charset="utf-8"><title>SAND Vault — Immich API</title>
<body style="font:16px/1.5 system-ui;max-width:40rem;margin:4rem auto;padding:0 1rem">
<h1>SAND Vault is answering Immich's API here</h1>
<p>Point the Immich app at this address. To use Immich's web page as well, give
<code>sand serve</code> a copy of it with <code>--immich-web</code>.</p>`

// webHandler serves Immich's web client: a single-page app whose routes are
// all the same index.html, beside files whose names never change once built.
func webHandler(web fs.FS) http.Handler {
	if web == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.URL.Path != "/" {
				w.WriteHeader(http.StatusNotFound)
			}
			_, _ = w.Write([]byte(noWebPage))
		})
	}
	files := http.FileServerFS(web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if info, err := fs.Stat(web, name); name == "" || err != nil || info.IsDir() {
			// Not a file: one of the app's own routes, which it draws itself.
			// A missing file with an extension is a missing file.
			if name != "" && path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, web, "index.html")
			return
		}
		if strings.HasPrefix(name, "_app/immutable/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}
