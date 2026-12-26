package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"golang.org/x/oauth2"
)

const (
	maxPendingWebLogins    = 32
	webLoginTTL            = 10 * time.Minute
	expiredStateRetention  = time.Hour
	maxExpiredStatesCached = 256
)

type pendingWebLogin struct {
	pluginID        string
	state           string
	verifier        string
	redirectURI     string
	clientID        string
	clientSecret    string
	requestedScopes []string
	expiresAt       time.Time
}

func stateHash(pluginID, state string) string {
	sum := sha256.Sum256([]byte(pluginID + "\x00" + state))
	return hex.EncodeToString(sum[:])
}

func (r *Registry) sweepExpiredWebLoginsLocked(now time.Time) {
	if r.webExpired == nil {
		r.webExpired = make(map[string]time.Time)
	}
	for key := range r.webPending {
		item := r.webPending[key]
		if !now.Before(item.expiresAt) {
			delete(r.webPending, key)
			if len(r.webExpired) < maxExpiredStatesCached {
				r.webExpired[stateHash(item.pluginID, item.state)] = now.Add(expiredStateRetention)
			}
		}
	}
	for hash, retainUntil := range r.webExpired {
		if !now.Before(retainUntil) {
			delete(r.webExpired, hash)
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
		return Errorf(ErrRateLimited, "too many pending sign-ins; wait or try again shortly")
	}
	r.webPending[item.state] = *item
	return nil
}

func (r *Registry) LookupPendingPlugin(state string) (pluginID string, found bool) {
	clean := strings.TrimSpace(state)
	if r == nil || clean == "" {
		return "", false
	}
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	r.sweepExpiredWebLoginsLocked(now)
	for key := range r.webPending {
		item := r.webPending[key]
		if len(item.state) == len(clean) && subtle.ConstantTimeCompare([]byte(item.state), []byte(clean)) == 1 {
			return item.pluginID, true
		}
	}
	return "", false
}

func (r *Registry) consumePendingWebLogin(pluginID, state string) (pendingWebLogin, bool, bool) {
	if pluginID == "" || state == "" {
		return pendingWebLogin{}, false, false
	}
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	r.sweepExpiredWebLoginsLocked(now)
	var matchedKey string
	var matched pendingWebLogin
	found := false
	for key := range r.webPending {
		item := r.webPending[key]
		sameState := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if sameState && item.pluginID == pluginID {
			matchedKey = key
			matched = item
			found = true
		}
	}
	if found {
		delete(r.webPending, matchedKey)
		return matched, true, false
	}
	if _, expired := r.webExpired[stateHash(pluginID, state)]; expired {
		return pendingWebLogin{}, false, true
	}
	return pendingWebLogin{}, false, false
}

func (r *Registry) peekPendingWebLogin(pluginID, state string) (pendingWebLogin, bool, bool) {
	if pluginID == "" || state == "" {
		return pendingWebLogin{}, false, false
	}
	now := r.now().UTC()
	r.webMu.Lock()
	defer r.webMu.Unlock()
	r.sweepExpiredWebLoginsLocked(now)
	var matched pendingWebLogin
	found := false
	for key := range r.webPending {
		item := r.webPending[key]
		sameState := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if sameState && item.pluginID == pluginID {
			matched = item
			found = true
		}
	}
	if found {
		return matched, true, false
	}
	if _, expired := r.webExpired[stateHash(pluginID, state)]; expired {
		return pendingWebLogin{}, false, true
	}
	return pendingWebLogin{}, false, false
}

func (s *oauth2Strategy) resolveRequestedScopes(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return slices.Clone(s.spec.Scopes), nil
	}
	out := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, raw := range requested {
		scope := strings.TrimSpace(raw)
		if scope == "" || !slices.Contains(s.spec.Scopes, scope) {
			return nil, Errorf(ErrInvalid, "requested scope is not declared by this app")
		}
		if _, dup := seen[scope]; !dup {
			seen[scope] = struct{}{}
			out = append(out, scope)
		}
	}
	if len(out) == 0 {
		return nil, Errorf(ErrInvalid, "at least one requested scope is required")
	}
	return out, nil
}

func (s *oauth2Strategy) BeginWebLogin(ctx context.Context, opts *WebLoginStartOptions) (WebLoginStart, error) {
	if ctx == nil {
		return WebLoginStart{}, Errorf(ErrInvalid, "a context is required")
	}
	clientID, clientSecret, err := s.clientCredentials(ctx)
	if err != nil {
		return WebLoginStart{}, err
	}
	var rawRequested []string
	if opts != nil {
		rawRequested = opts.RequestedScopes
	}
	requestedScopes, err := s.resolveRequestedScopes(rawRequested)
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
		pluginID:        s.spec.PluginID,
		state:           state,
		verifier:        verifier,
		redirectURI:     redirectURI,
		clientID:        clientID,
		clientSecret:    clientSecret,
		requestedScopes: requestedScopes,
		expiresAt:       expiresAt,
	}
	if err := s.registry.storePendingWebLogin(&entry); err != nil {
		return WebLoginStart{}, err
	}
	cfg := s.config(clientID, clientSecret)
	cfg.RedirectURL = redirectURI
	cfg.Scopes = slices.Clone(requestedScopes)
	authorizeURL := cfg.AuthCodeURL(state, s.authorizeOptions(verifier)...)
	return WebLoginStart{
		AuthorizeURL: authorizeURL,
		State:        state,
		RedirectURI:  redirectURI,
		Mode:         mode,
		ExpiresAt:    expiresAt,
	}, nil
}

func (s *oauth2Strategy) CompleteWebLoginCallback(ctx context.Context, input *WebLoginCallbackInput) error {
	_, err := s.CompleteWebLoginCallbackDetailed(ctx, input)
	return err
}

func (s *oauth2Strategy) CompleteWebLoginCallbackDetailed(ctx context.Context, input *WebLoginCallbackInput) (WebLoginResult, error) {
	if ctx == nil || input == nil {
		return WebLoginResult{}, Errorf(ErrInvalid, "a context and callback input are required")
	}
	state := strings.TrimSpace(input.State)
	if state == "" {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the sign-in link is missing its state")
	}
	pending, ok, expired := s.registry.consumePendingWebLogin(s.spec.PluginID, state)
	if !ok {
		if expired {
			return WebLoginResult{}, Errorf(ErrStateExpired, "this sign-in took too long; please start again")
		}
		return WebLoginResult{}, Errorf(ErrStateInvalid, "this sign-in state is invalid or already used")
	}
	return s.finishWebLogin(ctx, &pending, input)
}

func (s *oauth2Strategy) CompleteWebLoginPaste(ctx context.Context, opts *WebLoginCompleteOptions) error {
	_, err := s.CompleteWebLoginPasteDetailed(ctx, opts)
	return err
}

func (s *oauth2Strategy) CompleteWebLoginPasteDetailed(ctx context.Context, opts *WebLoginCompleteOptions) (WebLoginResult, error) {
	if ctx == nil || opts == nil {
		return WebLoginResult{}, Errorf(ErrInvalid, "a context and completion options are required")
	}
	state := strings.TrimSpace(opts.State)
	rawURL := strings.TrimSpace(opts.CallbackURL)
	if state == "" || rawURL == "" {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "state and callback url are required")
	}
	if len(rawURL) > maxPastedBytes {
		return WebLoginResult{}, Errorf(ErrInvalid, "the pasted callback url exceeds the size limit")
	}
	pending, ok, expired := s.registry.peekPendingWebLogin(s.spec.PluginID, state)
	if !ok {
		if expired {
			return WebLoginResult{}, Errorf(ErrStateExpired, "this sign-in took too long; please start again")
		}
		return WebLoginResult{}, Errorf(ErrStateInvalid, "this sign-in state is invalid or already used")
	}
	expected, err := url.Parse(pending.redirectURI)
	if err != nil {
		return WebLoginResult{}, Errorf(ErrInvalid, "the pending redirect uri is not valid")
	}
	pasted, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(pasted.Scheme, expected.Scheme) || !strings.EqualFold(pasted.Host, expected.Host) || pasted.Path != expected.Path {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the pasted address does not match the expected sign-in redirect")
	}
	query := pasted.Query()
	callbackState := strings.TrimSpace(query.Get("state"))
	if callbackState == "" {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the pasted address is missing its state; copy the full address bar")
	}
	if len(callbackState) != len(state) || subtle.ConstantTimeCompare([]byte(callbackState), []byte(state)) != 1 {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the pasted address does not match this sign-in")
	}
	if query.Get("error") == "" && strings.TrimSpace(query.Get("code")) == "" {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the pasted address is missing the sign-in code; copy the full address bar")
	}
	consumed, ok, expired := s.registry.consumePendingWebLogin(s.spec.PluginID, state)
	if !ok {
		if expired {
			return WebLoginResult{}, Errorf(ErrStateExpired, "this sign-in took too long; please start again")
		}
		return WebLoginResult{}, Errorf(ErrStateInvalid, "this sign-in state is invalid or already used")
	}
	return s.finishWebLogin(ctx, &consumed, &WebLoginCallbackInput{
		State:                  callbackState,
		Code:                   strings.TrimSpace(query.Get("code")),
		Issuers:                slices.Clone(query["iss"]),
		ProviderError:          query.Get("error") != "",
		ExpectedAccountSubject: opts.ExpectedAccountSubject,
		AllowAccountChange:     opts.AllowAccountChange,
	})
}

func (s *oauth2Strategy) finishWebLogin(ctx context.Context, pending *pendingWebLogin, input *WebLoginCallbackInput) (WebLoginResult, error) {
	if s.spec.Issuer != "" && (len(input.Issuers) != 1 || input.Issuers[0] != s.spec.Issuer) {
		return WebLoginResult{}, Errorf(ErrIssuerChanged, "the sign-in provider issuer does not match")
	}
	if input.ProviderError {
		return WebLoginResult{}, Errorf(ErrLogin, "the authorization server reported an error")
	}
	if strings.TrimSpace(input.Code) == "" {
		return WebLoginResult{}, Errorf(ErrStateInvalid, "the callback carries no authorization code")
	}
	cfg := s.config(pending.clientID, pending.clientSecret)
	cfg.RedirectURL = pending.redirectURI
	cfg.Scopes = slices.Clone(pending.requestedScopes)
	fetched, err := cfg.Exchange(s.tokenContext(ctx), input.Code, oauth2.VerifierOption(pending.verifier))
	if err != nil {
		return WebLoginResult{}, Errorf(ErrLogin, "the authorization code could not be exchanged")
	}
	next, err := s.acceptToken(fetched, "")
	if err != nil {
		return WebLoginResult{}, Errorf(ErrLogin, "the token endpoint returned an unusable token")
	}
	grant, err := s.evaluateGrant(pending.requestedScopes, fetched)
	if err != nil {
		return WebLoginResult{}, err
	}
	if next.RefreshToken == "" && !s.spec.AccessOnly {
		return WebLoginResult{}, Errorf(ErrLogin, "the token endpoint returned no refresh token")
	}

	subject, label := s.extractAccountIdentity(ctx, fetched)
	expectedSubject := strings.TrimSpace(input.ExpectedAccountSubject)
	if expectedSubject == "" {
		s.mu.Lock()
		s.ensureLoaded(ctx)
		if s.present && s.current.AccountSubject != "" {
			expectedSubject = s.current.AccountSubject
		}
		s.mu.Unlock()
	}
	if expectedSubject != "" && subject != expectedSubject && !input.AllowAccountChange {
		return WebLoginResult{}, Errorf(ErrAccountChanged, "signed into a different account; confirmation on a device that manages settings is required")
	}

	next.GrantedScopes = slices.Clone(grant.GrantedScopes)
	next.AccountSubject = subject
	next.AccountLabel = label
	next.CreatedAt = s.registry.now().UTC()
	if err := s.store.saveContext(ctx, &next); err != nil {
		return WebLoginResult{}, err
	}
	s.registry.register(next.AccessToken, next.RefreshToken)
	s.mu.Lock()
	s.loaded = true
	s.loadErr = nil
	s.current = next
	s.present = true
	s.failed = false
	s.mu.Unlock()
	grant.AccountSubject = subject
	grant.AccountLabel = label
	return grant, nil
}

func (s *oauth2Strategy) extractAccountIdentity(ctx context.Context, fetched *oauth2.Token) (subject, label string) {
	idToken, _ := fetched.Extra("id_token").(string)
	if idToken != "" {
		subject, label = parseIDTokenClaims(idToken)
	}
	if subject == "" {
		if rawSub, ok := fetched.Extra("sub").(string); ok {
			subject = strings.TrimSpace(rawSub)
		}
	}
	if label == "" {
		if rawEmail, ok := fetched.Extra("email").(string); ok {
			label = strings.TrimSpace(rawEmail)
		}
	}
	if s.registry.accountResolver != nil && (subject == "" || label == "") {
		if resSub, resLabel, err := s.registry.accountResolver(ctx, s.spec.PluginID, fetched.AccessToken, idToken); err == nil {
			if subject == "" {
				subject = strings.TrimSpace(resSub)
			}
			if label == "" {
				label = strings.TrimSpace(resLabel)
			}
		}
	}
	return subject, label
}

func parseIDTokenClaims(jwt string) (subject, label string) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return "", ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims struct {
		Sub               string `json:"sub"`
		Email             string `json:"email"`
		PreferredUsername string `json:"preferred_username"`
		Name              string `json:"name"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", ""
	}
	subject = strings.TrimSpace(claims.Sub)
	label = strings.TrimSpace(claims.Email)
	if label == "" {
		label = strings.TrimSpace(claims.PreferredUsername)
	}
	if label == "" {
		label = strings.TrimSpace(claims.Name)
	}
	return subject, label
}
