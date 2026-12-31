// Package web раздаёт встроенный через embed.FS оффлайн Web UI OCPool.
package web

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	webassets "ocpool/web"
)

// Handler возвращает http.Handler статических файлов Web UI.
func Handler() http.Handler {
	sub, err := fs.Sub(webassets.Content, ".")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "web assets unavailable", http.StatusInternalServerError)
		})
	}
	return &handler{fsys: sub}
}

type handler struct {
	fsys fs.FS
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	// Не отдаём исходники пакета.
	if clean == "/embed.go" || strings.HasSuffix(clean, ".go") {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(clean, "/")
	if name == "" {
		name = "index.html"
	}

	// Без листинга каталогов: если это каталог — ищем index.html внутри, иначе 404.
	if st, err := fs.Stat(h.fsys, name); err == nil && st.IsDir() {
		candidate := path.Join(name, "index.html")
		if _, err := fs.Stat(h.fsys, candidate); err == nil {
			name = candidate
		} else {
			http.NotFound(w, r)
			return
		}
	}

	data, err := fs.ReadFile(h.fsys, name)
	if err != nil {
		// SPA-fallback только для путей без расширения (не для отсутствующих ассетов).
		if !strings.Contains(path.Base(name), ".") {
			data, err = fs.ReadFile(h.fsys, "index.html")
			if err == nil {
				h.serve(w, r, "index.html", data)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	h.serve(w, r, name, data)
}

func (h *handler) serve(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	ct := contentType(name)
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(name, "vendor/") {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	// Базовая защита встроенного UI.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, bytes.NewReader(data))
}

func contentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	}
	return ""
}
