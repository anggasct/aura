package gittools

import (
	"context"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/egress"
)

type parsedRemoteURL struct {
	Scheme      string
	Host        string
	RedactedURL string
}

func parseAndValidateRemoteURL(ctx context.Context, raw string, resolver egress.Resolver) (parsedRemoteURL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || containsControlOrNUL(trimmed) {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL is empty or invalid")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(lower, "ext::") ||
		strings.HasPrefix(lower, "fd::") ||
		strings.HasPrefix(lower, "git://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(trimmed, "/") ||
		strings.HasPrefix(trimmed, ".") ||
		strings.HasPrefix(trimmed, "~") ||
		strings.HasPrefix(trimmed, "-") {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL scheme is not permitted")
	}

	normalized := trimmed
	if !strings.Contains(trimmed, "://") {
		scpURL, ok := normalizeSCPRemote(trimmed)
		if !ok {
			return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL must use https://, ssh://, or SCP-style SSH syntax")
		}
		normalized = scpURL
	}

	u, err := url.Parse(normalized)
	if err != nil {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL could not be parsed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL must not contain query strings or fragments")
	}
	hostname := strings.TrimSpace(u.Hostname())
	if u.Host == "" || hostname == "" || strings.HasPrefix(hostname, "-") || strings.Contains(hostname, "@") {
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL has an invalid host")
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote HTTPS URL must not embed credentials")
		}
	case "ssh":
		if u.User != nil {
			if _, hasPassword := u.User.Password(); hasPassword {
				return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote SSH URL must not embed a password")
			}
			username := u.User.Username()
			if strings.HasPrefix(username, "-") || strings.Contains(username, "@") {
				return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote SSH URL has an invalid username")
			}
		}
	default:
		return parsedRemoteURL{}, Errorf(ErrorCodeEgressDenied, "remote URL scheme %q is not permitted", u.Scheme)
	}

	var target string
	switch {
	case u.Port() != "":
		target = "https://" + u.Host
	case strings.Contains(hostname, ":"):
		target = "https://[" + hostname + "]"
	default:
		target = "https://" + hostname
	}
	if _, err := egress.Validate(ctx, target, resolver); err != nil {
		return parsedRemoteURL{}, Wrap(ErrorCodeEgressDenied, "remote host is denied by egress policy", err)
	}

	redacted := *u
	redacted.User = nil
	return parsedRemoteURL{
		Scheme:      u.Scheme,
		Host:        hostname,
		RedactedURL: redactURLUserinfo(redacted.String()),
	}, nil
}

func normalizeSCPRemote(raw string) (string, bool) {
	at := strings.IndexByte(raw, '@')
	colon := strings.IndexByte(raw, ':')
	if at <= 0 || colon <= at+1 {
		return "", false
	}
	user := raw[:at]
	host := raw[at+1 : colon]
	repoPath := raw[colon+1:]
	if strings.HasPrefix(user, "-") || strings.ContainsAny(user, ":/@ \t") {
		return "", false
	}
	if strings.HasPrefix(host, "-") || strings.ContainsAny(host, "/@ \t") || repoPath == "" {
		return "", false
	}
	if strings.ContainsAny(repoPath, "?#") {
		return "", false
	}
	if !strings.HasPrefix(repoPath, "/") {
		repoPath = "/" + repoPath
	}
	return "ssh://" + user + "@" + host + repoPath, true
}
