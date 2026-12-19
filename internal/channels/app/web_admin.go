package appchannel

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	webadmin "github.com/anggasct/aura/web/admin"
)

const (
	webAdminCSP            = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'"
	webAdminReferrerPolicy = "no-referrer"
)

func isReservedAPIRoute(reqPath string) bool {
	return reqPath == "/v1" ||
		strings.HasPrefix(reqPath, "/v1/") ||
		reqPath == "/ws" ||
		strings.HasPrefix(reqPath, "/ws/")
}

func setWebAdminSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", webAdminCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", webAdminReferrerPolicy)
}

func (h *Handler) serveWebAdminSPA(w http.ResponseWriter, r *http.Request) bool {
	if isReservedAPIRoute(r.URL.Path) {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}

	distFS, err := webadmin.DistFS()
	if err != nil {
		return false
	}

	cleaned := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		rel = "index.html"
	}

	if rel != "index.html" {
		if info, statErr := fs.Stat(distFS, rel); statErr == nil && !info.IsDir() {
			serveEmbeddedAsset(w, r, distFS, rel, strings.HasPrefix(rel, "assets/"))
			return true
		}
		if filepath.Ext(rel) != "" {
			setWebAdminSecurityHeaders(w)
			http.NotFound(w, r)
			return true
		}
	}

	serveEmbeddedAsset(w, r, distFS, "index.html", false)
	return true
}

func serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, immutable bool) {
	f, err := fsys.Open(name)
	if err != nil {
		setWebAdminSecurityHeaders(w)
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		setWebAdminSecurityHeaders(w)
		http.Error(w, "failed to read asset", http.StatusInternalServerError)
		return
	}

	setWebAdminSecurityHeaders(w)
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}

	ext := strings.ToLower(path.Ext(name))
	if ext == ".html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	} else if ctype := mime.TypeByExtension(ext); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}

	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}
