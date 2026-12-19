package httpchat

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	MCPHeaderSessionID      = "Mcp-Session-Id"
	MCPHeaderIdempotencyKey = "Idempotency-Key"

	MCPScopeRead     = "mcp:read"
	MCPScopeOpPrefix = "mcp:op:"

	maxMCPSSESessions      = 1024
	maxMCPSSEStreamsPerKey = 4
)

type MCPOperationInfo struct {
	ID          string
	Summary     string
	Risk        operation.Risk
	InputSchema map[string]any
}

type MCPBackend interface {
	AllowedOperations() []MCPOperationInfo
	Execute(ctx context.Context, opID string, caller *Principal, arguments json.RawMessage, idempotencyKey string) (json.RawMessage, error)
	ReadResource(ctx context.Context, uri string, caller *Principal) (json.RawMessage, error)
}

type MCPApprovalGate interface {
	RequestApproval(ctx context.Context, opID string, caller *Principal, arguments json.RawMessage, idempotencyKey string) error
}

type KeyBudgetChecker interface {
	AllowDailyBudget(ctx context.Context, keyID string, dailyBudgetMicros int64) (bool, error)
}

type MCPTransportOptions struct {
	Backend              MCPBackend
	ApprovalGate         MCPApprovalGate
	KeyBudgets           KeyBudgetChecker
	ListenAddress        string
	AllowNonLoopback     bool
	AllowApprovalGated   bool
	MaxRequestsPerMinute int
	MaxBodyBytes         int64
}

type MCPTransport struct {
	backend            MCPBackend
	approvalGate       MCPApprovalGate
	keyBudgets         KeyBudgetChecker
	listenAddress      string
	allowNonLoopback   bool
	allowApprovalGated bool
	maxBodyBytes       int64
	serverLimiter      *rateLimiter

	mu             sync.Mutex
	perKeyLimiters map[string]*rateLimiter
	sessions       map[string]*mcpHTTPSession
	streamsPerKey  map[string]int
	idemCache      map[string]json.RawMessage
	idemOrder      []string
}

type mcpHTTPSession struct {
	id        string
	keyID     string
	createdAt time.Time
	cancels   map[uint64]context.CancelFunc
	nextSeq   uint64
}

var _ MCPHandler = (*MCPTransport)(nil)

func NewMCPTransport(opts *MCPTransportOptions) (*MCPTransport, error) {
	if opts == nil || opts.Backend == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "mcp transport requires a backend")
	}
	if !opts.AllowNonLoopback && opts.ListenAddress != "" && !isLoopbackListen(opts.ListenAddress) {
		return nil, fault.New(ErrorCodeInvalidArgument, "mcp http transport refuses non-loopback listen address without allow_non_loopback")
	}
	rpm := opts.MaxRequestsPerMinute
	if rpm < 1 {
		rpm = DefaultRequestsPerMinute
	}
	maxBody := opts.MaxBodyBytes
	if maxBody < 1 {
		maxBody = DefaultMaxBodyBytes
	}
	return &MCPTransport{
		backend:            opts.Backend,
		approvalGate:       opts.ApprovalGate,
		keyBudgets:         opts.KeyBudgets,
		listenAddress:      opts.ListenAddress,
		allowNonLoopback:   opts.AllowNonLoopback,
		allowApprovalGated: opts.AllowApprovalGated,
		maxBodyBytes:       maxBody,
		serverLimiter:      newRateLimiter(rpm),
		perKeyLimiters:     make(map[string]*rateLimiter),
		sessions:           make(map[string]*mcpHTTPSession),
		streamsPerKey:      make(map[string]int),
		idemCache:          make(map[string]json.RawMessage),
	}, nil
}

func (t *MCPTransport) ServeMCP(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if caller == nil {
		writeError(w, &errInvalidAPIKey)
		return
	}
	if !t.originAllowed(r) {
		writeJSONStatus(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{"code": "origin_denied", "message": "origin is not allowed"},
		})
		return
	}
	if allowed, wait := t.allowRate(caller); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
		writeError(w, &errRateLimited)
		return
	}
	if caller.DailyBudgetMicros > 0 && t.keyBudgets != nil {
		allowed, err := t.keyBudgets.AllowDailyBudget(r.Context(), caller.KeyID, caller.DailyBudgetMicros)
		if err != nil {
			writeError(w, &errInternal)
			return
		}
		if !allowed {
			writeError(w, &errBudgetExhausted)
			return
		}
	}
	switch r.Method {
	case http.MethodPost:
		t.handlePost(w, r, caller)
	case http.MethodGet:
		t.handleGetSSE(w, r, caller)
	case http.MethodDelete:
		t.handleDelete(w, r, caller)
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeError(w, &errMethodNotAllowed)
	}
}

func (t *MCPTransport) allowRate(caller *Principal) (bool, time.Duration) {
	now := time.Now()
	if ok, wait := t.serverLimiter.allow(caller.KeyID, now); !ok {
		return false, wait
	}
	if caller.MaxRequestsPerMinute > 0 {
		t.mu.Lock()
		lim, ok := t.perKeyLimiters[caller.KeyID]
		if !ok || int(lim.capacity) != caller.MaxRequestsPerMinute {
			if len(t.perKeyLimiters) >= maxMCPSSESessions {
				clear(t.perKeyLimiters)
			}
			lim = newRateLimiter(caller.MaxRequestsPerMinute)
			t.perKeyLimiters[caller.KeyID] = lim
		}
		t.mu.Unlock()
		if ok, wait := lim.allow(caller.KeyID, now); !ok {
			return false, wait
		}
	}
	return true, 0
}

func (t *MCPTransport) originAllowed(r *http.Request) bool {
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
	if isLoopbackHost(u.Hostname()) {
		return true
	}
	if t.allowNonLoopback {
		if listenHost, _, err := net.SplitHostPort(t.listenAddress); err == nil {
			trimmedHost := strings.TrimSpace(strings.Trim(listenHost, "[]"))
			if trimmedHost != "" && trimmedHost != "0.0.0.0" && trimmedHost != "::" && strings.EqualFold(u.Hostname(), trimmedHost) {
				return true
			}
		}
	}
	return false
}

type mcpRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (t *MCPTransport) handlePost(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		writeError(w, &errUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, t.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, &errRequestTooLarge)
			return
		}
		writeError(w, &errInvalidRequest)
		return
	}
	var req mcpRPCReq
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		writeError(w, &errBodyNotJSON)
		return
	}

	switch req.Method {
	case "initialize":
		sid := t.createSession(caller.KeyID)
		w.Header().Set(MCPHeaderSessionID, sid)
		writeMCPRPC(w, r, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
				"serverInfo":      map[string]any{"name": "aura", "version": "1.0.0"},
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeMCPRPC(w, r, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
	case "tools/list":
		if !caller.HasScope(MCPScopeRead) && !hasAnyMCPOpScope(caller.Scopes) {
			writeScopeDenied(w, "mcp:read or mcp:op:<operation> scope required")
			return
		}
		ops := t.backend.AllowedOperations()
		list := make([]map[string]any, 0, len(ops))
		for i := range ops {
			if !callerCanCallOp(&ops[i], caller) {
				continue
			}
			list = append(list, map[string]any{
				"name":        ops[i].ID,
				"description": ops[i].Summary,
				"inputSchema": ops[i].InputSchema,
			})
		}
		writeMCPRPC(w, r, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": list}})
	case "tools/call":
		t.handleToolCall(w, r, caller, &req)
	case "resources/list":
		if !caller.HasScope(MCPScopeRead) {
			writeScopeDenied(w, "mcp:read scope required")
			return
		}
		writeMCPRPC(w, r, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"resources": []map[string]any{
					{"uri": "aura://goals", "name": "goals", "mimeType": "application/json"},
					{"uri": "aura://memory/recent", "name": "recent_memory", "mimeType": "application/json"},
				},
			},
		})
	case "resources/read":
		if !caller.HasScope(MCPScopeRead) {
			writeScopeDenied(w, "mcp:read scope required")
			return
		}
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
			writeError(w, &errInvalidRequest)
			return
		}
		data, err := t.backend.ReadResource(r.Context(), params.URI, caller)
		if err != nil {
			writeMCPRPC(w, r, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32001, "message": err.Error()},
			})
			return
		}
		writeMCPRPC(w, r, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"contents": []map[string]any{{"uri": params.URI, "mimeType": "application/json", "text": string(data)}},
			},
		})
	default:
		writeMCPRPC(w, r, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": -32601, "message": "method not found"},
		})
	}
}

func (t *MCPTransport) handleToolCall(w http.ResponseWriter, r *http.Request, caller *Principal, req *mcpRPCReq) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments,omitempty"`
		Meta      *struct {
			IdempotencyKey string `json:"idempotency_key,omitempty"`
		} `json:"_meta,omitempty"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	var target *MCPOperationInfo
	ops := t.backend.AllowedOperations()
	for i := range ops {
		if ops[i].ID == params.Name {
			target = &ops[i]
			break
		}
	}
	if target == nil {
		writeJSONStatus(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{"code": "mcp_server_operation_forbidden", "message": "operation is not allowlisted"},
		})
		return
	}
	if !callerCanCallOp(target, caller) {
		writeScopeDenied(w, "missing required scope for operation")
		return
	}
	if target.Risk == operation.RiskTrustGrant || target.Risk == operation.RiskDestructive {
		if !t.allowApprovalGated || t.approvalGate == nil {
			writeJSONStatus(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"code": "approval_required", "message": "approval-gated operations require allow_approval_gated and an approval gate"},
			})
			return
		}
	}
	idemKey := strings.TrimSpace(r.Header.Get(MCPHeaderIdempotencyKey))
	if idemKey == "" && params.Meta != nil {
		idemKey = strings.TrimSpace(params.Meta.IdempotencyKey)
	}
	cacheKey := caller.ID + ":" + target.ID + ":" + idemKey
	if idemKey != "" {
		if cached, ok := t.lookupIdem(cacheKey); ok {
			writeMCPToolResult(w, r, req.ID, cached)
			return
		}
	}
	args := params.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if (target.Risk == operation.RiskTrustGrant || target.Risk == operation.RiskDestructive) && t.approvalGate != nil {
		if err := t.approvalGate.RequestApproval(r.Context(), target.ID, caller, args, idemKey); err != nil {
			if r.Context().Err() != nil {
				return
			}
			writeJSONStatus(w, http.StatusForbidden, map[string]any{
				"error": map[string]any{"code": "approval_denied", "message": err.Error()},
			})
			return
		}
	}
	data, err := t.backend.Execute(r.Context(), target.ID, caller, args, idemKey)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeMCPRPC(w, r, map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": -32603, "message": err.Error()},
		})
		return
	}
	if idemKey != "" {
		t.storeIdem(cacheKey, data)
	}
	writeMCPToolResult(w, r, req.ID, data)
}

func (t *MCPTransport) handleGetSSE(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if !caller.HasScope(MCPScopeRead) {
		writeScopeDenied(w, "mcp:read scope required")
		return
	}
	sid := strings.TrimSpace(r.Header.Get(MCPHeaderSessionID))
	if sid == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	t.mu.Lock()
	sess, ok := t.sessions[sid]
	if !ok || sess.keyID != caller.KeyID {
		t.mu.Unlock()
		writeJSONStatus(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "session_not_found", "message": "mcp session not found"},
		})
		return
	}
	if t.streamsPerKey[caller.KeyID] >= maxMCPSSEStreamsPerKey {
		t.mu.Unlock()
		writeError(w, &errRateLimited)
		return
	}
	t.streamsPerKey[caller.KeyID]++
	sess.nextSeq++
	seq := sess.nextSeq
	sess.cancels[seq] = cancel
	t.mu.Unlock()

	defer func() {
		t.mu.Lock()
		if t.streamsPerKey[caller.KeyID] <= 1 {
			delete(t.streamsPerKey, caller.KeyID)
		} else {
			t.streamsPerKey[caller.KeyID]--
		}
		if s, exists := t.sessions[sid]; exists {
			delete(s.cancels, seq)
		}
		t.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set(MCPHeaderSessionID, sid)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": connected\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-streamCtx.Done()
}

func (t *MCPTransport) handleDelete(w http.ResponseWriter, r *http.Request, caller *Principal) {
	sid := strings.TrimSpace(r.Header.Get(MCPHeaderSessionID))
	if sid == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	t.mu.Lock()
	sess, ok := t.sessions[sid]
	if !ok || sess.keyID != caller.KeyID {
		t.mu.Unlock()
		writeJSONStatus(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "session_not_found", "message": "mcp session not found"},
		})
		return
	}
	delete(t.sessions, sid)
	cancels := make([]context.CancelFunc, 0, len(sess.cancels))
	for _, fn := range sess.cancels {
		cancels = append(cancels, fn)
	}
	t.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (t *MCPTransport) createSession(keyID string) string {
	id := "mcp_" + strings.ToLower(rand.Text())
	var evictedCancels []context.CancelFunc
	t.mu.Lock()
	if len(t.sessions) >= maxMCPSSESessions {
		var oldestID string
		var oldestTime time.Time
		for sid, s := range t.sessions {
			if oldestID == "" || s.createdAt.Before(oldestTime) {
				oldestID = sid
				oldestTime = s.createdAt
			}
		}
		if oldestID != "" {
			if evicted := t.sessions[oldestID]; evicted != nil {
				for _, fn := range evicted.cancels {
					evictedCancels = append(evictedCancels, fn)
				}
			}
			delete(t.sessions, oldestID)
		}
	}
	t.sessions[id] = &mcpHTTPSession{
		id:        id,
		keyID:     keyID,
		createdAt: time.Now(),
		cancels:   make(map[uint64]context.CancelFunc),
	}
	t.mu.Unlock()
	for _, fn := range evictedCancels {
		fn()
	}
	return id
}

func (t *MCPTransport) lookupIdem(key string) (json.RawMessage, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, ok := t.idemCache[key]
	return data, ok
}

func (t *MCPTransport) storeIdem(key string, data json.RawMessage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.idemCache[key]; exists {
		return
	}
	if len(t.idemOrder) >= maxMCPSSESessions {
		evict := t.idemOrder[0]
		t.idemOrder = t.idemOrder[1:]
		delete(t.idemCache, evict)
	}
	t.idemOrder = append(t.idemOrder, key)
	t.idemCache[key] = slices.Clone(data)
}

func callerCanCallOp(op *MCPOperationInfo, caller *Principal) bool {
	if caller.HasScope(MCPScopeOpPrefix + op.ID) {
		return true
	}
	return op.Risk == operation.RiskRead && caller.HasScope(MCPScopeRead)
}

func hasAnyMCPOpScope(scopes []string) bool {
	for _, sc := range scopes {
		if strings.HasPrefix(sc, MCPScopeOpPrefix) && len(sc) > len(MCPScopeOpPrefix) {
			return true
		}
	}
	return false
}

func writeScopeDenied(w http.ResponseWriter, msg string) {
	writeJSONStatus(w, http.StatusForbidden, map[string]any{
		"error": map[string]any{"code": "scope_denied", "message": msg},
	})
}

func writeJSONStatus(w http.ResponseWriter, status int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		writeError(w, &errInternal)
		return
	}
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeMCPRPC(w http.ResponseWriter, r *http.Request, payload any) {
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		raw, err := json.Marshal(payload)
		if err != nil {
			writeError(w, &errInternal)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}
	writeJSONStatus(w, http.StatusOK, payload)
}

func writeMCPToolResult(w http.ResponseWriter, r *http.Request, id, data json.RawMessage) {
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	var structured any
	if err := json.Unmarshal(data, &structured); err != nil {
		structured = string(data)
	}
	writeMCPRPC(w, r, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]any{
			"content":           []map[string]any{{"type": "text", "text": string(data)}},
			"structuredContent": structured,
		},
	})
}

func isLoopbackListen(listen string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}
