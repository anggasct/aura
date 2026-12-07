package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/net/idna"
)

const (
	maxBrowserSessionBytes  = 256 << 10
	maxBrowserCookies       = 256
	browserSessionVersion   = 1
	maxCookieExpiresSeconds = 1e11
)

type browserSessionFile struct {
	Version     int             `json:"version"`
	Fingerprint string          `json:"fingerprint"`
	Cookies     []BrowserCookie `json:"cookies"`
}

type browserSessionStrategy struct {
	registry *Registry
	spec     Spec
	store    tokenStore
	hosts    map[string]struct{}

	mu sync.Mutex
}

var (
	_ Interactive           = (*browserSessionStrategy)(nil)
	_ BrowserCookieProvider = (*browserSessionStrategy)(nil)
)

func newBrowserSession(r *Registry, spec *Spec) (Strategy, error) {
	if spec == nil || len(spec.Hosts) == 0 || spec.Fingerprint == "" {
		return nil, Errorf(ErrInvalid, "browser_session auth requires a fingerprint and at least one host")
	}
	hosts := make(map[string]struct{}, len(spec.Hosts))
	for _, raw := range spec.Hosts {
		norm, ok := normalizeAuthHost(raw)
		if !ok {
			return nil, Errorf(ErrInvalid, "browser_session host is not valid")
		}
		hosts[norm] = struct{}{}
	}
	return &browserSessionStrategy{
		registry: r,
		spec:     *spec,
		store:    tokenStore{dir: r.dir, id: spec.PluginID},
		hosts:    hosts,
	}, nil
}

func (s *browserSessionStrategy) Authorize(_ context.Context, _ *http.Request) error {
	return Errorf(ErrInvalid, "browser_session auth does not authorize raw HTTP requests")
}

func (s *browserSessionStrategy) Ready(ctx context.Context) error {
	_, err := s.Cookies(ctx)
	return err
}

func (s *browserSessionStrategy) Cookies(ctx context.Context) ([]BrowserCookie, error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalid, "a context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, present, err := s.loadSnapshot()
	if err != nil {
		return nil, err
	}
	if !present || stored.Fingerprint != s.spec.Fingerprint {
		return nil, Errorf(ErrRequired, "no valid browser session snapshot is stored")
	}
	valid, err := s.validateCookies(stored.Cookies, s.registry.now().Unix())
	if err != nil || len(valid) == 0 {
		return nil, Errorf(ErrRequired, "stored browser session has no valid unexpired cookies")
	}
	s.registerCookieSecrets(valid)
	return valid, nil
}

func (s *browserSessionStrategy) SecretValues(ctx context.Context) []string {
	cookies, err := s.Cookies(ctx)
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(cookies))
	out := make([]string, 0, len(cookies))
	for i := range cookies {
		val := cookies[i].Value
		if len(val) < MinBrowserSecretLen {
			continue
		}
		if _, dup := seen[val]; dup {
			continue
		}
		seen[val] = struct{}{}
		out = append(out, val)
	}
	return out
}

func (s *browserSessionStrategy) Login(ctx context.Context, opts *LoginOptions) error {
	if ctx == nil || opts == nil {
		return Errorf(ErrInvalid, "a context and login options are required")
	}
	if opts.Input == nil {
		return Errorf(ErrLogin, "browser session login requires cookie JSON input via --paste or --code-file")
	}
	if opts.Prompt != nil {
		target := s.spec.LoginURL
		if target == "" {
			sorted := slices.Clone(s.spec.Hosts)
			slices.Sort(sorted)
			target = strings.Join(sorted, ", ")
		}
		opts.Prompt(target)
	}
	raw, err := io.ReadAll(io.LimitReader(opts.Input, maxBrowserSessionBytes+1))
	if err != nil {
		return Errorf(ErrLogin, "the cookie snapshot input cannot be read")
	}
	if len(raw) > maxBrowserSessionBytes {
		return Errorf(ErrLogin, "the cookie snapshot exceeds %d bytes", maxBrowserSessionBytes)
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return Errorf(ErrLogin, "the cookie snapshot is empty")
	}
	parsed, err := parseCookieSnapshot(raw)
	if err != nil {
		return err
	}
	valid, err := s.validateCookies(parsed, s.registry.now().Unix())
	if err != nil {
		return err
	}
	if len(valid) == 0 {
		return Errorf(ErrLogin, "no valid unexpired secure cookies matched the declared auth hosts")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := browserSessionFile{
		Version:     browserSessionVersion,
		Fingerprint: s.spec.Fingerprint,
		Cookies:     valid,
	}
	if err := s.saveSnapshot(&snapshot); err != nil {
		return err
	}
	s.registerCookieSecrets(valid)
	return nil
}

func (s *browserSessionStrategy) registerCookieSecrets(cookies []BrowserCookie) {
	for i := range cookies {
		if len(cookies[i].Value) >= MinBrowserSecretLen {
			s.registry.register(cookies[i].Value)
		}
	}
}

func parseCookieSnapshot(raw []byte) ([]BrowserCookie, error) {
	if raw[0] == '[' {
		var list []BrowserCookie
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&list); err != nil {
			return nil, Errorf(ErrLogin, "the cookie snapshot is not valid JSON")
		}
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			return nil, Errorf(ErrLogin, "the cookie snapshot has trailing data")
		}
		return list, nil
	}
	var wrapper struct {
		Cookies []BrowserCookie `json:"cookies"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wrapper); err != nil {
		return nil, Errorf(ErrLogin, "the cookie snapshot is not valid JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, Errorf(ErrLogin, "the cookie snapshot has trailing data")
	}
	return wrapper.Cookies, nil
}

func (s *browserSessionStrategy) validateCookies(raw []BrowserCookie, nowUnix int64) ([]BrowserCookie, error) {
	if len(raw) == 0 {
		return nil, Errorf(ErrLogin, "the cookie snapshot contains no cookies")
	}
	if len(raw) > maxBrowserCookies {
		return nil, Errorf(ErrLogin, "the cookie snapshot exceeds %d cookies", maxBrowserCookies)
	}
	type cookieKey struct {
		name   string
		domain string
		path   string
	}
	seen := make(map[cookieKey]struct{}, len(raw))
	out := make([]BrowserCookie, 0, len(raw))
	for i := range raw {
		c := raw[i]
		if !validCookieName(c.Name) {
			return nil, Errorf(ErrLogin, "cookie name is invalid")
		}
		if c.Value == "" || hasControlChar(c.Value) {
			return nil, Errorf(ErrLogin, "cookie value must be non-empty without control characters")
		}
		if !c.Secure {
			return nil, Errorf(ErrLogin, "browser_session cookies must have secure=true")
		}
		normDomain, ok := normalizeCookieDomain(c.Domain)
		if !ok {
			return nil, Errorf(ErrLogin, "cookie domain is invalid")
		}
		if _, allowed := s.hosts[normDomain]; !allowed {
			return nil, Errorf(ErrLogin, "cookie domain does not match declared auth hosts")
		}
		cookiePath := c.Path
		if cookiePath == "" {
			cookiePath = "/"
		}
		if !strings.HasPrefix(cookiePath, "/") || hasControlChar(cookiePath) {
			return nil, Errorf(ErrLogin, "cookie path must start with /")
		}
		sameSite, ok := normalizeSameSite(c.SameSite)
		if !ok {
			return nil, Errorf(ErrLogin, "cookie same_site must be Strict, Lax, None, or empty")
		}
		if math.IsNaN(c.Expires) || math.IsInf(c.Expires, 0) || c.Expires >= maxCookieExpiresSeconds {
			return nil, Errorf(ErrLogin, "cookie expires must be a Unix timestamp in seconds")
		}
		expires := c.Expires
		if expires <= 0 {
			expires = 0
		} else if int64(expires) <= nowUnix {
			continue
		}
		key := cookieKey{name: c.Name, domain: normDomain, path: cookiePath}
		if _, dup := seen[key]; dup {
			return nil, Errorf(ErrLogin, "cookie snapshot contains duplicate cookie entries")
		}
		seen[key] = struct{}{}
		out = append(out, BrowserCookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   normDomain,
			Path:     cookiePath,
			Secure:   true,
			HTTPOnly: c.HTTPOnly,
			SameSite: sameSite,
			Expires:  expires,
		})
	}
	return out, nil
}

func (s *browserSessionStrategy) loadSnapshot() (browserSessionFile, bool, error) {
	ns, err := s.store.namespace(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return browserSessionFile{}, false, nil
		}
		return browserSessionFile{}, false, asUnavailable(err, "the stored browser session cannot be read")
	}
	defer func() { _ = ns.Close() }()
	file, err := ns.Open(BrowserSessionFileName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return browserSessionFile{}, false, nil
		}
		return browserSessionFile{}, false, fault.New(ErrUnavailable, "the stored browser session cannot be read")
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxBrowserSessionBytes+1))
	if err != nil {
		return browserSessionFile{}, false, fault.New(ErrUnavailable, "the stored browser session cannot be read")
	}
	if len(data) > maxBrowserSessionBytes {
		return browserSessionFile{}, false, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var stored browserSessionFile
	if err := decoder.Decode(&stored); err != nil {
		return browserSessionFile{}, false, nil
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return browserSessionFile{}, false, nil
	}
	if stored.Version != browserSessionVersion {
		return browserSessionFile{}, false, nil
	}
	return stored, true, nil
}

func (s *browserSessionStrategy) saveSnapshot(stored *browserSessionFile) error {
	stored.Version = browserSessionVersion
	data, err := json.Marshal(*stored)
	if err != nil {
		return fault.New(ErrUnavailable, "the browser session cannot be encoded")
	}
	if len(data) > maxBrowserSessionBytes {
		return Errorf(ErrLogin, "the browser session snapshot exceeds %d bytes", maxBrowserSessionBytes)
	}
	ns, err := s.store.namespace(true)
	if err != nil {
		return asUnavailable(err, "the browser session cannot be stored")
	}
	defer func() { _ = ns.Close() }()
	temp := ".tmp-" + rand.Text()
	file, err := ns.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return fault.New(ErrUnavailable, "the browser session cannot be stored")
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the browser session cannot be stored")
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the browser session cannot be stored")
	}
	if err := file.Close(); err != nil {
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the browser session cannot be stored")
	}
	if err := ns.Rename(temp, BrowserSessionFileName); err != nil {
		_ = ns.Remove(temp)
		return fault.New(ErrUnavailable, "the browser session cannot be stored")
	}
	return syncDirectory(ns)
}

func validCookieName(name string) bool {
	if name == "" || len(name) > 256 {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b <= 0x20 || b >= 0x7f || strings.IndexByte("()<>@,;:\\\"/[]?={}", b) >= 0 {
			return false
		}
	}
	return true
}

func hasControlChar(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func normalizeCookieDomain(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n:/\\*?[]%") || strings.HasSuffix(raw, ".") {
		return "", false
	}
	trimmed := strings.TrimPrefix(raw, ".")
	if trimmed == "" || strings.HasPrefix(trimmed, ".") {
		return "", false
	}
	return normalizeAuthHost(trimmed)
}

func normalizeAuthHost(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n:/\\*?[]%") || strings.HasPrefix(raw, ".") || strings.HasSuffix(raw, ".") {
		return "", false
	}
	if _, err := netip.ParseAddr(raw); err == nil {
		return "", false
	}
	ascii, err := idna.Lookup.ToASCII(raw)
	if err != nil || ascii == "" {
		return "", false
	}
	lower := strings.ToLower(ascii)
	if lower == "localhost" || !strings.Contains(lower, ".") || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".internal") {
		return "", false
	}
	return lower, true
}

func normalizeSameSite(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "strict":
		return "Strict", true
	case "lax":
		return "Lax", true
	case "none":
		return "None", true
	default:
		return "", false
	}
}
