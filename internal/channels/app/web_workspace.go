package appchannel

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	webworkspace "github.com/anggasct/aura/web/workspace"
)

const (
	webWorkspaceReferrerPolicy    = "no-referrer"
	WebWorkspaceCSP               = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self' ws: wss:; worker-src 'self' blob:; child-src 'none'; frame-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'"
	WebWorkspacePermissionsPolicy = "camera=(self), microphone=(self), geolocation=(), payment=(), usb=()"
)

func SetWebWorkspaceSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", WebWorkspaceCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", webWorkspaceReferrerPolicy)
	w.Header().Set("Permissions-Policy", WebWorkspacePermissionsPolicy)
}

func isReservedAPIRoute(reqPath string) bool {
	return reqPath == "/v1" ||
		strings.HasPrefix(reqPath, "/v1/") ||
		reqPath == "/ws" ||
		strings.HasPrefix(reqPath, "/ws/")
}

func legacyAdminRedirectTarget(cleanedPath, rawQuery string) (string, bool) {
	if cleanedPath != "/admin" && !strings.HasPrefix(cleanedPath, "/admin/") {
		return "", false
	}
	suffix := strings.TrimPrefix(cleanedPath, "/admin")
	if strings.HasPrefix(suffix, "//") {
		suffix = "/" + strings.TrimLeft(suffix, "/")
	}
	dest := url.URL{
		Path:     "/settings" + suffix,
		RawQuery: rawQuery,
	}
	return dest.RequestURI(), true
}

func (h *Handler) serveWebWorkspaceSPA(w http.ResponseWriter, r *http.Request) bool {
	if isReservedAPIRoute(r.URL.Path) {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}

	cleaned := path.Clean("/" + r.URL.Path)
	if target, ok := legacyAdminRedirectTarget(cleaned, r.URL.RawQuery); ok {
		SetWebWorkspaceSecurityHeaders(w)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusPermanentRedirect)
		return true
	}

	distFS, err := webworkspace.DistFS()
	if err != nil {
		return false
	}

	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		rel = "index.html"
	}

	if rel != "index.html" {
		if hasHiddenPathSegment(rel) {
			SetWebWorkspaceSecurityHeaders(w)
			http.NotFound(w, r)
			return true
		}
		if info, statErr := fs.Stat(distFS, rel); statErr == nil && !info.IsDir() {
			serveEmbeddedAsset(w, r, distFS, rel, strings.HasPrefix(rel, "assets/"))
			return true
		}
		if path.Ext(rel) != "" {
			SetWebWorkspaceSecurityHeaders(w)
			http.NotFound(w, r)
			return true
		}
	}

	serveEmbeddedAsset(w, r, distFS, "index.html", false)
	return true
}

func hasHiddenPathSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, immutable bool) {
	f, err := fsys.Open(name)
	if err != nil {
		SetWebWorkspaceSecurityHeaders(w)
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		SetWebWorkspaceSecurityHeaders(w)
		http.Error(w, "failed to read asset", http.StatusInternalServerError)
		return
	}

	SetWebWorkspaceSecurityHeaders(w)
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
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".wasm":
		return "application/wasm"
	default:
		return mime.TypeByExtension(ext)
	}
}
