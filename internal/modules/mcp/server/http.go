package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	HeaderSessionID      = "Mcp-Session-Id"
	HeaderIdempotencyKey = "Idempotency-Key"

	maxHTTPBodyBytes       = 1 << 20
	maxSSESessions         = 1024
	maxSSEStreamsPerKey    = 4
	defaultRateLimitWindow = time.Minute
)

type HTTPCaller struct {
	PrincipalID          string
	Class                principal.Class
	PersonaID            string
	KeyID                string
	Scopes               []string
	MaxRequestsPerMinute int
	DailyBudgetMicros    int64
}

type StreamableHTTP struct {
	server        *Server
	listenAddress string
	maxBodyBytes  int64

	mu             sync.Mutex
	sessions       map[string]*mcpSession
	streamsPerKey  map[string]int
	serverLimiter  *tokenLimiter
	perKeyLimiters map[string]*tokenLimiter
}

type mcpSession struct {
	id        string
	keyID     string
	createdAt time.Time
	cancels   map[uint64]context.CancelFunc
	nextSeq   uint64
}

type tokenLimiter struct {
	capacity float64
	perSec   float64
	buckets  map[string]*rateBucket
}

type rateBucket struct {
	tokens   float64
	lastSeen time.Time
}

func newTokenLimiter(rpm int) *tokenLimiter {
	if rpm < 1 {
		rpm = DefaultMaxRequestsPerMinute
	}
	return &tokenLimiter{
		capacity: float64(rpm),
		perSec:   float64(rpm) / defaultRateLimitWindow.Seconds(),
		buckets:  make(map[string]*rateBucket),
	}
}

func (l *tokenLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxSSESessions {
			clear(l.buckets)
		}
		b = &rateBucket{tokens: l.capacity, lastSeen: now}
		l.buckets[key] = b
	}
	elapsed := max(now.Sub(b.lastSeen), 0)
	b.tokens = math.Min(l.capacity, b.tokens+elapsed.Seconds()*l.perSec)
	if now.After(b.lastSeen) {
		b.lastSeen = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := (1 - b.tokens) / l.perSec
	return false, time.Duration(math.Ceil(wait)) * time.Second
}

func NewStreamableHTTP(srv *Server, listenAddress string) (*StreamableHTTP, error) {
	if srv == nil {
		return nil, errInvalidArgument("mcp server must not be nil")
	}
	if !srv.cfg.AllowNonLoopback && listenAddress != "" && !IsLoopbackListenAddress(listenAddress) {
		return nil, errInvalidArgument("mcp_server http transport refuses non-loopback listen_address without allow_non_loopback: true")
	}
	return &StreamableHTTP{
		server:         srv,
		listenAddress:  listenAddress,
		maxBodyBytes:   maxHTTPBodyBytes,
		sessions:       make(map[string]*mcpSession),
		streamsPerKey:  make(map[string]int),
		serverLimiter:  newTokenLimiter(srv.cfg.MaxRequestsPerMinute),
		perKeyLimiters: make(map[string]*tokenLimiter),
	}, nil
}

func (h *StreamableHTTP) ServeHTTPWithCaller(w http.ResponseWriter, r *http.Request, caller *HTTPCaller) {
	if caller == nil {
		writeHTTPError(w, http.StatusUnauthorized, "invalid_api_key", "missing caller identity")
		return
	}
	if !h.originAllowed(r) {
		writeHTTPError(w, http.StatusForbidden, string(ErrorCodeOriginDenied), "request origin is not allowed")
		return
	}
	if allowed, wait := h.allowRate(caller); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
		writeHTTPError(w, http.StatusTooManyRequests, string(ErrorCodeRateLimited), "mcp request rate limit exceeded")
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.handlePost(w, r, caller)
	case http.MethodGet:
		h.handleGetSSE(w, r, caller)
	case http.MethodDelete:
		h.handleDeleteSession(w, r, caller)
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeHTTPError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func (h *StreamableHTTP) allowRate(caller *HTTPCaller) (bool, time.Duration) {
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if ok, wait := h.serverLimiter.allow(caller.KeyID, now); !ok {
		return false, wait
	}
	if caller.MaxRequestsPerMinute > 0 {
		lim, exists := h.perKeyLimiters[caller.KeyID]
		if !exists || int(lim.capacity) != caller.MaxRequestsPerMinute {
			lim = newTokenLimiter(caller.MaxRequestsPerMinute)
			h.perKeyLimiters[caller.KeyID] = lim
		}
		if ok, wait := lim.allow(caller.KeyID, now); !ok {
			return false, wait
		}
	}
	return true, 0
}

func (h *StreamableHTTP) originAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if IsLoopbackHost(u.Hostname()) {
		return true
	}
	if h.server.cfg.AllowNonLoopback && h.listenAddress != "" {
		if listenHost, _, err := net.SplitHostPort(h.listenAddress); err == nil && strings.EqualFold(u.Hostname(), listenHost) {
			return true
		}
		if r.Host != "" && strings.EqualFold(u.Host, r.Host) {
			return true
		}
	}
	return false
}

func (h *StreamableHTTP) handlePost(w http.ResponseWriter, r *http.Request, caller *HTTPCaller) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeHTTPError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "content-type must be application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeHTTPError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large")
			return
		}
		writeHTTPError(w, http.StatusBadRequest, "invalid_request", "could not read request body")
		return
	}
	var req RPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeHTTPError(w, http.StatusBadRequest, "invalid_request", "request body must be valid json-rpc 2.0")
		return
	}
	if req.Method == "initialize" {
		sid := h.createSession(caller.KeyID)
		w.Header().Set(HeaderSessionID, sid)
	}
	callCtx := &CallContext{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: caller.PrincipalID,
			Class:       caller.Class,
			AgentID:     caller.PersonaID,
			Channel:     principal.ChannelHTTP,
		},
		Scopes:         caller.Scopes,
		EnforceScopes:  true,
		StdioTransport: false,
		IdempotencyKey: strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey)),
	}
	resp, shouldReply := h.server.HandleRPC(r.Context(), &req, callCtx)
	if !shouldReply || resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if resp.Error != nil {
		if dataMap, ok := resp.Error.Data.(map[string]any); ok {
			if code, _ := dataMap["code"].(string); code == string(ErrorCodeScopeDenied) {
				writeHTTPError(w, http.StatusForbidden, string(ErrorCodeScopeDenied), resp.Error.Message)
				return
			}
		}
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		payload, err := json.Marshal(resp)
		if err != nil {
			writeHTTPError(w, http.StatusInternalServerError, string(ErrorCodeInternal), "failed to encode response")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		writeHTTPError(w, http.StatusInternalServerError, string(ErrorCodeInternal), "failed to encode response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *StreamableHTTP) handleGetSSE(w http.ResponseWriter, r *http.Request, caller *HTTPCaller) {
	if !slices.Contains(caller.Scopes, ScopeRead) {
		writeHTTPError(w, http.StatusForbidden, string(ErrorCodeScopeDenied), "mcp:read scope required for event stream")
		return
	}
	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sessionID == "" {
		writeHTTPError(w, http.StatusBadRequest, "invalid_request", "Mcp-Session-Id header is required")
		return
	}
	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	h.mu.Lock()
	sess, exists := h.sessions[sessionID]
	if !exists || sess.keyID != caller.KeyID {
		h.mu.Unlock()
		writeHTTPError(w, http.StatusNotFound, string(ErrorCodeSessionNotFound), "mcp session not found")
		return
	}
	if h.streamsPerKey[caller.KeyID] >= maxSSEStreamsPerKey {
		h.mu.Unlock()
		writeHTTPError(w, http.StatusTooManyRequests, string(ErrorCodeRateLimited), "maximum concurrent mcp sse streams per key reached")
		return
	}
	h.streamsPerKey[caller.KeyID]++
	sess.nextSeq++
	seq := sess.nextSeq
	sess.cancels[seq] = cancel
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		if h.streamsPerKey[caller.KeyID] <= 1 {
			delete(h.streamsPerKey, caller.KeyID)
		} else {
			h.streamsPerKey[caller.KeyID]--
		}
		if s, ok := h.sessions[sessionID]; ok {
			delete(s.cancels, seq)
		}
		h.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set(HeaderSessionID, sessionID)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": connected\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-streamCtx.Done()
}

func (h *StreamableHTTP) handleDeleteSession(w http.ResponseWriter, r *http.Request, caller *HTTPCaller) {
	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sessionID == "" {
		writeHTTPError(w, http.StatusBadRequest, "invalid_request", "Mcp-Session-Id header is required")
		return
	}
	h.mu.Lock()
	sess, exists := h.sessions[sessionID]
	if !exists || sess.keyID != caller.KeyID {
		h.mu.Unlock()
		writeHTTPError(w, http.StatusNotFound, string(ErrorCodeSessionNotFound), "mcp session not found")
		return
	}
	delete(h.sessions, sessionID)
	cancels := make([]context.CancelFunc, 0, len(sess.cancels))
	for _, fn := range sess.cancels {
		cancels = append(cancels, fn)
	}
	h.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *StreamableHTTP) createSession(keyID string) string {
	id := "mcp_" + strings.ToLower(rand.Text())
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sessions) >= maxSSESessions {
		var oldestID string
		var oldestTime time.Time
		for sid, s := range h.sessions {
			if oldestID == "" || s.createdAt.Before(oldestTime) {
				oldestID = sid
				oldestTime = s.createdAt
			}
		}
		if oldestID != "" {
			delete(h.sessions, oldestID)
		}
	}
	h.sessions[id] = &mcpSession{
		id:        id,
		keyID:     keyID,
		createdAt: time.Now(),
		cancels:   make(map[uint64]context.CancelFunc),
	}
	return id
}

func writeHTTPError(w http.ResponseWriter, status int, code, message string) {
	raw, err := json.Marshal(struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: code, Message: message},
	})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
