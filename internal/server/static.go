package server

import (
	"bytes"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

// NewStaticHandler serves a Next.js static export filesystem (embedded or on disk).
// It resolves clean URLs (/view -> view.html, /docs/security -> docs/security.html),
// serves exact assets with appropriate caching, and falls back to 404.html.
func NewStaticHandler(fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		cleaned := path.Clean("/" + r.URL.Path)
		if cleaned == "/map" {
			http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
			return
		}

		rel := strings.TrimPrefix(cleaned, "/")
		if rel == "" {
			if serveEmbeddedFile(w, r, fsys, "index.html", false) {
				return
			}
			http.NotFound(w, r)
			return
		}

		// 1. Exact file match (assets, _next/*, _pagefind/*, *.txt RSC payloads, icons, etc.)
		if serveEmbeddedFile(w, r, fsys, rel, strings.HasPrefix(rel, "_next/static/")) {
			return
		}

		// 2. Clean URL -> <path>.html (default Next.js static export layout)
		if serveEmbeddedFile(w, r, fsys, rel+".html", false) {
			return
		}

		// 3. Directory index -> <path>/index.html
		if serveEmbeddedFile(w, r, fsys, rel+"/index.html", false) {
			return
		}

		// 4. Exported 404 page
		if data, err := fs.ReadFile(fsys, "404.html"); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusNotFound)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
		http.NotFound(w, r)
	})
}

func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, immutable bool) bool {
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else if strings.HasSuffix(name, ".html") {
		w.Header().Set("Cache-Control", "no-cache")
	}

	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}

	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
		return true
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return false
	}
	http.ServeContent(w, r, info.Name(), time.Time{}, bytes.NewReader(data))
	return true
}
