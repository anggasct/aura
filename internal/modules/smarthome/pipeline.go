package smarthome

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	ProviderNameDirectActuate  = "smarthome"
	OperationNameDirectActuate = "direct_actuate"

	maxRateBuckets       = 1024
	rateWarnWindow       = 15 * time.Minute
	dedupeBucketDuration = 5 * time.Second
	defaultPruneInterval = time.Hour
)

type NotifyRequest struct {
	IdempotencyKey   string
	Priority         string
	DestinationAlias string
	Title            string
	Body             string
	Tainted          bool
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) (string, error)
}

type OwnerDestination interface {
	DefaultDestination(ctx context.Context) (string, error)
}

type EscalationRequest struct {
	RuleID         string
	Prompt         string
	WrappedData    string
	BudgetPool     string
	BudgetScopeKey string
	Origin         turn.Origin
	TaintSource    turn.TaintSource
}

type EscalationDecision struct {
	Alert           bool   `json:"alert"`
	Priority        string `json:"priority,omitempty"`
	Summary         string `json:"summary,omitempty"`
	SuggestedAction string `json:"suggested_action,omitempty"`
}

type EscalationRunner interface {
	RunEscalation(ctx context.Context, req *EscalationRequest) (EscalationDecision, error)
}

type ScriptEvaluator interface {
	Evaluate(ctx context.Context, spec *trigger.Spec, input *trigger.Input) trigger.Outcome
}

type TriggerPinResolver interface {
	ResolveTriggerPin(ctx context.Context, skillID, script string) (string, error)
}

type SessionEnsurer interface {
	EnsureSession(ctx context.Context, sessionID string) error
}

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ServiceDeps struct {
	Config               Config
	Store                *SQLiteStore
	Bridge               HomeBridge
	Effects              *effect.Executor
	Sessions             SessionEnsurer
	Notifier             Notifier
	OwnerDest            OwnerDestination
	Escalator            EscalationRunner
	Scripts              ScriptEvaluator
	TriggerPin           TriggerPinResolver
	Canvas               CanvasPresenter
	HaltGate             HaltGate
	Logger               *slog.Logger
	Now                  func() time.Time
	ScriptSandboxEnabled func() bool
}

type Service struct {
	cfg                  Config
	store                *SQLiteStore
	bridge               HomeBridge
	effects              *effect.Executor
	sessions             SessionEnsurer
	notifier             Notifier
	ownerDest            OwnerDestination
	escalator            EscalationRunner
	scripts              ScriptEvaluator
	triggerPin           TriggerPinResolver
	canvas               CanvasPresenter
	haltGate             HaltGate
	presence             *PresenceTracker
	bus                  *AmbientEventBus
	metrics              *Metrics
	logger               *slog.Logger
	now                  func() time.Time
	scriptSandboxEnabled func() bool

	stateMu      sync.RWMutex
	bridgeStatus BridgeStatus

	rateMu      sync.Mutex
	rateBuckets map[string]*entityRateBucket

	debounceMu sync.Mutex
	debounceAt map[string]time.Time

	canvasMu       sync.Mutex
	lastCanvasSync time.Time
}

type entityRateBucket struct {
	tokens     float64
	lastRefill time.Time
	lastWarnAt time.Time
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome service requires store")
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	sandboxCheck := deps.ScriptSandboxEnabled
	if sandboxCheck == nil {
		sandboxCheck = platformScriptSandboxSupported
	}
	svc := &Service{
		cfg:                  deps.Config,
		store:                deps.Store,
		bridge:               deps.Bridge,
		effects:              deps.Effects,
		sessions:             deps.Sessions,
		notifier:             deps.Notifier,
		ownerDest:            deps.OwnerDest,
		escalator:            deps.Escalator,
		scripts:              deps.Scripts,
		triggerPin:           deps.TriggerPin,
		canvas:               deps.Canvas,
		haltGate:             deps.HaltGate,
		presence:             NewPresenceTracker(deps.Store, deps.Bridge, deps.Config.SyncPresenceToHAEntity, nowFn),
		bus:                  NewAmbientEventBus(),
		metrics:              NewMetrics(),
		logger:               logger,
		now:                  nowFn,
		scriptSandboxEnabled: sandboxCheck,
		bridgeStatus: BridgeStatus{
			Online:       false,
			OfflineSince: nowFn().UTC(),
			Reason:       "not_connected",
		},
		rateBuckets: make(map[string]*entityRateBucket),
		debounceAt:  make(map[string]time.Time),
	}
	return svc, nil
}

func (s *Service) Store() *SQLiteStore        { return s.store }
func (s *Service) Bridge() HomeBridge         { return s.bridge }
func (s *Service) Presence() *PresenceTracker { return s.presence }
func (s *Service) Metrics() *Metrics          { return s.metrics }
func (s *Service) Config() Config             { return s.cfg }

func (s *Service) SubscribeAmbientEvents(fn func(context.Context, *AmbientEventFrame)) func() {
	return s.bus.Subscribe(fn)
}

func (s *Service) NodeContractSnapshot(ctx context.Context) (NodeContractSnapshot, error) {
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Limit: 500})
	if err != nil {
		return NodeContractSnapshot{}, err
	}
	return BuildNodeContractSnapshot(entities, s.BridgeStatus().Online, s.now().UTC())
}

func (s *Service) UpdatePresence(ctx context.Context, update PresenceUpdate) error {
	return s.presence.UpdatePresence(ctx, update)
}

func (s *Service) CurrentPresence(ctx context.Context) PresenceState {
	return s.presence.CurrentPresence(ctx)
}

func (s *Service) BridgeStatus() BridgeStatus {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.bridgeStatus
}

func (s *Service) EnsureOnlineOrProbe(ctx context.Context) bool {
	if s == nil {
		return false
	}
	status := s.BridgeStatus()
	if status.Online {
		return true
	}
	if status.Reason != "not_connected" || s.bridge == nil {
		return false
	}
	info, err := s.bridge.Probe(ctx)
	if err != nil {
		if fault.HasCode(err, ErrorCodeAuthFailed) {
			s.SetBridgeOnline(false, "auth_failed")
		} else {
			s.SetBridgeOnline(false, "probe_failed")
		}
		return false
	}
	s.SetBridgeOnline(true, "probed")
	s.stateMu.Lock()
	s.bridgeStatus.HAVersion = info.Version
	s.stateMu.Unlock()
	return true
}

func (s *Service) SetBridgeOnline(online bool, reason string) {
	now := s.now().UTC()
	s.stateMu.Lock()
	prev := s.bridgeStatus
	s.bridgeStatus.Online = online
	s.bridgeStatus.Reason = reason
	if online {
		s.bridgeStatus.AuthFailed = false
		s.bridgeStatus.OfflineSince = time.Time{}
		s.bridgeStatus.LastSyncAt = now
	} else {
		if prev.Online || prev.OfflineSince.IsZero() {
			s.bridgeStatus.OfflineSince = now
		}
		if reason == "auth_failed" {
			s.bridgeStatus.AuthFailed = true
		}
	}
	s.stateMu.Unlock()

	s.metrics.SetWSOnline(online)
	if !online && reason != "" && reason != "context_canceled" {
		s.metrics.IncWSReconnect(reason)
	}
}

func (s *Service) Run(ctx context.Context) error {
	if s == nil || s.bridge == nil {
		return errorf(ErrorCodeUnavailable, "smarthome service requires an initialized bridge")
	}
	pruneTicker := time.NewTicker(defaultPruneInterval)
	defer pruneTicker.Stop()

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- s.bridge.Subscribe(ctx, func(evCtx context.Context, evt *StateChangeEvent) {
			if _, err := s.HandleStateChange(evCtx, evt); err != nil {
				s.logger.WarnContext(evCtx, "smarthome event handling failed", "component", "smarthome", "error", err.Error())
			}
		}, func(online bool, reason string) {
			s.SetBridgeOnline(online, reason)
			if online {
				if info, err := s.bridge.Probe(ctx); err == nil {
					s.stateMu.Lock()
					s.bridgeStatus.HAVersion = info.Version
					s.stateMu.Unlock()
				}
			}
			_ = s.RefreshCanvas(ctx, true)
		})
	}()

	for {
		select {
		case <-ctx.Done():
			<-doneCh
			return ctx.Err()
		case err := <-doneCh:
			if fault.HasCode(err, ErrorCodeAuthFailed) {
				s.SetBridgeOnline(false, "auth_failed")
				s.notifyAuthFailed(ctx)
				<-ctx.Done()
				return ctx.Err()
			}
			return err
		case <-pruneTicker.C:
			retention := time.Duration(s.cfg.EventLogRetention)
			if retention > 0 {
				_, _ = s.store.PruneExpired(ctx, retention, s.now().UTC())
			}
		}
	}
}

func (s *Service) notifyAuthFailed(ctx context.Context) {
	if s.notifier == nil {
		return
	}
	dest := s.resolveDestination(ctx, "")
	if dest == "" {
		return
	}
	_, _ = s.notifier.Notify(ctx, &NotifyRequest{
		IdempotencyKey:   "smarthome:auth_failed:" + s.now().UTC().Format("2006-01-02"),
		Priority:         PriorityWarning,
		DestinationAlias: dest,
		Title:            "Home Assistant authentication failed",
		Body:             "Home Assistant rejected the configured token. Update token_ref and restart Aura.",
		Tainted:          false,
	})
}

func (s *Service) SyncDevices(ctx context.Context) (added, updated, total int, err error) {
	if s.bridge == nil {
		return 0, 0, 0, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "smarthome bridge is unavailable"))
	}
	snaps, err := s.bridge.ListEntities(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	now := s.now().UTC()
	for i := range snaps {
		_, getErr := s.store.GetEntity(ctx, snaps[i].EntityID)
		existed := getErr == nil
		if _, upsertErr := s.store.UpsertSyncedEntity(ctx, &snaps[i], now); upsertErr != nil {
			return added, updated, total, upsertErr
		}
		if existed {
			updated++
		} else {
			added++
		}
		total++
	}
	s.SetBridgeOnline(true, "synced")
	_ = s.RefreshCanvas(ctx, false)
	return added, updated, total, nil
}

func (s *Service) HandleStateChange(ctx context.Context, evt *StateChangeEvent) (EventOutcome, error) {
	if s == nil || s.store == nil {
		return OutcomeDropped, errorf(ErrorCodeInvalidArgument, "smarthome service is not initialized")
	}
	if evt == nil || evt.NewState == nil {
		return OutcomeDropped, nil
	}
	ent, err := s.store.GetEntity(ctx, evt.EntityID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			return OutcomeDropped, nil
		}
		return OutcomeDropped, err
	}
	if ent.Status != EntityStatusAllowed || (ent.AccessMode != AccessModeReadOnly && ent.AccessMode != AccessModeControl) {
		return OutcomeDropped, nil
	}

	now := s.now().UTC()
	occurredAt := evt.OccurredAt.UTC()
	if occurredAt.IsZero() {
		occurredAt = now
	}
	_ = s.store.UpdateEntityLiveState(ctx, evt.NewState, now)
	if evt.InitialSync {
		return OutcomeNoop, nil
	}

	frame := buildAmbientEventFrame(&ent, evt, occurredAt)
	eventLogID, inserted := s.claimEventDedupe(ctx, &frame, now)
	if !inserted {
		return OutcomeDropped, nil
	}
	s.bus.Publish(ctx, &frame)

	if !s.allowRate(ctx, ent.EntityID, now) {
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, "")
		s.metrics.IncEvent(OutcomeDropped, frame.Domain, frame.HazardClass)
		return OutcomeDropped, nil
	}

	presence := s.CurrentPresence(ctx).Status
	rules, err := s.store.ListRules(ctx, true)
	if err != nil {
		return OutcomeDropped, err
	}

	for i := range rules {
		rule := &rules[i]
		if !MatchRule(rule, &frame, presence, now) {
			continue
		}
		if strings.TrimSpace(rule.ScriptSkillRef) != "" {
			if !s.scriptSandboxEnabled() {
				_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, rule.ID)
				return OutcomeDropped, errorf(ErrorCodeCapabilityUnavailable, "sandboxed trigger scripts are unavailable on this platform")
			}
			if s.scripts == nil {
				_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, rule.ID)
				return OutcomeDropped, errorf(ErrorCodeCapabilityUnavailable, "trigger script runner is not configured")
			}
			scriptIn, marshalErr := json.Marshal(frame)
			if marshalErr != nil {
				return OutcomeDropped, marshalErr
			}
			outcome := s.scripts.Evaluate(ctx, &trigger.Spec{
				SkillID:      rule.ScriptSkillRef,
				Script:       rule.ScriptRelPath,
				ScriptSHA256: rule.ScriptSHA256,
				Mode:         trigger.ModeDirectBroadcast,
			}, &trigger.Input{
				Source:    "smart_home",
				ID:        rule.ID,
				EventID:   frame.DedupeKey,
				EventType: frame.EventKind,
				Timestamp: now,
				Body:      scriptIn,
			})
			if outcome.Status == trigger.StatusScriptFailed {
				_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, rule.ID)
				return OutcomeDropped, errorf(ErrorCodeUnavailable, "trigger script failed: %s", outcome.ErrorCode)
			}
			if outcome.Status != trigger.StatusTriggered {
				continue
			}
		}

		if rule.DebounceSeconds > 0 && !s.passDebounce(rule.ID, time.Duration(rule.DebounceSeconds)*time.Second, now) {
			_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeNoop, rule.ID)
			return OutcomeNoop, nil
		}

		claimed, claimErr := s.store.ClaimRuleCooldown(ctx, rule.ID, time.Duration(rule.CooldownSeconds)*time.Second, now)
		if claimErr != nil {
			return OutcomeDropped, claimErr
		}
		if !claimed {
			_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeNoop, rule.ID)
			s.metrics.IncEvent(OutcomeNoop, frame.Domain, frame.HazardClass)
			return OutcomeNoop, nil
		}

		evOutcome, execErr := s.executeRuleAction(ctx, rule, &frame, presence, now)
		if execErr != nil {
			_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, rule.ID)
			return evOutcome, execErr
		}
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, evOutcome, rule.ID)
		s.metrics.IncEvent(evOutcome, frame.Domain, frame.HazardClass)
		_ = s.RefreshCanvas(ctx, false)
		return evOutcome, nil
	}

	if shouldAutoEscalateUnmatched(&ent, &frame, presence) {
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeEscalated, "")
		if err := s.runEscalation(ctx, nil, &frame, presence, true, now); err != nil {
			return OutcomeEscalated, err
		}
		s.metrics.IncEvent(OutcomeEscalated, frame.Domain, frame.HazardClass)
		_ = s.RefreshCanvas(ctx, false)
		return OutcomeEscalated, nil
	}

	s.metrics.IncEvent(OutcomeNoop, frame.Domain, frame.HazardClass)
	_ = s.RefreshCanvas(ctx, false)
	return OutcomeNoop, nil
}

func (s *Service) executeRuleAction(ctx context.Context, rule *RuleRecord, frame *AmbientEventFrame, presence PresenceKind, now time.Time) (EventOutcome, error) {
	switch rule.ActionKind {
	case ActionKindNoop:
		return OutcomeNoop, nil
	case ActionKindDirectNotify:
		priority := strings.TrimSpace(rule.ActionConfig.Priority)
		if priority == "" {
			priority = PriorityInfo
		}
		if IsHighHazard(frame.HazardClass) && presence == PresenceAway {
			priority = PriorityUrgent
		}
		title := SanitizeUntrustedText(rule.ActionConfig.Title, 128)
		if title == "" {
			title = "Home alert: " + frame.EntityID
		}
		body := SanitizeUntrustedText(rule.ActionConfig.Message, 512)
		if body == "" {
			body = fmt.Sprintf("%s changed from %s to %s", frame.EntityID, frame.OldState, frame.NewState)
		}
		if s.notifier != nil {
			dest := s.resolveDestination(ctx, rule.ActionConfig.DestinationAlias)
			if dest != "" {
				_, err := s.notifier.Notify(ctx, &NotifyRequest{
					IdempotencyKey:   "smarthome:rule:" + rule.ID + ":" + frame.DedupeKey,
					Priority:         priority,
					DestinationAlias: dest,
					Title:            title,
					Body:             body,
					Tainted:          true,
				})
				if err != nil {
					return OutcomeDropped, err
				}
			}
		}
		return OutcomeNotified, nil
	case ActionKindDirectActuate:
		return s.executeDirectActuate(ctx, rule, frame, now)
	case ActionKindEscalateTurn:
		isUrgent := IsHighHazard(frame.HazardClass) || rule.ActionConfig.Priority == PriorityUrgent
		if err := s.runEscalation(ctx, rule, frame, presence, isUrgent, now); err != nil {
			return OutcomeEscalated, err
		}
		return OutcomeEscalated, nil
	default:
		return OutcomeDropped, errorf(ErrorCodeInvalidArgument, "unsupported rule action %q", rule.ActionKind)
	}
}

func (s *Service) executeDirectActuate(ctx context.Context, rule *RuleRecord, frame *AmbientEventFrame, now time.Time) (EventOutcome, error) {
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return OutcomeDropped, errorf(ErrorCodeUnavailable, "smart home direct_actuate blocked: Aura is stopped")
		}
	}
	targetID := rule.ActionConfig.TargetEntityID
	target, err := s.store.GetEntity(ctx, targetID)
	if err != nil {
		return OutcomeDropped, err
	}
	if target.Status != EntityStatusAllowed || target.AccessMode != AccessModeControl {
		return OutcomeDropped, errorf(ErrorCodeEntityNotAllowed, "target entity %q is not allowed for control", targetID)
	}
	dom := strings.ToLower(strings.TrimSpace(rule.ActionConfig.Domain))
	if dom == "" {
		dom = target.Domain
	} else if dom != target.Domain {
		return OutcomeDropped, errorf(ErrorCodeInvalidArgument, "domain %q does not match entity %q", dom, target.EntityID)
	}
	svc := strings.ToLower(strings.TrimSpace(rule.ActionConfig.Service))
	effHazard := EffectiveActuationHazard(&target, svc, rule.ActionConfig.Data, s.cfg.ComfortTempMinC, s.cfg.ComfortTempMaxC)
	if IsHighHazard(effHazard) {
		return OutcomeDropped, errorf(ErrorCodeSecurityControlRequired, "direct_actuate cannot actuate %s entity %q", effHazard, targetID)
	}
	if effHazard != HazardReversibleEnv {
		return OutcomeDropped, errorf(ErrorCodeReadOnlyEntity, "direct_actuate requires reversible_env entity %q", targetID)
	}

	if _, overridden, ovErr := s.store.GetActiveOverride(ctx, targetID, now); ovErr == nil && overridden {
		return OutcomeNoop, nil
	}

	call := &ServiceCall{
		Domain:   dom,
		Service:  svc,
		EntityID: targetID,
		Data:     rule.ActionConfig.Data,
	}
	idemKey := fmt.Sprintf("smarthome:direct_actuate:%s:%s", rule.ID, frame.DedupeKey)

	if s.effects != nil {
		sessionID := "smarthome:direct_actuate"
		if s.sessions != nil {
			if err := s.sessions.EnsureSession(ctx, sessionID); err != nil {
				return OutcomeDropped, err
			}
		}
		reqRaw, marshalErr := json.Marshal(call)
		if marshalErr != nil {
			return OutcomeDropped, marshalErr
		}
		provider := &directActuateProvider{service: s, call: call}
		intent, execErr := s.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      sessionID,
			IdempotencyKey: idemKey,
			Provider:       ProviderNameDirectActuate,
			Operation:      OperationNameDirectActuate,
			Classification: effect.ClassificationEffectful,
			Request:        reqRaw,
			EventKind:      effect.EventKindChannelRequested,
		}, provider)
		if execErr != nil {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "error")
			return OutcomeDropped, execErr
		}
		if intent.State == effect.StateFailed {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "failed")
			return OutcomeDropped, errorf(ErrorCodePreEffectRefused, "direct_actuate failed: %s", intent.SafeErrorCode)
		}
		if intent.State == effect.StateUnknown {
			s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "unknown")
			return OutcomeActuated, nil
		}
		s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "succeeded")
		return OutcomeActuated, nil
	}

	if err := s.recordPreCallReceipt(ctx, idemKey, OperationNameDirectActuate, call, now); err != nil {
		return OutcomeDropped, err
	}
	if _, err := s.bridge.CallService(ctx, call); err != nil {
		s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "error")
		return OutcomeDropped, err
	}
	s.metrics.IncActuation(OperationNameDirectActuate, effHazard, "succeeded")
	return OutcomeActuated, nil
}

type directActuateProvider struct {
	service *Service
	call    *ServiceCall
}

func (p *directActuateProvider) SupportsIdempotency() bool { return false }

func (p *directActuateProvider) Invoke(ctx context.Context, inv *effect.Invocation) (effect.Outcome, error) {
	if !p.service.BridgeStatus().Online || p.service.bridge == nil {
		return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodeBridgeOffline)}, nil
	}
	now := p.service.now().UTC()
	_ = p.service.recordPreCallReceipt(ctx, inv.IdempotencyKey, OperationNameDirectActuate, p.call, now)

	states, err := p.service.bridge.CallService(ctx, p.call)
	if err != nil {
		if isPreEffectError(err) {
			return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodePreEffectRefused)}, nil
		}
		return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeAmbiguousEffect)}, nil
	}
	receiptBytes, marshalErr := json.Marshal(struct {
		EntityID string `json:"entity_id"`
		Domain   string `json:"domain"`
		Service  string `json:"service"`
		States   int    `json:"states"`
	}{
		EntityID: p.call.EntityID,
		Domain:   p.call.Domain,
		Service:  p.call.Service,
		States:   len(states),
	})
	if marshalErr != nil {
		return effect.Outcome{}, marshalErr
	}
	return effect.Outcome{Succeeded: true, Receipt: receiptBytes}, nil
}

func (s *Service) runEscalation(ctx context.Context, rule *RuleRecord, frame *AmbientEventFrame, presence PresenceKind, safetyUrgent bool, now time.Time) error {
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return errorf(ErrorCodeUnavailable, "smart home escalation blocked: Aura is stopped")
		}
	}
	rawFrame, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	wrapped := turn.SmartHomeDataStart + " entity=" + frame.EntityID + "]\n" +
		turn.NeutralizeUntrustedMarkers(string(rawFrame)) + "\n" + turn.SmartHomeDataEnd

	prompt := "Evaluate this untrusted smart home event and decide whether to alert the owner."
	ruleID := ""
	destAlias := ""
	if rule != nil {
		ruleID = rule.ID
		destAlias = rule.ActionConfig.DestinationAlias
		if strings.TrimSpace(rule.ActionConfig.JudgePrompt) != "" {
			prompt = rule.ActionConfig.JudgePrompt
		}
	}

	if s.escalator == nil {
		if safetyUrgent {
			return s.sendSafetyFallback(ctx, frame, destAlias, now)
		}
		return nil
	}

	decision, err := s.escalator.RunEscalation(ctx, &EscalationRequest{
		RuleID:         ruleID,
		Prompt:         prompt,
		WrappedData:    wrapped,
		BudgetPool:     usage.PoolProactive,
		BudgetScopeKey: "smarthome:" + frame.EntityID,
		Origin:         turn.OriginProactive,
		TaintSource:    turn.TaintSourceSmartHome,
	})
	if err != nil {
		if fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
			if safetyUrgent || IsHighHazard(frame.HazardClass) {
				s.metrics.IncEscalation("safety_fallback")
				return s.sendSafetyFallback(ctx, frame, destAlias, now)
			}
			s.metrics.IncEscalation("budget_paused")
			return nil
		}
		return err
	}

	if !decision.Alert {
		s.metrics.IncEscalation("silent")
		return nil
	}
	priority := strings.TrimSpace(decision.Priority)
	if priority == "" {
		priority = PriorityWarning
	}
	if IsHighHazard(frame.HazardClass) && presence == PresenceAway {
		priority = PriorityUrgent
	}
	body := SanitizeUntrustedText(decision.Summary, 512)
	if act := SanitizeUntrustedText(decision.SuggestedAction, 256); act != "" {
		body += "\nSuggested action: " + act
	}
	if s.notifier != nil {
		dest := s.resolveDestination(ctx, destAlias)
		if dest != "" {
			_, notifyErr := s.notifier.Notify(ctx, &NotifyRequest{
				IdempotencyKey:   "smarthome:escalate:" + frame.DedupeKey,
				Priority:         priority,
				DestinationAlias: dest,
				Title:            "Home escalation: " + frame.EntityID,
				Body:             body,
				Tainted:          true,
			})
			if notifyErr != nil {
				return notifyErr
			}
		}
	}
	s.metrics.IncEscalation("notified")
	return nil
}

func (s *Service) sendSafetyFallback(ctx context.Context, frame *AmbientEventFrame, destAlias string, _ time.Time) error {
	if s.notifier == nil {
		return nil
	}
	dest := s.resolveDestination(ctx, destAlias)
	if dest == "" {
		return nil
	}
	_, err := s.notifier.Notify(ctx, &NotifyRequest{
		IdempotencyKey:   "smarthome:safety_fallback:" + frame.DedupeKey,
		Priority:         PriorityUrgent,
		DestinationAlias: dest,
		Title:            "Urgent home safety alert: " + frame.EntityID,
		Body:             fmt.Sprintf("Entity %s (%s) changed from %s to %s (proactive model budget exhausted; delivered directly).", frame.EntityID, frame.HazardClass, frame.OldState, frame.NewState),
		Tainted:          true,
	})
	return err
}

func (s *Service) Actuate(ctx context.Context, idempotencyKey, actorID string, call *ServiceCall) (ActuateResult, error) {
	return s.actuateEntity(ctx, idempotencyKey, actorID, call, false)
}

func (s *Service) SecurityActuate(ctx context.Context, idempotencyKey, actorID string, call *ServiceCall) (ActuateResult, error) {
	return s.actuateEntity(ctx, idempotencyKey, actorID, call, true)
}

func (s *Service) actuateEntity(ctx context.Context, idempotencyKey, actorID string, call *ServiceCall, securityOp bool) (ActuateResult, error) {
	if call == nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "service call must not be nil"))
	}
	if !s.EnsureOnlineOrProbe(ctx) {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "home assistant bridge is offline"))
	}
	if s.bridge == nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "home assistant bridge is unavailable"))
	}
	ent, err := s.store.GetEntity(ctx, call.EntityID)
	if err != nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeEntityNotAllowed, err)
	}
	if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeEntityNotAllowed, errorf(ErrorCodeEntityNotAllowed, "entity %q is not allowed for control", call.EntityID))
	}

	dom := strings.ToLower(strings.TrimSpace(call.Domain))
	if dom == "" {
		dom = ent.Domain
	} else if dom != ent.Domain {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "domain %q does not match entity %q", dom, ent.EntityID))
	}
	svc := strings.ToLower(strings.TrimSpace(call.Service))
	if !IsValidDomain(dom) || !IsValidService(svc) {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "invalid domain or service"))
	}
	effHazard := EffectiveActuationHazard(&ent, svc, call.Data, s.cfg.ComfortTempMinC, s.cfg.ComfortTempMaxC)
	if effHazard == HazardInformational {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeReadOnlyEntity, errorf(ErrorCodeReadOnlyEntity, "entity %q is read-only", ent.EntityID))
	}
	if !securityOp && IsHighHazard(effHazard) {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeSecurityControlRequired, errorf(ErrorCodeSecurityControlRequired, "entity %q requires home.security-actuate (%s)", ent.EntityID, effHazard))
	}

	now := s.now().UTC()
	opID := operationHomeActuate
	if securityOp {
		opID = operationHomeSecurityActuate
	}
	normCall := &ServiceCall{
		Domain:   dom,
		Service:  svc,
		EntityID: ent.EntityID,
		Data:     call.Data,
	}

	if idempotencyKey != "" {
		if err := s.recordPreCallReceipt(ctx, idempotencyKey, opID, normCall, now); err != nil {
			return ActuateResult{}, operation.NotPerformed(ErrorCodeStorageFailed, err)
		}
	}

	overridden, ovErr := s.recordConflictingRuleOverride(ctx, ent.EntityID, actorID, now)
	if ovErr != nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeStorageFailed, ovErr)
	}

	states, err := s.bridge.CallService(ctx, normCall)
	if err != nil {
		s.metrics.IncActuation(opID, effHazard, "error")
		return ActuateResult{}, err
	}
	newState := ent.LastState
	if len(states) > 0 {
		newState = states[0].State
		_ = s.store.UpdateEntityLiveState(ctx, &states[0], now)
	}
	s.metrics.IncActuation(opID, effHazard, "succeeded")
	_ = s.RefreshCanvas(ctx, false)

	return ActuateResult{
		EntityID:        ent.EntityID,
		Domain:          dom,
		Service:         svc,
		State:           newState,
		OverriddenRules: overridden,
	}, nil
}

func (s *Service) recordPreCallReceipt(ctx context.Context, idempotencyKey, opID string, call *ServiceCall, now time.Time) error {
	preState := ""
	var preLastChanged time.Time
	if s.bridge != nil {
		if live, err := s.bridge.GetEntityState(ctx, call.EntityID); err == nil {
			preState = live.State
			preLastChanged = live.LastChangedAt
		}
	}
	if preState == "" {
		if ent, err := s.store.GetEntity(ctx, call.EntityID); err == nil {
			preState = ent.LastState
			preLastChanged = ent.LastChangedAt
		}
	}
	return s.store.UpsertActionReceipt(ctx, &ActionReceipt{
		IdempotencyKey:     idempotencyKey,
		OperationID:        opID,
		EntityID:           call.EntityID,
		Domain:             call.Domain,
		Service:            call.Service,
		PreCallState:       preState,
		ExpectedState:      DeriveExpectedState(call.Domain, call.Service, call.Data),
		PreCallLastChanged: preLastChanged,
		CreatedAt:          now,
	})
}

func (s *Service) recordConflictingRuleOverride(ctx context.Context, entityID, actorID string, now time.Time) ([]OverriddenRuleSummary, error) {
	rules, err := s.store.ListRules(ctx, true)
	if err != nil {
		return nil, err
	}
	cooldown := time.Duration(s.cfg.RuleOverrideCooldown)
	if cooldown <= 0 {
		cooldown = 30 * time.Minute
	}
	until := now.Add(cooldown)
	var overridden []OverriddenRuleSummary
	for i := range rules {
		r := &rules[i]
		if r.ActionKind == ActionKindDirectActuate && r.ActionConfig.TargetEntityID == entityID {
			overridden = append(overridden, OverriddenRuleSummary{
				ID:          r.ID,
				Name:        r.Name,
				PausedUntil: until,
			})
		}
	}
	if len(overridden) > 0 {
		by := strings.TrimSpace(actorID)
		if by == "" {
			by = "owner"
		}
		if err := s.store.UpsertEntityOverride(ctx, &EntityOverride{
			EntityID:      entityID,
			Reason:        "explicit_owner_actuation",
			OverriddenBy:  by,
			OverrideUntil: until,
			CreatedAt:     now,
		}); err != nil {
			return nil, err
		}
	}
	return overridden, nil
}

func (s *Service) resolveDestination(ctx context.Context, ruleAlias string) string {
	if a := strings.TrimSpace(ruleAlias); a != "" {
		return a
	}
	if a := strings.TrimSpace(s.cfg.DestinationAlias); a != "" {
		return a
	}
	if s.ownerDest != nil {
		if d, err := s.ownerDest.DefaultDestination(ctx); err == nil && strings.TrimSpace(d) != "" {
			return strings.TrimSpace(d)
		}
	}
	return ""
}

func (s *Service) allowRate(ctx context.Context, entityID string, now time.Time) bool {
	limit := s.cfg.EventRateLimitPerEntity
	if limit <= 0 {
		limit = 10
	}
	burst := s.cfg.EventRateBurst
	if burst <= 0 {
		burst = 5
	}
	ratePerSec := float64(limit) / 60.0

	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if len(s.rateBuckets) >= maxRateBuckets {
		clear(s.rateBuckets)
	}
	b, ok := s.rateBuckets[entityID]
	if !ok {
		b = &entityRateBucket{tokens: float64(burst), lastRefill: now}
		s.rateBuckets[entityID] = b
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens = min(float64(burst), b.tokens+elapsed*ratePerSec)
		b.lastRefill = now
	}
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true
	}
	if b.lastWarnAt.IsZero() || now.Sub(b.lastWarnAt) >= rateWarnWindow {
		b.lastWarnAt = now
		s.logger.WarnContext(ctx, "smarthome entity event rate limited", "component", "smarthome", "entity_id", entityID)
	}
	return false
}

func (s *Service) passDebounce(ruleID string, debounce time.Duration, now time.Time) bool {
	s.debounceMu.Lock()
	defer s.debounceMu.Unlock()
	if last, ok := s.debounceAt[ruleID]; ok && now.Sub(last) < debounce {
		return false
	}
	s.debounceAt[ruleID] = now
	return true
}

func (s *Service) claimEventDedupe(ctx context.Context, frame *AmbientEventFrame, now time.Time) (string, bool) {
	id := randomID("shev_")
	inserted, err := s.store.InsertEventLog(ctx, &EventLogRecord{
		ID:            id,
		NodeID:        frame.NodeID,
		EntityID:      frame.EntityID,
		EventKind:     frame.EventKind,
		DedupeKey:     frame.DedupeKey,
		Outcome:       OutcomeNoop,
		RuleID:        "",
		PayloadSHA256: frame.PayloadSHA256,
		OccurredAt:    frame.OccurredAt,
		CreatedAt:     now,
	})
	if err != nil || !inserted {
		return "", false
	}
	return id, true
}

func buildAmbientEventFrame(ent *EntityRecord, evt *StateChangeEvent, occurredAt time.Time) AmbientEventFrame {
	oldState := ""
	if evt.OldState != nil {
		oldState = SanitizeUntrustedText(evt.OldState.State, maxStateRunes)
	}
	newState := SanitizeUntrustedText(evt.NewState.State, maxStateRunes)
	attrs, attrJSON := SanitizeAttributesJSON(evt.NewState.Attributes)

	eventKind := classifyEventKind(ent, newState)
	bucket := occurredAt.UTC().Truncate(dedupeBucketDuration).Format(time.RFC3339)
	dedupeRaw := ent.EntityID + "|" + oldState + "|" + newState + "|" + bucket
	dedupeSum := sha256.Sum256([]byte(dedupeRaw))
	payloadSum := sha256.Sum256([]byte(attrJSON + "|" + newState))

	return AmbientEventFrame{
		NodeID:        DefaultNodeID,
		EntityID:      ent.EntityID,
		AreaID:        ent.AreaID,
		Domain:        ent.Domain,
		HazardClass:   ent.HazardClass,
		EventKind:     eventKind,
		OldState:      oldState,
		NewState:      newState,
		DedupeKey:     hex.EncodeToString(dedupeSum[:]),
		PayloadSHA256: hex.EncodeToString(payloadSum[:]),
		Attributes:    attrs,
		OccurredAt:    occurredAt.UTC(),
		Untrusted:     true,
	}
}

func classifyEventKind(ent *EntityRecord, newState string) string {
	switch {
	case ent.Domain == "binary_sensor" && strings.EqualFold(ent.DeviceClass, "moisture") && strings.EqualFold(newState, "on"):
		return EventKindLeak
	case ent.Domain == "alarm_control_panel" && strings.EqualFold(newState, "triggered"):
		return EventKindSec
	case ent.Domain == "binary_sensor" && (ent.DeviceClass == "smoke" || ent.DeviceClass == "gas" || ent.DeviceClass == "safety" || ent.DeviceClass == "tamper") && strings.EqualFold(newState, "on"):
		return EventKindSec
	case ent.Domain == "person" || ent.Domain == "device_tracker":
		return EventKindPres
	case ent.Domain == "sensor" && strings.EqualFold(ent.DeviceClass, "energy"):
		return EventKindEnergy
	default:
		return EventKindState
	}
}

func shouldAutoEscalateUnmatched(ent *EntityRecord, frame *AmbientEventFrame, presence PresenceKind) bool {
	if ent.Domain == "binary_sensor" && strings.EqualFold(frame.NewState, "on") {
		switch strings.ToLower(ent.DeviceClass) {
		case "smoke", "gas", "moisture", "safety", "tamper":
			return true
		}
	}
	if ent.Domain == "alarm_control_panel" && strings.EqualFold(frame.NewState, "triggered") {
		return true
	}
	if presence == PresenceAway {
		if ent.Domain == "lock" && strings.EqualFold(frame.NewState, "unlocked") {
			return true
		}
		if ent.Domain == "cover" && IsHighHazard(ent.HazardClass) && strings.EqualFold(frame.NewState, "open") {
			return true
		}
	}
	return false
}

func isPreEffectError(err error) bool {
	return fault.HasCode(err, ErrorCodePreEffectRefused) ||
		fault.HasCode(err, ErrorCodeAuthFailed) ||
		fault.HasCode(err, ErrorCodeNotFound) ||
		fault.HasCode(err, ErrorCodeInvalidArgument) ||
		fault.HasCode(err, ErrorCodeBridgeOffline) ||
		fault.HasCode(err, ErrorCodeSecurityControlRequired) ||
		fault.HasCode(err, ErrorCodeEntityNotAllowed) ||
		fault.HasCode(err, ErrorCodeReadOnlyEntity)
}

func randomID(prefix string) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return prefix + "fallback"
	}
	return prefix + hex.EncodeToString(buf[:])
}
