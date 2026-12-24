package auth

import (
	"context"
	"crypto/subtle"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"golang.org/x/oauth2"
)

const (
	maxPendingWebLogins = 32
	webLoginTTL         = 10 * time.Minute
)

type pendingWebLogin struct {
	pluginID     string
	state        string
	verifier     string
	redirectURI  string
	clientID     string
	clientSecret string
	expiresAt    time.Time
}

func (r *Registry) sweepExpiredWebLoginsLocked(now time.Time) {
	for key, item := range r.webPending {
		if !now.Before(item.expiresAt) {
			delete(r.webPending, key)
		}
	}
}

func (r *Registry) storePendingWebLogin(item *pendingWebLogin) error {
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	if r.webPending == nil {
		r.webPending = make(map[string]pendingWebLogin)
	}
	r.sweepExpiredWebLoginsLocked(now)
	if len(r.webPending) >= maxPendingWebLogins {
		return Errorf(ErrUnavailable, "too many pending plugin logins; wait or try again shortly")
	}
	r.webPending[item.state] = *item
	return nil
}

func (r *Registry) consumePendingWebLogin(pluginID, state string) (pendingWebLogin, bool) {
	if pluginID == "" || state == "" {
		return pendingWebLogin{}, false
	}
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	r.sweepExpiredWebLoginsLocked(now)
	var matchedKey string
	var matched pendingWebLogin
	found := false
	for key, item := range r.webPending {
		sameState := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if sameState && item.pluginID == pluginID {
			matchedKey = key
			matched = item
			found = true
		}
	}
	if !found {
		return pendingWebLogin{}, false
	}
	delete(r.webPending, matchedKey)
	return matched, true
}

func (r *Registry) peekPendingWebLogin(pluginID, state string) (pendingWebLogin, bool) {
	if pluginID == "" || state == "" {
		return pendingWebLogin{}, false
	}
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	r.sweepExpiredWebLoginsLocked(now)
	var matched pendingWebLogin
	found := false
	for _, item := range r.webPending {
		sameState := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if sameState && item.pluginID == pluginID {
			matched = item
			found = true
		}
	}
	return matched, found
}

func (s *oauth2Strategy) BeginWebLogin(ctx context.Context, opts *WebLoginStartOptions) (WebLoginStart, error) {
	if ctx == nil {
		return WebLoginStart{}, Errorf(ErrInvalid, "a context is required")
	}
	clientID, clientSecret, err := s.clientCredentials(ctx)
	if err != nil {
		return WebLoginStart{}, err
	}
	state, err := randomState()
	if err != nil {
		return WebLoginStart{}, Errorf(ErrLogin, "a login state cannot be generated")
	}
	verifier := oauth2.GenerateVerifier()
	redirectURI := s.spec.RedirectURI
	mode := WebLoginModePaste
	if opts != nil && strings.TrimSpace(opts.CallbackURL) != "" {
		rawCallback := strings.TrimSpace(opts.CallbackURL)
		parsed, parseErr := url.Parse(rawCallback)
		if parseErr != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
			return WebLoginStart{}, Errorf(ErrInvalid, "the callback url is not valid")
		}
		switch parsed.Scheme {
		case "https":
		case "http":
			if !egress.IsLoopbackBaseURL(rawCallback) {
				return WebLoginStart{}, Errorf(ErrInvalid, "non-loopback callback urls must use https")
			}
		default:
			return WebLoginStart{}, Errorf(ErrInvalid, "the callback url must use https or loopback http")
		}
		redirectURI = parsed.String()
		mode = WebLoginModeCallback
	}
	expiresAt := s.registry.now().UTC().Add(webLoginTTL)
	entry := pendingWebLogin{
		pluginID:     s.spec.PluginID,
		state:        state,
		verifier:     verifier,
		redirectURI:  redirectURI,
		clientID:     clientID,
		clientSecret: clientSecret,
		expiresAt:    expiresAt,
	}
	if err := s.registry.storePendingWebLogin(&entry); err != nil {
		return WebLoginStart{}, err
	}
	cfg := s.config(clientID, clientSecret)
	cfg.RedirectURL = redirectURI
	authorizeURL := cfg.AuthCodeURL(state, s.authorizeOptions(verifier)...)
	return WebLoginStart{
		AuthorizeURL: authorizeURL,
		State:        state,
		RedirectURI:  redirectURI,
		Mode:         mode,
		ExpiresAt:    expiresAt,
	}, nil
}

func (s *oauth2Strategy) CompleteWebLoginCallback(ctx context.Context, input WebLoginCallbackInput) error {
	if ctx == nil {
		return Errorf(ErrInvalid, "a context is required")
	}
	pending, ok := s.registry.consumePendingWebLogin(s.spec.PluginID, strings.TrimSpace(input.State))
	if !ok {
		return Errorf(ErrLogin, "the login state is invalid or expired")
	}
	return s.finishWebLogin(ctx, &pending, input)
}

func (s *oauth2Strategy) CompleteWebLoginPaste(ctx context.Context, opts *WebLoginCompleteOptions) error {
	if ctx == nil || opts == nil {
		return Errorf(ErrInvalid, "a context and completion options are required")
	}
	state := strings.TrimSpace(opts.State)
	rawURL := strings.TrimSpace(opts.CallbackURL)
	if state == "" || rawURL == "" {
		return Errorf(ErrInvalid, "state and callback url are required")
	}
	if len(rawURL) > maxPastedBytes {
		return Errorf(ErrInvalid, "the pasted callback url exceeds the size limit")
	}
	pending, ok := s.registry.peekPendingWebLogin(s.spec.PluginID, state)
	if !ok {
		return Errorf(ErrLogin, "the login state is invalid or expired")
	}
	expected, err := url.Parse(pending.redirectURI)
	if err != nil {
		return Errorf(ErrInvalid, "the pending redirect uri is not valid")
	}
	pasted, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(pasted.Scheme, expected.Scheme) || !strings.EqualFold(pasted.Host, expected.Host) || pasted.Path != expected.Path {
		return Errorf(ErrLogin, "the pasted url does not match the expected redirect uri")
	}
	query := pasted.Query()
	callbackState := query.Get("state")
	if len(callbackState) != len(state) || subtle.ConstantTimeCompare([]byte(callbackState), []byte(state)) != 1 {
		return Errorf(ErrLogin, "the callback state does not match this login")
	}
	consumed, ok := s.registry.consumePendingWebLogin(s.spec.PluginID, state)
	if !ok {
		return Errorf(ErrLogin, "the login state is invalid or expired")
	}
	return s.finishWebLogin(ctx, &consumed, WebLoginCallbackInput{
		State:         callbackState,
		Code:          query.Get("code"),
		Issuers:       slices.Clone(query["iss"]),
		ProviderError: query.Get("error") != "",
	})
}

func (s *oauth2Strategy) finishWebLogin(ctx context.Context, pending *pendingWebLogin, input WebLoginCallbackInput) error {
	if s.spec.Issuer != "" && (len(input.Issuers) != 1 || input.Issuers[0] != s.spec.Issuer) {
		return Errorf(ErrLogin, "the callback does not carry the declared issuer")
	}
	if input.ProviderError {
		return Errorf(ErrLogin, "the authorization server reported an error")
	}
	if strings.TrimSpace(input.Code) == "" {
		return Errorf(ErrLogin, "the callback carries no authorization code")
	}
	cfg := s.config(pending.clientID, pending.clientSecret)
	cfg.RedirectURL = pending.redirectURI
	fetched, err := cfg.Exchange(s.tokenContext(ctx), input.Code, oauth2.VerifierOption(pending.verifier))
	if err != nil {
		return Errorf(ErrLogin, "the authorization code could not be exchanged")
	}
	next, err := s.acceptToken(fetched, "")
	if err != nil {
		return Errorf(ErrLogin, "the token endpoint returned an unusable token")
	}
	if err := s.checkGrant(fetched); err != nil {
		return err
	}
	if next.RefreshToken == "" && !s.spec.AccessOnly {
		return Errorf(ErrLogin, "the token endpoint returned no refresh token")
	}
	if err := s.store.save(&next); err != nil {
		return err
	}
	s.registry.register(next.AccessToken, next.RefreshToken)
	s.mu.Lock()
	s.loaded = true
	s.loadErr = nil
	s.current = next
	s.present = true
	s.failed = false
	s.mu.Unlock()
	return nil
}
