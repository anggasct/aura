package twilio

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/telephony"
)

const (
	DefaultAPIBaseURL  = "https://api.twilio.com"
	maxResponseBytes   = 1 << 20
	mediaChannelBuffer = 64
	headerTwilioSig    = "X-Twilio-Signature"
	headerTimestamp    = "X-Aura-Webhook-Timestamp"
	headerStreamNonce  = "X-Aura-Stream-Nonce"
)

type Config struct {
	APIBaseURL              string
	AccountSIDRef           secret.Ref
	AuthTokenRef            secret.Ref
	WebhookSigningSecretRef secret.Ref
	WebhookPublicURL        string
	HTTPClient              *http.Client
	AllowLoopback           bool
	Now                     func() time.Time
	ReplayWindow            time.Duration
}

type Adapter struct {
	apiBaseURL              string
	accountSIDRef           secret.Ref
	authTokenRef            secret.Ref
	webhookSigningSecretRef secret.Ref
	webhookPublicURL        string
	client                  *http.Client
	allowLoopback           bool
	now                     func() time.Time
	replayWindow            time.Duration
}

var _ telephony.TelephonyProviderPort = (*Adapter)(nil)

func New(cfg *Config) (*Adapter, error) {
	if cfg == nil {
		return nil, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "twilio config must not be nil", nil)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	if !cfg.AllowLoopback {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			return nil, telephony.CodedError(telephony.ErrorCodeEgressBlocked, "invalid Twilio API base URL", err)
		}
	}
	if cfg.AccountSIDRef.IsZero() || cfg.AuthTokenRef.IsZero() {
		return nil, telephony.CodedError(telephony.ErrorCodeCredentialsMissing, "Twilio account SID and auth token secret references are required", nil)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	window := cfg.ReplayWindow
	if window <= 0 {
		window = telephony.DefaultWebhookReplayWindow
	}
	return &Adapter{
		apiBaseURL:              baseURL,
		accountSIDRef:           cfg.AccountSIDRef,
		authTokenRef:            cfg.AuthTokenRef,
		webhookSigningSecretRef: cfg.WebhookSigningSecretRef,
		webhookPublicURL:        strings.TrimSpace(cfg.WebhookPublicURL),
		client:                  client,
		allowLoopback:           cfg.AllowLoopback,
		now:                     nowFn,
		replayWindow:            window,
	}, nil
}

func (a *Adapter) Name() string {
	return "twilio"
}

func (a *Adapter) resolveCredentials() (accountSID, authToken string, err error) {
	accountSID, err = a.accountSIDRef.Reference().Resolve()
	if err != nil {
		return "", "", telephony.CodedError(telephony.ErrorCodeCredentialsMissing, "failed to resolve Twilio account SID", err)
	}
	authToken, err = a.authTokenRef.Reference().Resolve()
	if err != nil {
		return "", "", telephony.CodedError(telephony.ErrorCodeCredentialsMissing, "failed to resolve Twilio auth token", err)
	}
	accountSID = strings.TrimSpace(accountSID)
	authToken = strings.TrimSpace(authToken)
	if accountSID == "" || authToken == "" {
		return "", "", telephony.CodedError(telephony.ErrorCodeCredentialsMissing, "resolved Twilio credentials are empty", nil)
	}
	return accountSID, authToken, nil
}

func (a *Adapter) resolveSigningSecret() (string, error) {
	if !a.webhookSigningSecretRef.IsZero() {
		s, err := a.webhookSigningSecretRef.Reference().Resolve()
		if err != nil {
			return "", telephony.CodedError(telephony.ErrorCodeCredentialsMissing, "failed to resolve Twilio webhook signing secret", err)
		}
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s), nil
		}
	}
	_, token, err := a.resolveCredentials()
	return token, err
}

func buildConnectStreamTwiML(mediaStreamURL, callID, streamNonce string) string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return `<?xml version="1.0" encoding="UTF-8"?><Response><Connect><Stream url="` +
		esc.Replace(mediaStreamURL) +
		`"><Parameter name="call_id" value="` +
		esc.Replace(callID) +
		`"/><Parameter name="stream_nonce" value="` +
		esc.Replace(streamNonce) +
		`"/></Stream></Connect></Response>`
}

func (a *Adapter) Dial(ctx context.Context, req *telephony.DialRequest) (telephony.DialResult, error) {
	if req == nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "dial request must not be nil", nil)
	}
	fromE164, err := telephony.NormalizeE164(req.FromE164)
	if err != nil {
		return telephony.DialResult{}, err
	}
	toE164, err := telephony.NormalizeE164(req.ToE164)
	if err != nil {
		return telephony.DialResult{}, err
	}
	if strings.TrimSpace(req.CallID) == "" || strings.TrimSpace(req.StreamNonce) == "" {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "call_id and stream_nonce are required", nil)
	}
	if !a.allowLoopback {
		if req.WebhookURL != "" {
			if err := egress.ValidateBaseURL(req.WebhookURL); err != nil {
				return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeEgressBlocked, "invalid webhook URL", err)
			}
		}
		if _, err := egress.Validate(ctx, a.apiBaseURL, nil); err != nil {
			return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeEgressBlocked, "Twilio API endpoint blocked by egress policy", err)
		}
	}

	accountSID, authToken, err := a.resolveCredentials()
	if err != nil {
		return telephony.DialResult{}, err
	}

	form := url.Values{}
	form.Set("From", fromE164)
	form.Set("To", toE164)
	form.Set("Twiml", buildConnectStreamTwiML(req.MediaStreamURL, req.CallID, req.StreamNonce))
	if req.WebhookURL != "" {
		form.Set("StatusCallback", req.WebhookURL)
		form.Set("StatusCallbackMethod", http.MethodPost)
		form.Add("StatusCallbackEvent", "initiated")
		form.Add("StatusCallbackEvent", "ringing")
		form.Add("StatusCallbackEvent", "answered")
		form.Add("StatusCallbackEvent", "completed")
	}
	if req.MaxDuration > 0 {
		secs := max(int(req.MaxDuration.Seconds()), 1)
		form.Set("TimeLimit", strconv.Itoa(secs))
	}
	if req.MachineDetection {
		form.Set("MachineDetection", "Enable")
	}

	endpoint := fmt.Sprintf("%s/2010-04-01/Accounts/%s/Calls.json", a.apiBaseURL, url.PathEscape(accountSID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeProviderFailed, "build Twilio dial request", err)
	}
	httpReq.SetBasicAuth(accountSID, authToken)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeProviderFailed, "Twilio dial request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeProviderFailed, "read Twilio dial response", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return telephony.DialResult{}, telephony.CodedErrorf(telephony.ErrorCodeProviderFailed, "Twilio dial returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		SID string `json:"sid"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeProviderFailed, "decode Twilio dial response", err)
	}
	if strings.TrimSpace(parsed.SID) == "" {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeProviderFailed, "Twilio dial response missing call SID", nil)
	}
	return telephony.DialResult{
		ProviderCallSID: parsed.SID,
		AcceptedAt:      a.now(),
	}, nil
}

func (a *Adapter) Hangup(ctx context.Context, providerCallSID string) error {
	if strings.TrimSpace(providerCallSID) == "" {
		return telephony.CodedError(telephony.ErrorCodeInvalidArgument, "provider call SID must not be empty", nil)
	}
	if !a.allowLoopback {
		if _, err := egress.Validate(ctx, a.apiBaseURL, nil); err != nil {
			return telephony.CodedError(telephony.ErrorCodeEgressBlocked, "Twilio API endpoint blocked by egress policy", err)
		}
	}
	accountSID, authToken, err := a.resolveCredentials()
	if err != nil {
		return err
	}
	form := url.Values{}
	form.Set("Status", "completed")
	endpoint := fmt.Sprintf("%s/2010-04-01/Accounts/%s/Calls/%s.json", a.apiBaseURL, url.PathEscape(accountSID), url.PathEscape(providerCallSID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return telephony.CodedError(telephony.ErrorCodeProviderFailed, "build Twilio hangup request", err)
	}
	httpReq.SetBasicAuth(accountSID, authToken)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return telephony.CodedError(telephony.ErrorCodeProviderFailed, "Twilio hangup request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return telephony.CodedErrorf(telephony.ErrorCodeProviderFailed, "Twilio hangup returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (a *Adapter) VerifyWebhook(r *http.Request, body []byte) (telephony.ProviderWebhookEvent, error) {
	if r == nil {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "webhook request must not be nil", nil)
	}
	signingSecret, err := a.resolveSigningSecret()
	if err != nil {
		return telephony.ProviderWebhookEvent{}, err
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "parse Twilio webhook form", err)
	}

	fullURL := a.webhookPublicURL
	if fullURL == "" {
		scheme := "https"
		if r.TLS == nil && a.allowLoopback {
			scheme = "http"
		}
		fullURL = scheme + "://" + r.Host + r.URL.RequestURI()
	} else if !strings.Contains(fullURL, "?") && r.URL.RawQuery != "" {
		fullURL += "?" + r.URL.RawQuery
	}

	sig := r.Header.Get(headerTwilioSig)
	if err := telephony.VerifyTwilioSignature(signingSecret, fullURL, form, sig); err != nil {
		return telephony.ProviderWebhookEvent{}, err
	}

	tsRaw := strings.TrimSpace(form.Get("Timestamp"))
	var occurredAt time.Time
	if tsRaw != "" {
		occurredAt, err = parseWebhookTimestamp(tsRaw)
		if err != nil {
			return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeWebhookReplayRejected, "invalid webhook timestamp", err)
		}
		if err := telephony.VerifyTimestampWindow(occurredAt, a.now(), a.replayWindow); err != nil {
			return telephony.ProviderWebhookEvent{}, err
		}
	} else {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeWebhookReplayRejected, "signed webhook Timestamp parameter is required", nil)
	}

	durationSec := 0
	if d := strings.TrimSpace(form.Get("CallDuration")); d != "" {
		if parsed, perr := strconv.Atoi(d); perr == nil && parsed >= 0 {
			durationSec = parsed
		}
	}

	return telephony.ProviderWebhookEvent{
		ProviderCallSID: strings.TrimSpace(form.Get("CallSid")),
		CallID:          strings.TrimSpace(r.URL.Query().Get("call_id")),
		Kind:            mapTwilioStatus(form.Get("CallStatus"), form.Get("AnsweredBy")),
		DurationSeconds: durationSec,
		OccurredAt:      occurredAt,
		ErrorCode:       strings.TrimSpace(form.Get("ErrorCode")),
	}, nil
}

func parseWebhookTimestamp(raw string) (time.Time, error) {
	if unixSec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(unixSec, 0).UTC(), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, time.RFC1123Z, time.RFC1123} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, errors.New("unrecognized timestamp format")
}

func mapTwilioStatus(status, answeredBy string) telephony.ProviderEventKind {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(answeredBy)), "machine") {
		return telephony.ProviderEventVoicemail
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ringing", "queued", "initiated":
		return telephony.ProviderEventRinging
	case "in-progress", "answered":
		return telephony.ProviderEventAnswered
	case "completed":
		return telephony.ProviderEventCompleted
	case "busy":
		return telephony.ProviderEventBusy
	case "no-answer":
		return telephony.ProviderEventNoAnswer
	default:
		return telephony.ProviderEventFailed
	}
}

type twilioWSMessage struct {
	Event     string `json:"event"`
	StreamSID string `json:"streamSid,omitempty"`
	Start     *struct {
		StreamSID        string            `json:"streamSid"`
		CallSID          string            `json:"callSid"`
		CustomParameters map[string]string `json:"customParameters"`
	} `json:"start,omitempty"`
	Media *struct {
		Payload string `json:"payload"`
		Seq     string `json:"chunk,omitempty"`
	} `json:"media,omitempty"`
}

func (a *Adapter) AcceptMediaStream(ctx context.Context, callID, streamNonce string, w http.ResponseWriter, r *http.Request) (telephony.MediaStream, error) {
	if strings.TrimSpace(callID) == "" || strings.TrimSpace(streamNonce) == "" {
		return nil, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "callID and streamNonce are required", nil)
	}
	if hdrNonce := strings.TrimSpace(r.Header.Get(headerStreamNonce)); hdrNonce != "" {
		if subtle.ConstantTimeCompare([]byte(hdrNonce), []byte(streamNonce)) != 1 {
			return nil, telephony.CodedError(telephony.ErrorCodeStreamNonceMismatch, "media stream nonce header mismatch", nil)
		}
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: a.allowLoopback,
	})
	if err != nil {
		return nil, telephony.CodedError(telephony.ErrorCodeProviderFailed, "upgrade media stream websocket", err)
	}

	handshakeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var streamSID string
	nonceVerified := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(r.Header.Get(headerStreamNonce))), []byte(streamNonce)) == 1
	for !nonceVerified {
		_, data, rerr := conn.Read(handshakeCtx)
		if rerr != nil {
			_ = conn.Close(websocket.StatusPolicyViolation, "handshake failed")
			return nil, telephony.CodedError(telephony.ErrorCodeStreamNonceMismatch, "failed waiting for Twilio start event", rerr)
		}
		var msg twilioWSMessage
		if uerr := json.Unmarshal(data, &msg); uerr != nil {
			continue
		}
		if msg.Event == "start" && msg.Start != nil {
			streamSID = msg.Start.StreamSID
			gotNonce := strings.TrimSpace(msg.Start.CustomParameters["stream_nonce"])
			gotCallID := strings.TrimSpace(msg.Start.CustomParameters["call_id"])
			if subtle.ConstantTimeCompare([]byte(gotNonce), []byte(streamNonce)) != 1 || (gotCallID != "" && gotCallID != callID) {
				_ = conn.Close(websocket.StatusPolicyViolation, "invalid stream nonce")
				return nil, telephony.CodedError(telephony.ErrorCodeStreamNonceMismatch, "media stream nonce mismatch", nil)
			}
			nonceVerified = true
		}
	}

	streamCtx, streamCancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &twilioMediaStream{
		conn:      conn,
		streamSID: streamSID,
		recvCh:    make(chan telephony.MediaFrame, mediaChannelBuffer),
		cancel:    streamCancel,
	}
	go s.readLoop(streamCtx)
	return s, nil
}

type twilioMediaStream struct {
	conn      *websocket.Conn
	streamSID string
	recvCh    chan telephony.MediaFrame
	cancel    context.CancelFunc
	writeMu   sync.Mutex
	closed    atomic.Bool
	closeOnce sync.Once
}

func (s *twilioMediaStream) readLoop(ctx context.Context) {
	defer close(s.recvCh)
	var seq uint32
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}
		var msg twilioWSMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		switch msg.Event {
		case "start":
			if msg.Start != nil {
				s.writeMu.Lock()
				if s.streamSID == "" {
					s.streamSID = msg.Start.StreamSID
				}
				s.writeMu.Unlock()
			}
		case "media":
			if msg.Media == nil || msg.Media.Payload == "" {
				continue
			}
			raw, decErr := base64.StdEncoding.DecodeString(msg.Media.Payload)
			if decErr != nil {
				continue
			}
			seq++
			frame := telephony.MediaFrame{
				Encoding: telephony.EncodingPCMU8K,
				Payload:  raw,
				Seq:      seq,
			}
			select {
			case s.recvCh <- frame:
			case <-ctx.Done():
				return
			}
		case "stop":
			return
		}
	}
}

func (s *twilioMediaStream) Send(ctx context.Context, frame telephony.MediaFrame) error {
	if s.closed.Load() {
		return telephony.CodedError(telephony.ErrorCodeProviderFailed, "media stream closed", nil)
	}
	pcmuFrame, err := telephony.TranscodeFrame(frame, telephony.EncodingPCMU8K)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	out := map[string]any{
		"event":     "media",
		"streamSid": s.streamSID,
		"media": map[string]any{
			"payload": base64.StdEncoding.EncodeToString(pcmuFrame.Payload),
		},
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if err := s.conn.Write(ctx, websocket.MessageText, encoded); err != nil {
		return telephony.CodedError(telephony.ErrorCodeProviderFailed, "write Twilio media frame", err)
	}
	return nil
}

func (s *twilioMediaStream) Recv() <-chan telephony.MediaFrame {
	return s.recvCh
}

func (s *twilioMediaStream) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cancel()
		err = s.conn.Close(websocket.StatusNormalClosure, "closed")
	})
	return err
}
