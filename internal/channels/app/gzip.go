package appchannel

import (
	"bufio"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

func shouldAttemptGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	if r.URL.Path == "/v1/app/realtime" || r.URL.Path == "/v1/telephony/media" || r.URL.Path == estateOpenPath {
		return false
	}
	if !acceptsGzip(r.Header.Get("Accept-Encoding")) {
		return false
	}
	switch strings.ToLower(path.Ext(r.URL.Path)) {
	case ".woff2", ".woff", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".mp3", ".ogg", ".wav", ".mp4", ".zip", ".gz", ".br":
		return false
	}
	return true
}

func acceptsGzip(headerVal string) bool {
	for part := range strings.SplitSeq(headerVal, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		name, params, hasParams := strings.Cut(token, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if hasParams && isZeroQuality(params) {
			return false
		}
		return true
	}
	return false
}

func isZeroQuality(params string) bool {
	for seg := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(seg, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		val := strings.TrimSpace(v)
		return val == "0" || val == "0.0" || val == "0.00" || val == "0.000"
	}
	return false
}

func isCompressibleContentType(ct string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	if mediaType == "" {
		return true
	}
	if mediaType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mediaType, "image/") && mediaType != "image/svg+xml" {
		return false
	}
	if strings.HasPrefix(mediaType, "audio/") || strings.HasPrefix(mediaType, "video/") || strings.HasPrefix(mediaType, "font/") {
		return false
	}
	switch mediaType {
	case "application/octet-stream", "application/gzip", "application/zip", "application/wasm":
		return false
	}
	return true
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	decided     bool
	compressing bool
	wroteHeader bool
}

func (g *gzipResponseWriter) decide(statusCode int) {
	if g.decided {
		return
	}
	g.decided = true
	if statusCode < 200 || statusCode == http.StatusNoContent || statusCode == http.StatusNotModified {
		return
	}
	h := g.Header()
	if statusCode >= 300 && statusCode < 400 && h.Get("Content-Type") == "" {
		return
	}
	if h.Get("Content-Encoding") != "" {
		return
	}
	if !isCompressibleContentType(h.Get("Content-Type")) {
		return
	}
	h.Add("Vary", "Accept-Encoding")
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	zw, _ := gzipWriterPool.Get().(*gzip.Writer)
	if zw == nil {
		zw, _ = gzip.NewWriterLevel(g.ResponseWriter, gzip.DefaultCompression)
	} else {
		zw.Reset(g.ResponseWriter)
	}
	g.gz = zw
	g.compressing = true
}

func (g *gzipResponseWriter) WriteHeader(statusCode int) {
	if statusCode >= 100 && statusCode < 200 {
		g.ResponseWriter.WriteHeader(statusCode)
		return
	}
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.decide(statusCode)
	g.ResponseWriter.WriteHeader(statusCode)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" && len(p) > 0 {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.compressing && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.compressing && g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := g.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}
