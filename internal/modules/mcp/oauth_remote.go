package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"golang.org/x/oauth2"
)

const (
	ClientMethodStatic = "static"
	ClientMethodCIMD   = "cimd"
	ClientMethodDCR    = "dcr"

	WebOAuthModeCallback = "callback"
	WebOAuthModePaste    = "paste"

	maxPendingMCPOAuthStates = 32
	mcpOAuthStateTTL         = 10 * time.Minute
	mcpExpiredStateRetention = time.Hour
	maxExpiredMCPStates      = 256
	maxPastedMCPOAuthBytes   = 8 << 10
	probeMaxResponseBytes    = 1 << 20
	probeDefaultTimeout      = 10 * time.Second
)

type ClientMetadataDoc struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

func BuildClientMetadataDocument(publicBaseURL string) ClientMetadataDoc {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	clientID := base + "/v1/app/oauth/client-metadata.json"
	redirectURIs := []string{"http://127.0.0.1/callback"}
	if base != "" {
		redirectURIs = append([]string{base + "/v1/app/apps/oauth/callback"}, redirectURIs...)
	}
	return ClientMetadataDoc{
		ClientID:                clientID,
		ClientName:              "Aura",
		ClientURI:               base,
		RedirectURIs:            redirectURIs,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	}
}

type DiscoveredOAuthMetadata struct {
	Resource              string   `json:"resource"`
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	RevocationEndpoint    string   `json:"revocation_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
}

type RemoteOAuthStartOptions struct {
	ServerName        string
	ServerURL         string
	StaticClientID    string
	StaticClientSec   string
	ClientMetadataURL string
	PublicCIMDURL     string
	CallbackURL       string
	Scopes            []string
}

type RemoteOAuthStartResult struct {
	AuthorizeURL string
	State        string
	RedirectURI  string
	Mode         string
	ExpiresAt    time.Time
	Issuer       string
	ClientMethod string
}

type RemoteOAuthCallbackInput struct {
	State         string
	Code          string
	Issuers       []string
	ProviderError bool
}

type RemoteOAuthCompleteResult struct {
	ServerName    string
	ServerURL     string
	Issuer        string
	GrantedScopes []string
}

type pendingMCPOAuth struct {
	serverName   string
	serverURL    string
	issuer       string
	tokenURL     string
	clientID     string
	clientSecret string
	verifier     string
	redirectURI  string
	state        string
	expiresAt    time.Time
}

type RemoteOAuthManager struct {
	httpClient *http.Client
	policy     EndpointPolicy
	vault      VaultStore
	now        func() time.Time

	mu      sync.Mutex
	pending map[string]pendingMCPOAuth
	expired map[string]time.Time
}

func NewRemoteOAuthManager(httpClient *http.Client, policy EndpointPolicy, vault VaultStore, now func() time.Time) (*RemoteOAuthManager, error) {
	if httpClient == nil {
		return nil, Errorf(ErrConfigInvalid, "http client must not be nil")
	}
	if policy == nil {
		return nil, Errorf(ErrConfigInvalid, "endpoint policy must not be nil")
	}
	if vault == nil {
		return nil, Errorf(ErrConfigInvalid, "vault store must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &RemoteOAuthManager{
		httpClient: httpClient,
		policy:     policy,
		vault:      vault,
		now:        now,
		pending:    make(map[string]pendingMCPOAuth),
		expired:    make(map[string]time.Time),
	}, nil
}

func validateDiscoveredOAuthURL(ctx context.Context, policy EndpointPolicy, serverURL, targetURL string) error {
	clean := strings.TrimSpace(targetURL)
	if clean == "" {
		return Errorf(ErrEgressDenied, "oauth endpoint url must not be empty")
	}
	parsed, err := url.Parse(clean)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return Errorf(ErrEgressDenied, "oauth endpoint url is not valid")
	}
	serverLoopback := egress.IsLoopbackBaseURL(serverURL)
	targetLoopback := egress.IsLoopbackBaseURL(clean)
	if targetLoopback && !serverLoopback {
		return Errorf(ErrEgressDenied, "remote mcp oauth endpoint must not target loopback")
	}
	if !targetLoopback && parsed.Scheme != "https" {
		return Errorf(ErrEgressDenied, "remote mcp oauth endpoint must use https")
	}
	if policy == nil {
		return Errorf(ErrEgressDenied, "endpoint policy is required")
	}
	if err := policy.ValidateEndpoint(ctx, clean); err != nil {
		return Wrap(ErrEgressDenied, err, "oauth endpoint rejected by egress policy")
	}
	return nil
}

func DiscoverRemoteOAuth(ctx context.Context, client *http.Client, policy EndpointPolicy, serverURL string) (*DiscoveredOAuthMetadata, error) {
	if ctx == nil || client == nil || policy == nil {
		return nil, Errorf(ErrConfigInvalid, "context, http client, and endpoint policy are required")
	}
	canonicalServer := strings.TrimSpace(serverURL)
	if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, canonicalServer); err != nil {
		return nil, err
	}
	base, err := url.Parse(canonicalServer)
	if err != nil {
		return nil, Errorf(ErrConfigInvalid, "server url is not valid")
	}
	origin := base.Scheme + "://" + base.Host
	prmCandidates := []string{
		strings.TrimSuffix(canonicalServer, "/") + "/.well-known/oauth-protected-resource",
		origin + "/.well-known/oauth-protected-resource",
	}
	var authServers []string
	resource := canonicalServer
	for _, candidate := range prmCandidates {
		if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, candidate); err != nil {
			continue
		}
		var prm protectedResourceMetadata
		if err := fetchJSON(ctx, client, candidate, &prm); err != nil {
			continue
		}
		if len(prm.AuthorizationServers) > 0 {
			authServers = prm.AuthorizationServers
			if strings.TrimSpace(prm.Resource) != "" {
				resource = strings.TrimSpace(prm.Resource)
			}
			break
		}
	}
	if len(authServers) == 0 {
		authServers = []string{origin}
	}

	type extendedASMetadata struct {
		Issuer                string   `json:"issuer"`
		AuthorizationEndpoint string   `json:"authorization_endpoint"`
		TokenEndpoint         string   `json:"token_endpoint"`
		RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
		RevocationEndpoint    string   `json:"revocation_endpoint,omitempty"`
		ScopesSupported       []string `json:"scopes_supported,omitempty"`
	}

	for _, rawIssuer := range authServers {
		issuerRoot := strings.TrimSuffix(strings.TrimSpace(rawIssuer), "/")
		if issuerRoot == "" {
			continue
		}
		if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, issuerRoot); err != nil {
			return nil, err
		}
		for _, metaURL := range []string{
			issuerRoot + "/.well-known/oauth-authorization-server",
			issuerRoot + "/.well-known/openid-configuration",
		} {
			if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, metaURL); err != nil {
				return nil, err
			}
			var meta extendedASMetadata
			if err := fetchJSON(ctx, client, metaURL, &meta); err != nil {
				continue
			}
			if strings.TrimSpace(meta.AuthorizationEndpoint) == "" || strings.TrimSpace(meta.TokenEndpoint) == "" {
				continue
			}
			if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, meta.AuthorizationEndpoint); err != nil {
				return nil, err
			}
			if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, meta.TokenEndpoint); err != nil {
				return nil, err
			}
			if strings.TrimSpace(meta.RegistrationEndpoint) != "" {
				if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, meta.RegistrationEndpoint); err != nil {
					return nil, err
				}
			}
			if strings.TrimSpace(meta.RevocationEndpoint) != "" {
				if err := validateDiscoveredOAuthURL(ctx, policy, canonicalServer, meta.RevocationEndpoint); err != nil {
					return nil, err
				}
			}
			issuer := strings.TrimSpace(meta.Issuer)
			if issuer == "" {
				issuer = issuerRoot
			}
			return &DiscoveredOAuthMetadata{
				Resource:              resource,
				Issuer:                issuer,
				AuthorizationEndpoint: strings.TrimSpace(meta.AuthorizationEndpoint),
				TokenEndpoint:         strings.TrimSpace(meta.TokenEndpoint),
				RegistrationEndpoint:  strings.TrimSpace(meta.RegistrationEndpoint),
				RevocationEndpoint:    strings.TrimSpace(meta.RevocationEndpoint),
				ScopesSupported:       slices.Clone(meta.ScopesSupported),
			}, nil
		}
	}
	return nil, Errorf(ErrAuthRequired, "oauth authorization server metadata could not be discovered")
}

func (m *RemoteOAuthManager) Begin(ctx context.Context, opts *RemoteOAuthStartOptions) (RemoteOAuthStartResult, error) {
	if ctx == nil || opts == nil || strings.TrimSpace(opts.ServerName) == "" || strings.TrimSpace(opts.ServerURL) == "" {
		return RemoteOAuthStartResult{}, Errorf(ErrConfigInvalid, "server name and url are required")
	}
	meta, err := DiscoverRemoteOAuth(ctx, m.httpClient, m.policy, opts.ServerURL)
	if err != nil {
		return RemoteOAuthStartResult{}, err
	}
	store, err := NewVaultTokenStore(opts.ServerName, m.vault, "")
	if err != nil {
		return RemoteOAuthStartResult{}, err
	}
	normalizedServerURL := strings.TrimRight(strings.TrimSpace(opts.ServerURL), "/")
	if existingTok, found, loadErr := store.LoadContext(ctx); loadErr == nil && found {
		if (existingTok.Issuer != "" && existingTok.Issuer != meta.Issuer) ||
			(existingTok.ServerURL != "" && strings.TrimRight(strings.TrimSpace(existingTok.ServerURL), "/") != normalizedServerURL) {
			return RemoteOAuthStartResult{}, Errorf(ErrIssuerChanged, "oauth issuer or server binding changed for server %q", opts.ServerName)
		}
	}
	if existingClient, found, loadErr := store.LoadClient(ctx); loadErr == nil && found {
		if (existingClient.Issuer != "" && existingClient.Issuer != meta.Issuer) ||
			(existingClient.ServerURL != "" && strings.TrimRight(strings.TrimSpace(existingClient.ServerURL), "/") != normalizedServerURL) {
			return RemoteOAuthStartResult{}, Errorf(ErrIssuerChanged, "oauth issuer or server binding changed for server %q", opts.ServerName)
		}
	}

	redirectURI := "http://127.0.0.1/callback"
	mode := WebOAuthModePaste
	if cb := strings.TrimSpace(opts.CallbackURL); cb != "" {
		if err := validRedirectURL(cb); err != nil {
			return RemoteOAuthStartResult{}, err
		}
		redirectURI = cb
		mode = WebOAuthModeCallback
	}

	clientID, clientSecret, method, err := m.resolveClient(ctx, opts, meta, store, redirectURI)
	if err != nil {
		return RemoteOAuthStartResult{}, err
	}

	stateBytes := make([]byte, 32)
	if _, err := rand.Read(stateBytes); err != nil {
		return RemoteOAuthStartResult{}, Errorf(ErrServerUnavailable, "oauth state generation failed")
	}
	state := base64.RawURLEncoding.EncodeToString(stateBytes)
	verifier := oauth2.GenerateVerifier()
	expiresAt := m.now().UTC().Add(mcpOAuthStateTTL)

	if err := m.storePending(&pendingMCPOAuth{
		serverName:   opts.ServerName,
		serverURL:    strings.TrimSpace(opts.ServerURL),
		issuer:       meta.Issuer,
		tokenURL:     meta.TokenEndpoint,
		clientID:     clientID,
		clientSecret: clientSecret,
		verifier:     verifier,
		redirectURI:  redirectURI,
		state:        state,
		expiresAt:    expiresAt,
	}); err != nil {
		return RemoteOAuthStartResult{}, err
	}

	cfg := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  meta.AuthorizationEndpoint,
			TokenURL: meta.TokenEndpoint,
		},
		RedirectURL: redirectURI,
		Scopes:      slices.Clone(opts.Scopes),
	}
	authURL := cfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("resource", strings.TrimSpace(opts.ServerURL)),
	)
	return RemoteOAuthStartResult{
		AuthorizeURL: authURL,
		State:        state,
		RedirectURI:  redirectURI,
		Mode:         mode,
		ExpiresAt:    expiresAt,
		Issuer:       meta.Issuer,
		ClientMethod: method,
	}, nil
}

func (m *RemoteOAuthManager) resolveClient(ctx context.Context, opts *RemoteOAuthStartOptions, meta *DiscoveredOAuthMetadata, store *VaultTokenStore, redirectURI string) (clientID, clientSecret, method string, err error) {
	if id := strings.TrimSpace(opts.StaticClientID); id != "" {
		return id, strings.TrimSpace(opts.StaticClientSec), ClientMethodStatic, nil
	}
	if cimd := strings.TrimSpace(opts.ClientMetadataURL); cimd != "" {
		if err := validCIMDURL(cimd, opts.ServerURL); err != nil {
			return "", "", "", err
		}
		return cimd, "", ClientMethodCIMD, nil
	}
	if pubCIMD := strings.TrimSpace(opts.PublicCIMDURL); pubCIMD != "" {
		if parsed, parseErr := url.Parse(pubCIMD); parseErr == nil && parsed.Scheme == "https" && parsed.Host != "" {
			return pubCIMD, "", ClientMethodCIMD, nil
		}
	}
	if existing, found, loadErr := store.LoadClient(ctx); loadErr == nil && found && existing.ClientID != "" && existing.ServerURL == strings.TrimSpace(opts.ServerURL) && existing.Issuer == meta.Issuer {
		return existing.ClientID, existing.ClientSecret, ClientMethodDCR, nil
	}
	if meta.RegistrationEndpoint == "" {
		return "", "", "", Errorf(ErrAuthRequired, "oauth client id, client metadata url, or dynamic registration endpoint is required")
	}
	reg, err := m.registerDynamicClient(ctx, meta.RegistrationEndpoint, redirectURI)
	if err != nil {
		return "", "", "", err
	}
	reg.ServerURL = strings.TrimSpace(opts.ServerURL)
	reg.Issuer = meta.Issuer
	reg.RegistrationEndpoint = meta.RegistrationEndpoint
	reg.RedirectURI = redirectURI
	reg.RegisteredAt = m.now().UTC()
	if err := store.StoreClient(ctx, &reg); err != nil {
		return "", "", "", err
	}
	return reg.ClientID, reg.ClientSecret, ClientMethodDCR, nil
}

func validCIMDURL(rawCIMD, serverURL string) error {
	parsed, err := url.Parse(rawCIMD)
	if err != nil || parsed.Host == "" || parsed.Path == "" || parsed.Path == "/" || parsed.User != nil || parsed.Fragment != "" {
		return Errorf(ErrConfigInvalid, "client_metadata_url must be a valid URL with a path")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && egress.IsLoopbackBaseURL(rawCIMD) && egress.IsLoopbackBaseURL(serverURL) {
		return nil
	}
	return Errorf(ErrConfigInvalid, "client_metadata_url must use https (or loopback http for loopback servers)")
}

func (m *RemoteOAuthManager) registerDynamicClient(ctx context.Context, regEndpoint, redirectURI string) (DynamicClientRecord, error) {
	payload, err := json.Marshal(map[string]any{
		"client_name":                "Aura",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	if err != nil {
		return DynamicClientRecord{}, Errorf(ErrServerUnavailable, "dynamic client registration request encoding failed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, regEndpoint, bytes.NewReader(payload))
	if err != nil {
		return DynamicClientRecord{}, Errorf(ErrConfigInvalid, "dynamic client registration endpoint is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return DynamicClientRecord{}, Errorf(ErrServerUnavailable, "dynamic client registration failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return DynamicClientRecord{}, Errorf(ErrAuthRequired, "dynamic client registration was rejected")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, metadataDocumentLimit+1))
	if err != nil || int64(len(body)) > metadataDocumentLimit {
		return DynamicClientRecord{}, Errorf(ErrMessageTooLarge, "dynamic client registration response is invalid")
	}
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret,omitempty"`
	}
	if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.ClientID) == "" {
		return DynamicClientRecord{}, Errorf(ErrResultInvalid, "dynamic client registration returned no client_id")
	}
	return DynamicClientRecord{
		ClientID:     strings.TrimSpace(out.ClientID),
		ClientSecret: strings.TrimSpace(out.ClientSecret),
	}, nil
}

func (m *RemoteOAuthManager) LookupPendingServer(state string) (serverName string, found bool) {
	clean := strings.TrimSpace(state)
	if clean == "" {
		return "", false
	}
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	for key := range m.pending {
		item := m.pending[key]
		if len(item.state) == len(clean) && subtle.ConstantTimeCompare([]byte(item.state), []byte(clean)) == 1 {
			return item.serverName, true
		}
	}
	return "", false
}

func (m *RemoteOAuthManager) CompleteCallback(ctx context.Context, serverName string, input RemoteOAuthCallbackInput) (RemoteOAuthCompleteResult, error) {
	if ctx == nil || strings.TrimSpace(serverName) == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrConfigInvalid, "context and server name are required")
	}
	state := strings.TrimSpace(input.State)
	if state == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "sign-in state is missing")
	}
	pending, ok, expired := m.consumePending(serverName, state)
	if !ok {
		if expired {
			return RemoteOAuthCompleteResult{}, Errorf(ErrStateExpired, "sign-in took too long; please start again")
		}
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "sign-in state is invalid or already used")
	}
	return m.finishExchange(ctx, &pending, input)
}

func (m *RemoteOAuthManager) CompletePaste(ctx context.Context, serverName, state, rawCallbackURL string) (RemoteOAuthCompleteResult, error) {
	if ctx == nil || strings.TrimSpace(serverName) == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrConfigInvalid, "context and server name are required")
	}
	state = strings.TrimSpace(state)
	rawCallbackURL = strings.TrimSpace(rawCallbackURL)
	if state == "" || rawCallbackURL == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "state and callback url are required")
	}
	if len(rawCallbackURL) > maxPastedMCPOAuthBytes {
		return RemoteOAuthCompleteResult{}, Errorf(ErrConfigInvalid, "pasted callback url exceeds size limit")
	}
	pending, ok, expired := m.peekPending(serverName, state)
	if !ok {
		if expired {
			return RemoteOAuthCompleteResult{}, Errorf(ErrStateExpired, "sign-in took too long; please start again")
		}
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "sign-in state is invalid or already used")
	}
	expected, err := url.Parse(pending.redirectURI)
	if err != nil {
		return RemoteOAuthCompleteResult{}, Errorf(ErrConfigInvalid, "pending redirect uri is not valid")
	}
	pasted, err := url.Parse(rawCallbackURL)
	if err != nil || !strings.EqualFold(pasted.Scheme, expected.Scheme) || !strings.EqualFold(pasted.Host, expected.Host) || pasted.Path != expected.Path {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "pasted address does not match the expected sign-in redirect")
	}
	q := pasted.Query()
	cbState := strings.TrimSpace(q.Get("state"))
	if cbState == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "pasted address is missing its state")
	}
	if len(cbState) != len(state) || subtle.ConstantTimeCompare([]byte(cbState), []byte(state)) != 1 {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "pasted address does not match this sign-in")
	}
	if q.Get("error") == "" && strings.TrimSpace(q.Get("code")) == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "pasted address is missing the sign-in code")
	}
	consumed, ok, expired := m.consumePending(serverName, state)
	if !ok {
		if expired {
			return RemoteOAuthCompleteResult{}, Errorf(ErrStateExpired, "sign-in took too long; please start again")
		}
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "sign-in state is invalid or already used")
	}
	return m.finishExchange(ctx, &consumed, RemoteOAuthCallbackInput{
		State:         cbState,
		Code:          strings.TrimSpace(q.Get("code")),
		Issuers:       slices.Clone(q["iss"]),
		ProviderError: q.Get("error") != "",
	})
}

func (m *RemoteOAuthManager) finishExchange(ctx context.Context, pending *pendingMCPOAuth, input RemoteOAuthCallbackInput) (RemoteOAuthCompleteResult, error) {
	if len(input.Issuers) > 0 && (len(input.Issuers) != 1 || input.Issuers[0] != pending.issuer) {
		return RemoteOAuthCompleteResult{}, Errorf(ErrIssuerChanged, "oauth issuer does not match the discovered issuer")
	}
	if input.ProviderError {
		return RemoteOAuthCompleteResult{}, Errorf(ErrAuthRequired, "authorization server reported an error")
	}
	if strings.TrimSpace(input.Code) == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrStateInvalid, "callback carries no authorization code")
	}
	cfg := &oauth2.Config{
		ClientID:     pending.clientID,
		ClientSecret: pending.clientSecret,
		Endpoint: oauth2.Endpoint{
			TokenURL: pending.tokenURL,
		},
		RedirectURL: pending.redirectURI,
	}
	tokCtx := context.WithValue(ctx, oauth2.HTTPClient, m.httpClient)
	tok, err := cfg.Exchange(
		tokCtx,
		input.Code,
		oauth2.VerifierOption(pending.verifier),
		oauth2.SetAuthURLParam("resource", pending.serverURL),
	)
	if err != nil || tok == nil || strings.TrimSpace(tok.AccessToken) == "" {
		return RemoteOAuthCompleteResult{}, Errorf(ErrAuthRequired, "authorization code exchange failed")
	}
	var grantedScopes []string
	if rawScope, ok := tok.Extra("scope").(string); ok {
		grantedScopes = strings.Fields(rawScope)
	}
	store, err := NewVaultTokenStore(pending.serverName, m.vault, "")
	if err != nil {
		return RemoteOAuthCompleteResult{}, err
	}
	if err := store.StoreContext(ctx, &TokenRecord{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
		Expiry:       tok.Expiry,
		ServerURL:    pending.serverURL,
		Issuer:       pending.issuer,
		Scopes:       grantedScopes,
	}); err != nil {
		return RemoteOAuthCompleteResult{}, err
	}
	return RemoteOAuthCompleteResult{
		ServerName:    pending.serverName,
		ServerURL:     pending.serverURL,
		Issuer:        pending.issuer,
		GrantedScopes: grantedScopes,
	}, nil
}

func mcpStateHash(serverName, state string) string {
	sum := sha256.Sum256([]byte(serverName + "\x00" + state))
	return hex.EncodeToString(sum[:])
}

func (m *RemoteOAuthManager) sweepLocked(now time.Time) {
	if m.expired == nil {
		m.expired = make(map[string]time.Time)
	}
	for k := range m.pending {
		item := m.pending[k]
		if !now.Before(item.expiresAt) {
			delete(m.pending, k)
			if len(m.expired) < maxExpiredMCPStates {
				m.expired[mcpStateHash(item.serverName, item.state)] = now.Add(mcpExpiredStateRetention)
			}
		}
	}
	for h, until := range m.expired {
		if !now.Before(until) {
			delete(m.expired, h)
		}
	}
}

func (m *RemoteOAuthManager) storePending(item *pendingMCPOAuth) error {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	if len(m.pending) >= maxPendingMCPOAuthStates {
		return Errorf(ErrRateLimited, "too many pending sign-ins; try again shortly")
	}
	m.pending[item.state] = *item
	return nil
}

func (m *RemoteOAuthManager) peekPending(serverName, state string) (pendingMCPOAuth, bool, bool) {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	for key := range m.pending {
		item := m.pending[key]
		same := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if same && item.serverName == serverName {
			return item, true, false
		}
	}
	if _, exp := m.expired[mcpStateHash(serverName, state)]; exp {
		return pendingMCPOAuth{}, false, true
	}
	return pendingMCPOAuth{}, false, false
}

func (m *RemoteOAuthManager) consumePending(serverName, state string) (pendingMCPOAuth, bool, bool) {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	for key := range m.pending {
		item := m.pending[key]
		same := len(item.state) == len(state) && subtle.ConstantTimeCompare([]byte(item.state), []byte(state)) == 1
		if same && item.serverName == serverName {
			delete(m.pending, key)
			return item, true, false
		}
	}
	if _, exp := m.expired[mcpStateHash(serverName, state)]; exp {
		return pendingMCPOAuth{}, false, true
	}
	return pendingMCPOAuth{}, false, false
}

type ProbedFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
}

type RemoteProbeResult struct {
	Reachable       bool                     `json:"reachable"`
	AuthKind        string                   `json:"auth_kind"`
	Functions       []ProbedFunction         `json:"functions"`
	OAuthDiscovered *DiscoveredOAuthMetadata `json:"oauth_discovered,omitempty"`
}

func ProbeRemoteServer(ctx context.Context, httpClient *http.Client, policy EndpointPolicy, rawURL string, headers map[string]string) (RemoteProbeResult, error) {
	if ctx == nil || httpClient == nil || policy == nil {
		return RemoteProbeResult{}, Errorf(ErrConfigInvalid, "context, http client, and endpoint policy are required")
	}
	cleanURL := strings.TrimSpace(rawURL)
	if err := policy.ValidateEndpoint(ctx, cleanURL); err != nil {
		return RemoteProbeResult{}, Wrap(ErrEgressDenied, err, "url rejected by egress policy")
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeDefaultTimeout)
	defer cancel()

	baseTransport := httpClient.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	capped := &http.Client{
		Transport: &cappedTransport{next: baseTransport, limit: probeMaxResponseBytes},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, cleanURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"aura","version":"1.0.0"}}}`))
	if err != nil {
		return RemoteProbeResult{}, Errorf(ErrConfigInvalid, "url is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := capped.Do(req)
	if err != nil {
		return RemoteProbeResult{}, Errorf(ErrServerUnavailable, "remote app did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, probeMaxResponseBytes))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if meta, dErr := DiscoverRemoteOAuth(probeCtx, capped, policy, cleanURL); dErr == nil && meta != nil {
			return RemoteProbeResult{
				Reachable:       true,
				AuthKind:        "oauth2",
				Functions:       []ProbedFunction{},
				OAuthDiscovered: meta,
			}, nil
		}
		return RemoteProbeResult{
			Reachable: true,
			AuthKind:  "static_secret",
			Functions: []ProbedFunction{},
		}, nil
	}
	if resp.StatusCode >= 500 {
		return RemoteProbeResult{}, Errorf(ErrServerUnavailable, "remote app returned a server error")
	}

	cfg := &ServerConfig{
		Name:           "probe",
		Transport:      TransportStreamableHTTP,
		URL:            cleanURL,
		StartupTimeout: DefaultStartupTimeout,
		RequestTimeout: DefaultRequestTimeout,
		MaxMessageSize: probeMaxResponseBytes,
	}
	client, err := NewClient(cfg, nil, WithHTTPClient(capped), WithEndpointPolicy(policy))
	if err != nil {
		return RemoteProbeResult{Reachable: true, AuthKind: "none", Functions: []ProbedFunction{}}, nil
	}
	defer func() { _ = client.Close(context.WithoutCancel(ctx)) }()
	discovered, err := client.DiscoverTools(probeCtx)
	if err != nil {
		return RemoteProbeResult{Reachable: true, AuthKind: "none", Functions: []ProbedFunction{}}, nil
	}
	fns := make([]ProbedFunction, 0, len(discovered))
	for i := range discovered {
		fns = append(fns, ProbedFunction{
			Name:        discovered[i].Name,
			Description: discovered[i].Description,
		})
	}
	return RemoteProbeResult{
		Reachable: true,
		AuthKind:  "none",
		Functions: fns,
	}, nil
}
