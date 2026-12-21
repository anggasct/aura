package delegation

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	GrantTypeRFC8693       = "urn:ietf:params:oauth:grant-type:token-exchange"
	URNTypeAccess          = "urn:ietf:params:oauth:token-type:access_token"
	URNTypeRefresh         = "urn:ietf:params:oauth:token-type:refresh_token"
	ClientAssertionTypeJWT = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

	ClientAuthPrivateKeyJWT = "private_key_jwt"
	ClientAuthMTLS          = "mtls"
	ClientAuthClientSecret  = "client_secret"

	maxExchangeResponseBytes = 64 * 1024
)

type ConnectorConfig struct {
	Name                   string
	TokenEndpoint          string
	RevocationEndpoint     string
	ClientID               string
	AuthMethod             string
	ClientSecretVaultName  string
	SubjectTokenVaultName  string
	SubjectTokenType       string
	Resource               string
	Audience               string
	SupportsRFC8693        bool
	UpstreamProxyVaultName string
}

type BrokerOptions struct {
	Config     Config
	Vault      *secret.Vault
	Signer     *Signer
	HaltGate   ConstitutionGate
	Connectors map[string]ConnectorConfig
	HTTPClient *http.Client
	Resolver   egress.Resolver
	Clock      func() time.Time
	Logger     *slog.Logger
}

type ExchangeRequest struct {
	OwnerID             string
	GrantID             string
	Connector           string
	Scopes              []string
	OverrideEndpointURL string
}

type ExchangeResult struct {
	ProxyHandleID   string    `json:"proxy_handle_id"`
	Connector       string    `json:"connector"`
	AttenuationMode string    `json:"attenuation_mode"`
	Scopes          []string  `json:"scopes"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type proxyTokenEntry struct {
	grantID            string
	connector          string
	accessToken        string
	revocationEndpoint string
	resourceOrigin     string
	clientID           string
	authMethod         string
	clientSecretName   string
	attenuationMode    string
	expiresAt          time.Time
}

type TokenExchangeBroker struct {
	cfg        Config
	vault      *secret.Vault
	signer     *Signer
	haltGate   ConstitutionGate
	connectors map[string]ConnectorConfig
	client     *http.Client
	resolver   egress.Resolver
	clock      func() time.Time
	logger     *slog.Logger

	mu            sync.Mutex
	proxyTokens   map[string]proxyTokenEntry
	grantTokens   map[string][]string
	activeCancels map[string]map[string]context.CancelFunc
}

func NewTokenExchangeBroker(opts *BrokerOptions) (*TokenExchangeBroker, error) {
	if opts == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "broker options must not be nil")
	}
	if opts.Vault == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "secret vault must not be nil")
	}
	cfg := opts.Config
	if cfg == (Config{}) {
		cfg = Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid delegation config", err)
	}
	clockFn := opts.Clock
	if clockFn == nil {
		clockFn = func() time.Time { return time.Now().UTC() }
	}
	signer := opts.Signer
	if signer == nil {
		var err error
		signer, err = NewSigner(cfg.SigningKeyAlg, clockFn())
		if err != nil {
			return nil, err
		}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	baseClient := opts.HTTPClient
	if baseClient == nil {
		baseClient = egress.NewAPIClient(opts.Resolver)
	}
	clientCopy := *baseClient
	clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errorf(ErrorCodeEgressDenied, "redirects are disabled for token exchange")
	}

	pinned := make(map[string]ConnectorConfig, len(opts.Connectors))
	for name := range opts.Connectors {
		c := opts.Connectors[name]
		c.Name = cmp.Or(strings.TrimSpace(c.Name), strings.TrimSpace(name))
		c.AuthMethod = cmp.Or(strings.TrimSpace(c.AuthMethod), ClientAuthPrivateKeyJWT)
		pinned[name] = c
	}

	return &TokenExchangeBroker{
		cfg:           cfg,
		vault:         opts.Vault,
		signer:        signer,
		haltGate:      opts.HaltGate,
		connectors:    pinned,
		client:        &clientCopy,
		resolver:      opts.Resolver,
		clock:         clockFn,
		logger:        logger,
		proxyTokens:   make(map[string]proxyTokenEntry),
		grantTokens:   make(map[string][]string),
		activeCancels: make(map[string]map[string]context.CancelFunc),
	}, nil
}

func (b *TokenExchangeBroker) validatePinnedEndpoint(ctx context.Context, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errorf(ErrorCodeEgressDenied, "pinned endpoint URL is empty")
	}
	if err := egress.ValidateBaseURL(raw); err != nil {
		return wrapError(ErrorCodeEgressDenied, "endpoint failed base URL validation", err)
	}
	if _, err := egress.Validate(ctx, raw, b.resolver); err != nil {
		return wrapError(ErrorCodeEgressDenied, "endpoint failed egress SSRF validation", err)
	}
	return nil
}

func (b *TokenExchangeBroker) Exchange(ctx context.Context, req *ExchangeRequest) (ExchangeResult, error) {
	if b == nil {
		return ExchangeResult{}, errorf(ErrorCodeInvalidArgument, "broker must not be nil")
	}
	if req == nil {
		return ExchangeResult{}, errorf(ErrorCodeInvalidArgument, "exchange request must not be nil")
	}
	if strings.TrimSpace(req.OverrideEndpointURL) != "" {
		return ExchangeResult{}, errorf(ErrorCodeEgressDenied, "caller-supplied token endpoint URLs are forbidden")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	grantID := strings.TrimSpace(req.GrantID)
	connName := strings.TrimSpace(req.Connector)
	if ownerID == "" || grantID == "" || connName == "" {
		return ExchangeResult{}, errorf(ErrorCodeInvalidArgument, "owner_id, grant_id, and connector are required")
	}
	if b.haltGate != nil {
		halted, err := b.haltGate.IsHalted(ctx, ownerID)
		if err != nil {
			return ExchangeResult{}, wrapError(ErrorCodeHalted, "constitution halt check failed", err)
		}
		if halted {
			return ExchangeResult{}, errorf(ErrorCodeHalted, "token exchange blocked: owner constitution halt is active")
		}
	}
	conn, ok := b.connectors[connName]
	if !ok {
		return ExchangeResult{}, errorf(ErrorCodeEgressDenied, "connector %q is not pinned in host config", connName)
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		return ExchangeResult{}, err
	}
	now := b.clock().UTC()
	maxUpstreamTTL := time.Duration(b.cfg.UpstreamMaxTTL)

	if !conn.SupportsRFC8693 {
		vaultKey := cmp.Or(conn.UpstreamProxyVaultName, conn.SubjectTokenVaultName)
		upstreamSecret := b.vault.Raw(vaultKey)
		if upstreamSecret == "" {
			return ExchangeResult{}, errorf(ErrorCodeExchangeFailed, "proxy credential unavailable in vault for connector %q", connName)
		}
		exp := now.Add(maxUpstreamTTL)
		handleID := b.storeProxyToken(&proxyTokenEntry{
			grantID:         grantID,
			connector:       connName,
			accessToken:     upstreamSecret,
			resourceOrigin:  cmp.Or(conn.Audience, conn.Resource),
			attenuationMode: AttenuationModeProxy,
			expiresAt:       exp,
		})
		return ExchangeResult{
			ProxyHandleID:   handleID,
			Connector:       connName,
			AttenuationMode: AttenuationModeProxy,
			Scopes:          scopes,
			ExpiresAt:       exp,
		}, nil
	}

	if err := b.validatePinnedEndpoint(ctx, conn.TokenEndpoint); err != nil {
		return ExchangeResult{}, err
	}
	if conn.RevocationEndpoint != "" {
		if err := b.validatePinnedEndpoint(ctx, conn.RevocationEndpoint); err != nil {
			return ExchangeResult{}, err
		}
	}

	subjectToken := b.vault.Raw(conn.SubjectTokenVaultName)
	if subjectToken == "" {
		return ExchangeResult{}, errorf(ErrorCodeExchangeFailed, "subject token unavailable in vault")
	}

	form := url.Values{}
	form.Set("grant_type", GrantTypeRFC8693)
	form.Set("subject_token", subjectToken)
	form.Set("subject_token_type", cmp.Or(conn.SubjectTokenType, URNTypeRefresh))
	form.Set("requested_token_type", URNTypeAccess)
	form.Set("scope", strings.Join(scopes, " "))
	if conn.Resource != "" {
		form.Set("resource", conn.Resource)
	}
	if conn.Audience != "" {
		form.Set("audience", conn.Audience)
	}

	if err := b.applyClientAuth(&form, &conn, conn.TokenEndpoint, now); err != nil {
		return ExchangeResult{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, conn.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return ExchangeResult{}, wrapError(ErrorCodeExchangeFailed, "cannot build token exchange request", err)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := b.client.Do(httpReq)
	if err != nil {
		return ExchangeResult{}, wrapError(ErrorCodeExchangeFailed, "token exchange request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxExchangeResponseBytes+1))
	if err != nil {
		return ExchangeResult{}, wrapError(ErrorCodeExchangeFailed, "cannot read token exchange response", err)
	}
	if int64(len(body)) > maxExchangeResponseBytes {
		return ExchangeResult{}, errorf(ErrorCodeExchangeFailed, "token exchange response exceeded size limit")
	}
	if resp.StatusCode != http.StatusOK {
		return ExchangeResult{}, errorf(ErrorCodeExchangeFailed, "token exchange rejected with status %d", resp.StatusCode)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || strings.TrimSpace(parsed.AccessToken) == "" {
		return ExchangeResult{}, errorf(ErrorCodeExchangeFailed, "invalid token exchange response payload")
	}

	ttl := maxUpstreamTTL
	maxSeconds := int64(ttl / time.Second)
	if parsed.ExpiresIn > 0 && parsed.ExpiresIn < maxSeconds {
		ttl = time.Duration(parsed.ExpiresIn) * time.Second
	}
	exp := now.Add(ttl)

	handleID := b.storeProxyToken(&proxyTokenEntry{
		grantID:            grantID,
		connector:          connName,
		accessToken:        parsed.AccessToken,
		revocationEndpoint: conn.RevocationEndpoint,
		resourceOrigin:     cmp.Or(conn.Audience, conn.Resource),
		clientID:           conn.ClientID,
		authMethod:         conn.AuthMethod,
		clientSecretName:   conn.ClientSecretVaultName,
		attenuationMode:    AttenuationMode8693,
		expiresAt:          exp,
	})
	return ExchangeResult{
		ProxyHandleID:   handleID,
		Connector:       connName,
		AttenuationMode: AttenuationMode8693,
		Scopes:          scopes,
		ExpiresAt:       exp,
	}, nil
}

func (b *TokenExchangeBroker) applyClientAuth(form *url.Values, conn *ConnectorConfig, endpoint string, now time.Time) error {
	switch conn.AuthMethod {
	case ClientAuthPrivateKeyJWT, "":
		assertion, err := b.buildClientAssertion(conn.ClientID, endpoint, now)
		if err != nil {
			return err
		}
		form.Set("client_id", conn.ClientID)
		form.Set("client_assertion_type", ClientAssertionTypeJWT)
		form.Set("client_assertion", assertion)
		return nil
	case ClientAuthClientSecret:
		secretVal := b.vault.Raw(conn.ClientSecretVaultName)
		if secretVal == "" {
			return errorf(ErrorCodeExchangeFailed, "client secret unavailable in vault")
		}
		form.Set("client_id", conn.ClientID)
		form.Set("client_secret", secretVal)
		return nil
	case ClientAuthMTLS:
		form.Set("client_id", conn.ClientID)
		return nil
	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported client auth method %q", conn.AuthMethod)
	}
}

func (b *TokenExchangeBroker) buildClientAssertion(clientID, audience string, now time.Time) (string, error) {
	if strings.TrimSpace(clientID) == "" {
		return "", errorf(ErrorCodeInvalidArgument, "client_id is required for private_key_jwt")
	}
	keyID, alg, _ := b.signer.ActiveKey()
	hdrBytes, err := json.Marshal(map[string]string{"alg": alg, "kid": keyID, "typ": "JWT"})
	if err != nil {
		return "", wrapError(ErrorCodeExchangeFailed, "cannot encode client assertion header", err)
	}
	claimsBytes, err := json.Marshal(map[string]any{
		"iss": clientID,
		"sub": clientID,
		"aud": audience,
		"jti": newRandomID("ca"),
		"iat": now.Unix(),
		"exp": now.Add(time.Minute).Unix(),
	})
	if err != nil {
		return "", wrapError(ErrorCodeExchangeFailed, "cannot encode client assertion claims", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	sig, _, _, _, err := b.signer.Sign([]byte(signingInput))
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (b *TokenExchangeBroker) sweepExpiredLocked(now time.Time) {
	for hid := range b.proxyTokens {
		if !b.proxyTokens[hid].expiresAt.After(now) {
			delete(b.proxyTokens, hid)
		}
	}
	for gid, handles := range b.grantTokens {
		kept := handles[:0]
		for _, hid := range handles {
			if _, ok := b.proxyTokens[hid]; ok {
				kept = append(kept, hid)
			}
		}
		if len(kept) == 0 {
			delete(b.grantTokens, gid)
		} else {
			b.grantTokens[gid] = kept
		}
	}
}

func (b *TokenExchangeBroker) storeProxyToken(entry *proxyTokenEntry) string {
	handleID := newRandomID("pxh")
	now := b.clock().UTC()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepExpiredLocked(now)
	b.proxyTokens[handleID] = *entry
	b.grantTokens[entry.grantID] = append(b.grantTokens[entry.grantID], handleID)
	return handleID
}

type proxyCancelBody struct {
	io.ReadCloser
	done    <-chan struct{}
	errFn   func() error
	cleanup func()
}

func (p *proxyCancelBody) Read(buf []byte) (int, error) {
	select {
	case <-p.done:
		return 0, p.errFn()
	default:
	}
	n, err := p.ReadCloser.Read(buf)
	select {
	case <-p.done:
		return 0, p.errFn()
	default:
		return n, err
	}
}

func (p *proxyCancelBody) Close() error {
	err := p.ReadCloser.Close()
	p.cleanup()
	return err
}

func (b *TokenExchangeBroker) ProxyDo(ctx context.Context, grantID, proxyHandleID string, outboundReq *http.Request) (*http.Response, error) {
	if b == nil || outboundReq == nil || outboundReq.URL == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "broker and outbound request must not be nil")
	}
	now := b.clock().UTC()
	b.mu.Lock()
	entry, ok := b.proxyTokens[proxyHandleID]
	if ok && !entry.expiresAt.After(now) {
		b.sweepExpiredLocked(now)
		b.mu.Unlock()
		return nil, errorf(ErrorCodeTokenExpired, "proxy token handle has expired")
	}
	b.mu.Unlock()
	if !ok || entry.grantID != grantID {
		return nil, errorf(ErrorCodeTokenRevoked, "proxy token handle is unavailable or revoked")
	}
	pinnedOrigin, err := url.Parse(entry.resourceOrigin)
	if err != nil || pinnedOrigin.Scheme != "https" || pinnedOrigin.Host == "" {
		return nil, errorf(ErrorCodeEgressDenied, "connector has no valid pinned resource origin")
	}
	if outboundReq.URL.Scheme != "https" || outboundReq.URL.Host != pinnedOrigin.Host {
		return nil, errorf(ErrorCodeEgressDenied, "outbound request host does not match pinned connector origin")
	}
	if err := b.validatePinnedEndpoint(ctx, entry.resourceOrigin); err != nil {
		return nil, err
	}

	reqCtx, cancel := context.WithCancel(ctx)
	reqID := newRandomID("req")
	now = b.clock().UTC()
	b.mu.Lock()
	current, stillValid := b.proxyTokens[proxyHandleID]
	if stillValid && !current.expiresAt.After(now) {
		b.sweepExpiredLocked(now)
		b.mu.Unlock()
		cancel()
		return nil, errorf(ErrorCodeTokenExpired, "proxy token handle has expired")
	}
	if !stillValid || current.grantID != grantID {
		b.mu.Unlock()
		cancel()
		return nil, errorf(ErrorCodeTokenRevoked, "proxy token handle is unavailable or revoked")
	}
	if b.activeCancels[grantID] == nil {
		b.activeCancels[grantID] = make(map[string]context.CancelFunc)
	}
	b.activeCancels[grantID][reqID] = cancel
	b.mu.Unlock()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			b.mu.Lock()
			if m := b.activeCancels[grantID]; m != nil {
				delete(m, reqID)
				if len(m) == 0 {
					delete(b.activeCancels, grantID)
				}
			}
			b.mu.Unlock()
		})
	}

	proxyReq, err := http.NewRequestWithContext(reqCtx, outboundReq.Method, entry.resourceOrigin, outboundReq.Body)
	if err != nil {
		cleanup()
		return nil, wrapError(ErrorCodeExchangeFailed, "cannot build outbound proxy request", err)
	}
	proxyReq.URL.Path = outboundReq.URL.Path
	proxyReq.URL.RawQuery = outboundReq.URL.RawQuery
	proxyReq.Header = outboundReq.Header.Clone()
	proxyReq.Header.Set("Authorization", "Bearer "+entry.accessToken)
	rt := b.client.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	resp, err := rt.RoundTrip(proxyReq)
	if err != nil || resp == nil || resp.Body == nil {
		cleanup()
		return resp, err
	}
	if ctxErr := reqCtx.Err(); ctxErr != nil {
		_ = resp.Body.Close()
		cleanup()
		return nil, wrapError(ErrorCodeTokenRevoked, "proxy request cancelled", ctxErr)
	}
	resp.Body = &proxyCancelBody{
		ReadCloser: resp.Body,
		done:       reqCtx.Done(),
		errFn:      reqCtx.Err,
		cleanup:    cleanup,
	}
	return resp, nil
}

func (b *TokenExchangeBroker) OnGrantsRevoked(ctx context.Context, grantIDs []string) error {
	if b == nil {
		return errorf(ErrorCodeInvalidArgument, "broker must not be nil")
	}
	if len(grantIDs) == 0 {
		return nil
	}
	var (
		cancels []context.CancelFunc
		entries []proxyTokenEntry
	)
	b.mu.Lock()
	for _, gid := range grantIDs {
		if m := b.activeCancels[gid]; m != nil {
			for _, fn := range m {
				cancels = append(cancels, fn)
			}
			delete(b.activeCancels, gid)
		}
		for _, hid := range b.grantTokens[gid] {
			if e, ok := b.proxyTokens[hid]; ok {
				entries = append(entries, e)
				delete(b.proxyTokens, hid)
			}
		}
		delete(b.grantTokens, gid)
	}
	b.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}

	timeout := time.Duration(b.cfg.RFC7009Timeout)
	if timeout <= 0 {
		timeout = DefaultRFC7009TO
	}
	var errs []error
	for i := range entries {
		entry := &entries[i]
		if entry.revocationEndpoint == "" || entry.attenuationMode != AttenuationMode8693 {
			continue
		}
		revCtx, cancel := context.WithTimeout(ctx, timeout)
		err := b.revokeRFC7009(revCtx, entry)
		cancel()
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *TokenExchangeBroker) revokeRFC7009(ctx context.Context, entry *proxyTokenEntry) error {
	if err := b.validatePinnedEndpoint(ctx, entry.revocationEndpoint); err != nil {
		return err
	}
	form := url.Values{}
	form.Set("token", entry.accessToken)
	form.Set("token_type_hint", "access_token")
	conn := ConnectorConfig{
		ClientID:              entry.clientID,
		AuthMethod:            entry.authMethod,
		ClientSecretVaultName: entry.clientSecretName,
	}
	if err := b.applyClientAuth(&form, &conn, entry.revocationEndpoint, b.clock().UTC()); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, entry.revocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return wrapError(ErrorCodeExchangeFailed, "cannot build rfc7009 revocation request", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.client.Do(req)
	if err != nil {
		return wrapError(ErrorCodeExchangeFailed, "rfc7009 revocation request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errorf(ErrorCodeExchangeFailed, "rfc7009 revocation returned status %d", resp.StatusCode)
	}
	return nil
}
