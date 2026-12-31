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
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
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
	Resolver             egress.Resolver
	Vault                *secret.Vault
	StateDir             string
	Effects              *effect.Executor
	Sessions             SessionEnsurer
	Notifier             Notifier
	OwnerDest            OwnerDestination
	Escalator            EscalationRunner
	Scripts              ScriptEvaluator
	TriggerPin           TriggerPinResolver
	Canvas               CanvasPresenter
	HaltGate             HaltGate
	KeepRulesWhilePaused func(ctx context.Context) bool
	AmbientActuator      AmbientActuatorPort
	SecretPersist        SecretPersistence
	ConfigPersist        ConfigPersistence
	RuleDrafter          RuleDrafter
	EventSink            HomeEventSink
	Telephony            TelephonyDialer
	BridgeFactory        func(Config) (HomeBridge, error)
	DiscoverFn           func(context.Context) ([]DiscoveryCandidate, error)
	Logger               *slog.Logger
	Now                  func() time.Time
	ScriptSandboxEnabled func() bool
}

type Service struct {
	cfgMu                sync.RWMutex
	cfg                  Config
	store                *SQLiteStore
	bridgeMu             sync.RWMutex
	bridge               HomeBridge
	resolver             egress.Resolver
	vault                *secret.Vault
	stateDir             string
	effects              *effect.Executor
	sessions             SessionEnsurer
	notifier             Notifier
	ownerDest            OwnerDestination
	escalator            EscalationRunner
	scripts              ScriptEvaluator
	triggerPin           TriggerPinResolver
	canvas               CanvasPresenter
	haltGate             HaltGate
	keepRulesWhilePaused func(ctx context.Context) bool
	ambientActuator      AmbientActuatorPort
	secretPersist        SecretPersistence
	configPersist        ConfigPersistence
	ruleDrafter          RuleDrafter
	eventSink            HomeEventSink
	telephony            TelephonyDialer
	bridgeFactory        func(Config) (HomeBridge, error)
	discoverFn           func(context.Context) ([]DiscoveryCandidate, error)
	presence             *PresenceTracker
	bus                  *AmbientEventBus
	metrics              *Metrics
	logger               *slog.Logger
	now                  func() time.Time
	scriptSandboxEnabled func() bool
	reloadCh             chan struct{}

	stateMu      sync.RWMutex
	bridgeStatus BridgeStatus

	rateMu      sync.Mutex
	rateBuckets map[string]*entityRateBucket

	debounceMu sync.Mutex
	debounceAt map[string]time.Time

	ctxMu   sync.Mutex
	ctxRing []trackedContextEntry

	cmdMu       sync.Mutex
	pendingCmds map[string]*pendingUICommand
	cmdStopCh   chan struct{}
	cmdWG       sync.WaitGroup

	loopMu      sync.Mutex
	loopFirings map[string][]time.Time

	alertMu     sync.RWMutex
	ackedAlerts map[string]time.Time

	findMu     sync.Mutex
	lastFindAt time.Time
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
		resolver:             deps.Resolver,
		vault:                deps.Vault,
		stateDir:             deps.StateDir,
		effects:              deps.Effects,
		sessions:             deps.Sessions,
		notifier:             deps.Notifier,
		ownerDest:            deps.OwnerDest,
		escalator:            deps.Escalator,
		scripts:              deps.Scripts,
		triggerPin:           deps.TriggerPin,
		canvas:               deps.Canvas,
		haltGate:             deps.HaltGate,
		keepRulesWhilePaused: deps.KeepRulesWhilePaused,
		ambientActuator:      deps.AmbientActuator,
		secretPersist:        deps.SecretPersist,
		configPersist:        deps.ConfigPersist,
		ruleDrafter:          deps.RuleDrafter,
		eventSink:            deps.EventSink,
		telephony:            deps.Telephony,
		bridgeFactory:        deps.BridgeFactory,
		discoverFn:           deps.DiscoverFn,
		presence:             NewPresenceTracker(deps.Store, deps.Bridge, deps.Config.SyncPresenceToHAEntity, nowFn),
		bus:                  NewAmbientEventBus(),
		metrics:              NewMetrics(),
		logger:               logger,
		now:                  nowFn,
		scriptSandboxEnabled: sandboxCheck,
		reloadCh:             make(chan struct{}, 1),
		bridgeStatus: BridgeStatus{
			Online:       false,
			OfflineSince: nowFn().UTC(),
			Reason:       "not_connected",
		},
		rateBuckets: make(map[string]*entityRateBucket),
		debounceAt:  make(map[string]time.Time),
		pendingCmds: make(map[string]*pendingUICommand),
		loopFirings: make(map[string][]time.Time),
		ackedAlerts: make(map[string]time.Time),
	}
	return svc, nil
}

func (s *Service) Store() *SQLiteStore { return s.store }

func (s *Service) Bridge() HomeBridge {
	if s == nil {
		return nil
	}
	s.bridgeMu.RLock()
	defer s.bridgeMu.RUnlock()
	return s.bridge
}

func (s *Service) Presence() *PresenceTracker { return s.presence }
func (s *Service) Metrics() *Metrics          { return s.metrics }

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Service) SubscribeAmbientEvents(fn func(context.Context, *AmbientEventFrame)) func() {
	return s.bus.Subscribe(fn)
}

func (s *Service) NodeContractSnapshot(ctx context.Context) (NodeContractSnapshot, error) {
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Unlimited: true})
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
	bridge := s.Bridge()
	if status.Reason != "not_connected" || bridge == nil {
		return false
	}
	info, err := bridge.Probe(ctx)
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
	offlineSince := formatTime(s.bridgeStatus.OfflineSince)
	s.stateMu.Unlock()

	s.metrics.SetWSOnline(online)
	if !online && reason != "" && reason != "context_canceled" {
		s.metrics.IncWSReconnect(reason)
	}
	s.emitHomeEvent(&HomeEvent{
		Kind: "connection",
		Connection: &HomeConnectionEvent{
			Online:       online,
			Reason:       reason,
			OfflineSince: offlineSince,
		},
	})
}

func (s *Service) Run(ctx context.Context) error {
	return s.RunSupervisor(ctx)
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
		Body:             "Home Assistant rejected your key. Paste a new key in Smart Home settings.",
		Tainted:          false,
	})
}

func (s *Service) SyncDevices(ctx context.Context) (added, updated, total int, err error) {
	bridge := s.Bridge()
	if bridge == nil {
		return 0, 0, 0, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "smarthome bridge is unavailable"))
	}
	snaps, err := bridge.ListEntities(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	now := s.now().UTC()
	present := make(map[string]struct{}, len(snaps))
	for i := range snaps {
		present[snaps[i].EntityID] = struct{}{}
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
	_, _ = s.store.MarkMissingEntities(ctx, present, now)
	s.SetBridgeOnline(true, "synced")
	newCount := s.NewPendingCount(ctx)
	s.emitHomeEvent(&HomeEvent{Kind: "inventory_changed", NewCount: &newCount})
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
	s.notifyPendingCommandsOnStateChange(evt.NewState)

	if updatedEnt, getErr := s.store.GetEntity(ctx, evt.EntityID); getErr == nil {
		ent = updatedEnt
		s.emitHomeEvent(&HomeEvent{
			Kind:     "entity_state",
			EntityID: updatedEnt.EntityID,
			Entity:   &updatedEnt,
		})
		if alertKind, alertMsg, active := detectEntityAlert(&updatedEnt); active {
			s.emitHomeEvent(&HomeEvent{
				Kind:     "alert",
				EntityID: updatedEnt.EntityID,
				Alert: &HomeAlert{
					ID:          "ha_" + updatedEnt.EntityID,
					EntityID:    updatedEnt.EntityID,
					DisplayName: updatedEnt.DisplayName(),
					RoomID:      updatedEnt.AreaID,
					RoomName:    updatedEnt.AreaName,
					Kind:        alertKind,
					Message:     alertMsg,
					Since:       occurredAt,
				},
			})
		}
	}

	if evt.InitialSync {
		return OutcomeNoop, nil
	}

	hopDepth := 0
	evCtx := evt.Context
	if evCtx.ID == "" && evt.NewState != nil {
		evCtx = evt.NewState.Context
	}
	if tracked, found := s.lookupAuraContext(&evCtx, now); found && tracked.origin == contextOriginAuraRule {
		hopDepth = tracked.hopDepth
	} else if evCtx.ID != "" || evCtx.UserID != "" || evCtx.ParentID != "" {
		_ = s.recordManualOverrideIfTargeted(ctx, ent.EntityID, "manual_switch", "manual_switch", now)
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
	evOutcome, firedRuleID, matchedAny, evalErr := s.evaluateHomeRulesForStateChange(ctx, &ent, &frame, presence, hopDepth, now)
	if evalErr != nil {
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeDropped, firedRuleID)
		return evOutcome, evalErr
	}
	if matchedAny {
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, evOutcome, firedRuleID)
		s.metrics.IncEvent(evOutcome, frame.Domain, frame.HazardClass)
		return evOutcome, nil
	}

	if shouldAutoEscalateUnmatched(&ent, &frame, presence) {
		_ = s.store.UpdateEventLogOutcome(ctx, eventLogID, OutcomeEscalated, "")
		if err := s.runEscalation(ctx, nil, &frame, presence, true, now); err != nil {
			return OutcomeEscalated, err
		}
		s.metrics.IncEvent(OutcomeEscalated, frame.Domain, frame.HazardClass)
		return OutcomeEscalated, nil
	}

	s.metrics.IncEvent(OutcomeNoop, frame.Domain, frame.HazardClass)
	return OutcomeNoop, nil
}

type directActuateProvider struct {
	service  *Service
	call     *ServiceCall
	ruleID   string
	hopDepth int
}

func (p *directActuateProvider) SupportsIdempotency() bool { return false }

func (p *directActuateProvider) Invoke(ctx context.Context, inv *effect.Invocation) (effect.Outcome, error) {
	bridge := p.service.Bridge()
	if !p.service.BridgeStatus().Online || bridge == nil {
		return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodeBridgeOffline)}, nil
	}
	now := p.service.now().UTC()
	_ = p.service.recordPreCallReceipt(ctx, inv.IdempotencyKey, OperationNameDirectActuate, p.call, now)

	states, err := bridge.CallService(ctx, p.call)
	if err != nil {
		if isPreEffectError(err) {
			return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodePreEffectRefused)}, nil
		}
		return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeAmbiguousEffect)}, nil
	}
	p.service.recordAuraContextFromStates(states, p.call.EntityID, contextOriginAuraRule, p.ruleID, p.hopDepth, now)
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
	bridge := s.Bridge()
	if bridge == nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "home assistant bridge is unavailable"))
	}
	ent, err := s.store.GetEntity(ctx, call.EntityID)
	if err != nil {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeEntityNotAllowed, errorf(ErrorCodeEntityNotAllowed, "entity is not allowed for control"))
	}
	if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeEntityNotAllowed, errorf(ErrorCodeEntityNotAllowed, "entity is not allowed for control"))
	}
	if IsCameraDomain(ent.Domain) {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeCameraLocked, errorf(ErrorCodeCameraLocked, "cameras are permanently locked"))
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
	cfg := s.Config()
	effHazard := EffectiveActuationHazard(&ent, svc, call.Data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC)
	if effHazard == HazardInformational {
		return ActuateResult{}, operation.NotPerformed(ErrorCodeReadOnlyEntity, errorf(ErrorCodeReadOnlyEntity, "entity %q is read-only", ent.EntityID))
	}
	if !securityOp && IsHighHazard(effHazard) {
		if strings.EqualFold(ent.Domain, "climate") && climateExceedsComfortBounds(svc, call.Data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC) {
			lim := s.ComfortLimitDetails(ctx)
			return ActuateResult{}, operation.NotPerformed(ErrorCodeSecurityControlRequired, errorf(ErrorCodeSecurityControlRequired, "entity %q exceeds comfort limits (%.1f-%.1f %s); requires home.security-actuate", ent.EntityID, lim.MinDisplay, lim.MaxDisplay, lim.Unit))
		}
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

	states, err := bridge.CallService(ctx, normCall)
	if err != nil {
		s.metrics.IncActuation(opID, effHazard, "error")
		return ActuateResult{}, err
	}
	overridden, ovErr := s.recordConflictingRuleOverride(ctx, ent.EntityID, actorID, now)
	if ovErr != nil {
		s.logger.WarnContext(ctx, "failed to record rule override after actuation", "component", "smarthome", "error", ovErr.Error())
	}
	s.recordAuraContextFromStates(states, ent.EntityID, contextOriginAuraOwner, "", 0, now)
	if strings.EqualFold(ent.Domain, "scene") {
		_ = s.store.RecordSceneUsed(ctx, ent.EntityID, now)
	}
	newState := ent.LastState
	if len(states) > 0 {
		newState = states[0].State
		_ = s.store.UpdateEntityLiveState(ctx, &states[0], now)
	}
	s.metrics.IncActuation(opID, effHazard, "succeeded")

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
	if bridge := s.Bridge(); bridge != nil {
		if live, err := bridge.GetEntityState(ctx, call.EntityID); err == nil {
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
	rules, err := s.store.ListHomeRules(ctx, true, "")
	if err != nil {
		return nil, err
	}
	cooldown := time.Duration(s.Config().RuleOverrideCooldown)
	if cooldown <= 0 {
		cooldown = 30 * time.Minute
	}
	var overridden []OverriddenRuleSummary
	maxUntil := time.Time{}
	for i := range rules {
		r := &rules[i]
		for j := range r.Actions {
			a := &r.Actions[j]
			if a.ActionKind == ActionKindDirectActuate && a.ActionConfig.TargetEntityID == entityID {
				cd := cooldown
				if r.OverrideCooldownSeconds > 0 {
					cd = time.Duration(r.OverrideCooldownSeconds) * time.Second
				}
				until := now.Add(cd)
				if until.After(maxUntil) {
					maxUntil = until
				}
				overridden = append(overridden, OverriddenRuleSummary{
					ID:          r.ID,
					Name:        r.Name,
					PausedUntil: until,
				})
				break
			}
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
			OverrideUntil: maxUntil,
			CreatedAt:     now,
		}); err != nil {
			return nil, err
		}
		s.emitHomeEvent(&HomeEvent{
			Kind:     "override_changed",
			EntityID: entityID,
			Override: &HomeOverrideEvent{
				EntityID: entityID,
				Active:   true,
				Reason:   "explicit_owner_actuation",
				Until:    maxUntil.UTC().Format(time.RFC3339),
			},
		})
	}
	return overridden, nil
}

func (s *Service) resolveDestination(ctx context.Context, ruleAlias string) string {
	if a := strings.TrimSpace(ruleAlias); a != "" {
		return a
	}
	if a := strings.TrimSpace(s.Config().DestinationAlias); a != "" {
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
	cfg := s.Config()
	limit := cfg.EventRateLimitPerEntity
	if limit <= 0 {
		limit = 10
	}
	burst := cfg.EventRateBurst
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
