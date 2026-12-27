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
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

const (
	routeA2AAgentCard = "/.well-known/agent-card.json"
	routeA2ARPC       = "/v1/a2a"

	A2AScopeInvoke = "a2a:invoke"

	defaultA2ACardRPM       = 60
	defaultA2ARPCMaxPayload = int64(131072)
	defaultA2AMaxConcurrent = 4
	defaultA2ARPCPerMinute  = 60
	maxTrackedA2ATasks      = 1024
)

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
}

type a2aTaskRecord struct {
	ID        string          `json:"id"`
	KeyID     string          `json:"-"`
	PersonaID string          `json:"persona_id"`
	State     string          `json:"state"`
	Output    json.RawMessage `json:"output,omitempty"`
	Tainted   bool            `json:"tainted"`
}

var _ A2AHandler = (*A2ATransport)(nil)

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
		location:        loc,
		answerTexts:     opts.AnswerTexts,
		maxPayloadBytes: maxPayload,
		cardLimiter:     newRateLimiter(defaultA2ACardRPM),
		rpcLimiter:      newRateLimiter(rpm),
		rpcSlots:        newSlotTable(maxConc),
		perKeyLimiters:  make(map[string]*rateLimiter),
		tasks:           make(map[string]*a2aTaskRecord),
	}, nil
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
	if !caller.HasScope(A2AScopeInvoke) {
		writeScopeDenied(w, "a2a:invoke scope required")
		return
	}
	if caller.Class == principal.ClassOwner {
		writeJSONStatus(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{"code": "policy_denied", "message": "owner-class API keys are forbidden on /v1/a2a"},
		})
		return
	}
	persona, botVersionID, ok, fromServing, lErr := lookupServingPersona(r.Context(), t.personas, caller.PersonaID, caller.Class)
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

	a2aPrincipalID := "a2a:" + caller.KeyID
	if t.bots != nil && caller.Class != principal.ClassOwner {
		blocked, bErr := t.bots.IsBlocked(r.Context(), persona.ID, a2aPrincipalID)
		if bErr == nil && !blocked && caller.ID != "" && caller.ID != a2aPrincipalID {
			blocked, bErr = t.bots.IsBlocked(r.Context(), persona.ID, caller.ID)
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
	effectiveRPM := caller.MaxRequestsPerMinute
	if caller.Class != principal.ClassOwner && effectiveRPM == 0 && (t.bots != nil || persona.IsBot()) {
		if t.bots != nil {
			res, pErr := t.bots.CheckPaceOnly(r.Context(), persona.ID, a2aPrincipalID, agent.DefaultBotPacePerMinute)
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
		runCtx = delegation.WithDelegationContext(ctx, delegation.DelegationContext{
			OwnerID:    caller.ID,
			GrantID:    caller.GrantID,
			ActorChain: caller.ActorChain,
		})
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
