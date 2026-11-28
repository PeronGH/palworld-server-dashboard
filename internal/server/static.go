package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
)

// NewStaticHandler serves a Next.js static export filesystem (embedded or on disk).
// It resolves clean URLs (/view -> view.html, /docs/security -> docs/security.html),
// serves exact assets with appropriate caching, and falls back to 404.html.
func NewStaticHandler(fsys fs.FS) http.Handler {
	files := &staticFiles{fsys: fsys}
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
			if files.serve(w, r, "index.html", false) {
				return
			}
			http.NotFound(w, r)
			return
		}

		// 1. Exact file match (assets, _next/*, _pagefind/*, *.txt RSC payloads, icons, etc.)
		if files.serve(w, r, rel, strings.HasPrefix(rel, "_next/static/")) {
			return
		}

		// 2. Clean URL -> <path>.html (default Next.js static export layout)
		if files.serve(w, r, rel+".html", false) {
			return
		}

		// 3. Directory index -> <path>/index.html
		if files.serve(w, r, rel+"/index.html", false) {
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

type staticFiles struct {
	fsys  fs.FS
	etags sync.Map // file name -> quoted ETag
}

// etag hashes a file once. Embedded files carry no modification time, so the
// content hash is the only validator that lets a browser reuse its copy.
func (s *staticFiles) etag(name string, content io.ReadSeeker) string {
	if tag, ok := s.etags.Load(name); ok {
		return tag.(string)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, content); err != nil {
		return ""
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	tag := `"` + hex.EncodeToString(hash.Sum(nil)[:16]) + `"`
	s.etags.Store(name, tag)
	return tag
}

func (s *staticFiles) serve(w http.ResponseWriter, r *http.Request, name string, immutable bool) bool {
	f, err := s.fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	content, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		content = bytes.NewReader(data)
	}

	// Everything outside _next/static keeps its URL across builds, so it is
	// revalidated on use; the ETag turns that into a 304 instead of a download.
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if tag := s.etag(name, content); tag != "" {
		w.Header().Set("ETag", tag)
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}

	http.ServeContent(w, r, info.Name(), info.ModTime(), content)
	return true
}
