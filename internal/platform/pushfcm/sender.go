package pushfcm

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL     = "https://fcm.googleapis.com"
	DefaultOAuthURL    = "https://oauth2.googleapis.com/token"
	fcmScope           = "https://www.googleapis.com/auth/firebase.messaging"
	fcmRefreshBuffer   = 2 * time.Minute
	pushCallTimeout    = 10 * time.Second
	maxPushRespBytes   = 64 * 1024
	maxTTLSeconds      = 2419200
	pushRedirectErrMsg = "push transport redirects are forbidden"
)

type Priority string

const (
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
)

var errPushRedirectBlocked = errors.New(pushRedirectErrMsg)

type ServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func ParseServiceAccount(rawJSON []byte) (ServiceAccount, error) {
	var sa ServiceAccount
	if err := json.Unmarshal(rawJSON, &sa); err != nil {
		return ServiceAccount{}, errInvalidArg("invalid fcm service account json")
	}
	sa.ProjectID = strings.TrimSpace(sa.ProjectID)
	sa.ClientEmail = strings.TrimSpace(sa.ClientEmail)
	sa.PrivateKey = strings.TrimSpace(sa.PrivateKey)
	sa.TokenURI = strings.TrimSpace(sa.TokenURI)
	if sa.ClientEmail == "" || sa.PrivateKey == "" {
		return ServiceAccount{}, errInvalidArg("fcm service account missing client_email or private_key")
	}
	if _, err := parseRSAPrivateKey(sa.PrivateKey); err != nil {
		return ServiceAccount{}, err
	}
	return sa, nil
}

type SenderOptions struct {
	ProjectID          string
	ServiceAccountJSON func() (string, error)
	BaseURL            string
	TokenURI           string
	HTTPClient         *http.Client
	Clock              func() time.Time
}

type Message struct {
	Token       string
	Data        map[string]string
	Priority    Priority
	TTL         time.Duration
	CollapseKey string
}

type Sender struct {
	projectID          string
	serviceAccountJSON func() (string, error)
	baseURL            string
	tokenURIOverride   string
	client             *http.Client
	clock              func() time.Time

	mu          sync.Mutex
	refreshMu   sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

func NewSender(opts *SenderOptions) *Sender {
	if opts == nil {
		return &Sender{}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Sender{
		projectID:          strings.TrimSpace(opts.ProjectID),
		serviceAccountJSON: opts.ServiceAccountJSON,
		baseURL:            baseURL,
		tokenURIOverride:   strings.TrimSpace(opts.TokenURI),
		client:             hardenClient(opts.HTTPClient),
		clock:              clock,
	}
}

func (s *Sender) ProjectID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectID
}

func hardenClient(override *http.Client) *http.Client {
	if override != nil {
		cloned := *override
		cloned.Timeout = pushCallTimeout
		cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return errPushRedirectBlocked
		}
		return &cloned
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport: transport,
		Timeout:   pushCallTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errPushRedirectBlocked
		},
	}
}

func readCappedBody(r io.Reader) []byte {
	if r == nil {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(r, maxPushRespBytes))
	return raw
}

func jwtBase64URL(raw []byte) string {
	return base64.RawURLEncoding.EncodeToString(raw)
}

func parseRSAPrivateKey(rawPEM string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(rawPEM)))
	if block == nil {
		return nil, errInvalidArg("invalid fcm private key PEM")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errInvalidArg("fcm service account key must be RSA")
		}
		return rsaKey, nil
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, errInvalidArg("invalid fcm RSA private key")
	}
	return key, nil
}

func (s *Sender) oauthToken(ctx context.Context) (accessToken, projectID string, err error) {
	now := s.clock().UTC()
	s.mu.Lock()
	if s.accessToken != "" && s.projectID != "" && now.Add(fcmRefreshBuffer).Before(s.tokenExpiry) {
		tok := s.accessToken
		proj := s.projectID
		s.mu.Unlock()
		return tok, proj, nil
	}
	s.mu.Unlock()

	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	now = s.clock().UTC()
	s.mu.Lock()
	if s.accessToken != "" && s.projectID != "" && now.Add(fcmRefreshBuffer).Before(s.tokenExpiry) {
		tok := s.accessToken
		proj := s.projectID
		s.mu.Unlock()
		return tok, proj, nil
	}
	configuredProjectID := s.projectID
	s.mu.Unlock()

	if s.serviceAccountJSON == nil {
		return "", "", newDeliveryError(ErrorCodeNotConfigured, 0, "push_not_configured", "fcm credentials are incomplete", 0, nil)
	}
	rawJSON, err := s.serviceAccountJSON()
	if err != nil {
		return "", "", newDeliveryError(ErrorCodePermanent, 0, "fcm_secret_unavailable", "failed to resolve fcm service account", 0, err)
	}
	sa, err := ParseServiceAccount([]byte(rawJSON))
	if err != nil {
		return "", "", newDeliveryError(ErrorCodePermanent, 0, "fcm_service_account_invalid", "invalid fcm service account json", 0, err)
	}
	projectID = configuredProjectID
	if projectID == "" {
		projectID = sa.ProjectID
	}
	if projectID == "" {
		return "", "", newDeliveryError(ErrorCodeNotConfigured, 0, "push_not_configured", "fcm project_id is required", 0, nil)
	}
	rsaKey, err := parseRSAPrivateKey(sa.PrivateKey)
	if err != nil {
		return "", "", newDeliveryError(ErrorCodePermanent, 0, "fcm_key_invalid", "invalid fcm private key", 0, err)
	}
	tokenURI := s.tokenURIOverride
	if tokenURI == "" {
		tokenURI = sa.TokenURI
	}
	if tokenURI == "" {
		tokenURI = DefaultOAuthURL
	}

	headerRaw, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}{Alg: "RS256", Typ: "JWT"})
	if err != nil {
		return "", "", err
	}
	claimsRaw, err := json.Marshal(struct {
		Iss   string `json:"iss"`
		Scope string `json:"scope"`
		Aud   string `json:"aud"`
		Iat   int64  `json:"iat"`
		Exp   int64  `json:"exp"`
	}{
		Iss:   sa.ClientEmail,
		Scope: fcmScope,
		Aud:   tokenURI,
		Iat:   now.Unix(),
		Exp:   now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", "", err
	}
	signingInput := jwtBase64URL(headerRaw) + "." + jwtBase64URL(claimsRaw)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", "", fmt.Errorf("sign fcm oauth jwt: %w", err)
	}
	assertion := signingInput + "." + jwtBase64URL(sig)

	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", newDeliveryError(ErrorCodePermanent, 0, "fcm_oauth_request_invalid", "invalid fcm oauth request", 0, err)
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", "", newDeliveryError(ErrorCodeTransient, 0, "fcm_oauth_transport_error", "fcm oauth transport failure", 0, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody := readCappedBody(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), now)
		if resp.StatusCode == http.StatusTooManyRequests {
			return "", "", newDeliveryError(ErrorCodeRateLimited, resp.StatusCode, "fcm_oauth_rate_limited", "fcm oauth rate limited", retryAfter, nil)
		}
		if resp.StatusCode >= 500 {
			return "", "", newDeliveryError(ErrorCodeTransient, resp.StatusCode, "fcm_oauth_transient", "fcm oauth temporary failure", retryAfter, nil)
		}
		return "", "", newDeliveryError(ErrorCodePermanent, resp.StatusCode, "fcm_oauth_rejected", "fcm oauth rejected", 0, nil)
	}
	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &tokenResp); err != nil || tokenResp.AccessToken == "" {
		return "", "", newDeliveryError(ErrorCodePermanent, 0, "fcm_oauth_invalid_response", "fcm oauth returned invalid response", 0, nil)
	}
	ttl := time.Duration(tokenResp.ExpiresIn) * time.Second
	if ttl <= fcmRefreshBuffer {
		ttl = 5 * time.Minute
	}
	s.mu.Lock()
	s.accessToken = tokenResp.AccessToken
	s.tokenExpiry = now.Add(ttl)
	if s.projectID == "" {
		s.projectID = projectID
	}
	s.mu.Unlock()
	return tokenResp.AccessToken, projectID, nil
}

type fcmMessageEnvelope struct {
	Message fcmMessage `json:"message"`
}

type fcmMessage struct {
	Token   string            `json:"token"`
	Data    map[string]string `json:"data"`
	Android fcmAndroidConfig  `json:"android"`
}

type fcmAndroidConfig struct {
	Priority    string `json:"priority"`
	TTL         string `json:"ttl,omitempty"`
	CollapseKey string `json:"collapse_key,omitempty"`
}

func (s *Sender) SendEncrypted(ctx context.Context, token, encodedBody string, priority Priority, ttl time.Duration) error {
	if s == nil {
		return newDeliveryError(ErrorCodeNotConfigured, 0, "push_not_configured", "fcm sender is not configured", 0, nil)
	}
	if strings.TrimSpace(token) == "" || strings.TrimSpace(encodedBody) == "" {
		return errInvalidArg("token and encrypted body are required")
	}
	return s.Send(ctx, &Message{
		Token:    token,
		Data:     map[string]string{"e": encodedBody},
		Priority: priority,
		TTL:      ttl,
	})
}

func (s *Sender) Send(ctx context.Context, msg *Message) error {
	if s == nil || s.client == nil {
		return newDeliveryError(ErrorCodeNotConfigured, 0, "push_not_configured", "fcm sender is not configured", 0, nil)
	}
	if msg == nil || strings.TrimSpace(msg.Token) == "" {
		return errInvalidArg("fcm message token is required")
	}
	accessToken, projectID, err := s.oauthToken(ctx)
	if err != nil {
		return err
	}
	androidPriority := "NORMAL"
	if msg.Priority == PriorityHigh {
		androidPriority = "HIGH"
	}
	androidCfg := fcmAndroidConfig{
		Priority:    androidPriority,
		CollapseKey: msg.CollapseKey,
	}
	if msg.TTL > 0 {
		secs := int64(msg.TTL / time.Second)
		if secs <= 0 {
			secs = 1
		}
		if secs > maxTTLSeconds {
			secs = maxTTLSeconds
		}
		androidCfg.TTL = strconv.FormatInt(secs, 10) + "s"
	}

	body, err := json.Marshal(fcmMessageEnvelope{
		Message: fcmMessage{
			Token:   msg.Token,
			Data:    msg.Data,
			Android: androidCfg,
		},
	})
	if err != nil {
		return err
	}

	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	endpoint := s.baseURL + "/v1/projects/" + url.PathEscape(projectID) + "/messages:send"
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return newDeliveryError(ErrorCodePermanent, 0, "fcm_request_invalid", "invalid fcm send request", 0, err)
	}
	req.Header.Set("authorization", "Bearer "+accessToken)
	req.Header.Set("content-type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return newDeliveryError(ErrorCodeTransient, 0, "fcm_transport_error", "fcm transport failure", 0, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody := readCappedBody(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		s.mu.Lock()
		if s.accessToken == accessToken {
			s.accessToken = ""
			s.tokenExpiry = time.Time{}
		}
		s.mu.Unlock()
	}
	errInfo := parseFCMErrorBody(respBody)
	retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), s.clock().UTC())
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || errInfo.unregistered {
		return newDeliveryError(ErrorCodeUnregistered, resp.StatusCode, "fcm_unregistered", "fcm device token unregistered", 0, nil)
	}
	if resp.StatusCode == http.StatusTooManyRequests || errInfo.quotaExceeded {
		return newDeliveryError(ErrorCodeRateLimited, resp.StatusCode, "fcm_rate_limited", "fcm rate limited", retryAfter, nil)
	}
	if resp.StatusCode >= 500 {
		return newDeliveryError(ErrorCodeTransient, resp.StatusCode, "fcm_transient", "fcm temporary failure", retryAfter, nil)
	}
	return newDeliveryError(ErrorCodePermanent, resp.StatusCode, "fcm_rejected", "fcm rejected push", 0, nil)
}

type fcmErrorInfo struct {
	unregistered  bool
	quotaExceeded bool
}

func parseFCMErrorBody(respBody []byte) fcmErrorInfo {
	if len(respBody) == 0 {
		return fcmErrorInfo{}
	}
	var envelope struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return fcmErrorInfo{}
	}
	var info fcmErrorInfo
	if envelope.Error.Status == "NOT_FOUND" {
		info.unregistered = true
	}
	if envelope.Error.Status == "RESOURCE_EXHAUSTED" {
		info.quotaExceeded = true
	}
	for _, detail := range envelope.Error.Details {
		switch detail.ErrorCode {
		case "UNREGISTERED":
			info.unregistered = true
		case "QUOTA_EXCEEDED":
			info.quotaExceeded = true
		}
	}
	return info
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(trimmed); err == nil {
		d := when.Sub(now)
		if d > 0 {
			return d
		}
	}
	return 0
}
