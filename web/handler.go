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
		switch {
		case servedAs == "index.html" || servedAs == "sw.js":
			w.Header().Set("Cache-Control", "no-cache")
		case strings.HasPrefix(servedAs, "assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case servedAs == "manifest.webmanifest":
			w.Header().Set("Cache-Control", "public, max-age=3600")
		case strings.HasPrefix(servedAs, "icons/"):
			w.Header().Set("Cache-Control", "public, max-age=604800")
		}
		if servedAs == "sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
		}
		contentType := ""
		switch servedAs {
		case "index.html":
			contentType = "text/html; charset=utf-8"
		case "sw.js":
			contentType = "text/javascript; charset=utf-8"
		case "manifest.webmanifest":
			contentType = "application/manifest+json; charset=utf-8"
		default:
			contentType = mime.TypeByExtension(path.Ext(servedAs))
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
