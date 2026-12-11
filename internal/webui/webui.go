package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Enabled reports whether the console was built before compiling (dist/index.html is embedded).
func Enabled() bool { return assets != nil }

// Handler serves the console under prefix (e.g. /ui/); unknown paths fall back to index.html for client routing.
func Handler(prefix string) http.Handler {
	if assets == nil {
		return http.NotFoundHandler()
	}
	files := http.FileServerFS(assets)
	return http.StripPrefix(strings.TrimSuffix(prefix, "/"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" || p == "." {
			p = "index.html"
		}
		if _, err := fs.Stat(assets, p); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
}
