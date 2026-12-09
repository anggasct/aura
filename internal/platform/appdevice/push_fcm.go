package appdevice

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	fcmDefaultBaseURL  = "https://fcm.googleapis.com"
	fcmDefaultOAuthURL = "https://oauth2.googleapis.com/token"
	fcmScope           = "https://www.googleapis.com/auth/firebase.messaging"
	fcmRefreshBuffer   = 2 * time.Minute
)

type FCMSenderOptions struct {
	ProjectID          string
	ServiceAccountJSON func() (string, error)
	BaseURL            string
	TokenURI           string
	Resolver           egress.Resolver
	HTTPClient         *http.Client
	Clock              func() time.Time
}

type fcmServiceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

type FCMSender struct {
	projectID          string
	serviceAccountJSON func() (string, error)
	baseURL            string
	tokenURIOverride   string
	client             *http.Client
	clock              func() time.Time

	mu          sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

func NewFCMSender(opts *FCMSenderOptions) *FCMSender {
	if opts == nil {
		return &FCMSender{}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = fcmDefaultBaseURL
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &FCMSender{
		projectID:          strings.TrimSpace(opts.ProjectID),
		serviceAccountJSON: opts.ServiceAccountJSON,
		baseURL:            baseURL,
		tokenURIOverride:   strings.TrimSpace(opts.TokenURI),
		client:             newHardenedPushClient(opts.Resolver, opts.HTTPClient),
		clock:              clock,
	}
}

func parseRSAPrivateKey(rawPEM string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(rawPEM)))
	if block == nil {
		return nil, invalidArg("invalid fcm private key PEM")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, invalidArg("fcm service account key must be RSA")
		}
		return rsaKey, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func (s *FCMSender) oauthToken(ctx context.Context) (string, error) {
	now := s.clock().UTC()
	s.mu.Lock()
	if s.accessToken != "" && now.Add(fcmRefreshBuffer).Before(s.tokenExpiry) {
		tok := s.accessToken
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()

	if s.projectID == "" || s.serviceAccountJSON == nil {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "fcm credentials are incomplete"}
	}
	rawJSON, err := s.serviceAccountJSON()
	if err != nil {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: "fcm_secret_unavailable", Message: "failed to resolve fcm service account", Err: err}
	}
	var sa fcmServiceAccount
	if err := json.Unmarshal([]byte(rawJSON), &sa); err != nil || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: "fcm_service_account_invalid", Message: "invalid fcm service account json"}
	}
	rsaKey, err := parseRSAPrivateKey(sa.PrivateKey)
	if err != nil {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: "fcm_key_invalid", Message: "invalid fcm private key", Err: err}
	}
	tokenURI := s.tokenURIOverride
	if tokenURI == "" {
		tokenURI = strings.TrimSpace(sa.TokenURI)
	}
	if tokenURI == "" {
		tokenURI = fcmDefaultOAuthURL
	}

	headerRaw, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}{Alg: "RS256", Typ: "JWT"})
	if err != nil {
		return "", err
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
		return "", err
	}
	signingInput := jwtBase64URL(headerRaw) + "." + jwtBase64URL(claimsRaw)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign fcm oauth jwt: %w", err)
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
		return "", &PushSendError{Kind: PushErrorPermanent, Code: "fcm_oauth_request_invalid", Err: err}
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", &PushSendError{Kind: PushErrorTransient, Code: "fcm_oauth_transport_error", Message: "fcm oauth transport failure", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	respBody := readCappedPushBody(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return "", &PushSendError{Kind: PushErrorTransient, StatusCode: resp.StatusCode, Code: "fcm_oauth_transient", Message: "fcm oauth temporary failure"}
		}
		return "", &PushSendError{Kind: PushErrorPermanent, StatusCode: resp.StatusCode, Code: "fcm_oauth_rejected", Message: "fcm oauth rejected"}
	}
	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &tokenResp); err != nil || tokenResp.AccessToken == "" {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: "fcm_oauth_invalid_response", Message: "fcm oauth returned invalid response"}
	}
	ttl := time.Duration(tokenResp.ExpiresIn) * time.Second
	if ttl <= fcmRefreshBuffer {
		ttl = 5 * time.Minute
	}
	s.mu.Lock()
	s.accessToken = tokenResp.AccessToken
	s.tokenExpiry = now.Add(ttl)
	s.mu.Unlock()
	return tokenResp.AccessToken, nil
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
	CollapseKey string `json:"collapse_key,omitempty"`
}

func (s *FCMSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || s.client == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "fcm sender is not configured"}
	}
	accessToken, err := s.oauthToken(ctx)
	if err != nil {
		return err
	}
	androidPriority := "NORMAL"
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		androidPriority = "HIGH"
	}
	dataMap := map[string]string{
		"v":            strconv.Itoa(payload.V),
		"event_type":   payload.EventType,
		"ref_id":       payload.RefID,
		"priority":     payload.Priority,
		"collapse_key": payload.CollapseKey,
		"sent_at":      payload.SentAt,
	}
	body, err := json.Marshal(fcmMessageEnvelope{
		Message: fcmMessage{
			Token: dev.PushTarget,
			Data:  dataMap,
			Android: fcmAndroidConfig{
				Priority:    androidPriority,
				CollapseKey: payload.CollapseKey,
			},
		},
	})
	if err != nil {
		return err
	}

	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	endpoint := s.baseURL + "/v1/projects/" + url.PathEscape(s.projectID) + "/messages:send"
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: "fcm_request_invalid", Err: err}
	}
	req.Header.Set("authorization", "Bearer "+accessToken)
	req.Header.Set("content-type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return &PushSendError{Kind: PushErrorTransient, Code: "fcm_transport_error", Message: "fcm transport failure", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	respBody := readCappedPushBody(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || isFCMUnregisteredBody(respBody) {
		return &PushSendError{Kind: PushErrorUnregistered, StatusCode: resp.StatusCode, Code: "fcm_unregistered", Message: "fcm device token unregistered"}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return &PushSendError{Kind: PushErrorTransient, StatusCode: resp.StatusCode, Code: "fcm_transient", Message: "fcm temporary failure"}
	}
	return &PushSendError{Kind: PushErrorPermanent, StatusCode: resp.StatusCode, Code: "fcm_rejected", Message: "fcm rejected push"}
}

func isFCMUnregisteredBody(respBody []byte) bool {
	if len(respBody) == 0 {
		return false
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
		return false
	}
	if envelope.Error.Status == "NOT_FOUND" {
		return true
	}
	for _, detail := range envelope.Error.Details {
		if detail.ErrorCode == "UNREGISTERED" {
			return true
		}
	}
	return false
}
