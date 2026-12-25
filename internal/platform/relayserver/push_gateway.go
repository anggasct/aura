package relayserver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/pushfcm"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

const (
	pushEpochRawBytes          = 16
	pushClockSkewWindow        = 5 * time.Minute
	pushMaxRegisterBodyBytes   = 16 * 1024
	pushMaxSendBodyBytes       = 16 * 1024
	pushMaxNonceLen            = 128
	pushRegisterPerIPPerMinute = 10
	pushSendPerIPPerMinute     = 120
	pushSendPerPhonePerMinute  = 30
	pushSendPerPhonePerDay     = 500
	pushDefaultRetryAfterSecs  = 60
)

type pushGateway struct {
	epoch           string
	projectID       string
	sealer          *pushHandleSealer
	sender          *pushfcm.Sender
	nonces          *pushNonceStore
	regIPLimiter    *keyedWindowLimiter[string]
	sendIPLimiter   *keyedWindowLimiter[string]
	phoneLimiter    *phoneWindowLimiter
	globalLimiter   *singleWindowLimiter
	clock           func() time.Time
	metrics         *Metrics
	logger          *slog.Logger
	bodyReadTimeout time.Duration
}

func newPushGateway(cfg *Config, metrics *Metrics) (*pushGateway, error) {
	secrets, err := loadPushSecretsFile(cfg.PushSecretFile)
	if err != nil {
		return nil, err
	}
	sealer, err := newPushHandleSealer(secrets)
	if err != nil {
		return nil, err
	}
	credsJSON, sa, err := loadPushCredentialsFile(cfg.PushCredentialsFile)
	if err != nil {
		return nil, err
	}
	epochRaw := make([]byte, pushEpochRawBytes)
	if _, err := rand.Read(epochRaw); err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "generate push gateway epoch", err)
	}
	clock := cfg.PushClock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	sender := pushfcm.NewSender(&pushfcm.SenderOptions{
		ProjectID:          sa.ProjectID,
		ServiceAccountJSON: func() (string, error) { return credsJSON, nil },
		BaseURL:            cfg.PushFCMBaseURL,
		TokenURI:           cfg.PushFCMTokenURI,
		HTTPClient:         cfg.PushHTTPClient,
		Clock:              clock,
	})
	return &pushGateway{
		epoch:           hex.EncodeToString(epochRaw),
		projectID:       sa.ProjectID,
		sealer:          sealer,
		sender:          sender,
		nonces:          newPushNonceStore(cfg.PushMaxNonceEntries),
		regIPLimiter:    newKeyedWindowLimiter[string](pushRegisterPerIPPerMinute, time.Minute, pushIPWindowMaxSlots),
		sendIPLimiter:   newKeyedWindowLimiter[string](pushSendPerIPPerMinute, time.Minute, pushIPWindowMaxSlots),
		phoneLimiter:    newPhoneWindowLimiter(pushSendPerPhonePerMinute, pushSendPerPhonePerDay, pushPhoneWindowMaxSlots),
		globalLimiter:   newSingleWindowLimiter(cfg.PushGlobalPerMinute, time.Minute),
		clock:           clock,
		metrics:         metrics,
		logger:          cfg.Logger,
		bodyReadTimeout: cfg.HTTPBodyReadTimeout,
	}, nil
}

func (g *pushGateway) handleRegister(w http.ResponseWriter, r *http.Request, clientIP string) {
	if r.Method != http.MethodPost {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultMethodNotAllowed, http.StatusMethodNotAllowed, relayproto.PushGatewayErrorResponse{Error: "method_not_allowed"}, 0)
		return
	}
	now := g.clock().UTC()
	if ok, retryAfter := g.regIPLimiter.Allow(now, clientIP); !ok {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultRateLimited, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, retryAfter)
		return
	}
	var req relayproto.PushRegisterRequest
	if status, res, errCode := g.decodeJSONBody(w, r, pushMaxRegisterBodyBytes, &req); status != 0 {
		g.writeOutcome(r, w, PushEndpointRegister, res, status, relayproto.PushGatewayErrorResponse{Error: errCode}, 0)
		return
	}
	if !isValidPushToken(req.Token) {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_token"}, 0)
		return
	}
	if req.ProjectID == "" || len(req.ProjectID) > pushMaxProjectIDBytes || req.ProjectID != g.projectID {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_project_id"}, 0)
		return
	}
	serverKey, err := relayproto.DecodePushKey32(req.ServerKey)
	if err != nil {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_server_key"}, 0)
		return
	}
	handle, err := g.sealer.Seal(now, serverKey, req.Token)
	if err != nil {
		g.writeOutcome(r, w, PushEndpointRegister, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_request"}, 0)
		return
	}
	g.writeOutcome(r, w, PushEndpointRegister, PushResultOK, http.StatusOK, relayproto.PushRegisterResponse{Handle: handle}, 0)
}

func (g *pushGateway) handleSend(w http.ResponseWriter, r *http.Request, clientIP string) {
	if r.Method != http.MethodPost {
		g.writeOutcome(r, w, PushEndpointSend, PushResultMethodNotAllowed, http.StatusMethodNotAllowed, relayproto.PushGatewayErrorResponse{Error: "method_not_allowed"}, 0)
		return
	}
	now := g.clock().UTC()
	if ok, retryAfter := g.sendIPLimiter.Allow(now, clientIP); !ok {
		g.writeOutcome(r, w, PushEndpointSend, PushResultRateLimited, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, retryAfter)
		return
	}
	var req relayproto.PushSendRequest
	if status, res, errCode := g.decodeJSONBody(w, r, pushMaxSendBodyBytes, &req); status != 0 {
		g.writeOutcome(r, w, PushEndpointSend, res, status, relayproto.PushGatewayErrorResponse{Error: errCode}, 0)
		return
	}
	if _, err := relayproto.DecodeWebPushGatewayBody(req.Body); err != nil {
		if fault.HasCode(err, relayproto.ErrorCodePayloadTooLarge) {
			g.writeOutcome(r, w, PushEndpointSend, PushResultPayloadTooLarge, http.StatusRequestEntityTooLarge, relayproto.PushGatewayErrorResponse{Error: "payload_too_large"}, 0)
			return
		}
		g.writeOutcome(r, w, PushEndpointSend, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_body"}, 0)
		return
	}
	var fcmPriority pushfcm.Priority
	switch req.Priority {
	case relayproto.PushPriorityHigh:
		fcmPriority = pushfcm.PriorityHigh
	case relayproto.PushPriorityNormal:
		fcmPriority = pushfcm.PriorityNormal
	default:
		g.writeOutcome(r, w, PushEndpointSend, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_priority"}, 0)
		return
	}
	if req.TTL < 0 || req.TTL > relayproto.PushMaxTTLSeconds {
		g.writeOutcome(r, w, PushEndpointSend, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_ttl"}, 0)
		return
	}
	if !isValidPushNonce(req.Nonce) {
		g.writeOutcome(r, w, PushEndpointSend, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_nonce"}, 0)
		return
	}
	if strings.TrimSpace(req.Handle) == "" {
		g.writeOutcome(r, w, PushEndpointSend, PushResultInvalidRequest, http.StatusBadRequest, relayproto.PushGatewayErrorResponse{Error: "invalid_handle"}, 0)
		return
	}

	handleData, ok := g.sealer.Open(now, req.Handle)
	if !ok {
		g.writeOutcome(r, w, PushEndpointSend, PushResultTokenGone, http.StatusNotFound, relayproto.PushGatewayErrorResponse{Error: "token_gone"}, 0)
		return
	}
	if err := relayproto.VerifyPushSendSignature(handleData.ServerKey, &req); err != nil {
		g.writeOutcome(r, w, PushEndpointSend, PushResultSignatureInvalid, http.StatusUnauthorized, relayproto.PushGatewayErrorResponse{Error: "signature_invalid"}, 0)
		return
	}

	nowUnix := now.Unix()
	const skewSecs = int64(pushClockSkewWindow / time.Second)
	if req.Epoch != g.epoch || req.Time <= 0 || req.Time < nowUnix-skewSecs || req.Time > nowUnix+skewSecs {
		g.writeOutcome(r, w, PushEndpointSend, PushResultClock, http.StatusConflict, relayproto.PushGatewayErrorResponse{
			Error: "clock",
			Epoch: g.epoch,
			Time:  nowUnix,
		}, 0)
		return
	}
	reqTime := time.Unix(req.Time, 0).UTC()
	if reqTime.Before(now.Add(-pushClockSkewWindow)) || reqTime.After(now.Add(pushClockSkewWindow)) {
		g.writeOutcome(r, w, PushEndpointSend, PushResultClock, http.StatusConflict, relayproto.PushGatewayErrorResponse{
			Error: "clock",
			Epoch: g.epoch,
			Time:  nowUnix,
		}, 0)
		return
	}

	if g.nonces.IsReplay(now, handleData.ServerKey, req.Nonce) {
		g.writeOutcome(r, w, PushEndpointSend, PushResultSignatureInvalid, http.StatusUnauthorized, relayproto.PushGatewayErrorResponse{Error: "signature_invalid"}, 0)
		return
	}

	tokenHash := sha256.Sum256([]byte(handleData.Token))
	if ok, retryAfter := g.phoneLimiter.Allow(now, tokenHash); !ok {
		g.writeOutcome(r, w, PushEndpointSend, PushResultRateLimited, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, retryAfter)
		return
	}
	if ok, retryAfter := g.globalLimiter.Allow(now); !ok {
		g.metrics.IncPushGlobalCapExceeded()
		g.writeOutcome(r, w, PushEndpointSend, PushResultGlobalCapExceeded, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, retryAfter)
		return
	}

	nonceExpiry := reqTime.Add(pushClockSkewWindow)
	nonceStatus, nonceRetryAfter := g.nonces.CheckAndRecord(now, handleData.ServerKey, req.Nonce, nonceExpiry)
	switch nonceStatus {
	case nonceReplay:
		g.writeOutcome(r, w, PushEndpointSend, PushResultSignatureInvalid, http.StatusUnauthorized, relayproto.PushGatewayErrorResponse{Error: "signature_invalid"}, 0)
		return
	case nonceStoreFull:
		g.writeOutcome(r, w, PushEndpointSend, PushResultRateLimited, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, nonceRetryAfter)
		return
	case nonceAccepted:
	}

	err := g.sender.SendEncrypted(r.Context(), handleData.Token, req.Body, fcmPriority, time.Duration(req.TTL)*time.Second)
	if err == nil {
		g.writeOutcome(r, w, PushEndpointSend, PushResultAccepted, http.StatusAccepted, struct {
			Status string `json:"status"`
		}{Status: "accepted"}, 0)
		return
	}
	var retryAfter time.Duration
	if de, ok := pushfcm.AsDeliveryError(err); ok {
		retryAfter = de.RetryAfter
	}
	switch {
	case fault.HasCode(err, pushfcm.ErrorCodeUnregistered):
		g.writeOutcome(r, w, PushEndpointSend, PushResultTokenGone, http.StatusNotFound, relayproto.PushGatewayErrorResponse{Error: "token_gone"}, 0)
	case fault.HasCode(err, pushfcm.ErrorCodeRateLimited):
		if retryAfter <= 0 {
			retryAfter = pushDefaultRetryAfterSecs * time.Second
		}
		g.writeOutcome(r, w, PushEndpointSend, PushResultUpstreamRateLimit, http.StatusTooManyRequests, relayproto.PushGatewayErrorResponse{Error: "rate_limited"}, retryAfter)
	default:
		g.writeOutcome(r, w, PushEndpointSend, PushResultUpstreamError, http.StatusServiceUnavailable, relayproto.PushGatewayErrorResponse{Error: "upstream_unavailable"}, retryAfter)
	}
}

func (g *pushGateway) decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) (status int, metricResult, errCode string) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(g.bodyReadTimeout))
	defer func() {
		_ = rc.SetReadDeadline(time.Time{})
	}()
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		w.Header().Set("Connection", "close")
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return http.StatusRequestEntityTooLarge, PushResultPayloadTooLarge, "payload_too_large"
		}
		var netErr net.Error
		if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return http.StatusRequestTimeout, PushResultRequestTimeout, "request_timeout"
		}
		return http.StatusBadRequest, PushResultInvalidRequest, "invalid_request"
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return http.StatusBadRequest, PushResultInvalidRequest, "invalid_request"
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return http.StatusBadRequest, PushResultInvalidRequest, "invalid_request"
	}
	return 0, "", ""
}

func (g *pushGateway) writeOutcome(r *http.Request, w http.ResponseWriter, endpoint, result string, status int, payload any, retryAfter time.Duration) {
	g.metrics.IncPushRequest(endpoint, result)
	g.logger.InfoContext(r.Context(), "push gateway request", "endpoint", endpoint, "result", result, "status", status)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if retryAfter > 0 {
		secs := max(int64(ceilSeconds(retryAfter)/time.Second), 1)
		w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

func isValidPushToken(token string) bool {
	if token == "" || len(token) > pushMaxTokenBytes {
		return false
	}
	for i := range len(token) {
		b := token[i]
		if b < 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func isValidPushNonce(nonce string) bool {
	if nonce == "" || len(nonce) > pushMaxNonceLen {
		return false
	}
	for i := range len(nonce) {
		b := nonce[i]
		if b <= 0x20 || b >= 0x7f {
			return false
		}
	}
	return true
}
