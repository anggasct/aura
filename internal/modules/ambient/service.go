package ambient

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/trigger"
)

const nodeOnlineWindow = 5 * time.Minute

type ServiceDeps struct {
	Config                Config
	Store                 *SQLiteStore
	Effects               *effect.Executor
	Sessions              SessionEnsurer
	Notifier              Notifier
	OwnerDest             OwnerDestination
	Escalator             EscalationRunner
	Scripts               ScriptEvaluator
	TriggerPin            TriggerPinResolver
	HaltGate              ConstitutionGate
	HostVerifier          HostStateVerifier
	Dispatcher            ActuatorDispatcher
	UnifiedRules          UnifiedRulePort
	LeaseKey              ed25519.PrivateKey
	LeaseIssuer           *LeaseIssuer
	ScriptSandboxOverride *bool
	Now                   func() time.Time
	Logger                *slog.Logger
}

type nodeBucket struct {
	tokens   float64
	lastFill time.Time
}

type Service struct {
	cfg                   Config
	store                 *SQLiteStore
	safety                *SafetyInterlock
	leases                *LeaseIssuer
	effects               *effect.Executor
	sessions              SessionEnsurer
	notifier              Notifier
	ownerDest             OwnerDestination
	escalator             EscalationRunner
	scripts               ScriptEvaluator
	triggerPin            TriggerPinResolver
	dispatcher            ActuatorDispatcher
	unifiedRules          UnifiedRulePort
	scriptSandboxOverride *bool
	now                   func() time.Time
	logger                *slog.Logger

	queueSem chan struct{}

	rateMu      sync.Mutex
	nodeBuckets map[string]*nodeBucket

	escMu         sync.Mutex
	escalationLog map[string][]time.Time
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "ambient service requires store")
	}
	cfg := deps.Config
	if cfg.MaxPayloadBytes == 0 {
		cfg = Default()
		cfg.Enabled = deps.Config.Enabled
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid ambient config", err)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	leases := deps.LeaseIssuer
	if leases == nil {
		var err error
		leases, err = NewLeaseIssuer(deps.LeaseKey, time.Duration(cfg.LeaseMaxTTL), now)
		if err != nil {
			return nil, err
		}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		cfg:                   cfg,
		store:                 deps.Store,
		safety:                NewSafetyInterlock(deps.HaltGate, deps.Store, deps.HostVerifier, now, time.Duration(cfg.MaxClockSkew)),
		leases:                leases,
		effects:               deps.Effects,
		sessions:              deps.Sessions,
		notifier:              deps.Notifier,
		ownerDest:             deps.OwnerDest,
		escalator:             deps.Escalator,
		scripts:               deps.Scripts,
		triggerPin:            deps.TriggerPin,
		dispatcher:            deps.Dispatcher,
		unifiedRules:          deps.UnifiedRules,
		scriptSandboxOverride: deps.ScriptSandboxOverride,
		now:                   now,
		logger:                logger,
		queueSem:              make(chan struct{}, cfg.GlobalQueueCap),
		nodeBuckets:           make(map[string]*nodeBucket),
		escalationLog:         make(map[string][]time.Time),
	}, nil
}

func (s *Service) Config() Config {
	return s.cfg
}

func (s *Service) LeaseIssuer() *LeaseIssuer {
	if s == nil {
		return nil
	}
	return s.leases
}

func (s *Service) scriptSandboxSupported() bool {
	if s != nil && s.scriptSandboxOverride != nil {
		return *s.scriptSandboxOverride
	}
	return platformScriptSandboxSupported()
}

func (s *Service) RegisterNode(ctx context.Context, rec *NodeRecord) (NodeRecord, error) {
	if rec == nil {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node record is required")
	}
	cp := *rec
	cp.Status = NodeStatusPending
	return s.store.InsertPendingNode(ctx, &cp, s.now().UTC())
}

func (s *Service) ApproveNode(ctx context.Context, ownerID, nodeID, expectedCapabilitiesSHA256 string) (NodeRecord, error) {
	return s.store.ApproveNode(ctx, ownerID, nodeID, expectedCapabilitiesSHA256, s.now().UTC())
}

func (s *Service) RevokeNode(ctx context.Context, ownerID, nodeID string) (NodeRecord, error) {
	return s.store.RevokeNode(ctx, ownerID, nodeID, s.now().UTC())
}

func (s *Service) UpdateNodeCapabilities(ctx context.Context, nodeID string, caps NodeCapabilities, preserveActive bool) (NodeRecord, error) {
	return s.store.UpdateNodeCapabilities(ctx, nodeID, caps, preserveActive, s.now().UTC())
}

func (s *Service) GetNode(ctx context.Context, nodeID string) (NodeRecord, error) {
	return s.store.GetNode(ctx, nodeID)
}

func (s *Service) ListNodes(ctx context.Context, filter *NodeListFilter) ([]NodeRecord, error) {
	return s.store.ListNodes(ctx, filter)
}

func (s *Service) BackfillMaxHazardClass(ctx context.Context) error {
	return s.store.BackfillMaxHazardClass(ctx)
}

func (s *Service) ListHomeNodes(ctx context.Context, ownerID string) ([]NodeRecord, error) {
	return s.store.ListHomeNodes(ctx, ownerID)
}

func (s *Service) UpdateNodeHomeChoice(ctx context.Context, ownerID, nodeID string, choice *AccessChoice, customName, areaID, areaName *string) (NodeRecord, error) {
	return s.store.UpdateNodeHomeChoice(ctx, ownerID, nodeID, choice, customName, areaID, areaName, s.now().UTC())
}

func (s *Service) ForgetMissingNode(ctx context.Context, ownerID, nodeID string) error {
	rec, err := s.store.GetNode(ctx, nodeID)
	if err != nil {
		return err
	}
	if ownerID != "" && rec.OwnerID != ownerID {
		return errorf(ErrorCodeOwnerOnly, "ambient node %q does not belong to owner", nodeID)
	}
	return s.store.DeleteNode(ctx, nodeID)
}

func (s *Service) ListLegacyRules(ctx context.Context) ([]RuleRecord, error) {
	return s.store.ListLegacyRules(ctx)
}

func (s *Service) DeleteLegacyRule(ctx context.Context, ruleID string) error {
	return s.store.DeleteLegacyRule(ctx, ruleID)
}

func (s *Service) DirectActuateFromHomeRule(ctx context.Context, ownerID, nodeID, actuatorID, action string, params map[string]any, idempotencyKey string) (ActuationResponse, error) {
	return s.Actuate(ctx, &ActuationRequest{
		OwnerID:        ownerID,
		NodeID:         nodeID,
		ActuatorID:     actuatorID,
		Action:         action,
		Params:         params,
		Critical:       false,
		DirectRule:     true,
		Tainted:        true,
		SessionID:      "ambient:" + ownerID,
		IdempotencyKey: idempotencyKey,
	})
}

func (s *Service) NodeOnline(ctx context.Context, node *NodeRecord) bool {
	if node == nil || node.Status != NodeStatusActive {
		return false
	}
	if s.dispatcher != nil {
		return s.dispatcher.IsReachable(ctx, node.ID)
	}
	if node.LastSeenAt.IsZero() {
		return false
	}
	age := s.now().UTC().Sub(node.LastSeenAt.UTC())
	return age <= nodeOnlineWindow && age >= -time.Duration(s.cfg.MaxClockSkew)
}

func (s *Service) UpsertRule(ctx context.Context, rule *RuleRecord) (RuleRecord, error) {
	if err := ValidateRule(ctx, rule, s.store); err != nil {
		return RuleRecord{}, err
	}
	if s.unifiedRules != nil {
		return s.unifiedRules.UpsertAmbientRule(ctx, rule)
	}
	return s.store.UpsertRule(ctx, rule, s.now().UTC())
}

func (s *Service) ListRules(ctx context.Context, ownerID, eventKind string, enabledOnly bool) ([]RuleRecord, error) {
	if s.unifiedRules != nil {
		return s.unifiedRules.ListAmbientRules(ctx, ownerID, eventKind, enabledOnly)
	}
	return s.store.ListRules(ctx, ownerID, eventKind, enabledOnly)
}

func (s *Service) allowNodeRate(nodeID string, now time.Time) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	b, ok := s.nodeBuckets[nodeID]
	if !ok {
		b = &nodeBucket{
			tokens:   float64(s.cfg.PerNodeBurst),
			lastFill: now,
		}
		s.nodeBuckets[nodeID] = b
	}
	elapsed := now.Sub(b.lastFill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * float64(s.cfg.PerNodeRatePerSec)
		if b.tokens > float64(s.cfg.PerNodeBurst) {
			b.tokens = float64(s.cfg.PerNodeBurst)
		}
		b.lastFill = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func (s *Service) allowEscalation(ownerID string, now time.Time) bool {
	s.escMu.Lock()
	defer s.escMu.Unlock()
	cutoff := now.Add(-time.Hour)
	entries := s.escalationLog[ownerID]
	kept := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= s.cfg.MaxEscalationsPerHour {
		s.escalationLog[ownerID] = kept
		return false
	}
	s.escalationLog[ownerID] = append(kept, now)
	return true
}

func (s *Service) IngestEvent(ctx context.Context, env *EventEnvelope) (IngestResult, error) {
	if env == nil {
		return IngestResult{}, errorf(ErrorCodeInvalidArgument, "event envelope must not be nil")
	}
	if len(env.PayloadJSON) > s.cfg.MaxPayloadBytes {
		return IngestResult{}, errorf(ErrorCodePayloadTooLarge, "event payload %d bytes exceeds max_payload_bytes %d", len(env.PayloadJSON), s.cfg.MaxPayloadBytes)
	}
	if strings.TrimSpace(env.NodeID) == "" || strings.TrimSpace(env.EventKind) == "" || strings.TrimSpace(env.DedupeKey) == "" {
		return IngestResult{}, errorf(ErrorCodeInvalidArgument, "node_id, event_kind, and dedupe_key are required")
	}

	select {
	case s.queueSem <- struct{}{}:
		defer func() { <-s.queueSem }()
	default:
		return IngestResult{}, errorf(ErrorCodeRateLimited, "ambient event bus global queue cap reached")
	}

	now := s.now().UTC()
	node, err := s.store.GetNode(ctx, env.NodeID)
	if err != nil {
		return IngestResult{}, err
	}
	if node.Status != NodeStatusActive {
		return IngestResult{}, errorf(ErrorCodeNodeInactive, "ambient node %q is not active (status=%s)", node.ID, node.Status)
	}
	if env.CapabilitiesSHA256 == "" || env.CapabilitiesSHA256 != node.CapabilitiesSHA256 {
		return IngestResult{}, errorf(ErrorCodeCapabilitiesMismatch, "event capabilities_sha256 does not match pinned node contract")
	}
	if !nodeHasActiveSensor(&node, env.EventKind) {
		return IngestResult{}, errorf(ErrorCodeOSPermissionDenied, "sensor for event_kind %q on node %q is not granted OS permission", env.EventKind, node.ID)
	}
	if env.SigAlg != node.PubKeyAlg {
		return IngestResult{}, errorf(ErrorCodeAuthFailed, "event sig_alg %q does not match pinned pubkey_alg %q", env.SigAlg, node.PubKeyAlg)
	}
	payloadSHA := SHA256Hex(env.PayloadJSON)
	signingMsg, err := BuildEventSigningPayload(env, payloadSHA)
	if err != nil {
		return IngestResult{}, err
	}
	if err := VerifySignature(node.PubKeyAlg, node.PubKeyB64, signingMsg, env.SignatureB64); err != nil {
		return IngestResult{}, err
	}
	if !s.allowNodeRate(node.ID, now) {
		return IngestResult{}, errorf(ErrorCodeRateLimited, "ambient node %q rate limit exceeded", node.ID)
	}

	// Reject timestamps outside [now - min(event_retention_ttl, max_clock_skew), now + max_clock_skew].
	// Retention pruning only removes rows older than event_retention_ttl + max_clock_skew,
	// so pruned dedupe_keys can never pass this window check and be replayed.
	pastWindow := min(time.Duration(s.cfg.EventRetentionTTL), time.Duration(s.cfg.MaxClockSkew))
	if env.OccurredAt.IsZero() || env.OccurredAt.Before(now.Add(-pastWindow)) || env.OccurredAt.After(now.Add(time.Duration(s.cfg.MaxClockSkew))) {
		return IngestResult{}, errorf(ErrorCodeEventTimestampSkew, "event occurred_at %s is outside allowed clock skew window", formatTime(env.OccurredAt))
	}

	if len(env.PayloadJSON) > 0 && !json.Valid(env.PayloadJSON) {
		return IngestResult{}, errorf(ErrorCodeInvalidArgument, "payload_json must be valid JSON")
	}

	logRec := &EventLogRecord{
		ID:            newID("ambevt"),
		OwnerID:       node.OwnerID,
		NodeID:        node.ID,
		EventKind:     env.EventKind,
		DedupeKey:     env.DedupeKey,
		OccurredAt:    env.OccurredAt.UTC(),
		Outcome:       EventOutcomeNoop,
		PayloadSHA256: payloadSHA,
		CreatedAt:     now,
	}
	inserted, err := s.store.InsertEventLog(ctx, logRec)
	if err != nil {
		return IngestResult{}, err
	}
	if !inserted {
		return IngestResult{Outcome: EventOutcomeDropped}, errorf(ErrorCodeEventDuplicate, "duplicate event (%s, %s)", env.NodeID, env.DedupeKey)
	}
	_ = s.store.TouchNodeLastSeen(ctx, node.ID, now)

	payloadMap := make(map[string]any)
	if len(env.PayloadJSON) > 0 {
		_ = json.Unmarshal(env.PayloadJSON, &payloadMap)
	}

	if s.unifiedRules != nil {
		res, evalErr := s.unifiedRules.EvaluateAmbientEvent(ctx, &node, env, payloadMap, logRec.ID, now)
		if evalErr != nil {
			_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
			return res, evalErr
		}
		if res.EventID == "" {
			res.EventID = logRec.ID
		}
		if err := s.store.UpdateEventOutcome(ctx, logRec.ID, res.Outcome); err != nil {
			return res, err
		}
		return res, nil
	}

	rules, err := s.store.ListRules(ctx, node.OwnerID, env.EventKind, true)
	if err != nil {
		return IngestResult{}, err
	}

	res := IngestResult{
		EventID: logRec.ID,
		Outcome: EventOutcomeNoop,
	}

	for i := range rules {
		rule := &rules[i]
		if !MatchesNodeFilter(&rule.NodeFilter, &node) {
			continue
		}
		if !EvaluateCondition(&rule.Predicate, env, payloadMap) {
			continue
		}
		res.Matched++

		if strings.TrimSpace(rule.ScriptSkillRef) != "" {
			if !s.scriptSandboxSupported() {
				_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
				return res, errorf(ErrorCodeCapabilityUnavailable, "zero-LLM trigger scripts require Linux sandbox support")
			}
			scriptOutcome, scriptErr := s.evaluateRuleScript(ctx, rule, &node, env, payloadMap)
			if scriptErr != nil {
				_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
				return res, scriptErr
			}
			if scriptOutcome.Status == trigger.StatusScriptFailed {
				_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
				if scriptOutcome.ErrorCode == "sandbox_unavailable" {
					return res, errorf(ErrorCodeCapabilityUnavailable, "trigger script sandbox unavailable")
				}
				return res, errorf(ErrorCodeUnavailable, "trigger script failed: %s", scriptOutcome.ErrorCode)
			}
			if scriptOutcome.Status == trigger.StatusNoop {
				continue
			}
			if scriptOutcome.Status != trigger.StatusTriggered {
				continue
			}
		}

		claimed, claimErr := s.store.TryClaimRuleCooldown(ctx, rule.ID, rule.CooldownSeconds, now)
		if claimErr != nil {
			_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
			return res, claimErr
		}
		if !claimed {
			continue
		}

		outcome, execErr := s.executeRuleAction(ctx, rule, &node, env, logRec.ID, now)
		if execErr != nil {
			_ = s.store.UpdateEventOutcome(ctx, logRec.ID, EventOutcomeDropped)
			return res, execErr
		}
		res.FiredRules = append(res.FiredRules, rule.ID)
		res.Outcome = promoteOutcome(res.Outcome, outcome)
	}

	if err := s.store.UpdateEventOutcome(ctx, logRec.ID, res.Outcome); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Service) evaluateRuleScript(ctx context.Context, rule *RuleRecord, node *NodeRecord, env *EventEnvelope, payload map[string]any) (trigger.Outcome, error) {
	if s.scripts == nil {
		return trigger.Outcome{}, errorf(ErrorCodeCapabilityUnavailable, "trigger script runner is not configured")
	}
	sha := rule.ActionConfig.ScriptSHA256
	if sha == "" && s.triggerPin != nil && rule.ActionConfig.ScriptRelPath != "" {
		resolved, err := s.triggerPin.ResolveTriggerPin(ctx, rule.ScriptSkillRef, rule.ActionConfig.ScriptRelPath)
		if err != nil {
			return trigger.Outcome{}, wrapError(ErrorCodeCapabilityUnavailable, "resolve pinned trigger script", err)
		}
		sha = resolved
	}
	spec := &trigger.Spec{
		SkillID:      rule.ScriptSkillRef,
		Script:       rule.ActionConfig.ScriptRelPath,
		ScriptSHA256: sha,
		Mode:         trigger.ModeLLMTurn,
	}
	bodyRaw, marshalErr := json.Marshal(map[string]any{
		"node_id":    node.ID,
		"node_class": string(node.NodeClass),
		"event_kind": env.EventKind,
		"dedupe_key": env.DedupeKey,
		"data":       payload,
	})
	if marshalErr != nil {
		return trigger.Outcome{}, wrapError(ErrorCodeUnavailable, "marshal trigger script input", marshalErr)
	}
	input := &trigger.Input{
		Source:    "ambient",
		ID:        rule.ID,
		EventID:   env.DedupeKey,
		EventType: env.EventKind,
		Timestamp: env.OccurredAt.UTC(),
		Body:      bodyRaw,
	}
	return s.scripts.Evaluate(ctx, spec, input), nil
}

func (s *Service) executeRuleAction(ctx context.Context, rule *RuleRecord, node *NodeRecord, env *EventEnvelope, eventID string, now time.Time) (EventOutcome, error) {
	switch rule.ActionKind {
	case ActionKindNoop:
		return EventOutcomeNoop, nil

	case ActionKindDirectNotify:
		if s.notifier == nil {
			return EventOutcomeNotified, nil
		}
		dest := strings.TrimSpace(rule.ActionConfig.DestinationAlias)
		if dest == "" && s.ownerDest != nil {
			if def, err := s.ownerDest.DefaultDestination(ctx); err == nil {
				dest = def
			}
		}
		priority := strings.TrimSpace(rule.ActionConfig.Priority)
		if priority == "" {
			priority = PriorityInfo
		}
		body := strings.TrimSpace(rule.ActionConfig.Message)
		if body == "" {
			body = "Ambient event " + env.EventKind + " from " + node.Name
		}
		if _, err := s.notifier.Notify(ctx, &NotifyRequest{
			IdempotencyKey:   "ambient:notify:" + eventID + ":" + rule.ID,
			Priority:         priority,
			DestinationAlias: dest,
			Title:            rule.Name,
			Body:             body,
			Tainted:          true,
		}); err != nil {
			return EventOutcomeDropped, err
		}
		return EventOutcomeNotified, nil

	case ActionKindDirectActuate:
		_, err := s.Actuate(ctx, &ActuationRequest{
			OwnerID:        node.OwnerID,
			NodeID:         rule.ActionConfig.TargetNodeID,
			ActuatorID:     rule.ActionConfig.ActuatorID,
			Action:         rule.ActionConfig.Action,
			Params:         rule.ActionConfig.Params,
			Critical:       false,
			DirectRule:     true,
			Tainted:        true,
			SessionID:      "ambient:" + node.OwnerID,
			IdempotencyKey: "ambient:direct:" + eventID + ":" + rule.ID,
		})
		if err != nil {
			return EventOutcomeDropped, err
		}
		return EventOutcomeActuated, nil

	case ActionKindEscalateTurn:
		if !s.allowEscalation(node.OwnerID, now) {
			return EventOutcomeDropped, errorf(ErrorCodeRateLimited, "ambient max_escalations_per_hour cap reached for owner %q", node.OwnerID)
		}
		if s.escalator != nil {
			if err := s.escalator.Escalate(ctx, &EscalationRequest{
				OwnerID:     node.OwnerID,
				NodeID:      node.ID,
				EventID:     eventID,
				EventKind:   env.EventKind,
				RuleID:      rule.ID,
				RuleName:    rule.Name,
				Prompt:      rule.ActionConfig.Prompt,
				PayloadJSON: env.PayloadJSON,
				Tainted:     true,
				TaintSource: "ambient_node:" + node.ID,
			}); err != nil {
				return EventOutcomeDropped, err
			}
		}
		return EventOutcomeEscalated, nil

	default:
		return EventOutcomeDropped, errorf(ErrorCodeInvalidArgument, "unsupported action_kind %q", rule.ActionKind)
	}
}

func (s *Service) Actuate(ctx context.Context, req *ActuationRequest) (ActuationResponse, error) {
	if req == nil {
		return ActuationResponse{}, errorf(ErrorCodeInvalidArgument, "actuation request must not be nil")
	}
	if strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.ActuatorID) == "" || strings.TrimSpace(req.Action) == "" {
		return ActuationResponse{}, errorf(ErrorCodeInvalidArgument, "node_id, actuator_id, and action are required")
	}
	if strings.TrimSpace(req.OwnerID) == "" {
		req.OwnerID = defaultOwnerID
	}

	node, err := s.store.GetNode(ctx, req.NodeID)
	if err != nil {
		return ActuationResponse{}, err
	}
	actuator, found := findActuator(&node, req.ActuatorID)
	if !found {
		return ActuationResponse{}, errorf(ErrorCodeNotFound, "actuator %q not found on node %q", req.ActuatorID, node.ID)
	}

	if err := s.safety.CheckActuation(ctx, &node, &actuator, req); err != nil {
		return ActuationResponse{}, err
	}

	if s.dispatcher == nil || !s.dispatcher.IsReachable(ctx, node.ID) {
		return ActuationResponse{}, errorf(ErrorCodeNodeUnreachable, "ambient node %q is offline or unreachable", node.ID)
	}

	actionDigest, err := CanonicalActionDigest(node.ID, actuator.ID, req.Action, req.Params)
	if err != nil {
		return ActuationResponse{}, err
	}

	intentID := strings.TrimSpace(req.IdempotencyKey)
	if intentID == "" {
		intentID = newID("ambint")
	}

	dispatchOnce := func(execCtx context.Context, effIntentID string) (ActuationResponse, error) {
		lease, leaseErr := s.leases.Issue(effIntentID, node.ID, actuator.ID, actionDigest, time.Duration(s.cfg.LeaseMaxTTL))
		if leaseErr != nil {
			return ActuationResponse{}, leaseErr
		}
		callCtx, cancel := context.WithTimeout(execCtx, time.Duration(s.cfg.ActuationTimeout))
		defer cancel()
		dispRes, dispErr := s.dispatcher.Dispatch(callCtx, &DispatchCommand{
			Lease:      lease,
			NodeID:     node.ID,
			ActuatorID: actuator.ID,
			Action:     req.Action,
			Params:     req.Params,
		})
		if dispErr != nil {
			if errors.Is(dispErr, context.DeadlineExceeded) {
				return ActuationResponse{}, wrapError(ErrorCodeNodeUnreachable, "ambient actuation timed out", dispErr)
			}
			return ActuationResponse{}, dispErr
		}
		executedAt := s.now().UTC()
		status := "executed"
		var state map[string]any
		if dispRes != nil {
			if dispRes.Status != "" {
				status = dispRes.Status
			}
			state = dispRes.State
			if !dispRes.ExecutedAt.IsZero() {
				executedAt = dispRes.ExecutedAt.UTC()
			}
		}
		return ActuationResponse{
			IntentID:    effIntentID,
			LeaseID:     lease.LeaseID,
			NodeID:      node.ID,
			ActuatorID:  actuator.ID,
			Action:      req.Action,
			HazardClass: actuator.HazardClass,
			Status:      status,
			State:       state,
			ExecutedAt:  executedAt,
		}, nil
	}

	if req.EffectIntentID != "" {
		return dispatchOnce(ctx, req.EffectIntentID)
	}

	if s.effects != nil {
		sessionID := strings.TrimSpace(req.SessionID)
		if sessionID == "" {
			sessionID = "ambient:" + req.OwnerID
		}
		if s.sessions != nil {
			_ = s.sessions.EnsureSystemSession(ctx, sessionID)
		}
		reqPayload, marshalErr := json.Marshal(map[string]any{
			"node_id":      node.ID,
			"actuator_id":  actuator.ID,
			"action":       req.Action,
			"params":       req.Params,
			"hazard_class": actuator.HazardClass,
		})
		if marshalErr != nil {
			return ActuationResponse{}, wrapError(ErrorCodeUnavailable, "marshal actuation effect request", marshalErr)
		}
		classification := effect.ClassificationEffectful
		if IsCriticalHazard(actuator.HazardClass) {
			classification = effect.ClassificationIrreversible
		}
		opName := OperationNameDirectActuate
		if !req.DirectRule {
			opName = operationAmbientActuate
			if req.Critical {
				opName = operationAmbientActuateCritical
			}
		}
		var resp ActuationResponse
		provider := &actuationEffectProvider{
			run: func(execCtx context.Context, effIntentID string) (ActuationResponse, error) {
				out, callErr := dispatchOnce(execCtx, effIntentID)
				if callErr != nil {
					return ActuationResponse{}, callErr
				}
				resp = out
				return out, nil
			},
		}
		execOut, execErr := s.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      sessionID,
			TurnID:         req.TurnID,
			ToolCallID:     req.ToolCallID,
			IdempotencyKey: intentID,
			Provider:       ProviderNameDirectActuate,
			Operation:      opName,
			Classification: classification,
			Request:        reqPayload,
			EventKind:      effect.EventKindChannelRequested,
		}, provider)
		if execErr != nil {
			return ActuationResponse{}, execErr
		}
		if execOut != nil && execOut.State == effect.StateFailed {
			return ActuationResponse{}, errorf(ErrorCodeUnavailable, "ambient actuation failed: %s", execOut.SafeErrorCode)
		}
		if resp.IntentID == "" && execOut != nil && len(execOut.ProviderReceipt) > 0 {
			_ = json.Unmarshal(execOut.ProviderReceipt, &resp)
		}
		return resp, nil
	}

	return dispatchOnce(ctx, intentID)
}

func (s *Service) PruneRetention(ctx context.Context) (int64, error) {
	cutoff := s.now().UTC().Add(-(time.Duration(s.cfg.EventRetentionTTL) + time.Duration(s.cfg.MaxClockSkew)))
	return s.store.PruneExpiredEvents(ctx, cutoff)
}

func (s *Service) Run(ctx context.Context) error {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := s.PruneRetention(ctx); err != nil {
				s.logger.WarnContext(ctx, "ambient event log retention sweep failed", "error", err)
			}
		}
	}
}

func nodeHasActiveSensor(node *NodeRecord, eventKind string) bool {
	if node == nil {
		return false
	}
	for i := range node.Capabilities.Sensors {
		sensor := &node.Capabilities.Sensors[i]
		if sensor.EventKind == eventKind || sensor.EventKind == "*" {
			if sensor.OSPermissionGranted {
				return true
			}
		}
	}
	return false
}

func findActuator(node *NodeRecord, actuatorID string) (ActuatorDescriptor, bool) {
	if node == nil {
		return ActuatorDescriptor{}, false
	}
	for i := range node.Capabilities.Actuators {
		if node.Capabilities.Actuators[i].ID == actuatorID {
			return node.Capabilities.Actuators[i], true
		}
	}
	return ActuatorDescriptor{}, false
}

func outcomeRank(o EventOutcome) int {
	switch o {
	case EventOutcomeDropped:
		return 0
	case EventOutcomeNoop:
		return 1
	case EventOutcomeNotified:
		return 2
	case EventOutcomeActuated:
		return 3
	case EventOutcomeEscalated:
		return 4
	default:
		return 0
	}
}

func promoteOutcome(cur, next EventOutcome) EventOutcome {
	if outcomeRank(next) > outcomeRank(cur) {
		return next
	}
	return cur
}

type actuationEffectProvider struct {
	run func(ctx context.Context, intentID string) (ActuationResponse, error)
}

func (*actuationEffectProvider) SupportsIdempotency() bool { return false }

func (p *actuationEffectProvider) Invoke(ctx context.Context, inv *effect.Invocation) (effect.Outcome, error) {
	out, err := p.run(ctx, inv.IntentID)
	if err != nil {
		return effect.Outcome{
			Succeeded:     false,
			SafeErrorCode: string(ErrorCodeUnavailable),
		}, err
	}
	raw, marshalErr := json.Marshal(out)
	if marshalErr != nil {
		return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodeUnavailable)}, marshalErr
	}
	return effect.Outcome{
		Succeeded: true,
		Receipt:   raw,
		Result:    raw,
	}, nil
}
