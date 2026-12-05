package plan

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type EventStore interface {
	ListSessionEvents(ctx context.Context, sessionID string, filter turn.EventFilter) ([]turn.Event, error)
	AllocateSequence(ctx context.Context, sessionID string) (uint64, error)
	AppendEvent(ctx context.Context, e *turn.Event) error
	CreateSession(ctx context.Context, sess *turn.Session) error
	SessionOwner(ctx context.Context, sessionID string) (string, error)
}

type ProgressFunc func(sessionID, activity string, completed, total int)

type ServiceOptions struct {
	Config           Config
	Store            EventStore
	PolicyVersion    func(ctx context.Context) string
	CapabilityDigest func() string
	OnProgress       ProgressFunc
	Now              func() time.Time
}

type Service struct {
	cfg              Config
	store            EventStore
	policyVersion    func(ctx context.Context) string
	capabilityDigest func() string
	onProgress       ProgressFunc
	now              func() time.Time

	mu        sync.Mutex
	memEvents map[string][]turn.Event
}

type planEventPayload struct {
	PlanID            string     `json:"plan_id,omitempty"`
	OwnerID           string     `json:"owner_id,omitempty"`
	Goal              string     `json:"goal,omitempty"`
	Revision          int        `json:"revision,omitempty"`
	Digest            string     `json:"digest,omitempty"`
	PolicyVersion     string     `json:"policy_version,omitempty"`
	CapabilityDigest  string     `json:"capability_digest,omitempty"`
	Steps             []Step     `json:"steps,omitempty"`
	StepID            string     `json:"step_id,omitempty"`
	Detail            string     `json:"detail,omitempty"`
	Reason            string     `json:"reason,omitempty"`
	ApprovedBy        string     `json:"approved_by,omitempty"`
	ApprovalExpiresAt string     `json:"approval_expires_at,omitempty"`
	Todos             []TodoItem `json:"todos,omitempty"`
	Focus             string     `json:"focus,omitempty"`
}

func NewService(opts *ServiceOptions) (*Service, error) {
	if opts == nil {
		defaults := Default()
		opts = &ServiceOptions{Config: defaults}
	}
	cfg := opts.Config
	if cfg.MaxSteps == 0 {
		cfg.MaxSteps = DefaultMaxSteps
	}
	if cfg.ApprovalTTL == 0 {
		cfg.ApprovalTTL = Default().ApprovalTTL
	}
	if cfg.MaxStepTitleBytes == 0 {
		cfg.MaxStepTitleBytes = DefaultMaxStepTitleBytes
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapPlan(ErrorCodeInvalidArgument, err.Error(), err)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		cfg:              cfg,
		store:            opts.Store,
		policyVersion:    opts.PolicyVersion,
		capabilityDigest: opts.CapabilityDigest,
		onProgress:       opts.OnProgress,
		now:              nowFn,
		memEvents:        make(map[string][]turn.Event),
	}, nil
}

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	return s.cfg
}

func (s *Service) currentPolicyVersion(ctx context.Context) string {
	if s != nil && s.policyVersion != nil {
		return strings.TrimSpace(s.policyVersion(ctx))
	}
	return "default"
}

func (s *Service) currentCapabilityDigest() string {
	if s != nil && s.capabilityDigest != nil {
		return strings.TrimSpace(s.capabilityDigest())
	}
	return "default"
}

func (s *Service) LoadState(ctx context.Context, sessionID string) (SessionState, error) {
	if s == nil {
		return SessionState{}, errPlan(ErrorCodeStorageFailed, "plan service unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SessionState{}, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	events, err := s.listEvents(ctx, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	return ProjectSession(events, s.now().UTC()), nil
}

func (s *Service) IsReadOnlyPlanning(ctx context.Context, sessionID string) bool {
	if s == nil || !s.cfg.Enabled {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	state, err := s.LoadState(ctx, sessionID)
	if err != nil {
		return true
	}
	return state.Plan != nil && state.Plan.State.IsReadOnly()
}

func (s *Service) Start(ctx context.Context, sessionID, ownerID, goal string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	ownerID = strings.TrimSpace(ownerID)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if ownerID == "" {
		ownerID = "owner"
	}
	cleanGoal, err := validateBoundedText("goal", goal, maxGoalBytes, true)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureSession(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	planID, err := newPlanID()
	if err != nil {
		return nil, wrapPlan(ErrorCodeStorageFailed, "allocate plan id", err)
	}
	payload := planEventPayload{
		PlanID:           planID,
		OwnerID:          ownerID,
		Goal:             cleanGoal,
		Revision:         1,
		PolicyVersion:    s.currentPolicyVersion(ctx),
		CapabilityDigest: s.currentCapabilityDigest(),
	}
	if err := s.appendEventLocked(ctx, sessionID, ownerID, EventKindStarted, &payload); err != nil {
		return nil, err
	}
	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(events, s.now().UTC())
	return st.Plan, nil
}

func (s *Service) Submit(ctx context.Context, sessionID, ownerID, goal string, steps []Step) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	ownerID = strings.TrimSpace(ownerID)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if ownerID == "" {
		ownerID = "owner"
	}
	cleanGoal, err := validateBoundedText("goal", goal, maxGoalBytes, false)
	if err != nil {
		return nil, err
	}
	validSteps, err := validatePlanSteps(steps, s.cfg)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureSession(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	cur := ProjectSession(events, s.now().UTC())

	var planID string
	revision := 1
	if cur.Plan != nil && !cur.Plan.State.IsTerminal() {
		planID = cur.Plan.ID
		revision = cur.Plan.Revision + 1
		if cleanGoal == "" {
			cleanGoal = cur.Plan.Goal
		}
		if cur.Plan.OwnerID != "" {
			ownerID = cur.Plan.OwnerID
		}
	} else {
		if cleanGoal == "" {
			return nil, errPlan(ErrorCodeInvalidArgument, "goal must not be empty when starting a new plan")
		}
		planID, err = newPlanID()
		if err != nil {
			return nil, wrapPlan(ErrorCodeStorageFailed, "allocate plan id", err)
		}
		if err := s.appendEventLocked(ctx, sessionID, ownerID, EventKindStarted, &planEventPayload{
			PlanID:           planID,
			OwnerID:          ownerID,
			Goal:             cleanGoal,
			Revision:         1,
			PolicyVersion:    s.currentPolicyVersion(ctx),
			CapabilityDigest: s.currentCapabilityDigest(),
		}); err != nil {
			return nil, err
		}
	}

	policyVer := s.currentPolicyVersion(ctx)
	capDigest := s.currentCapabilityDigest()
	digest := computePlanDigest(planID, sessionID, revision, cleanGoal, policyVer, capDigest, validSteps)

	if err := s.appendEventLocked(ctx, sessionID, ownerID, EventKindRevised, &planEventPayload{
		PlanID:           planID,
		OwnerID:          ownerID,
		Goal:             cleanGoal,
		Revision:         revision,
		Digest:           digest,
		PolicyVersion:    policyVer,
		CapabilityDigest: capDigest,
		Steps:            validSteps,
	}); err != nil {
		return nil, err
	}
	if err := s.appendEventLocked(ctx, sessionID, ownerID, EventKindApprovalRequired, &planEventPayload{
		PlanID:           planID,
		Revision:         revision,
		Digest:           digest,
		PolicyVersion:    policyVer,
		CapabilityDigest: capDigest,
	}); err != nil {
		return nil, err
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, s.now().UTC())
	return st.Plan, nil
}

func (s *Service) Approve(ctx context.Context, sessionID, approverID, expectedDigest string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	approverID = strings.TrimSpace(approverID)
	expectedDigest = strings.TrimSpace(expectedDigest)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if approverID == "" {
		approverID = "owner"
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	cur := ProjectSession(events, s.now().UTC())
	if cur.Plan == nil {
		return nil, errPlan(ErrorCodePlanNotFound, "no plan exists in this session")
	}
	if cur.Plan.State != StateAwaitingApproval {
		return nil, errPlan(ErrorCodePlanInvalidState, fmt.Sprintf("plan is in state %q, expected awaiting_approval", cur.Plan.State))
	}
	if len(cur.Plan.Steps) == 0 || cur.Plan.Digest == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "plan has no submitted steps to approve")
	}
	if expectedDigest != "" && expectedDigest != cur.Plan.Digest {
		return nil, errPlan(ErrorCodePolicyDenied, "plan digest mismatch; inspect the latest plan revision before approving")
	}
	policyVer := s.currentPolicyVersion(ctx)
	capDigest := s.currentCapabilityDigest()
	if cur.Plan.PolicyVersion != policyVer || cur.Plan.CapabilityDigest != capDigest {
		return nil, errPlan(ErrorCodePolicyDenied, "policy or capabilities changed since plan submission; revise and resubmit the plan")
	}
	recomputed := computePlanDigest(cur.Plan.ID, sessionID, cur.Plan.Revision, cur.Plan.Goal, policyVer, capDigest, cur.Plan.Steps)
	if recomputed != cur.Plan.Digest {
		return nil, errPlan(ErrorCodePolicyDenied, "plan digest integrity check failed")
	}
	expiresAt := s.now().UTC().Add(time.Duration(s.cfg.ApprovalTTL))
	if err := s.appendEventLocked(ctx, sessionID, approverID, EventKindApproved, &planEventPayload{
		PlanID:            cur.Plan.ID,
		Revision:          cur.Plan.Revision,
		Digest:            cur.Plan.Digest,
		PolicyVersion:     policyVer,
		CapabilityDigest:  capDigest,
		ApprovedBy:        approverID,
		ApprovalExpiresAt: expiresAt.Format(time.RFC3339Nano),
	}); err != nil {
		return nil, err
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, s.now().UTC())
	return st.Plan, nil
}

func (s *Service) Reject(ctx context.Context, sessionID, actorID, reason string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	actorID = strings.TrimSpace(actorID)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if actorID == "" {
		actorID = "owner"
	}
	cleanReason, err := validateBoundedText("reason", reason, maxReasonBytes, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	cur := ProjectSession(events, s.now().UTC())
	if cur.Plan == nil {
		return nil, errPlan(ErrorCodePlanNotFound, "no plan exists in this session")
	}
	if cur.Plan.State.IsTerminal() {
		return nil, errPlan(ErrorCodePlanInvalidState, fmt.Sprintf("plan is already terminal (%q)", cur.Plan.State))
	}
	if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindRejected, &planEventPayload{
		PlanID:   cur.Plan.ID,
		Revision: cur.Plan.Revision,
		Digest:   cur.Plan.Digest,
		Reason:   cleanReason,
	}); err != nil {
		return nil, err
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, s.now().UTC())
	return st.Plan, nil
}

func (s *Service) Execute(ctx context.Context, sessionID, actorID string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	actorID = strings.TrimSpace(actorID)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if actorID == "" {
		actorID = "owner"
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	cur := ProjectSession(events, now)
	if cur.Plan == nil {
		return nil, errPlan(ErrorCodePlanNotFound, "no plan exists in this session")
	}
	if cur.Plan.State == StateExecuting {
		if err := s.validateActiveApproval(ctx, cur.Plan, now); err != nil {
			return nil, err
		}
		return cur.Plan, nil
	}
	if cur.Plan.State != StateApproved {
		return nil, errPlan(ErrorCodeApprovalRequired, fmt.Sprintf("plan is in state %q and requires owner approval before execution", cur.Plan.State))
	}
	if err := s.validateActiveApproval(ctx, cur.Plan, now); err != nil {
		return nil, err
	}
	if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindExecutionStarted, &planEventPayload{
		PlanID:           cur.Plan.ID,
		Revision:         cur.Plan.Revision,
		Digest:           cur.Plan.Digest,
		PolicyVersion:    cur.Plan.PolicyVersion,
		CapabilityDigest: cur.Plan.CapabilityDigest,
	}); err != nil {
		return nil, err
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, now)
	return st.Plan, nil
}

func (s *Service) AdvanceStep(ctx context.Context, sessionID, actorID, stepID, action, detail string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	actorID = strings.TrimSpace(actorID)
	stepID = strings.TrimSpace(stepID)
	action = strings.TrimSpace(action)
	if sessionID == "" || stepID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id and step_id are required")
	}
	var eventKind string
	switch action {
	case "start":
		eventKind = EventKindStepStarted
	case "complete":
		eventKind = EventKindStepCompleted
	case "fail":
		eventKind = EventKindStepFailed
	default:
		return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("unsupported step action %q (want start, complete, or fail)", action))
	}
	if actorID == "" {
		actorID = "agent"
	}
	cleanDetail, err := validateBoundedText("detail", detail, maxReasonBytes, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	cur := ProjectSession(events, now)
	if cur.Plan == nil {
		return nil, errPlan(ErrorCodePlanNotFound, "no plan exists in this session")
	}
	if cur.Plan.State != StateApproved && cur.Plan.State != StateExecuting {
		return nil, errPlan(ErrorCodeApprovalRequired, fmt.Sprintf("cannot advance step while plan is in state %q", cur.Plan.State))
	}
	if err := s.validateActiveApproval(ctx, cur.Plan, now); err != nil {
		return nil, err
	}
	stepIdx := -1
	for i := range cur.Plan.Steps {
		if cur.Plan.Steps[i].ID == stepID {
			stepIdx = i
			break
		}
	}
	if stepIdx < 0 {
		return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("step %q not found in active plan", stepID))
	}
	targetStep := cur.Plan.Steps[stepIdx]
	if targetStep.State == StepCompleted || targetStep.State == StepSkipped {
		return nil, errPlan(ErrorCodePlanInvalidState, fmt.Sprintf("step %q is already %q and cannot transition via %q", stepID, targetStep.State, action))
	}
	for _, dep := range targetStep.DependsOn {
		if stepStateByID(cur.Plan.Steps, dep) != StepCompleted {
			return nil, errPlan(ErrorCodePlanStepBlocked, fmt.Sprintf("step %q is blocked on incomplete dependency %q", stepID, dep))
		}
	}

	if cur.Plan.State == StateApproved {
		if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindExecutionStarted, &planEventPayload{
			PlanID:           cur.Plan.ID,
			Revision:         cur.Plan.Revision,
			Digest:           cur.Plan.Digest,
			PolicyVersion:    cur.Plan.PolicyVersion,
			CapabilityDigest: cur.Plan.CapabilityDigest,
		}); err != nil {
			return nil, err
		}
	}

	if err := s.appendEventLocked(ctx, sessionID, actorID, eventKind, &planEventPayload{
		PlanID:   cur.Plan.ID,
		Revision: cur.Plan.Revision,
		StepID:   stepID,
		Detail:   cleanDetail,
	}); err != nil {
		return nil, err
	}

	switch action {
	case "fail":
		if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindPaused, &planEventPayload{
			PlanID:   cur.Plan.ID,
			Revision: cur.Plan.Revision,
			StepID:   stepID,
			Reason:   cleanDetail,
		}); err != nil {
			return nil, err
		}
	case "complete":
		allDone := true
		for i := range cur.Plan.Steps {
			st := cur.Plan.Steps[i].State
			if i == stepIdx {
				st = StepCompleted
			}
			if st != StepCompleted && st != StepSkipped {
				allDone = false
				break
			}
		}
		if allDone {
			if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindCompleted, &planEventPayload{
				PlanID:   cur.Plan.ID,
				Revision: cur.Plan.Revision,
				Digest:   cur.Plan.Digest,
			}); err != nil {
				return nil, err
			}
		}
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, now)
	if st.Plan != nil {
		s.notifyProgress(sessionID, targetStep.Title, countCompletedSteps(st.Plan.Steps), len(st.Plan.Steps))
	}
	return st.Plan, nil
}

func (s *Service) Cancel(ctx context.Context, sessionID, actorID, reason string) (*Plan, error) {
	if !s.cfg.Enabled {
		return nil, errPlan(ErrorCodeCapabilityUnavailable, "plan mode is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	actorID = strings.TrimSpace(actorID)
	if sessionID == "" {
		return nil, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if actorID == "" {
		actorID = "owner"
	}
	cleanReason, err := validateBoundedText("reason", reason, maxReasonBytes, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	cur := ProjectSession(events, s.now().UTC())
	if cur.Plan == nil {
		return nil, errPlan(ErrorCodePlanNotFound, "no plan exists in this session")
	}
	if cur.Plan.State.IsTerminal() {
		return nil, errPlan(ErrorCodePlanInvalidState, fmt.Sprintf("plan is already terminal (%q)", cur.Plan.State))
	}
	if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindCancelled, &planEventPayload{
		PlanID:   cur.Plan.ID,
		Revision: cur.Plan.Revision,
		Digest:   cur.Plan.Digest,
		Reason:   cleanReason,
	}); err != nil {
		return nil, err
	}

	updated, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	st := ProjectSession(updated, s.now().UTC())
	return st.Plan, nil
}

func (s *Service) UpdateTodos(ctx context.Context, sessionID, actorID, focus string, items []TodoItem) (SessionState, error) {
	if !s.cfg.Enabled {
		return SessionState{}, errPlan(ErrorCodeCapabilityUnavailable, "plan and todo tracking is disabled in configuration")
	}
	sessionID = strings.TrimSpace(sessionID)
	actorID = strings.TrimSpace(actorID)
	if sessionID == "" {
		return SessionState{}, errPlan(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if actorID == "" {
		actorID = "agent"
	}
	cleanFocus, err := validateBoundedText("focus", focus, maxFocusBytes, false)
	if err != nil {
		return SessionState{}, err
	}
	validItems, err := validateTodoItems(items, s.cfg)
	if err != nil {
		return SessionState{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureSession(ctx, sessionID, actorID); err != nil {
		return SessionState{}, err
	}
	if err := s.appendEventLocked(ctx, sessionID, actorID, EventKindTodoUpdated, &planEventPayload{
		Todos: validItems,
		Focus: cleanFocus,
	}); err != nil {
		return SessionState{}, err
	}
	events, err := s.listEventsLocked(ctx, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	st := ProjectSession(events, s.now().UTC())
	activity := cleanFocus
	if activity == "" {
		for _, item := range validItems {
			if item.Status == StepInProgress {
				activity = item.Title
				break
			}
		}
	}
	if activity != "" {
		s.notifyProgress(sessionID, activity, countCompletedTodos(validItems), len(validItems))
	}
	return st, nil
}

func (s *Service) ClearTodos(ctx context.Context, sessionID, actorID string) (SessionState, error) {
	return s.UpdateTodos(ctx, sessionID, actorID, "", nil)
}

func (s *Service) validateActiveApproval(ctx context.Context, p *Plan, now time.Time) error {
	if p.Digest == "" {
		return errPlan(ErrorCodeApprovalRequired, "plan has no approved digest")
	}
	if p.PolicyVersion != s.currentPolicyVersion(ctx) || p.CapabilityDigest != s.currentCapabilityDigest() {
		return errPlan(ErrorCodePolicyDenied, "policy or capabilities changed after approval; revise and re-approve the plan")
	}
	if !p.ApprovalExpiresAt.IsZero() && now.After(p.ApprovalExpiresAt) {
		return errPlan(ErrorCodeApprovalRequired, "plan approval has expired; re-approve before continuing")
	}
	recomputed := computePlanDigest(p.ID, p.SessionID, p.Revision, p.Goal, p.PolicyVersion, p.CapabilityDigest, p.Steps)
	if recomputed != p.Digest {
		return errPlan(ErrorCodePolicyDenied, "plan digest mismatch")
	}
	return nil
}

func (s *Service) notifyProgress(sessionID, activity string, completed, total int) {
	if s.onProgress != nil && activity != "" {
		s.onProgress(sessionID, activity, completed, total)
	}
}

func (s *Service) ensureSession(ctx context.Context, sessionID, ownerID string) error {
	if s.store == nil {
		return nil
	}
	if _, err := s.store.SessionOwner(ctx, sessionID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) && !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
		return wrapPlan(ErrorCodeStorageFailed, "lookup session", err)
	}
	now := s.now().UTC()
	if err := s.store.CreateSession(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   ownerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		if _, ownerErr := s.store.SessionOwner(ctx, sessionID); ownerErr == nil {
			return nil
		}
		return wrapPlan(ErrorCodeStorageFailed, "create session", err)
	}
	return nil
}

func (s *Service) listEvents(ctx context.Context, sessionID string) ([]turn.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listEventsLocked(ctx, sessionID)
}

func (s *Service) listEventsLocked(ctx context.Context, sessionID string) ([]turn.Event, error) {
	if s.store == nil {
		return slices.Clone(s.memEvents[sessionID]), nil
	}
	events, err := s.store.ListSessionEvents(ctx, sessionID, turn.EventFilter{
		IDPrefix: EventIDPrefix,
	})
	if err != nil {
		return nil, wrapPlan(ErrorCodeStorageFailed, "load plan events", err)
	}
	return events, nil
}

func (s *Service) appendEventLocked(ctx context.Context, sessionID, author, kind string, payload *planEventPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return wrapPlan(ErrorCodeStorageFailed, "marshal plan event", err)
	}
	id, err := newEventID()
	if err != nil {
		return wrapPlan(ErrorCodeStorageFailed, "allocate plan event id", err)
	}
	now := s.now().UTC()
	if s.store == nil {
		seq := uint64(len(s.memEvents[sessionID]) + 1)
		s.memEvents[sessionID] = append(s.memEvents[sessionID], turn.Event{
			ID:            id,
			SessionID:     sessionID,
			Sequence:      seq,
			Author:        author,
			Kind:          kind,
			SchemaVersion: 1,
			Payload:       raw,
			CreatedAt:     now,
		})
		return nil
	}
	seq, err := s.store.AllocateSequence(ctx, sessionID)
	if err != nil {
		return wrapPlan(ErrorCodeStorageFailed, "allocate sequence", err)
	}
	ev := &turn.Event{
		ID:            id,
		SessionID:     sessionID,
		Sequence:      seq,
		Author:        author,
		Kind:          kind,
		SchemaVersion: 1,
		Payload:       raw,
		CreatedAt:     now,
	}
	if err := s.store.AppendEvent(ctx, ev); err != nil {
		return wrapPlan(ErrorCodeStorageFailed, "append plan event", err)
	}
	return nil
}

func ProjectSession(events []turn.Event, now time.Time) SessionState {
	var state SessionState
	for i := range events {
		ev := &events[i]
		var payload planEventPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			continue
		}
		state.UpdatedAt = ev.CreatedAt
		switch ev.Kind {
		case EventKindTodoUpdated:
			state.Todos = slices.Clone(payload.Todos)
			state.Focus = payload.Focus
		case EventKindStarted:
			state.Plan = &Plan{
				ID:               payload.PlanID,
				SessionID:        ev.SessionID,
				OwnerID:          payload.OwnerID,
				Goal:             payload.Goal,
				State:            StateDraft,
				Revision:         max(payload.Revision, 1),
				PolicyVersion:    payload.PolicyVersion,
				CapabilityDigest: payload.CapabilityDigest,
				Steps:            []Step{},
				UpdatedAt:        ev.CreatedAt,
			}
		case EventKindRevised:
			if state.Plan == nil || state.Plan.ID != payload.PlanID {
				state.Plan = &Plan{
					ID:        payload.PlanID,
					SessionID: ev.SessionID,
					OwnerID:   payload.OwnerID,
				}
			}
			state.Plan.Goal = payload.Goal
			state.Plan.Revision = payload.Revision
			state.Plan.Digest = payload.Digest
			state.Plan.PolicyVersion = payload.PolicyVersion
			state.Plan.CapabilityDigest = payload.CapabilityDigest
			state.Plan.Steps = cloneSteps(payload.Steps)
			state.Plan.ApprovedBy = ""
			state.Plan.ApprovedAt = time.Time{}
			state.Plan.ApprovalExpiresAt = time.Time{}
			state.Plan.Reason = ""
			state.Plan.State = StateDraft
			state.Plan.UpdatedAt = ev.CreatedAt
		case EventKindApprovalRequired:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				state.Plan.State = StateAwaitingApproval
				state.Plan.Digest = payload.Digest
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindApproved:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision && state.Plan.Digest == payload.Digest {
				state.Plan.State = StateApproved
				state.Plan.ApprovedBy = payload.ApprovedBy
				state.Plan.ApprovedAt = ev.CreatedAt
				if parsed, err := time.Parse(time.RFC3339Nano, payload.ApprovalExpiresAt); err == nil {
					state.Plan.ApprovalExpiresAt = parsed
				}
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindRejected:
			if state.Plan != nil && state.Plan.ID == payload.PlanID {
				state.Plan.State = StateRejected
				state.Plan.Reason = payload.Reason
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindExecutionStarted:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				state.Plan.State = StateExecuting
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindStepStarted:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				updateStepState(state.Plan.Steps, payload.StepID, StepInProgress, payload.Detail)
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindStepCompleted:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				updateStepState(state.Plan.Steps, payload.StepID, StepCompleted, payload.Detail)
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindStepFailed:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				updateStepState(state.Plan.Steps, payload.StepID, StepFailed, payload.Detail)
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindPaused:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				state.Plan.State = StatePaused
				state.Plan.Reason = payload.Reason
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindCompleted:
			if state.Plan != nil && state.Plan.ID == payload.PlanID && state.Plan.Revision == payload.Revision {
				state.Plan.State = StateCompleted
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		case EventKindCancelled:
			if state.Plan != nil && state.Plan.ID == payload.PlanID {
				state.Plan.State = StateCancelled
				state.Plan.Reason = payload.Reason
				state.Plan.UpdatedAt = ev.CreatedAt
			}
		}
	}
	if state.Plan != nil && (state.Plan.State == StateApproved || state.Plan.State == StateExecuting) && !state.Plan.ApprovalExpiresAt.IsZero() && !now.IsZero() && now.After(state.Plan.ApprovalExpiresAt) {
		state.Plan.State = StateAwaitingApproval
	}
	return state
}

func RenderPlan(p *Plan) string {
	if p == nil {
		return "No active plan in this session."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Plan %s [%s] (rev %d)\n", p.ID, p.State, p.Revision)
	fmt.Fprintf(&b, "Goal: %s\n", p.Goal)
	if p.Digest != "" {
		short := p.Digest
		if len(short) > 12 {
			short = short[:12]
		}
		fmt.Fprintf(&b, "Digest: %s\n", short)
	}
	if len(p.Steps) == 0 {
		b.WriteString("Steps: (drafting — none submitted yet)\n")
	} else {
		b.WriteString("Steps:\n")
		for i := range p.Steps {
			step := &p.Steps[i]
			fmt.Fprintf(&b, "  %s %s: %s", stepMarker(step.State), step.ID, step.Title)
			if step.Tool != "" {
				fmt.Fprintf(&b, " [%s]", step.Tool)
			}
			if len(step.DependsOn) > 0 {
				fmt.Fprintf(&b, " (after: %s)", strings.Join(step.DependsOn, ", "))
			}
			b.WriteByte('\n')
		}
	}
	if p.State == StateAwaitingApproval {
		fmt.Fprintf(&b, "Action: run /plan approve %s to approve or /plan reject to decline.", p.Digest)
	}
	return strings.TrimRight(b.String(), "\n")
}

func RenderTodos(items []TodoItem, focus string) string {
	if len(items) == 0 {
		return "No active todo items in this session."
	}
	var b strings.Builder
	if focus != "" {
		fmt.Fprintf(&b, "Focus: %s\n", focus)
	}
	for _, item := range items {
		fmt.Fprintf(&b, "%s %s: %s\n", stepMarker(item.Status), item.ID, item.Title)
	}
	return strings.TrimRight(b.String(), "\n")
}

func stepMarker(st StepState) string {
	switch st {
	case StepCompleted:
		return "[x]"
	case StepInProgress:
		return "[>]"
	case StepFailed:
		return "[!]"
	case StepSkipped:
		return "[-]"
	default:
		return "[ ]"
	}
}

func cloneSteps(in []Step) []Step {
	out := make([]Step, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].DependsOn = slices.Clone(in[i].DependsOn)
	}
	return out
}

func stepStateByID(steps []Step, id string) StepState {
	for i := range steps {
		if steps[i].ID == id {
			return steps[i].State
		}
	}
	return ""
}

func updateStepState(steps []Step, id string, state StepState, detail string) {
	for i := range steps {
		if steps[i].ID == id {
			steps[i].State = state
			if detail != "" {
				steps[i].Detail = detail
			}
			return
		}
	}
}

func countCompletedSteps(steps []Step) int {
	n := 0
	for i := range steps {
		if steps[i].State == StepCompleted {
			n++
		}
	}
	return n
}

func countCompletedTodos(items []TodoItem) int {
	n := 0
	for i := range items {
		if items[i].Status == StepCompleted {
			n++
		}
	}
	return n
}

func newPlanID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "plan-" + hex.EncodeToString(buf[:]), nil
}

func newEventID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return EventIDPrefix + hex.EncodeToString(buf[:]), nil
}

func mapServiceError(err error) error {
	if err == nil {
		return nil
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		return err
	}
	return wrapPlan(ErrorCodeStorageFailed, err.Error(), err)
}
