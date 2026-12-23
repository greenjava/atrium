package web

import (
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// Handler serves the embedded SPA with history API fallback to index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic("web: embedded dist missing: " + err.Error())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		name := strings.TrimPrefix(clean, "/")
		if name == "" {
			name = "index.html"
		}
		data, err := fs.ReadFile(sub, name)
		servedAs := name
		if err != nil {
			// Missing assets should be a 404; other paths fall back to the SPA.
			if path.Ext(name) != "" && name != "index.html" {
				http.NotFound(w, r)
				return
			}
			data, err = fs.ReadFile(sub, "index.html")
			if err != nil {
				http.Error(w, "frontend not built", http.StatusInternalServerError)
				return
			}
			servedAs = "index.html"
		}
		if servedAs == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(servedAs, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		contentType := mime.TypeByExtension(path.Ext(servedAs))
		if contentType == "" && servedAs == "index.html" {
			contentType = "text/html; charset=utf-8"
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(data) //nolint:gosec // data is an embedded static asset, content type is set above
	})
}
