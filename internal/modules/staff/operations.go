package staff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	answerRateWindow   = time.Minute
	answerRateMaxCalls = 30
)

type answerRateEntry struct {
	at             time.Time
	idempotencyKey string
}

type Operations struct {
	service        *Service
	clarifications *ClarificationService
	now            func() time.Time
	rateMu         sync.Mutex
	answerTimes    map[string][]answerRateEntry
}

func NewOperations(service *Service, clarifications *ClarificationService) *Operations {
	now := time.Now
	if service != nil && service.now != nil {
		now = service.now
	}
	return &Operations{
		service:        service,
		clarifications: clarifications,
		now:            now,
		answerTimes:    make(map[string][]answerRateEntry),
	}
}

func UnavailableOperations() *Operations {
	return &Operations{
		now:         time.Now,
		answerTimes: make(map[string][]answerRateEntry),
	}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationSpecialists, Handle: o.specialists},
		{ID: operationDelegate, Handle: o.delegate},
		{ID: operationMessage, Handle: o.message},
		{ID: operationList, Handle: o.list},
		{ID: operationCancel, Handle: o.cancel},
		{ID: operationAnswer, Handle: o.answer, RateLimit: o.answerRateLimit},
	}
}

func (o *Operations) answerRateLimit(_ context.Context, call *operation.Call) error {
	if o == nil || call == nil {
		return Errorf(ErrorCodeInvalidArgument, "staff answer rate limit requires initialized operations and call")
	}
	key := strings.TrimSpace(call.Caller.SessionID)
	if key == "" {
		key = "global"
	}
	idemKey := strings.TrimSpace(call.IdempotencyKey)
	now := time.Now().UTC()
	if o.now != nil {
		now = o.now().UTC()
	}
	cutoff := now.Add(-answerRateWindow)
	o.rateMu.Lock()
	defer o.rateMu.Unlock()
	if o.answerTimes == nil {
		o.answerTimes = make(map[string][]answerRateEntry)
	}
	for sessionKey, entries := range o.answerTimes {
		kept := entries[:0]
		for _, entry := range entries {
			if entry.at.After(cutoff) {
				kept = append(kept, entry)
			}
		}
		if len(kept) == 0 {
			delete(o.answerTimes, sessionKey)
		} else {
			o.answerTimes[sessionKey] = kept
		}
	}
	recent := o.answerTimes[key]
	if idemKey != "" {
		for _, entry := range recent {
			if entry.idempotencyKey == idemKey {
				return nil
			}
		}
	}
	if len(recent) >= answerRateMaxCalls {
		return operation.NewError(operation.ErrorCodeRateLimited, "clarification answer rate limit exceeded")
	}
	o.answerTimes[key] = append(recent, answerRateEntry{at: now, idempotencyKey: idemKey})
	return nil
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func delegateFailure(err error) error {
	if err == nil {
		return nil
	}
	if isPreFlight(err) {
		if code, ok := fault.CodeOf[ErrorCode](err); ok {
			return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
		}
	}
	return moduleFailure(err)
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func (o *Operations) ready(call *operation.Call, into any) error {
	if o == nil || o.service == nil {
		return moduleFailure(Errorf(ErrorCodeUnavailable, "staff module is disabled"))
	}
	return call.Decode(into)
}

type specialistsOpInput struct {
	Coordinator string `json:"coordinator"`
}

type delegateOpInput struct {
	Tasks          json.RawMessage `json:"tasks"`
	Task           string          `json:"task"`
	AgentID        string          `json:"agent_id"`
	RoutingTags    []string        `json:"routing_tags"`
	Tools          []string        `json:"tools"`
	BudgetTokens   int64           `json:"budget_tokens"`
	Background     *bool           `json:"background"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	WorkspaceMode  string          `json:"workspace_mode"`
	RepoPath       string          `json:"repo_path"`
	BaseRef        string          `json:"base_ref"`
}

type messageOpInput struct {
	ChildID          string `json:"child_id"`
	Message          string `json:"message"`
	Interrupt        bool   `json:"interrupt"`
	Background       *bool  `json:"background"`
	AdditionalTokens int64  `json:"additional_tokens"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
}

type listOpInput struct {
	State     string `json:"state"`
	SessionID string `json:"session_id"`
}

type cancelOpInput struct {
	ChildID   string `json:"child_id"`
	All       bool   `json:"all"`
	SessionID string `json:"session_id"`
}

type answerOpInput struct {
	TokenID string `json:"token_id"`
	Answer  string `json:"answer"`
}

func (o *Operations) specialists(_ context.Context, call *operation.Call) (operation.Result, error) {
	var in specialistsOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if call.Caller.Surface == operation.SurfaceAgent && call.Caller.Class != principal.ClassOwner {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodePermissionDenied, "only owner principals may inspect specialists"))
	}
	coordinator := strings.TrimSpace(in.Coordinator)
	if coordinator == "" {
		coordinator = strings.TrimSpace(call.Caller.AgentID)
	}
	if coordinator == "" {
		coordinator = "main"
	}
	rows := o.service.ListSpecialists(coordinator)
	if rows == nil {
		rows = []SpecialistInfo{}
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) delegate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.service == nil {
		err := Errorf(ErrorCodeUnavailable, "staff module is disabled")
		return operation.Result{}, operation.NotPerformed(ErrorCodeUnavailable, operation.RenderedOnce[ErrorCode](err))
	}
	var in delegateOpInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	hasTasks := len(bytes.TrimSpace(in.Tasks)) > 0 && string(bytes.TrimSpace(in.Tasks)) != "null"
	hasSingle := strings.TrimSpace(in.Task) != ""
	if hasTasks && hasSingle {
		return operation.Result{}, usage("provide either tasks or task, not both")
	}
	if !hasTasks && !hasSingle {
		return operation.Result{}, usage("either tasks or task is required")
	}

	var tasks []DelegationTaskSpec
	if hasTasks {
		raw := bytes.TrimSpace(in.Tasks)
		if len(raw) > maxDelegateTasksJSON {
			return operation.Result{}, usage("tasks JSON exceeds maximum size of 32 KiB")
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&tasks); err != nil {
			return operation.Result{}, usage("tasks must be a valid JSON array of delegation task objects")
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return operation.Result{}, usage("tasks must contain a single JSON array")
		}
	} else {
		tasks = []DelegationTaskSpec{{
			AgentID:        strings.TrimSpace(in.AgentID),
			RoutingTags:    in.RoutingTags,
			Task:           in.Task,
			Tools:          in.Tools,
			BudgetTokens:   in.BudgetTokens,
			TimeoutSeconds: in.TimeoutSeconds,
			WorkspaceMode:  strings.TrimSpace(in.WorkspaceMode),
			RepoPath:       strings.TrimSpace(in.RepoPath),
			BaseRef:        strings.TrimSpace(in.BaseRef),
		}}
	}

	var reqTimeout time.Duration
	if in.TimeoutSeconds > 0 {
		reqTimeout = time.Duration(in.TimeoutSeconds) * time.Second
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	class := call.Caller.Class
	if class == "" && call.Caller.Surface != operation.SurfaceAgent {
		class = principal.ClassOwner
	}

	background := true
	if in.Background != nil {
		background = *in.Background
	}

	resp, err := o.service.Delegate(ctx, &DelegateRequest{
		IdempotencyKey:     call.IdempotencyKey,
		PrincipalClass:     class,
		OwnerID:            ownerID,
		CoordinatorAgentID: call.Caller.AgentID,
		ParentSessionID:    call.Caller.SessionID,
		ParentTurnID:       call.Caller.TurnID,
		ParentInvocation:   call.IdempotencyKey,
		ParentOrigin:       turn.Origin(call.Caller.Origin),
		ParentReplyCtx:     call.Caller.ReplyContext,
		ParentWakeupDepth:  call.Caller.WakeupDepth,
		ParentTainted:      call.Caller.Tainted,
		ParentTaintSource:  call.Caller.TaintSource,
		ParentDeadline:     call.Caller.Deadline,
		ParentBudgetTokens: call.Caller.BudgetMaxTokens,
		ParentBudgetCost:   call.Caller.BudgetMaxCost,
		ParentBudgetTools:  call.Caller.BudgetMaxTools,
		ExecutionTarget:    call.Caller.ExecutionTarget.Clone(),
		Background:         background,
		Timeout:            reqTimeout,
		Tasks:              tasks,
	})
	if err != nil {
		return operation.Result{}, delegateFailure(err)
	}
	return operation.JSONResult(resp)
}

func (o *Operations) message(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.service == nil {
		err := Errorf(ErrorCodeUnavailable, "staff module is disabled")
		return operation.Result{}, operation.NotPerformed(ErrorCodeUnavailable, operation.RenderedOnce[ErrorCode](err))
	}
	var in messageOpInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.ChildID) == "" {
		return operation.Result{}, usage("child_id is required")
	}
	if strings.TrimSpace(in.Message) == "" {
		return operation.Result{}, usage("message is required")
	}
	var reqTimeout time.Duration
	if in.TimeoutSeconds > 0 {
		reqTimeout = time.Duration(in.TimeoutSeconds) * time.Second
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	class := call.Caller.Class
	if class == "" && call.Caller.Surface != operation.SurfaceAgent {
		class = principal.ClassOwner
	}
	background := true
	if in.Background != nil {
		background = *in.Background
	}
	resp, err := o.service.Message(ctx, &MessageRequest{
		IdempotencyKey:       call.IdempotencyKey,
		PrincipalClass:       class,
		OwnerID:              ownerID,
		ParentSessionID:      call.Caller.SessionID,
		RequireParentSession: call.Caller.Surface == operation.SurfaceAgent,
		ParentOrigin:         turn.Origin(call.Caller.Origin),
		ParentTainted:        call.Caller.Tainted,
		ParentTaintSource:    call.Caller.TaintSource,
		ParentDeadline:       call.Caller.Deadline,
		ChildID:              in.ChildID,
		Message:              in.Message,
		Interrupt:            in.Interrupt,
		Background:           background,
		AdditionalTokens:     in.AdditionalTokens,
		Timeout:              reqTimeout,
	})
	if err != nil {
		return operation.Result{}, delegateFailure(err)
	}
	return operation.JSONResult(resp)
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in listOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if call.Caller.Surface == operation.SurfaceAgent {
		callerSession := strings.TrimSpace(call.Caller.SessionID)
		if callerSession == "" {
			return operation.Result{}, moduleFailure(Errorf(ErrorCodePermissionDenied, "agent session is required"))
		}
		if sessionID != "" && sessionID != callerSession {
			return operation.Result{}, moduleFailure(Errorf(ErrorCodePermissionDenied, "session does not match caller session"))
		}
		sessionID = callerSession
	}
	snap, err := o.service.Snapshot(ctx, &ListFilter{
		ParentSessionID: sessionID,
		State:           strings.TrimSpace(in.State),
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(snap)
}

func (o *Operations) cancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in cancelOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	childID := strings.TrimSpace(in.ChildID)
	if childID != "" && in.All {
		return operation.Result{}, usage("provide either child_id or all=true, not both")
	}
	if childID == "" && !in.All {
		return operation.Result{}, usage("either child_id or all=true is required")
	}
	var parentSession string
	switch call.Caller.Surface {
	case operation.SurfaceAgent:
		parentSession = strings.TrimSpace(call.Caller.SessionID)
		if parentSession == "" {
			return operation.Result{}, moduleFailure(Errorf(ErrorCodePermissionDenied, "agent session is required"))
		}
	case operation.SurfaceChat:
		parentSession = strings.TrimSpace(call.Caller.SessionID)
		if in.All && parentSession == "" {
			return operation.Result{}, usage("--all requires an active session")
		}
	default:
		parentSession = strings.TrimSpace(in.SessionID)
		if in.All && parentSession == "" {
			return operation.Result{}, usage("--all on CLI requires --session-id")
		}
	}

	var targets []CancelTarget
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		t, txErr := o.service.PrepareCancel(txCtx, &CancelRequest{
			ParentSessionID: parentSession,
			ChildID:         childID,
			All:             in.All,
		})
		if txErr != nil {
			return operation.Result{}, txErr
		}
		targets = t
		ids := make([]string, 0, len(targets))
		state := "cancelled"
		for i := range targets {
			ids = append(ids, targets[i].ChildID)
			if len(targets) == 1 && targets[i].State != "" {
				state = targets[i].State
			}
		}
		return operation.JSONResult(map[string]any{
			"cancelled_ids": ids,
			"state":         state,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	_ = o.service.FinalizeCancel(ctx, targets)
	return result, nil
}

func (o *Operations) answer(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in answerOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if o.clarifications == nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeUnavailable, "staff clarification service is disabled"))
	}
	tokenID := strings.TrimSpace(in.TokenID)
	if tokenID == "" {
		return operation.Result{}, usage("token_id must not be blank")
	}
	answerText := strings.TrimSpace(in.Answer)
	if answerText == "" {
		return operation.Result{}, usage("answer must not be blank")
	}
	isAgent := call.Caller.Surface == operation.SurfaceAgent
	answeredBy := strings.TrimSpace(call.Caller.AgentID)
	if !isAgent && answeredBy == "" {
		answeredBy = strings.TrimSpace(call.Caller.PrincipalID)
	}
	if answeredBy == "" {
		answeredBy = "owner"
	}

	var rec ClarificationRecord
	var payload []byte
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		r, p, txErr := o.clarifications.PrepareAnswer(txCtx, &AnswerInput{
			TokenID:            tokenID,
			Answer:             answerText,
			AnsweredBy:         answeredBy,
			ParentSessionID:    call.Caller.SessionID,
			CheckParentSession: isAgent,
			Tainted:            call.Caller.Tainted,
		})
		if txErr != nil {
			return operation.Result{}, txErr
		}
		rec = r
		payload = p
		return operation.JSONResult(map[string]any{
			"token_id": r.TokenID,
			"child_id": r.ChildID,
			"state":    r.State,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if rec.RunKey != "" && rec.SignalName != "" {
		_ = o.clarifications.DeliverAnswerSignal(ctx, &rec, payload)
	}
	return result, nil
}
