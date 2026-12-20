package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	ProtocolVersion = "2025-03-26"
	ServerName      = "aura"
	ServerVersion   = "1.0.0"

	ScopeRead     = "mcp:read"
	ScopeOpPrefix = "mcp:op:"

	ResourceURIBlockGoals        = "aura://goals"
	ResourceURIBlockMemoryRecent = "aura://memory/recent"
	ResourceURIProjects          = "aura://projects"

	maxIdempotencyEntries = 1024
)

type OperationExecutor interface {
	Execute(ctx context.Context, opID string, call *operation.Call) (operation.Result, error)
}

type ApprovalGate interface {
	RequestApproval(ctx context.Context, opID string, caller *operation.Caller, input json.RawMessage, idempotencyKey string) error
}

type ResourceReader interface {
	ReadResource(ctx context.Context, uri string, caller *operation.Caller) (json.RawMessage, error)
}

type DaemonProxy interface {
	CallTool(ctx context.Context, opID string, arguments json.RawMessage, idempotencyKey string) (json.RawMessage, error)
}

type Options struct {
	Config       Config
	Descriptors  []operation.Descriptor
	Executor     OperationExecutor
	ApprovalGate ApprovalGate
	Resources    ResourceReader
	DaemonProxy  DaemonProxy
	Logger       *slog.Logger
}

type Server struct {
	cfg         Config
	allowed     map[string]operation.Descriptor
	orderedIDs  []string
	executor    OperationExecutor
	approvals   ApprovalGate
	resources   ResourceReader
	daemonProxy DaemonProxy
	logger      *slog.Logger

	idemMu    sync.Mutex
	idemCache map[string]cachedResult
	idemOrder []string
}

type cachedResult struct {
	data json.RawMessage
}

func New(opts *Options) (*Server, error) {
	if opts == nil {
		return nil, errInvalidArgument("mcp server options must not be nil")
	}
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	byID := make(map[string]operation.Descriptor, len(opts.Descriptors))
	for i := range opts.Descriptors {
		byID[opts.Descriptors[i].ID] = opts.Descriptors[i]
	}
	if err := ValidateAllowOperations(opts.Config.AllowOperations, byID); err != nil {
		return nil, err
	}
	allowed := make(map[string]operation.Descriptor, len(opts.Config.AllowOperations))
	ordered := make([]string, 0, len(opts.Config.AllowOperations))
	for _, id := range opts.Config.AllowOperations {
		allowed[id] = byID[id]
		ordered = append(ordered, id)
	}
	return &Server{
		cfg:         opts.Config,
		allowed:     allowed,
		orderedIDs:  ordered,
		executor:    opts.Executor,
		approvals:   opts.ApprovalGate,
		resources:   opts.Resources,
		daemonProxy: opts.DaemonProxy,
		logger:      logger,
		idemCache:   make(map[string]cachedResult),
	}, nil
}

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

const (
	rpcErrParseError     = -32700
	rpcErrInvalidRequest = -32600
	rpcErrMethodNotFound = -32601
	rpcErrInvalidParams  = -32602
	rpcErrInternal       = -32603
	rpcErrForbidden      = -32001
	rpcErrUnavailable    = -32002
)

type CallContext struct {
	Caller         operation.Caller
	Scopes         []string
	EnforceScopes  bool
	StdioTransport bool
	IdempotencyKey string
}

func (c *CallContext) hasScope(scope string) bool {
	if !c.EnforceScopes {
		return true
	}
	return slices.Contains(c.Scopes, scope)
}

func (s *Server) HandleRPC(ctx context.Context, req *RPCRequest, callCtx *CallContext) (*RPCResponse, bool) {
	if req == nil || req.JSONRPC != "2.0" || req.Method == "" {
		return &RPCResponse{
			JSONRPC: "2.0",
			Error:   &RPCError{Code: rpcErrInvalidRequest, Message: "invalid json-rpc 2.0 request"},
		}, true
	}
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if callCtx == nil {
		callCtx = &CallContext{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
		}
	}

	switch req.Method {
	case "initialize":
		if isNotification {
			return nil, false
		}
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}, true

	case "notifications/initialized":
		return nil, false

	case "ping":
		if isNotification {
			return nil, false
		}
		return &RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		if !callCtx.hasScope(ScopeRead) && !hasAnyOpScope(callCtx) {
			return rpcErrorResponse(req.ID, rpcErrForbidden, "scope_denied", string(ErrorCodeScopeDenied)), true
		}
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.listTools(callCtx)},
		}, true

	case "tools/call":
		return s.handleToolCall(ctx, req, callCtx), true

	case "resources/list":
		if !callCtx.hasScope(ScopeRead) {
			return rpcErrorResponse(req.ID, rpcErrForbidden, "scope_denied", string(ErrorCodeScopeDenied)), true
		}
		return &RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resources": []map[string]any{
					{
						"uri":      ResourceURIBlockGoals,
						"name":     "goals",
						"mimeType": "application/json",
					},
					{
						"uri":      ResourceURIBlockMemoryRecent,
						"name":     "recent_memory",
						"mimeType": "application/json",
					},
					{
						"uri":      ResourceURIProjects,
						"name":     "projects",
						"mimeType": "application/json",
					},
				},
			},
		}, true

	case "resources/read":
		if !callCtx.hasScope(ScopeRead) {
			return rpcErrorResponse(req.ID, rpcErrForbidden, "scope_denied", string(ErrorCodeScopeDenied)), true
		}
		return s.handleResourceRead(ctx, req, callCtx), true

	default:
		if isNotification {
			return nil, false
		}
		return rpcErrorResponse(req.ID, rpcErrMethodNotFound, "method not found", "method_not_found"), true
	}
}

func hasAnyOpScope(c *CallContext) bool {
	if !c.EnforceScopes {
		return true
	}
	for _, sc := range c.Scopes {
		if len(sc) > len(ScopeOpPrefix) && sc[:len(ScopeOpPrefix)] == ScopeOpPrefix {
			return true
		}
	}
	return false
}

func (s *Server) listTools(callCtx *CallContext) []map[string]any {
	toolsList := make([]map[string]any, 0, len(s.orderedIDs))
	for _, id := range s.orderedIDs {
		desc := s.allowed[id]
		if callCtx.EnforceScopes && !s.callerCanInvoke(&desc, callCtx) {
			continue
		}
		toolsList = append(toolsList, map[string]any{
			"name":        desc.ID,
			"description": desc.Summary,
			"inputSchema": DescriptorInputSchema(&desc),
		})
	}
	return toolsList
}

func (s *Server) callerCanInvoke(desc *operation.Descriptor, callCtx *CallContext) bool {
	if !callCtx.EnforceScopes {
		return true
	}
	if callCtx.hasScope(ScopeOpPrefix + desc.ID) {
		return true
	}
	return desc.Risk == operation.RiskRead && callCtx.hasScope(ScopeRead)
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      *toolCallMeta   `json:"_meta,omitempty"`
}

type toolCallMeta struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

func (s *Server) handleToolCall(ctx context.Context, req *RPCRequest, callCtx *CallContext) *RPCResponse {
	var params toolCallParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorResponse(req.ID, rpcErrInvalidParams, "invalid tool call parameters", "invalid_params")
		}
	}
	if params.Name == "" {
		return rpcErrorResponse(req.ID, rpcErrInvalidParams, "tool name is required", "invalid_params")
	}
	desc, ok := s.allowed[params.Name]
	if !ok {
		return rpcErrorResponse(req.ID, rpcErrForbidden, fmt.Sprintf("operation %q is not allowlisted", params.Name), string(ErrorCodeOperationForbidden))
	}
	if reason := OperationForbiddenReason(&desc); reason != "" {
		return rpcErrorResponse(req.ID, rpcErrForbidden, reason, string(ErrorCodeOperationForbidden))
	}
	if !s.callerCanInvoke(&desc, callCtx) {
		return rpcErrorResponse(req.ID, rpcErrForbidden, "missing required scope for operation", string(ErrorCodeScopeDenied))
	}
	if (desc.Risk == operation.RiskTrustGrant || desc.Risk == operation.RiskDestructive) && !s.cfg.AllowApprovalGated {
		return rpcErrorResponse(req.ID, rpcErrForbidden, "approval-gated operations are disabled", string(ErrorCodeApprovalRequired))
	}

	idemKey := callCtx.IdempotencyKey
	if idemKey == "" && params.Meta != nil {
		idemKey = params.Meta.IdempotencyKey
	}
	cacheKey := callCtx.Caller.PrincipalID + ":" + desc.ID + ":" + idemKey
	if idemKey != "" {
		if cached, found := s.lookupIdempotency(cacheKey); found {
			return toolResultResponse(req.ID, cached.data)
		}
	}

	args := params.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}

	if callCtx.StdioTransport && desc.Risk != operation.RiskRead {
		if !s.cfg.AllowApprovalGated {
			return rpcErrorResponse(req.ID, rpcErrForbidden, "mutating operations require allow_approval_gated", string(ErrorCodeApprovalRequired))
		}
		if s.daemonProxy == nil {
			return rpcErrorResponse(req.ID, rpcErrUnavailable, "daemon proxy is not configured", string(ErrorCodeDaemonUnavailable))
		}
		data, err := s.daemonProxy.CallTool(ctx, desc.ID, args, idemKey)
		if err != nil {
			code := string(ErrorCodeDaemonUnavailable)
			if fc, ok := fault.CodeOf[ErrorCode](err); ok {
				code = string(fc)
			}
			return rpcErrorResponse(req.ID, rpcErrUnavailable, err.Error(), code)
		}
		if idemKey != "" {
			s.storeIdempotency(cacheKey, data)
		}
		return toolResultResponse(req.ID, data)
	}

	if desc.Risk != operation.RiskRead && s.approvals != nil {
		if err := s.approvals.RequestApproval(ctx, desc.ID, &callCtx.Caller, args, idemKey); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return rpcErrorResponse(req.ID, rpcErrInternal, "request canceled while awaiting approval", "canceled")
			}
			return rpcErrorResponse(req.ID, rpcErrForbidden, err.Error(), string(ErrorCodeApprovalDenied))
		}
	}

	if s.executor == nil {
		return rpcErrorResponse(req.ID, rpcErrInternal, "operation executor is not configured", string(ErrorCodeInternal))
	}
	res, err := s.executor.Execute(ctx, desc.ID, &operation.Call{
		Caller:         callCtx.Caller,
		Input:          args,
		IdempotencyKey: idemKey,
	})
	if err != nil {
		s.logger.WarnContext(ctx, "mcp tool execution failed", "component", "mcp_server", "operation", desc.ID, "error", err)
		return rpcErrorResponse(req.ID, rpcErrInternal, err.Error(), string(ErrorCodeInternal))
	}
	if idemKey != "" {
		s.storeIdempotency(cacheKey, res.Data)
	}
	return toolResultResponse(req.ID, res.Data)
}

func (s *Server) handleResourceRead(ctx context.Context, req *RPCRequest, callCtx *CallContext) *RPCResponse {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
		return rpcErrorResponse(req.ID, rpcErrInvalidParams, "resource uri is required", "invalid_params")
	}
	if params.URI != ResourceURIBlockGoals && params.URI != ResourceURIBlockMemoryRecent && params.URI != ResourceURIProjects {
		return rpcErrorResponse(req.ID, rpcErrForbidden, "resource uri is not allowlisted", string(ErrorCodeOperationForbidden))
	}
	if params.URI == ResourceURIProjects && callCtx.Caller.Class != principal.ClassOwner {
		return rpcErrorResponse(req.ID, rpcErrForbidden, "owner principal required for aura://projects", string(ErrorCodeScopeDenied))
	}
	if s.resources == nil {
		return rpcErrorResponse(req.ID, rpcErrInternal, "resource reader is not configured", string(ErrorCodeInternal))
	}
	data, err := s.resources.ReadResource(ctx, params.URI, &callCtx.Caller)
	if err != nil {
		return rpcErrorResponse(req.ID, rpcErrInternal, err.Error(), string(ErrorCodeInternal))
	}
	return &RPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"contents": []map[string]any{
				{
					"uri":      params.URI,
					"mimeType": "application/json",
					"text":     string(data),
				},
			},
		},
	}
}

func (s *Server) lookupIdempotency(key string) (cachedResult, bool) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	res, ok := s.idemCache[key]
	return res, ok
}

func (s *Server) storeIdempotency(key string, data json.RawMessage) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if _, exists := s.idemCache[key]; exists {
		return
	}
	if len(s.idemOrder) >= maxIdempotencyEntries {
		evict := s.idemOrder[0]
		s.idemOrder = s.idemOrder[1:]
		delete(s.idemCache, evict)
	}
	s.idemOrder = append(s.idemOrder, key)
	s.idemCache[key] = cachedResult{data: slices.Clone(data)}
}

func toolResultResponse(id, data json.RawMessage) *RPCResponse {
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	var structured any
	if err := json.Unmarshal(data, &structured); err != nil {
		structured = string(data)
	}
	return &RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": string(data),
				},
			},
			"structuredContent": structured,
		},
	}
}

func rpcErrorResponse(id json.RawMessage, code int, message, errCode string) *RPCResponse {
	return &RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: message,
			Data:    map[string]any{"code": errCode},
		},
	}
}

func DescriptorInputSchema(desc *operation.Descriptor) map[string]any {
	props := make(map[string]any, len(desc.Params))
	var required []string
	for i := range desc.Params {
		p := &desc.Params[i]
		prop := map[string]any{
			"type":        paramJSONType(p.Kind),
			"description": p.Summary,
		}
		if p.Kind == operation.KindStrings {
			prop["items"] = map[string]any{"type": "string"}
		}
		if len(p.Enum) > 0 {
			vals := make([]string, 0, len(p.Enum))
			for _, ev := range p.Enum {
				vals = append(vals, ev.Value)
			}
			prop["enum"] = vals
		}
		props[p.Name] = maps.Clone(prop)
		if p.Required {
			required = append(required, p.Name)
		}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func paramJSONType(kind operation.ParamKind) string {
	switch kind {
	case operation.KindInteger:
		return "integer"
	case operation.KindBoolean:
		return "boolean"
	case operation.KindStrings:
		return "array"
	case operation.KindJSON:
		return "object"
	default:
		return "string"
	}
}
