// Package web содержит встроенный дашборд (embedded assets) и карточку узла.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed assets
var assetsFS embed.FS

var (
	appHTML []byte
	appCSS  []byte
	appJS   []byte
)

func init() {
	appHTML, _ = fs.ReadFile(assetsFS, "assets/app.html")
	appCSS, _ = fs.ReadFile(assetsFS, "assets/app.css")
	appJS, _ = fs.ReadFile(assetsFS, "assets/app.js")
}

// App — обработчик дашборда на GET "/".
func App() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(appHTML)
	}
}

// Asset — обработчик /assets/*.
func Asset() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/assets/") {
		case "app.css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			_, _ = w.Write(appCSS)
		case "app.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = w.Write(appJS)
		default:
			http.NotFound(w, r)
		}
	}
}
