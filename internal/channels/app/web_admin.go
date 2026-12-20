package appchannel

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	webadmin "github.com/anggasct/aura/web/admin"
)

const (
	webAdminCSP                   = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'"
	webAdminReferrerPolicy        = "no-referrer"
	WebWorkspaceCSP               = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self' ws: wss:; worker-src 'self' blob:; child-src 'none'; frame-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'"
	WebWorkspacePermissionsPolicy = "camera=(self), microphone=(self), geolocation=(), payment=(), usb=()"
)

func SetWebWorkspaceSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", WebWorkspaceCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", webAdminReferrerPolicy)
	w.Header().Set("Permissions-Policy", WebWorkspacePermissionsPolicy)
}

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
		if path.Ext(rel) != "" {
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

	if ctype := embeddedContentType(path.Ext(name)); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}

	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func embeddedContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	default:
		return mime.TypeByExtension(ext)
	}
}
