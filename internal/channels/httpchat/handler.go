package httpchat

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	routeModels          = "/v1/models"
	routeChatCompletions = "/v1/chat/completions"
	routeMCP             = "/v1/mcp"

	authorizationHeader = "Authorization"
	bearerScheme        = "Bearer"
	contentTypeJSON     = "application/json"
	overloadRetryAfter  = "1"
)

type Key struct {
	ID                   string
	Digest               string
	PersonaID            string
	Class                principal.Class
	Scopes               []string
	MaxRequestsPerMinute int
	DailyBudgetMicros    int64
	CreatedAt            time.Time
	ExpiresAt            time.Time
	Revoked              bool
	// PersonaMissing marks a key whose persona can no longer serve it.
	PersonaMissing bool
}

type KeyStore interface {
	GetByID(ctx context.Context, id string) (Key, bool, error)
}

type CapabilityVerifier interface {
	VerifyAndConsume(ctx context.Context, rawToken, expectedAudience, requiredScope string) (delegation.VerifiedToken, error)
}

type Principal struct {
	ID                   string
	Class                principal.Class
	PersonaID            string
	KeyID                string
	Scopes               []string
	MaxRequestsPerMinute int
	DailyBudgetMicros    int64
	KeyCreatedAt         time.Time
	ActorChain           []string
	TaskID               string
	GrantID              string
	Tainted              bool
	TaintSource          string
	Delegated            bool
}

func (p *Principal) HasScope(scope string) bool {
	return p != nil && slices.Contains(p.Scopes, scope)
}

type MCPHandler interface {
	ServeMCP(w http.ResponseWriter, r *http.Request, caller *Principal)
}

type Call struct {
	Principal Principal
	Body      []byte
}

type ChatHandler interface {
	ServeChat(w http.ResponseWriter, r *http.Request, call *Call)
}

type Options struct {
	Keys                   KeyStore
	Capabilities           CapabilityVerifier
	Chat                   ChatHandler
	Replies                RepliesHandler
	DurableApprovals       DurableApprovalsHandler
	ClarificationStore     durable.ClarificationStore
	ClarificationResolver  durable.ClarificationResolver
	CommandCenter          cc.ControlService
	CommandCenterKeepalive time.Duration
	Team                   TeamService
	TeamKeepalive          time.Duration
	MCP                    MCPHandler
	A2A                    A2AHandler
	A2ATokens              A2ATokenExchanger
	HaltGate               halt.Gate
	MaxBodyBytes           int64
	RequestsPerMinute      int
	MaxConcurrentPerKey    int
	Now                    func() time.Time
	Logger                 *slog.Logger
}

type route struct {
	method     string
	methods    []string
	authExempt bool
	skipSlots  bool
	serve      func(w http.ResponseWriter, r *http.Request, caller *Principal)
}

type Handler struct {
	keys                   KeyStore
	capabilities           CapabilityVerifier
	routes                 map[string]route
	durableApprovals       DurableApprovalsHandler
	clarificationStore     durable.ClarificationStore
	clarificationResolver  durable.ClarificationResolver
	commandCenter          cc.ControlService
	commandCenterKeepalive time.Duration
	team                   TeamService
	teamKeepalive          time.Duration
	haltGate               halt.Gate
	sseSlots               *slotTable
	maxBodyBytes           int64
	now                    func() time.Time
	limiter                *rateLimiter
	slots                  *slotTable
	logger                 *slog.Logger
}

func NewHandler(opts *Options) (*Handler, error) {
	switch {
	case opts == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "handler options must not be nil")
	case opts.Keys == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "key store must not be nil")
	case opts.MaxBodyBytes < 1:
		return nil, fault.New(ErrorCodeInvalidArgument, "body bound must be positive")
	case opts.RequestsPerMinute < 1:
		return nil, fault.New(ErrorCodeInvalidArgument, "request rate must be positive")
	case opts.MaxConcurrentPerKey < 1:
		return nil, fault.New(ErrorCodeInvalidArgument, "concurrency limit must be positive")
	case opts.Logger == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "logger must not be nil")
	}
	ccKeepalive := opts.CommandCenterKeepalive
	if ccKeepalive <= 0 {
		ccKeepalive = defaultCommandCenterKeepalive
	}
	teamKeepalive := opts.TeamKeepalive
	if teamKeepalive <= 0 {
		teamKeepalive = defaultTeamKeepalive
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	h := &Handler{
		keys:                   opts.Keys,
		capabilities:           opts.Capabilities,
		routes:                 map[string]route{routeModels: {method: http.MethodGet, serve: serveModels}},
		clarificationStore:     opts.ClarificationStore,
		clarificationResolver:  opts.ClarificationResolver,
		commandCenter:          opts.CommandCenter,
		commandCenterKeepalive: ccKeepalive,
		team:                   opts.Team,
		teamKeepalive:          teamKeepalive,
		haltGate:               opts.HaltGate,
		sseSlots:               newSlotTable(maxSSEStreamsPerKey),
		maxBodyBytes:           opts.MaxBodyBytes,
		now:                    nowFn,
		limiter:                newRateLimiter(opts.RequestsPerMinute),
		slots:                  newSlotTable(opts.MaxConcurrentPerKey),
		logger:                 opts.Logger,
	}
	if opts.Chat != nil {
		chat := opts.Chat
		h.routes[routeChatCompletions] = route{
			method: http.MethodPost,
			serve:  func(w http.ResponseWriter, r *http.Request, caller *Principal) { h.serveChat(chat, w, r, caller) },
		}
	}
	if opts.Replies != nil {
		h.routes[routeHandoffReplies] = route{method: http.MethodGet, serve: opts.Replies.ServeReplies}
	}
	if opts.DurableApprovals != nil {
		h.durableApprovals = opts.DurableApprovals
		h.routes[routeApprovals] = route{
			method:    http.MethodGet,
			skipSlots: true,
			serve:     opts.DurableApprovals.ServeList,
		}
	}
	if opts.MCP != nil {
		mcpHandler := opts.MCP
		h.routes[routeMCP] = route{
			methods:   []string{http.MethodPost, http.MethodGet, http.MethodDelete},
			skipSlots: true,
			serve:     mcpHandler.ServeMCP,
		}
	}
	if opts.A2A != nil {
		a2aHandler := opts.A2A
		h.routes[routeA2AAgentCard] = route{
			method:     http.MethodGet,
			authExempt: true,
			skipSlots:  true,
			serve: func(w http.ResponseWriter, r *http.Request, _ *Principal) {
				a2aHandler.ServeAgentCard(w, r)
			},
		}
		h.routes[routeA2ARPC] = route{
			method:    http.MethodPost,
			skipSlots: true,
			serve:     a2aHandler.ServeA2A,
		}
	}
	if opts.A2ATokens != nil {
		exchanger := opts.A2ATokens
		tokenLimiter := newRateLimiter(defaultA2ACardRPM)
		h.routes[routeA2AExchange] = route{
			method:     http.MethodPost,
			authExempt: true,
			skipSlots:  true,
			serve: func(w http.ResponseWriter, r *http.Request, _ *Principal) {
				serveA2ATokenExchange(w, r, exchanger, tokenLimiter, h.maxBodyBytes)
			},
		}
	}
	return h, nil
}

func (h *Handler) matchRoute(path string) (route, bool) {
	if target, ok := h.routes[path]; ok {
		return target, true
	}
	if target, ok := h.matchClarificationRoute(path); ok {
		return target, true
	}
	if h.commandCenter != nil {
		if target, ok := h.matchCommandCenterRoute(path); ok {
			return target, true
		}
	}
	if h.team != nil {
		if target, ok := h.matchTeamRoute(path); ok {
			return target, true
		}
	}
	if h.durableApprovals == nil || !strings.HasPrefix(path, routeApprovalsPrefix) {
		return route{}, false
	}
	rest := strings.TrimPrefix(path, routeApprovalsPrefix)
	if rest == "" {
		return route{}, false
	}
	tokenID, tail, hasSlash := strings.Cut(rest, "/")
	if tokenID == "" {
		return route{}, false
	}
	if !hasSlash {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.durableApprovals.ServeShow(w, r, caller, tokenID)
			},
		}, true
	}
	if tail == "resolve" {
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.durableApprovals.ServeResolve(w, r, caller, tokenID)
			},
		}, true
	}
	return route{}, false
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	target, mounted := h.matchRoute(r.URL.Path)
	if !mounted {
		h.reject(ctx, w, &errNotFound, "route")
		return
	}
	if !target.allowsMethod(r.Method) {
		w.Header().Set("Allow", target.allowHeader())
		h.reject(ctx, w, &errMethodNotAllowed, "method")
		return
	}
	if target.authExempt {
		target.serve(w, r, nil)
		return
	}
	caller, slotKey, spec, reason := h.authenticate(r)
	if spec != nil {
		h.reject(ctx, w, spec, reason)
		return
	}
	if !target.skipSlots {
		if !h.slots.acquire(slotKey) {
			w.Header().Set("Retry-After", overloadRetryAfter)
			h.reject(ctx, w, &errRuntimeOverloaded, "concurrency")
			return
		}
		defer h.slots.release(slotKey)
	}
	if allowed, wait := h.limiter.allow(slotKey, time.Now()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)))
		h.reject(ctx, w, &errRateLimited, "rate")
		return
	}
	target.serve(w, r, &caller)
}

func (h *Handler) authenticate(r *http.Request) (caller Principal, slotKey string, spec *errorSpec, reason string) {
	presented, ok := bearerToken(r)
	if !ok {
		return Principal{}, "", &errInvalidAPIKey, "missing_key"
	}
	if strings.HasPrefix(presented, delegation.CapabilityPrefix) {
		if h.capabilities == nil {
			return Principal{}, "", &errInvalidAPIKey, "delegation_unavailable"
		}
		expectedAud, allowed := expectedDelegationTarget(r.URL.Path)
		if !allowed {
			return Principal{}, "", &errInvalidAPIKey, "delegation_route_denied"
		}
		verified, err := h.capabilities.VerifyAndConsume(r.Context(), presented, expectedAud, "")
		if err != nil {
			if fault.HasCode(err, delegation.ErrorCodeHalted) {
				return Principal{}, "", &errDelegationHalted, "delegation_halted"
			}
			return Principal{}, "", &errInvalidAPIKey, "delegation_invalid"
		}
		if r.URL.Path == routeA2ARPC && !hasAnyValidA2AScope(verified.Scopes) {
			return Principal{}, "", &errInvalidAPIKey, "delegation_scope_invalid"
		}
		class := principal.ClassOwner
		if r.URL.Path == routeA2ARPC {
			class = principal.ClassTrusted
		}
		p := Principal{
			ID:          verified.OwnerID,
			Class:       class,
			KeyID:       verified.JTI,
			Scopes:      slices.Clone(verified.Scopes),
			ActorChain:  slices.Clone(verified.ActorChain),
			TaskID:      verified.TaskID,
			GrantID:     verified.GrantID,
			Tainted:     verified.Tainted,
			TaintSource: verified.TaintSource,
			Delegated:   true,
		}
		return p, verified.GrantID, nil, ""
	}
	id, err := ParseKey(presented)
	if err != nil {
		return Principal{}, "", &errInvalidAPIKey, "malformed_key"
	}
	key, found, err := h.keys.GetByID(r.Context(), id)
	switch {
	case err != nil:
		h.logger.ErrorContext(r.Context(), "http api key lookup failed", "component", "http", "error", err)
		return Principal{}, "", &errInternal, "key_lookup"
	case !found:
		return Principal{}, "", &errInvalidAPIKey, "unknown_key"
	case !VerifyKey(presented, key.Digest):
		return Principal{}, "", &errInvalidAPIKey, "digest_mismatch"
	case key.Revoked:
		return Principal{}, "", &errInvalidAPIKey, "revoked_key"
	case !key.ExpiresAt.IsZero() && !h.now().UTC().Before(key.ExpiresAt.UTC()):
		return Principal{}, "", &errInvalidAPIKey, "expired_key"
	case key.PersonaMissing:
		return Principal{}, "", &errKeyPersonaMissing, "persona_missing"
	}
	return principalFor(&key), key.ID, nil, ""
}

func expectedDelegationTarget(path string) (audience string, allowed bool) {
	switch path {
	case routeMCP:
		return routeMCP, true
	case routeA2ARPC:
		return routeA2ARPC, true
	default:
		return "", false
	}
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values(authorizationHeader)
	if len(values) != 1 {
		return "", false
	}
	scheme, token, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, bearerScheme) || token == "" {
		return "", false
	}
	return token, true
}

func principalFor(key *Key) Principal {
	id := principal.Namespaced(principal.ChannelHTTP, key.ID)
	if key.Class == principal.ClassOwner {
		id = principal.OwnerID
	}
	return Principal{
		ID:                   id,
		Class:                key.Class,
		PersonaID:            key.PersonaID,
		KeyID:                key.ID,
		Scopes:               slices.Clone(key.Scopes),
		MaxRequestsPerMinute: key.MaxRequestsPerMinute,
		DailyBudgetMicros:    key.DailyBudgetMicros,
		KeyCreatedAt:         key.CreatedAt,
	}
}

func (rt route) allowsMethod(method string) bool {
	if len(rt.methods) > 0 {
		return slices.Contains(rt.methods, method)
	}
	return method == rt.method
}

func (rt route) allowHeader() string {
	if len(rt.methods) > 0 {
		return strings.Join(rt.methods, ", ")
	}
	return rt.method
}

func (h *Handler) serveChat(chat ChatHandler, w http.ResponseWriter, r *http.Request, caller *Principal) {
	ctx := r.Context()
	if h.haltGate != nil {
		if halted, err := h.haltGate.IsHalted(ctx, principal.OwnerID); err != nil || halted {
			h.reject(ctx, w, &errAuraStopped, "aura_stopped")
			return
		}
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		h.reject(ctx, w, &errUnsupportedMediaType, "content_type")
		return
	}
	if r.ContentLength > h.maxBodyBytes {
		h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
			return
		}
		h.reject(ctx, w, &errInvalidRequest, "body_unreadable")
		return
	}
	chat.ServeChat(w, r, &Call{Principal: *caller, Body: body})
}

func (h *Handler) reject(ctx context.Context, w http.ResponseWriter, spec *errorSpec, reason string) {
	h.logger.WarnContext(ctx, "http request rejected", "component", "http", "reason", reason, "status", spec.status)
	writeError(w, spec)
}

func serveModels(w http.ResponseWriter, _ *http.Request, caller *Principal) {
	writeJSON(w, http.StatusOK, &modelList{
		Object: "list",
		Data:   []model{{ID: caller.PersonaID, Object: "model", Created: caller.KeyCreatedAt.Unix(), OwnedBy: "aura"}},
	})
}

type modelList struct {
	Object string  `json:"object"`
	Data   []model `json:"data"`
}

type model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}
