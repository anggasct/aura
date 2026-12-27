package httpchat

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

const (
	routeA2AAgentCard = "/.well-known/agent-card.json"
	routeA2ARPC       = "/v1/a2a"
	routeA2AExchange  = "/v1/a2a/token"

	A2AScopeInvoke          = "a2a:invoke"
	A2AScopeProjectReadPref = "a2a:project:read:"
	A2AScopeViewReadPref    = "a2a:view:read:"
	A2AScopeCalendarFree    = "a2a:calendar:freebusy"
	A2AScopeMessageLeave    = "a2a:message:leave"

	defaultA2ACardRPM       = 60
	defaultA2ARPCMaxPayload = int64(131072)
	defaultA2AMaxConcurrent = 4
	defaultA2ARPCPerMinute  = 60
	maxTrackedA2ATasks      = 1024
	maxLeaveMessageBody     = 8192
	maxLeaveMessageSubject  = 200
)

type A2ATokenExchangeRequest struct {
	Assertion  string   `json:"assertion"`
	GrantID    string   `json:"grant_id,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	TTLSeconds int      `json:"ttl_seconds,omitempty"`
}

type A2ATokenExchangeResponse struct {
	Token     string    `json:"token"`
	JTI       string    `json:"jti"`
	GrantID   string    `json:"grant_id"`
	Audience  string    `json:"audience"`
	Scopes    []string  `json:"scopes"`
	ExpiresAt time.Time `json:"expires_at"`
}

type A2ATokenExchanger interface {
	ExchangePeerAssertion(ctx context.Context, req *A2ATokenExchangeRequest) (A2ATokenExchangeResponse, error)
}

type A2AProjectSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status,omitempty"`
}

type A2AViewSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind,omitempty"`
	BodyText  string `json:"body_text,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type A2AFreeBusySlot struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	Status string `json:"status"`
}

type A2ALeaveMessageRequest struct {
	OwnerID   string
	PeerID    string
	GrantID   string
	FromLabel string
	Subject   string
	Body      string
}

type A2AScopedDataPort interface {
	ReadProject(ctx context.Context, ownerID, projectID string) (A2AProjectSummary, bool, error)
	ReadView(ctx context.Context, ownerID, viewID string) (A2AViewSummary, bool, error)
	CalendarFreeBusy(ctx context.Context, ownerID string, from, to time.Time) ([]A2AFreeBusySlot, error)
	LeaveInboxMessage(ctx context.Context, req *A2ALeaveMessageRequest) (string, error)
}

func isValidScopedA2AScope(scope string) bool {
	if scope == A2AScopeCalendarFree || scope == A2AScopeMessageLeave {
		return true
	}
	if strings.HasPrefix(scope, A2AScopeProjectReadPref) && len(scope) > len(A2AScopeProjectReadPref) {
		return true
	}
	if strings.HasPrefix(scope, A2AScopeViewReadPref) && len(scope) > len(A2AScopeViewReadPref) {
		return true
	}
	return false
}

func hasAnyValidA2AScope(scopes []string) bool {
	for _, s := range scopes {
		if s == A2AScopeInvoke || isValidScopedA2AScope(s) {
			return true
		}
	}
	return false
}

func serveA2ATokenExchange(w http.ResponseWriter, r *http.Request, exchanger A2ATokenExchanger, limiter *rateLimiter, maxBody int64) {
	ip := clientIP(r.RemoteAddr)
	if allowed, wait := limiter.allow(ip, time.Now()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
		writeError(w, &errRateLimited)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		writeError(w, &errUnsupportedMediaType)
		return
	}
	if maxBody <= 0 {
		maxBody = defaultA2ARPCMaxPayload
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, &errRequestTooLarge)
			return
		}
		writeError(w, &errInvalidRequest)
		return
	}
	var req A2ATokenExchangeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, &errBodyNotJSON)
		return
	}
	resp, err := exchanger.ExchangePeerAssertion(r.Context(), &req)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		status := http.StatusUnauthorized
		errCode := "a2a_token_exchange_failed"
		if code, ok := fault.CodeString(err); ok {
			switch code {
			case "a2a_peer_not_approved", "scope_denied", "a2a_grant_revoked":
				status = http.StatusForbidden
				errCode = code
			}
		}
		writeJSONStatus(w, status, map[string]any{
			"error": map[string]any{"code": errCode, "message": err.Error()},
		})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeJSONStatus(w, http.StatusOK, resp)
}

type A2AHandler interface {
	ServeAgentCard(w http.ResponseWriter, r *http.Request)
	ServeA2A(w http.ResponseWriter, r *http.Request, caller *Principal)
}

type A2APersonas interface {
	Lookup(id string) (agent.Definition, bool)
	ExposedA2APersonas() []agent.Definition
}

type A2ATaskLedger interface {
	RecordInboundTask(ctx context.Context, id, personaID, state string, at time.Time) error
	UpdateInboundTaskState(ctx context.Context, id, state string, at time.Time) error
}

type A2ATransportOptions struct {
	Personas        A2APersonas
	Runtime         turn.AgentRuntime
	Sessions        SessionStore
	Budgets         access.BudgetGate
	KeyBudgets      KeyBudgetChecker
	Bots            access.BotGate
	Evals           access.EvalGate
	Ledger          A2ATaskLedger
	ScopedData      A2AScopedDataPort
	Location        *time.Location
	AnswerTexts     func(events []turn.Event) []string
	MaxPayloadBytes int64
	MaxConcurrent   int
	RPM             int
}

type A2ATransport struct {
	personas        A2APersonas
	runtime         turn.AgentRuntime
	sessions        SessionStore
	budgets         access.BudgetGate
	keyBudgets      KeyBudgetChecker
	bots            access.BotGate
	evals           access.EvalGate
	ledger          A2ATaskLedger
	scopedData      A2AScopedDataPort
	location        *time.Location
	answerTexts     func(events []turn.Event) []string
	maxPayloadBytes int64
	cardLimiter     *rateLimiter
	rpcLimiter      *rateLimiter
	rpcSlots        *slotTable

	mu             sync.Mutex
	perKeyLimiters map[string]*rateLimiter
	tasks          map[string]*a2aTaskRecord
	taskOrder      []string

	activeMu      sync.Mutex
	activeSeq     uint64
	activeByGrant map[string]map[uint64]context.CancelFunc
	activeByActor map[string]map[uint64]context.CancelFunc
}

type a2aTaskRecord struct {
	ID        string          `json:"id"`
	KeyID     string          `json:"-"`
	PersonaID string          `json:"persona_id"`
	State     string          `json:"state"`
	Output    json.RawMessage `json:"output,omitempty"`
	Tainted   bool            `json:"tainted"`
}

var (
	_ A2AHandler                      = (*A2ATransport)(nil)
	_ delegation.RevocationCancelHook = (*A2ATransport)(nil)
)

func NewA2ATransport(opts *A2ATransportOptions) (*A2ATransport, error) {
	if opts == nil || opts.Personas == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "a2a transport requires a persona directory")
	}
	maxPayload := opts.MaxPayloadBytes
	if maxPayload < 1 {
		maxPayload = defaultA2ARPCMaxPayload
	}
	maxConc := opts.MaxConcurrent
	if maxConc < 1 {
		maxConc = defaultA2AMaxConcurrent
	}
	rpm := opts.RPM
	if rpm < 1 {
		rpm = defaultA2ARPCPerMinute
	}
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	return &A2ATransport{
		personas:        opts.Personas,
		runtime:         opts.Runtime,
		sessions:        opts.Sessions,
		budgets:         opts.Budgets,
		keyBudgets:      opts.KeyBudgets,
		bots:            opts.Bots,
		evals:           opts.Evals,
		ledger:          opts.Ledger,
		scopedData:      opts.ScopedData,
		location:        loc,
		answerTexts:     opts.AnswerTexts,
		maxPayloadBytes: maxPayload,
		cardLimiter:     newRateLimiter(defaultA2ACardRPM),
		rpcLimiter:      newRateLimiter(rpm),
		rpcSlots:        newSlotTable(maxConc),
		perKeyLimiters:  make(map[string]*rateLimiter),
		tasks:           make(map[string]*a2aTaskRecord),
		activeByGrant:   make(map[string]map[uint64]context.CancelFunc),
		activeByActor:   make(map[string]map[uint64]context.CancelFunc),
	}, nil
}

func (t *A2ATransport) registerActiveRequest(ctx context.Context, grantID string, actorChain []string) (reqCtx context.Context, cleanup func()) {
	reqCtx, cancel := context.WithCancel(ctx)
	t.activeMu.Lock()
	t.activeSeq++
	id := t.activeSeq
	if grantID != "" {
		if t.activeByGrant[grantID] == nil {
			t.activeByGrant[grantID] = make(map[uint64]context.CancelFunc)
		}
		t.activeByGrant[grantID][id] = cancel
	}
	for _, actor := range actorChain {
		if actor == "" {
			continue
		}
		if t.activeByActor[actor] == nil {
			t.activeByActor[actor] = make(map[uint64]context.CancelFunc)
		}
		t.activeByActor[actor][id] = cancel
	}
	t.activeMu.Unlock()
	cleanup = func() {
		cancel()
		t.activeMu.Lock()
		if grantID != "" {
			if m := t.activeByGrant[grantID]; m != nil {
				delete(m, id)
				if len(m) == 0 {
					delete(t.activeByGrant, grantID)
				}
			}
		}
		for _, actor := range actorChain {
			if m := t.activeByActor[actor]; m != nil {
				delete(m, id)
				if len(m) == 0 {
					delete(t.activeByActor, actor)
				}
			}
		}
		t.activeMu.Unlock()
	}
	return reqCtx, cleanup
}

func (t *A2ATransport) OnGrantsRevoked(_ context.Context, grantIDs []string) error {
	if t == nil {
		return fault.New(ErrorCodeInvalidArgument, "a2a transport is nil")
	}
	if len(grantIDs) == 0 {
		return nil
	}
	var cancels []context.CancelFunc
	t.activeMu.Lock()
	for _, gid := range grantIDs {
		for _, fn := range t.activeByGrant[gid] {
			cancels = append(cancels, fn)
		}
		delete(t.activeByGrant, gid)
	}
	t.activeMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return nil
}

func (t *A2ATransport) CancelActor(actorID string) {
	if t == nil || strings.TrimSpace(actorID) == "" {
		return
	}
	var cancels []context.CancelFunc
	t.activeMu.Lock()
	for _, fn := range t.activeByActor[actorID] {
		cancels = append(cancels, fn)
	}
	delete(t.activeByActor, actorID)
	t.activeMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (t *A2ATransport) ServeAgentCard(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r.RemoteAddr)
	if allowed, wait := t.cardLimiter.allow(ip, time.Now()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
		writeError(w, &errRateLimited)
		return
	}
	exposed := t.personas.ExposedA2APersonas()
	if len(exposed) == 0 {
		writeError(w, &errNotFound)
		return
	}
	skills := make([]map[string]any, 0, len(exposed))
	for i := range exposed {
		p := &exposed[i]
		skillIDs := []string{p.ID}
		if p.A2A != nil && len(p.A2A.Skills) > 0 {
			skillIDs = p.A2A.Skills
		}
		for _, sid := range skillIDs {
			skills = append(skills, map[string]any{
				"id":          sid,
				"name":        p.Name,
				"description": p.Description,
				"persona_id":  p.ID,
			})
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"name":        "aura",
		"description": "Aura A2A Federation Endpoint",
		"url":         routeA2ARPC,
		"version":     "1.0.0",
		"authentication": map[string]any{
			"schemes": []string{"Bearer"},
		},
		"skills": skills,
	})
}

func (t *A2ATransport) ServeA2A(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if caller == nil {
		writeError(w, &errInvalidAPIKey)
		return
	}
	if !hasAnyValidA2AScope(caller.Scopes) {
		writeScopeDenied(w, "a2a:invoke scope required")
		return
	}
	if caller.Class == principal.ClassOwner {
		writeJSONStatus(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{"code": "policy_denied", "message": "owner-class API keys are forbidden on /v1/a2a"},
		})
		return
	}
	a2aPrincipalID := "a2a:" + caller.KeyID
	if !t.rpcSlots.acquire(a2aPrincipalID) {
		w.Header().Set("Retry-After", overloadRetryAfter)
		writeError(w, &errRuntimeOverloaded)
		return
	}
	defer t.rpcSlots.release(a2aPrincipalID)

	if allowed, wait := t.rpcLimiter.allow(a2aPrincipalID, time.Now()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
		writeError(w, &errRateLimited)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		writeError(w, &errUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, t.maxPayloadBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, &errRequestTooLarge)
			return
		}
		writeError(w, &errInvalidRequest)
		return
	}
	var rpcReq struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}
	if err := json.Unmarshal(body, &rpcReq); err != nil || rpcReq.JSONRPC != "2.0" || rpcReq.Method == "" {
		writeError(w, &errBodyNotJSON)
		return
	}

	reqCtx, cleanup := t.registerActiveRequest(r.Context(), caller.GrantID, caller.ActorChain)
	defer cleanup()
	r = r.WithContext(reqCtx)

	switch rpcReq.Method {
	case "projects/read":
		t.handleScopedProjectRead(w, r, caller, rpcReq.ID, rpcReq.Params)
		return
	case "views/read":
		t.handleScopedViewRead(w, r, caller, rpcReq.ID, rpcReq.Params)
		return
	case "calendar/freebusy":
		t.handleScopedCalendarFreeBusy(w, r, caller, rpcReq.ID, rpcReq.Params)
		return
	case "messages/leave":
		t.handleScopedMessageLeave(w, r, caller, rpcReq.ID, rpcReq.Params)
		return
	}

	if !caller.HasScope(A2AScopeInvoke) {
		writeScopeDenied(w, "a2a:invoke scope required")
		return
	}
	persona, botVersionID, ok, fromServing, lErr := lookupServingPersona(reqCtx, t.personas, caller.PersonaID, caller.Class)
	if lErr != nil {
		writeError(w, &errInternal)
		return
	}
	if (!ok || !persona.ExposesA2A()) && caller.Delegated && caller.PersonaID == "" {
		exposed := t.personas.ExposedA2APersonas()
		if len(exposed) > 0 {
			persona, botVersionID, ok, fromServing, lErr = lookupServingPersona(r.Context(), t.personas, exposed[0].ID, caller.Class)
			if lErr != nil {
				writeError(w, &errInternal)
				return
			}
		}
	}
	if !ok || (fromServing && !persona.Enabled) || !persona.ExposesA2A() {
		writeJSONStatus(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{"code": "persona_not_exposed", "message": "persona is not exposed for A2A federation"},
		})
		return
	}
	if !persona.Admits(caller.Class) {
		writeError(w, &errAudienceDenied)
		return
	}

	if t.bots != nil && caller.Class != principal.ClassOwner {
		blocked, bErr := t.bots.IsBlocked(reqCtx, persona.ID, a2aPrincipalID)
		if bErr == nil && !blocked && caller.ID != "" && caller.ID != a2aPrincipalID {
			blocked, bErr = t.bots.IsBlocked(reqCtx, persona.ID, caller.ID)
		}
		if bErr != nil {
			writeError(w, &errInternal)
			return
		}
		if blocked {
			writeError(w, &errBlocked)
			return
		}
	}
	effectiveRPM := caller.MaxRequestsPerMinute
	if caller.Class != principal.ClassOwner && effectiveRPM == 0 && (t.bots != nil || persona.IsBot()) {
		if t.bots != nil {
			res, pErr := t.bots.CheckPaceOnly(reqCtx, persona.ID, a2aPrincipalID, agent.DefaultBotPacePerMinute)
			if pErr != nil {
				writeError(w, &errInternal)
				return
			}
			switch res.Outcome {
			case access.BotOutcomeBlocked:
				writeError(w, &errBlocked)
				return
			case access.BotOutcomeSilent, access.BotOutcomeDailyLimit:
				writeError(w, &errBudgetExhausted)
				return
			case access.BotOutcomeRateLimited:
				w.Header().Set("Retry-After", strconv.Itoa(max(int(res.RetryAfter/time.Second), 1)))
				writeError(w, &errRateLimited)
				return
			case access.BotOutcomeAllowed:
			}
		} else {
			effectiveRPM = agent.DefaultBotPacePerMinute
		}
	}
	if effectiveRPM > 0 {
		t.mu.Lock()
		lim, ok := t.perKeyLimiters[caller.KeyID]
		if !ok || int(lim.capacity) != effectiveRPM {
			if len(t.perKeyLimiters) >= maxTrackedA2ATasks {
				clear(t.perKeyLimiters)
			}
			lim = newRateLimiter(effectiveRPM)
			t.perKeyLimiters[caller.KeyID] = lim
		}
		t.mu.Unlock()
		if allowed, wait := lim.allow(caller.KeyID, time.Now()); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
			writeError(w, &errRateLimited)
			return
		}
	}
	if caller.DailyBudgetMicros > 0 && t.keyBudgets != nil {
		allowed, err := t.keyBudgets.AllowDailyBudget(reqCtx, caller.KeyID, caller.DailyBudgetMicros)
		if err != nil {
			writeError(w, &errInternal)
			return
		}
		if !allowed {
			writeError(w, &errBudgetExhausted)
			return
		}
	}

	switch rpcReq.Method {
	case "tasks/send":
		t.handleTasksSend(w, r, caller, a2aPrincipalID, &persona, botVersionID, rpcReq.ID, rpcReq.Params)
	case "tasks/get":
		t.handleTasksGet(w, caller, rpcReq.ID, rpcReq.Params)
	case "tasks/cancel":
		t.handleTasksCancel(w, r, caller, rpcReq.ID, rpcReq.Params)
	default:
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcReq.ID,
			"error":   map[string]any{"code": -32601, "message": "method not found"},
		})
	}
}

func (t *A2ATransport) handleScopedProjectRead(w http.ResponseWriter, r *http.Request, caller *Principal, rpcID, rawParams json.RawMessage) {
	var params struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	pid := strings.TrimSpace(params.ProjectID)
	if !caller.HasScope(A2AScopeProjectReadPref + pid) {
		writeScopeDenied(w, "scope "+A2AScopeProjectReadPref+pid+" required")
		return
	}
	if t.scopedData == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"code": "unavailable", "message": "project data store is unavailable"},
		})
		return
	}
	ownerID := cmp.Or(strings.TrimSpace(caller.ID), principal.OwnerID)
	proj, found, err := t.scopedData.ReadProject(r.Context(), ownerID, pid)
	if err != nil {
		writeError(w, &errInternal)
		return
	}
	if !found {
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"error":   map[string]any{"code": -32004, "message": "project not found"},
		})
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  proj,
	})
}

func (t *A2ATransport) handleScopedViewRead(w http.ResponseWriter, r *http.Request, caller *Principal, rpcID, rawParams json.RawMessage) {
	var params struct {
		ViewID string `json:"view_id"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.ViewID) == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	vid := strings.TrimSpace(params.ViewID)
	if !caller.HasScope(A2AScopeViewReadPref + vid) {
		writeScopeDenied(w, "scope "+A2AScopeViewReadPref+vid+" required")
		return
	}
	if t.scopedData == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"code": "unavailable", "message": "view data store is unavailable"},
		})
		return
	}
	ownerID := cmp.Or(strings.TrimSpace(caller.ID), principal.OwnerID)
	view, found, err := t.scopedData.ReadView(r.Context(), ownerID, vid)
	if err != nil {
		writeError(w, &errInternal)
		return
	}
	if !found {
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"error":   map[string]any{"code": -32004, "message": "view not found"},
		})
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  view,
	})
}

func (t *A2ATransport) handleScopedCalendarFreeBusy(w http.ResponseWriter, r *http.Request, caller *Principal, rpcID, rawParams json.RawMessage) {
	if !caller.HasScope(A2AScopeCalendarFree) {
		writeScopeDenied(w, "scope "+A2AScopeCalendarFree+" required")
		return
	}
	var params struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if len(rawParams) > 0 {
		if err := json.Unmarshal(rawParams, &params); err != nil {
			writeError(w, &errInvalidRequest)
			return
		}
	}
	now := time.Now().UTC()
	from := now
	if strings.TrimSpace(params.From) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(params.From))
		if err != nil {
			writeError(w, &errInvalidRequest)
			return
		}
		from = parsed.UTC()
	}
	to := from.Add(7 * 24 * time.Hour)
	if strings.TrimSpace(params.To) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(params.To))
		if err != nil {
			writeError(w, &errInvalidRequest)
			return
		}
		to = parsed.UTC()
	}
	if !to.After(from) || to.Sub(from) > 31*24*time.Hour {
		writeError(w, &errInvalidRequest)
		return
	}
	if t.scopedData == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"code": "unavailable", "message": "calendar free/busy source is unavailable"},
		})
		return
	}
	ownerID := cmp.Or(strings.TrimSpace(caller.ID), principal.OwnerID)
	slots, err := t.scopedData.CalendarFreeBusy(r.Context(), ownerID, from, to)
	if err != nil {
		if fault.HasCode(err, ErrorCodeCalendarNotConfigured) {
			writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
				"error": map[string]any{"code": string(ErrorCodeCalendarNotConfigured), "message": err.Error()},
			})
			return
		}
		writeError(w, &errInternal)
		return
	}
	if slots == nil {
		slots = []A2AFreeBusySlot{}
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result": map[string]any{
			"from":  from.Format(time.RFC3339),
			"to":    to.Format(time.RFC3339),
			"slots": slots,
		},
	})
}

func (t *A2ATransport) handleScopedMessageLeave(w http.ResponseWriter, r *http.Request, caller *Principal, rpcID, rawParams json.RawMessage) {
	if !caller.HasScope(A2AScopeMessageLeave) {
		writeScopeDenied(w, "scope "+A2AScopeMessageLeave+" required")
		return
	}
	var params struct {
		From    string `json:"from,omitempty"`
		Subject string `json:"subject,omitempty"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil {
		writeError(w, &errInvalidRequest)
		return
	}
	body := strings.TrimSpace(params.Body)
	if body == "" || len(body) > maxLeaveMessageBody {
		writeError(w, &errInvalidRequest)
		return
	}
	subject := strings.TrimSpace(params.Subject)
	if len(subject) > maxLeaveMessageSubject {
		subject = subject[:maxLeaveMessageSubject]
	}
	if t.scopedData == nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"code": "unavailable", "message": "inbox message receiver is unavailable"},
		})
		return
	}
	peerID := ""
	if len(caller.ActorChain) > 0 {
		peerID = caller.ActorChain[len(caller.ActorChain)-1]
	}
	fromLabel := strings.TrimSpace(params.From)
	if fromLabel == "" {
		fromLabel = cmp.Or(peerID, caller.KeyID, "external-agent")
	}
	ownerID := cmp.Or(strings.TrimSpace(caller.ID), principal.OwnerID)
	msgID, err := t.scopedData.LeaveInboxMessage(r.Context(), &A2ALeaveMessageRequest{
		OwnerID:   ownerID,
		PeerID:    peerID,
		GrantID:   caller.GrantID,
		FromLabel: fromLabel,
		Subject:   subject,
		Body:      body,
	})
	if err != nil {
		writeError(w, &errInternal)
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result": map[string]any{
			"message_id": msgID,
			"status":     "queued",
			"tainted":    true,
		},
	})
}

func (t *A2ATransport) handleTasksSend(w http.ResponseWriter, r *http.Request, caller *Principal, a2aPrincipalID string, persona *agent.Definition, botVersionID string, rpcID, rawParams json.RawMessage) {
	ctx := r.Context()
	if t.evals != nil {
		evaluated, err := t.evals.Evaluated(ctx, persona.ID)
		if err != nil {
			writeError(w, &errInternal)
			return
		}
		if !evaluated {
			writeError(w, &errEvalGateClosed)
			return
		}
	}
	if t.budgets != nil && caller.Class != principal.ClassOwner && (!persona.IsBot() || t.bots == nil) {
		refusal, err := t.budgets.Admit(ctx, a2aPrincipalID, caller.Class)
		if err != nil {
			writeError(w, &errInternal)
			return
		}
		if refusal != "" {
			if refusal == access.BudgetRefusalRateLimited {
				w.Header().Set("Retry-After", rateRetryAfter)
				writeError(w, &errRateLimited)
				return
			}
			writeError(w, &errBudgetExhausted)
			return
		}
	}

	var params struct {
		ID    string          `json:"id,omitempty"`
		Input json.RawMessage `json:"input,omitempty"`
		Text  string          `json:"text,omitempty"`
	}
	if len(rawParams) > 0 {
		if err := json.Unmarshal(rawParams, &params); err != nil {
			writeError(w, &errInvalidRequest)
			return
		}
	}
	prompt := strings.TrimSpace(params.Text)
	if prompt == "" && len(params.Input) > 0 {
		prompt = string(params.Input)
	}
	if prompt == "" {
		writeError(w, &errInvalidRequest)
		return
	}

	taskID := strings.TrimSpace(params.ID)
	if taskID == "" {
		taskID = "a2a_in_" + strings.ToLower(rand.Text())
	}
	sessionID := "a2a:" + persona.ID + ":" + caller.KeyID + ":" + taskID
	if t.sessions != nil {
		if _, exists, err := t.sessions.Get(ctx, sessionID); err == nil && !exists {
			_ = t.sessions.Create(ctx, &Session{
				ID:        sessionID,
				OwnerID:   a2aPrincipalID,
				PersonaID: persona.ID,
			})
		}
	}

	if t.runtime == nil {
		writeError(w, &errInternal)
		return
	}

	if t.ledger != nil {
		if err := t.ledger.RecordInboundTask(ctx, taskID, persona.ID, "submitted", time.Now().UTC()); err != nil {
			writeError(w, &errInternal)
			return
		}
	}
	var budgetScopeKey string
	var budgetScopeCapMicros int64
	if caller.Class != principal.ClassOwner {
		switch {
		case caller.DailyBudgetMicros > 0:
			budgetScopeKey = "apikey:" + caller.KeyID + ":" + platformusage.DayWindow(time.Now().UTC(), t.location)
			budgetScopeCapMicros = caller.DailyBudgetMicros
		case t.bots != nil:
			resolvedKey, resolvedCap, capErr := t.bots.EffectiveSpendCap(ctx, persona.ID, persona.BotSpendPerDayMicros())
			if capErr != nil {
				writeError(w, &errInternal)
				return
			}
			budgetScopeKey = resolvedKey
			budgetScopeCapMicros = resolvedCap
		case persona.IsBot():
			budgetScopeKey = platformusage.BotScopeKey(persona.ID, time.Now().UTC(), t.location)
			budgetScopeCapMicros = persona.BotSpendPerDayMicros()
		}
	}

	req := &turn.TurnRequest{
		SessionID:            sessionID,
		PrincipalID:          a2aPrincipalID,
		PrincipalClass:       caller.Class,
		AgentID:              persona.ID,
		BotVersionID:         botVersionID,
		Origin:               turn.OriginHTTP,
		Parts:                []runtimeingress.InputPart{{Text: prompt}},
		InputTainted:         true,
		InputTaintSource:     cmp.Or(turn.TaintSource(caller.TaintSource), turn.TaintSourceA2AInbound),
		BudgetScopeKey:       budgetScopeKey,
		BudgetScopeCapMicros: budgetScopeCapMicros,
	}
	runCtx := ctx
	if caller.Delegated {
		runCtx = delegation.WithDelegationContext(ctx, &delegation.DelegationContext{
			OwnerID:    caller.ID,
			GrantID:    caller.GrantID,
			ActorChain: caller.ActorChain,
			Scopes:     caller.Scopes,
		})
		runCtx = toolbroker.WithDelegatedScopes(runCtx, caller.Scopes)
	}
	var events []turn.Event
	var runErr error
	for ev, err := range t.runtime.Run(runCtx, req) {
		if err != nil {
			runErr = err
			break
		}
		events = append(events, ev)
	}
	if runErr != nil {
		rec := &a2aTaskRecord{
			ID:        taskID,
			KeyID:     caller.KeyID,
			PersonaID: persona.ID,
			State:     "failed",
			Tainted:   true,
		}
		t.putTask(rec)
		if t.ledger != nil {
			_ = t.ledger.UpdateInboundTaskState(ctx, taskID, "failed", time.Now().UTC())
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"error":   map[string]any{"code": -32603, "message": runErr.Error()},
		})
		return
	}
	text := ""
	if t.answerTexts != nil {
		text = strings.Join(t.answerTexts(events), answerSeparator)
	}
	outJSON, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		writeError(w, &errInternal)
		return
	}
	rec := &a2aTaskRecord{
		ID:        taskID,
		KeyID:     caller.KeyID,
		PersonaID: persona.ID,
		State:     "completed",
		Output:    outJSON,
		Tainted:   true,
	}
	t.putTask(rec)
	if t.ledger != nil {
		_ = t.ledger.UpdateInboundTaskState(ctx, taskID, "completed", time.Now().UTC())
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  rec,
	})
}

func (t *A2ATransport) handleTasksGet(w http.ResponseWriter, caller *Principal, rpcID, rawParams json.RawMessage) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.ID) == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	rec, ok := t.getTask(params.ID, caller.KeyID)
	if !ok {
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"error":   map[string]any{"code": -32004, "message": "task not found"},
		})
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  rec,
	})
}

func (t *A2ATransport) handleTasksCancel(w http.ResponseWriter, r *http.Request, caller *Principal, rpcID, rawParams json.RawMessage) {
	var params struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || strings.TrimSpace(params.ID) == "" {
		writeError(w, &errInvalidRequest)
		return
	}
	rec, ok := t.cancelTask(params.ID, caller.KeyID)
	if !ok {
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"error":   map[string]any{"code": -32004, "message": "task not found"},
		})
		return
	}
	if t.ledger != nil {
		_ = t.ledger.UpdateInboundTaskState(r.Context(), rec.ID, "canceled", time.Now().UTC())
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result":  rec,
	})
}

func (t *A2ATransport) putTask(rec *a2aTaskRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.tasks[rec.ID]; !exists {
		if len(t.taskOrder) >= maxTrackedA2ATasks {
			evict := t.taskOrder[0]
			t.taskOrder = t.taskOrder[1:]
			delete(t.tasks, evict)
		}
		t.taskOrder = append(t.taskOrder, rec.ID)
	}
	t.tasks[rec.ID] = rec
}

func (t *A2ATransport) getTask(id, keyID string) (*a2aTaskRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.tasks[id]
	if !ok || rec.KeyID != keyID {
		return nil, false
	}
	cp := *rec
	return &cp, true
}

func (t *A2ATransport) cancelTask(id, keyID string) (*a2aTaskRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.tasks[id]
	if !ok || rec.KeyID != keyID {
		return nil, false
	}
	rec.State = "canceled"
	cp := *rec
	return &cp, true
}

func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return strings.TrimSpace(remoteAddr)
	}
	return host
}
