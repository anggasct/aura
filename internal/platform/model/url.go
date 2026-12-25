package model

import (
	"net/url"
	"strings"
)

const (
	defaultVersionV1     = "v1"
	defaultVersionV1Beta = "v1beta"
)

func DefaultVersion(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case ProtocolGeminiNative, ProtocolGeminiImagen:
		return defaultVersionV1Beta
	case ProtocolComfyUI:
		return ""
	default:
		return defaultVersionV1
	}
}

func EndpointURL(base, leaf string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(base), "/")
	trimmedLeaf := strings.TrimSpace(leaf)
	if trimmedLeaf == "" {
		return trimmedBase
	}
	if !strings.HasPrefix(trimmedLeaf, "/") {
		trimmedLeaf = "/" + trimmedLeaf
	}
	return trimmedBase + trimmedLeaf
}

func OriginURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}
	return u.Scheme + "://" + u.Host
}

func WithDefaultVersion(protocol, base string) (string, bool) {
	ver := DefaultVersion(protocol)
	if ver == "" {
		return strings.TrimRight(strings.TrimSpace(base), "/"), false
	}
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "unix://") {
		return trimmed, false
	}
	suffix := "/" + ver
	if strings.HasSuffix(strings.ToLower(trimmed), suffix) {
		return trimmed, false
	}
	return trimmed + suffix, true
}

func UnixBaseURL(protocol string) string {
	return NormalizeBaseURL(protocol, "http://localhost")
}

func NormalizeBaseURL(protocol, input string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "unix://") {
		return strings.TrimRight(trimmed, "/")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}
	path := strings.TrimRight(u.Path, "/")
	strippedPath, stripped := stripPastedEndpoint(protocol, path)
	if stripped {
		path = strings.TrimRight(strippedPath, "/")
		u.RawQuery = ""
		u.Fragment = ""
	}
	if path == "" {
		if ver := DefaultVersion(protocol); ver != "" {
			path = "/" + ver
		}
	}
	u.Path = path
	u.RawPath = ""
	return u.String()
}

func stripPastedEndpoint(protocol, path string) (string, bool) {
	if path == "" {
		return path, false
	}
	if strings.EqualFold(strings.TrimSpace(protocol), ProtocolComfyUI) {
		for _, suffix := range []string{"/upload/image", "/prompt", "/interrupt", "/view"} {
			if strings.HasSuffix(path, suffix) {
				return strings.TrimSuffix(path, suffix), true
			}
		}
		if idx := strings.LastIndex(path, "/history/"); idx >= 0 && !strings.Contains(path[idx+len("/history/"):], "/") {
			return path[:idx], true
		}
		return path, false
	}
	for _, suffix := range []string{
		"/chat/completions",
		"/images/generations",
		"/images/edits",
		"/responses",
		"/messages",
		"/api/tags",
		"/api/chat",
		"/api/generate",
		"/models",
	} {
		if strings.HasSuffix(path, suffix) {
			return strings.TrimSuffix(path, suffix), true
		}
	}
	if idx := strings.LastIndex(path, "/models/"); idx >= 0 {
		rest := path[idx+len("/models/"):]
		if !strings.Contains(rest, "/") && strings.Contains(rest, ":") {
			return path[:idx], true
		}
	}
	return path, false
}
