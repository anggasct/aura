package appdevice

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	apnsProdBaseURL    = "https://api.push.apple.com"
	apnsSandboxBaseURL = "https://api.sandbox.push.apple.com"
	apnsJWTRefreshTTL  = 45 * time.Minute
)

type APNsSenderOptions struct {
	KeyID          string
	TeamID         string
	BundleID       string
	PrivateKeyPEM  func() (string, error)
	DefaultSandbox bool
	ProdBaseURL    string
	SandboxBaseURL string
	Resolver       egress.Resolver
	HTTPClient     *http.Client
	Clock          func() time.Time
}

type APNsSender struct {
	keyID          string
	teamID         string
	bundleID       string
	privateKeyPEM  func() (string, error)
	defaultSandbox bool
	prodBaseURL    string
	sandboxBaseURL string
	client         *http.Client
	clock          func() time.Time

	mu          sync.Mutex
	cachedJWT   string
	cachedAt    time.Time
	cachedKey   *ecdsa.PrivateKey
	cachedKeyID string
}

func NewAPNsSender(opts *APNsSenderOptions) *APNsSender {
	if opts == nil {
		return &APNsSender{}
	}
	prod := strings.TrimRight(strings.TrimSpace(opts.ProdBaseURL), "/")
	if prod == "" {
		prod = apnsProdBaseURL
	}
	sandbox := strings.TrimRight(strings.TrimSpace(opts.SandboxBaseURL), "/")
	if sandbox == "" {
		sandbox = apnsSandboxBaseURL
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &APNsSender{
		keyID:          strings.TrimSpace(opts.KeyID),
		teamID:         strings.TrimSpace(opts.TeamID),
		bundleID:       strings.TrimSpace(opts.BundleID),
		privateKeyPEM:  opts.PrivateKeyPEM,
		defaultSandbox: opts.DefaultSandbox,
		prodBaseURL:    prod,
		sandboxBaseURL: sandbox,
		client:         newHardenedPushClient(opts.Resolver, opts.HTTPClient),
		clock:          clock,
	}
}

func parseAPNsPrivateKey(rawPEM string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(rawPEM)))
	if block == nil {
		return nil, invalidArg("invalid apns private key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		ecKey, ecErr := x509.ParseECPrivateKey(block.Bytes)
		if ecErr != nil {
			return nil, fmt.Errorf("parse apns private key: %w", err)
		}
		if ecKey.Curve != elliptic.P256() {
			return nil, invalidArg("apns private key must use P-256")
		}
		return ecKey, nil
	}
	ecKey, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, invalidArg("apns private key must be an ECDSA P-256 key")
	}
	return ecKey, nil
}

func (s *APNsSender) bearerToken(now time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedJWT != "" && now.Sub(s.cachedAt) < apnsJWTRefreshTTL {
		return s.cachedJWT, nil
	}
	if s.keyID == "" || s.teamID == "" || s.bundleID == "" || s.privateKeyPEM == nil {
		return "", &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "apns credentials are incomplete"}
	}
	key := s.cachedKey
	if key == nil || s.cachedKeyID != s.keyID {
		pemStr, err := s.privateKeyPEM()
		if err != nil {
			return "", &PushSendError{Kind: PushErrorPermanent, Code: "apns_secret_unavailable", Message: "failed to resolve apns private key", Err: err}
		}
		parsed, err := parseAPNsPrivateKey(pemStr)
		if err != nil {
			return "", &PushSendError{Kind: PushErrorPermanent, Code: "apns_key_invalid", Message: "invalid apns private key", Err: err}
		}
		key = parsed
		s.cachedKey = key
		s.cachedKeyID = s.keyID
	}
	headerRaw, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{Alg: "ES256", Kid: s.keyID})
	if err != nil {
		return "", err
	}
	claimsRaw, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{Iss: s.teamID, Iat: now.Unix()})
	if err != nil {
		return "", err
	}
	signingInput := jwtBase64URL(headerRaw) + "." + jwtBase64URL(claimsRaw)
	digest := sha256.Sum256([]byte(signingInput))
	r, sigS, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign apns jwt: %w", err)
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	sigS.FillBytes(sig[32:])
	token := signingInput + "." + jwtBase64URL(sig[:])
	s.cachedJWT = token
	s.cachedAt = now
	return token, nil
}

type apnsEnvelope struct {
	APS  apnsAPS           `json:"aps"`
	Aura PushWakeupPayload `json:"aura"`
}

type apnsAPS struct {
	Alert            apnsAlert `json:"alert"`
	ContentAvailable int       `json:"content-available"`
	Interruption     string    `json:"interruption-level,omitempty"`
}

type apnsAlert struct {
	LocKey string `json:"loc-key"`
}

func (s *APNsSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || s.client == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "apns sender is not configured"}
	}
	now := s.clock().UTC()
	jwtToken, err := s.bearerToken(now)
	if err != nil {
		return err
	}
	baseURL := s.prodBaseURL
	if dev.PushEnvironment == PushEnvSandbox || (dev.PushEnvironment == "" && s.defaultSandbox) {
		baseURL = s.sandboxBaseURL
	}
	priorityHeader := "5"
	interruption := "active"
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		priorityHeader = "10"
		interruption = "time-sensitive"
	}
	body, err := json.Marshal(apnsEnvelope{
		APS: apnsAPS{
			Alert:            apnsAlert{LocKey: "AURA_WAKEUP_" + strings.ToUpper(payload.EventType)},
			ContentAvailable: 1,
			Interruption:     interruption,
		},
		Aura: PushWakeupPayload{
			V:           payload.V,
			EventType:   payload.EventType,
			RefID:       payload.RefID,
			Priority:    payload.Priority,
			CollapseKey: payload.CollapseKey,
			SentAt:      payload.SentAt,
		},
	})
	if err != nil {
		return err
	}

	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	endpoint := baseURL + "/3/device/" + url.PathEscape(dev.PushTarget)
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: "apns_request_invalid", Err: err}
	}
	req.Header.Set("authorization", "bearer "+jwtToken)
	req.Header.Set("apns-topic", s.bundleID)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", priorityHeader)
	if payload.CollapseKey != "" {
		req.Header.Set("apns-collapse-id", payload.CollapseKey)
	}
	req.Header.Set("content-type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return &PushSendError{Kind: PushErrorTransient, Code: "apns_transport_error", Message: "apns transport failure", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	respBody := readCappedPushBody(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var apnsErr struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(respBody, &apnsErr)
	reason := strings.TrimSpace(apnsErr.Reason)
	if resp.StatusCode == http.StatusGone || reason == "Unregistered" || reason == "BadDeviceToken" {
		return &PushSendError{Kind: PushErrorUnregistered, StatusCode: resp.StatusCode, Code: "apns_unregistered", Message: "apns device token unregistered"}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return &PushSendError{Kind: PushErrorTransient, StatusCode: resp.StatusCode, Code: "apns_transient", Message: "apns temporary failure"}
	}
	return &PushSendError{Kind: PushErrorPermanent, StatusCode: resp.StatusCode, Code: "apns_rejected", Message: "apns rejected push"}
}
