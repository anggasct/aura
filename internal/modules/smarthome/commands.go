package smarthome

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	contextOriginAuraRule  = "aura_rule"
	contextOriginAuraOwner = "aura_owner"
	contextRingTTL         = 5 * time.Minute
	contextRingCap         = 512
	commandConfirmTimeout  = 5 * time.Second
)

type trackedContextEntry struct {
	contextID string
	entityID  string
	origin    string
	ruleID    string
	hopDepth  int
	createdAt time.Time
}

type pendingUICommand struct {
	commandID  string
	entityID   string
	expected   CommandExpected
	deadlineAt time.Time
	done       chan struct{}
}

func (s *Service) recordAuraContext(contextID, entityID, origin, ruleID string, hopDepth int, now time.Time) {
	id := strings.TrimSpace(contextID)
	if id == "" {
		return
	}
	s.ctxMu.Lock()
	defer s.ctxMu.Unlock()
	cutoff := now.Add(-contextRingTTL)
	kept := s.ctxRing[:0]
	for i := range s.ctxRing {
		if s.ctxRing[i].createdAt.After(cutoff) {
			kept = append(kept, s.ctxRing[i])
		}
	}
	if len(kept) >= contextRingCap {
		kept = kept[len(kept)-contextRingCap+1:]
	}
	s.ctxRing = kept
	s.ctxRing = append(s.ctxRing, trackedContextEntry{
		contextID: id,
		entityID:  entityID,
		origin:    origin,
		ruleID:    ruleID,
		hopDepth:  hopDepth,
		createdAt: now,
	})
}

func (s *Service) recordAuraContextFromStates(states []EntitySnapshot, entityID, origin, ruleID string, hopDepth int, now time.Time) {
	for i := range states {
		if states[i].Context.ID != "" {
			s.recordAuraContext(states[i].Context.ID, entityID, origin, ruleID, hopDepth, now)
		}
	}
}

func (s *Service) lookupAuraContext(evCtx *EventContext, now time.Time) (trackedContextEntry, bool) {
	if evCtx == nil || (evCtx.ID == "" && evCtx.ParentID == "") {
		return trackedContextEntry{}, false
	}
	s.ctxMu.Lock()
	defer s.ctxMu.Unlock()
	cutoff := now.Add(-contextRingTTL)
	for i := len(s.ctxRing) - 1; i >= 0; i-- {
		e := s.ctxRing[i]
		if !e.createdAt.After(cutoff) {
			continue
		}
		if (evCtx.ID != "" && e.contextID == evCtx.ID) || (evCtx.ParentID != "" && e.contextID == evCtx.ParentID) {
			return e, true
		}
	}
	return trackedContextEntry{}, false
}

func (s *Service) recordManualOverrideIfTargeted(ctx context.Context, entityID, reason, actor string, now time.Time) error {
	rules, err := s.store.ListHomeRules(ctx, true, "")
	if err != nil {
		return err
	}
	maxCooldown := 0
	targeted := false
	for i := range rules {
		r := &rules[i]
		for j := range r.Actions {
			a := &r.Actions[j]
			if a.ActionKind == ActionKindDirectActuate && a.ActionConfig.TargetEntityID == entityID {
				targeted = true
				cd := r.OverrideCooldownSeconds
				if cd <= 0 {
					cd = int(time.Duration(s.Config().RuleOverrideCooldown).Seconds())
				}
				if cd <= 0 {
					cd = defaultOverrideCooldown
				}
				if cd > maxCooldown {
					maxCooldown = cd
				}
			}
		}
	}
	if !targeted {
		return nil
	}
	until := now.UTC().Add(time.Duration(maxCooldown) * time.Second)
	by := strings.TrimSpace(actor)
	if by == "" {
		by = "owner"
	}
	if err := s.store.UpsertEntityOverride(ctx, &EntityOverride{
		EntityID:      entityID,
		Reason:        reason,
		OverriddenBy:  by,
		OverrideUntil: until,
		CreatedAt:     now.UTC(),
	}); err != nil {
		return err
	}
	s.emitHomeEvent(&HomeEvent{
		Kind:     "override_changed",
		EntityID: entityID,
		Override: &HomeOverrideEvent{
			EntityID: entityID,
			Active:   true,
			Reason:   reason,
			Until:    until.Format(time.RFC3339),
		},
	})
	return nil
}

func (s *Service) ClearEntityOverride(ctx context.Context, entityID string) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	if err := s.store.DeleteEntityOverride(ctx, entityID); err != nil {
		return err
	}
	s.emitHomeEvent(&HomeEvent{
		Kind:     "override_changed",
		EntityID: entityID,
		Override: &HomeOverrideEvent{
			EntityID: entityID,
			Active:   false,
		},
	})
	return nil
}

func (s *Service) DispatchUICommand(ctx context.Context, entityID, function string, value any, idempotencyKey, actorID string) (CommandAccepted, error) {
	if s == nil || s.store == nil {
		return CommandAccepted{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return CommandAccepted{}, errorf(ErrorCodeConstitutionHalted, "smart home control is paused while Aura is stopped")
		}
	}
	if !s.EnsureOnlineOrProbe(ctx) {
		return CommandAccepted{}, errorf(ErrorCodeBridgeOffline, "home assistant bridge is offline")
	}
	bridge := s.Bridge()
	if bridge == nil {
		return CommandAccepted{}, errorf(ErrorCodeBridgeOffline, "home assistant bridge is unavailable")
	}

	ent, err := s.store.GetEntity(ctx, entityID)
	if err != nil {
		return CommandAccepted{}, err
	}
	if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl {
		return CommandAccepted{}, errorf(ErrorCodeReadOnlyEntity, "entity %q is not allowed for control", entityID)
	}
	if IsCameraDomain(ent.Domain) {
		return CommandAccepted{}, errorf(ErrorCodeCameraLocked, "cameras are permanently locked")
	}

	svc, data, expected, err := mapUIFunctionToService(&ent, function, value)
	if err != nil {
		return CommandAccepted{}, err
	}

	cfg := s.Config()
	if strings.EqualFold(ent.Domain, "climate") && climateExceedsComfortBounds(svc, data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC) {
		return CommandAccepted{}, errorf(ErrorCodeComfortLimitExceeded, "temperature is outside allowed comfort limits (%.1f-%.1f °C)", cfg.ComfortTempMinC, cfg.ComfortTempMaxC)
	}

	now := s.now().UTC()
	cmdID := randomID("cmd_")
	intentID := strings.TrimSpace(idempotencyKey)
	if intentID == "" {
		intentID = randomID("eff_")
	}
	call := &ServiceCall{
		Domain:   ent.Domain,
		Service:  svc,
		EntityID: ent.EntityID,
		Data:     data,
	}

	if err := s.recordPreCallReceipt(ctx, intentID, "home.ui-actuate", call, now); err != nil {
		return CommandAccepted{}, err
	}

	deadline := now.Add(commandConfirmTimeout)
	pending := &pendingUICommand{
		commandID:  cmdID,
		entityID:   ent.EntityID,
		expected:   expected,
		deadlineAt: deadline,
		done:       make(chan struct{}),
	}
	s.cmdMu.Lock()
	s.pendingCmds[cmdID] = pending
	s.cmdMu.Unlock()

	dropPending := func() {
		s.cmdMu.Lock()
		if _, exists := s.pendingCmds[cmdID]; exists {
			delete(s.pendingCmds, cmdID)
			close(pending.done)
		}
		s.cmdMu.Unlock()
	}

	var respStates []EntitySnapshot
	if s.effects != nil {
		sessionID := "smarthome:ui"
		if s.sessions != nil {
			_ = s.sessions.EnsureSession(ctx, sessionID)
		}
		reqRaw, marshalErr := json.Marshal(call)
		if marshalErr != nil {
			dropPending()
			return CommandAccepted{}, wrapError(ErrorCodeInvalidArgument, "encode service call", marshalErr)
		}
		provider := &uiActuateProvider{service: s, call: call}
		execOut, execErr := s.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      sessionID,
			IdempotencyKey: intentID,
			Provider:       ProviderNameDirectActuate,
			Operation:      "home.ui-actuate",
			Classification: effect.ClassificationEffectful,
			Request:        reqRaw,
			EventKind:      effect.EventKindChannelRequested,
		}, provider)
		if execErr != nil {
			dropPending()
			return CommandAccepted{}, execErr
		}
		if execOut != nil && execOut.ID != "" {
			intentID = execOut.ID
		}
		if execOut != nil && execOut.State == effect.StateFailed {
			dropPending()
			return CommandAccepted{}, errorf(ErrorCodePreEffectRefused, "command refused: %s", execOut.SafeErrorCode)
		}
		respStates = provider.states
	} else {
		var callErr error
		respStates, callErr = bridge.CallService(ctx, call)
		if callErr != nil {
			dropPending()
			return CommandAccepted{}, callErr
		}
	}

	_ = s.recordManualOverrideIfTargeted(ctx, ent.EntityID, "explicit_owner_actuation", actorID, now)
	s.recordAuraContextFromStates(respStates, ent.EntityID, contextOriginAuraOwner, "", 0, now)
	if strings.EqualFold(ent.Domain, "scene") {
		_ = s.store.RecordSceneUsed(ctx, ent.EntityID, now)
	}

	accepted := CommandAccepted{
		CommandID:  cmdID,
		IntentID:   intentID,
		EntityID:   ent.EntityID,
		Expected:   expected,
		DeadlineAt: deadline,
	}

	if strings.EqualFold(ent.Domain, "scene") {
		s.resolvePendingCommand(pending, "confirmed", ent.LastState)
		return accepted, nil
	}

	s.cmdMu.Lock()
	_, stillPending := s.pendingCmds[cmdID]
	var stopCh chan struct{}
	if stillPending {
		if s.cmdStopCh == nil {
			s.cmdStopCh = make(chan struct{})
		}
		stopCh = s.cmdStopCh
		s.cmdWG.Add(1)
	}
	s.cmdMu.Unlock()
	if stillPending {
		go s.watchCommandConfirmation(context.WithoutCancel(ctx), stopCh, pending)
	}
	return accepted, nil
}

type uiActuateProvider struct {
	service *Service
	call    *ServiceCall
	states  []EntitySnapshot
}

func (*uiActuateProvider) SupportsIdempotency() bool { return false }

func (p *uiActuateProvider) Invoke(ctx context.Context, _ *effect.Invocation) (effect.Outcome, error) {
	bridge := p.service.Bridge()
	if bridge == nil {
		return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodeBridgeOffline)}, nil
	}
	states, err := bridge.CallService(ctx, p.call)
	if err != nil {
		if isPreEffectError(err) {
			return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodePreEffectRefused)}, nil
		}
		return effect.Outcome{Ambiguous: true, SafeErrorCode: string(ErrorCodeAmbiguousEffect)}, nil
	}
	p.states = states
	receiptBytes, marshalErr := json.Marshal(struct {
		EntityID string `json:"entity_id"`
		Service  string `json:"service"`
	}{
		EntityID: p.call.EntityID,
		Service:  p.call.Service,
	})
	if marshalErr != nil {
		return effect.Outcome{Succeeded: false, SafeErrorCode: string(ErrorCodeInvalidArgument)}, marshalErr
	}
	return effect.Outcome{Succeeded: true, Receipt: receiptBytes}, nil
}

func (s *Service) cancelPendingCommands() {
	s.cmdMu.Lock()
	if s.cmdStopCh != nil {
		close(s.cmdStopCh)
		s.cmdStopCh = nil
	}
	for id, cmd := range s.pendingCmds {
		delete(s.pendingCmds, id)
		close(cmd.done)
	}
	s.cmdMu.Unlock()
	s.cmdWG.Wait()
}

func (s *Service) watchCommandConfirmation(baseCtx context.Context, stopCh <-chan struct{}, pending *pendingUICommand) {
	defer s.cmdWG.Done()
	wait := pending.deadlineAt.Sub(s.now())
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-pending.done:
		return
	case <-stopCh:
		return
	case <-timer.C:
	}

	reconcileCtx, cancel := context.WithTimeout(baseCtx, 3*time.Second)
	defer cancel()
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-stopCh:
			cancel()
		case <-doneWatch:
		}
	}()
	currentState := ""
	matched := false
	if bridge := s.Bridge(); bridge != nil {
		if snap, err := bridge.GetEntityState(reconcileCtx, pending.entityID); err == nil {
			currentState = snap.State
			_ = s.store.UpdateEntityLiveState(reconcileCtx, &snap, s.now().UTC())
			if commandExpectationMatches(&pending.expected, &snap) {
				matched = true
			}
		}
	}
	if matched {
		s.resolvePendingCommand(pending, "confirmed", currentState)
	} else {
		s.resolvePendingCommand(pending, "no_answer", currentState)
	}
}

func (s *Service) notifyPendingCommandsOnStateChange(snap *EntitySnapshot) {
	if snap == nil {
		return
	}
	s.cmdMu.Lock()
	var matched []*pendingUICommand
	for _, cmd := range s.pendingCmds {
		if cmd.entityID == snap.EntityID && commandExpectationMatches(&cmd.expected, snap) {
			matched = append(matched, cmd)
		}
	}
	s.cmdMu.Unlock()
	for _, cmd := range matched {
		s.resolvePendingCommand(cmd, "confirmed", snap.State)
	}
}

func (s *Service) resolvePendingCommand(pending *pendingUICommand, status, currentState string) {
	s.cmdMu.Lock()
	_, exists := s.pendingCmds[pending.commandID]
	if exists {
		delete(s.pendingCmds, pending.commandID)
		close(pending.done)
	}
	s.cmdMu.Unlock()
	if !exists {
		return
	}
	s.emitHomeEvent(&HomeEvent{
		Kind:     "command_result",
		EntityID: pending.entityID,
		Command: &HomeCommandEvent{
			CommandID:    pending.commandID,
			Status:       status,
			CurrentState: currentState,
		},
	})
}

func commandExpectationMatches(expected *CommandExpected, snap *EntitySnapshot) bool {
	if expected == nil || snap == nil {
		return false
	}
	if expected.State != "" && !strings.EqualFold(snap.State, expected.State) {
		return false
	}
	for k, want := range expected.Attributes {
		got, ok := snap.Attributes[k]
		if !ok {
			return false
		}
		switch k {
		case "brightness":
			if !floatWithin(got, want, 3.0) {
				return false
			}
		case "temperature":
			if !floatWithin(got, want, 0.5) {
				return false
			}
		case "current_position":
			if !floatWithin(got, want, 3.0) {
				return false
			}
		case "volume_level":
			if !floatWithin(got, want, 0.03) {
				return false
			}
		case "hvac_mode":
			if !strings.EqualFold(fmt.Sprint(got), fmt.Sprint(want)) {
				return false
			}
		default:
			if fmt.Sprint(got) != fmt.Sprint(want) {
				return false
			}
		}
	}
	return expected.State != "" || len(expected.Attributes) > 0
}

func floatWithin(got, want any, tol float64) bool {
	g, ok1 := extractFloat(got)
	w, ok2 := extractFloat(want)
	if !ok1 || !ok2 {
		return false
	}
	return math.Abs(g-w) <= tol
}

func mapUIFunctionToService(ent *EntityRecord, function string, value any) (service string, data map[string]any, expected CommandExpected, err error) {
	fn := strings.ToLower(strings.TrimSpace(function))
	dom := strings.ToLower(strings.TrimSpace(ent.Domain))
	data = make(map[string]any)

	switch fn {
	case "turn_on", "on":
		service = "turn_on"
		if m, ok := value.(map[string]any); ok {
			for k, v := range m {
				data[k] = v
			}
		}
		expected = CommandExpected{State: DeriveExpectedState(dom, service, data)}
		if dom == "scene" {
			expected.State = ""
		}
		if b, ok := data["brightness"]; ok {
			expected.Attributes = map[string]any{"brightness": b}
		}
		return service, data, expected, nil
	case "turn_off", "off":
		service = "turn_off"
		expected = CommandExpected{State: DeriveExpectedState(dom, service, data)}
		return service, data, expected, nil
	case "set_brightness":
		service = "turn_on"
		data["brightness"] = value
		expected = CommandExpected{State: "on", Attributes: map[string]any{"brightness": value}}
		return service, data, expected, nil
	case "set_temperature":
		service = "set_temperature"
		data["temperature"] = value
		expected = CommandExpected{Attributes: map[string]any{"temperature": value}}
		return service, data, expected, nil
	case "set_hvac_mode":
		service = "set_hvac_mode"
		data["hvac_mode"] = value
		expected = CommandExpected{State: fmt.Sprint(value)}
		return service, data, expected, nil
	case "set_position", "set_cover_position":
		service = "set_cover_position"
		data["position"] = value
		expected = CommandExpected{Attributes: map[string]any{"current_position": value}}
		return service, data, expected, nil
	case "set_volume", "volume_set":
		service = "volume_set"
		data["volume_level"] = value
		expected = CommandExpected{Attributes: map[string]any{"volume_level": value}}
		return service, data, expected, nil
	default:
		if !IsValidService(fn) {
			return "", nil, CommandExpected{}, errorf(ErrorCodeInvalidArgument, "invalid function %q", function)
		}
		service = fn
		if m, ok := value.(map[string]any); ok {
			for k, v := range m {
				data[k] = v
			}
		}
		expected = CommandExpected{State: DeriveExpectedState(dom, service, data)}
		return service, data, expected, nil
	}
}

func (s *Service) CheckEntityNow(ctx context.Context, entityID string) (CheckEntityResult, error) {
	if s == nil || s.store == nil {
		return CheckEntityResult{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	ent, err := s.store.GetEntity(ctx, entityID)
	if err != nil {
		return CheckEntityResult{}, err
	}
	now := s.now().UTC()
	bridge := s.Bridge()
	if bridge == nil || !s.EnsureOnlineOrProbe(ctx) {
		return CheckEntityResult{
			ID:            ent.EntityID,
			Available:     false,
			LastState:     ent.LastState,
			LastChangedAt: ent.LastChangedAt,
			CheckedAt:     now,
		}, nil
	}
	if snap, snapErr := bridge.GetEntityState(ctx, ent.EntityID); snapErr == nil {
		_ = s.store.UpdateEntityLiveState(ctx, &snap, now)
		updated, _ := s.store.GetEntity(ctx, ent.EntityID)
		s.emitHomeEvent(&HomeEvent{Kind: "entity_state", EntityID: updated.EntityID, Entity: &updated})
		return CheckEntityResult{
			ID:            updated.EntityID,
			Available:     updated.Available,
			LastState:     updated.LastState,
			LastChangedAt: updated.LastChangedAt,
			CheckedAt:     now,
		}, nil
	}
	return CheckEntityResult{
		ID:            ent.EntityID,
		Available:     false,
		LastState:     ent.LastState,
		LastChangedAt: ent.LastChangedAt,
		CheckedAt:     now,
	}, nil
}

func (s *Service) BulkSetRoomChoice(ctx context.Context, roomID string, choice AccessChoice, actor string) (BulkRoomChoiceResult, error) {
	if s == nil || s.store == nil {
		return BulkRoomChoiceResult{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	if !IsValidAccessChoice(choice) {
		return BulkRoomChoiceResult{}, errorf(ErrorCodeInvalidArgument, "invalid access choice %q", choice)
	}
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{
		AreaID:         roomID,
		IncludePending: true,
		IncludeRevoked: true,
		Unlimited:      true,
	})
	if err != nil {
		return BulkRoomChoiceResult{}, err
	}
	now := s.now().UTC()
	res := BulkRoomChoiceResult{
		Updated:          make([]string, 0),
		SkippedForReview: make([]SkippedReviewThing, 0),
	}
	for i := range entities {
		ent := &entities[i]
		if IsCameraDomain(ent.Domain) {
			res.LockedCameraCount++
			if choice != AccessChoiceNotAtAll {
				res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
					ID:          ent.EntityID,
					DisplayName: ent.DisplayName(),
					Reason:      "camera_locked",
				})
				continue
			}
		}
		if choice == AccessChoiceMaySwitch {
			if ent.HazardFloor != HazardReversibleEnv {
				res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
					ID:          ent.EntityID,
					DisplayName: ent.DisplayName(),
					Reason:      "hazard_floor_" + string(ent.HazardFloor),
				})
				continue
			}
			if RequiresIndividualReviewDomain(ent.Domain) {
				res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
					ID:          ent.EntityID,
					DisplayName: ent.DisplayName(),
					Reason:      "requires_individual_review",
				})
				continue
			}
			if (ent.Domain == "switch" || ent.Domain == "outlet") && MatchesHighRiskSwitchKeyword(ent.EntityID, ent.DisplayName()) {
				res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
					ID:          ent.EntityID,
					DisplayName: ent.DisplayName(),
					Reason:      "high_risk_appliance_keyword",
				})
				continue
			}
		}
		if choice == AccessChoiceAsksMe && ent.HazardFloor == HazardInformational {
			res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
				ID:          ent.EntityID,
				DisplayName: ent.DisplayName(),
				Reason:      "read_only_entity",
			})
			continue
		}
		if _, err := s.store.UpdateEntityChoiceAndMeta(ctx, ent.EntityID, &choice, nil, nil, nil, false, actor, now); err != nil {
			res.SkippedForReview = append(res.SkippedForReview, SkippedReviewThing{
				ID:          ent.EntityID,
				DisplayName: ent.DisplayName(),
				Reason:      "skipped",
			})
			continue
		}
		res.Updated = append(res.Updated, ent.EntityID)
	}
	s.emitHomeEvent(&HomeEvent{Kind: "inventory_changed"})
	return res, nil
}

func (s *Service) ListActiveAlerts(ctx context.Context) ([]HomeAlert, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Unlimited: true})
	if err != nil {
		return nil, err
	}
	s.alertMu.RLock()
	acked := make(map[string]time.Time, len(s.ackedAlerts))
	for k, v := range s.ackedAlerts {
		acked[k] = v
	}
	s.alertMu.RUnlock()

	alerts := make([]HomeAlert, 0)
	for i := range entities {
		ent := &entities[i]
		kind, msg, active := detectEntityAlert(ent)
		if !active {
			continue
		}
		id := "ha_" + ent.EntityID
		since := ent.LastChangedAt
		if since.IsZero() {
			since = ent.UpdatedAt
		}
		alert := HomeAlert{
			ID:          id,
			EntityID:    ent.EntityID,
			DisplayName: ent.DisplayName(),
			RoomID:      ent.AreaID,
			RoomName:    ent.AreaName,
			Kind:        kind,
			Message:     msg,
			Since:       since,
		}
		if ackAt, ok := acked[id]; ok && !ackAt.Before(since) {
			alert.AcknowledgedAt = ackAt
		}
		alerts = append(alerts, alert)
	}
	slices.SortFunc(alerts, func(a, b HomeAlert) int {
		return b.Since.Compare(a.Since)
	})
	return alerts, nil
}

func detectEntityAlert(ent *EntityRecord) (kind, msg string, active bool) {
	if ent == nil || !ent.Available {
		return "", "", false
	}
	switch {
	case ent.Domain == "alarm_control_panel" && strings.EqualFold(ent.LastState, "triggered"):
		return "alarm", ent.DisplayName() + " alarm triggered", true
	case ent.Domain == "binary_sensor" && strings.EqualFold(ent.LastState, "on"):
		switch strings.ToLower(ent.DeviceClass) {
		case "moisture":
			return "leak", "Water detected at " + ent.DisplayName(), true
		case "smoke":
			return "smoke", "Smoke detected at " + ent.DisplayName(), true
		case "gas":
			return "gas", "Gas detected at " + ent.DisplayName(), true
		case "safety", "tamper":
			return "safety", "Safety alert at " + ent.DisplayName(), true
		}
	}
	return "", "", false
}

func (s *Service) AcknowledgeAlert(ctx context.Context, alertID string) (time.Time, error) {
	alerts, err := s.ListActiveAlerts(ctx)
	if err != nil {
		return time.Time{}, err
	}
	found := false
	for i := range alerts {
		if alerts[i].ID == alertID {
			found = true
			break
		}
	}
	if !found {
		return time.Time{}, errorf(ErrorCodeNotFound, "alert %q not found", alertID)
	}
	now := s.now().UTC()
	s.alertMu.Lock()
	s.ackedAlerts[alertID] = now
	s.alertMu.Unlock()
	return now, nil
}

func (s *Service) CallMeForAlert(ctx context.Context, ownerID, alertID string) (string, error) {
	if s.telephony == nil || !s.telephony.IsConfigured() {
		return "", errorf(ErrorCodeTelephonyUnconfigured, "telephony is not configured")
	}
	alerts, err := s.ListActiveAlerts(ctx)
	if err != nil {
		return "", err
	}
	var target *HomeAlert
	for i := range alerts {
		if alerts[i].ID == alertID {
			target = &alerts[i]
			break
		}
	}
	if target == nil {
		return "", errorf(ErrorCodeNotFound, "alert %q not found", alertID)
	}
	return s.telephony.CallOwnerForAlert(ctx, ownerID, target)
}

func (s *Service) TelephonyAvailable() bool {
	return s != nil && s.telephony != nil && s.telephony.IsConfigured()
}

func (s *Service) emitHomeEvent(evt *HomeEvent) {
	if s == nil || s.eventSink == nil || evt == nil {
		return
	}
	s.eventSink.PublishHomeEvent("owner", evt)
}

func (s *Service) ValidateUICommandPolicy(ctx context.Context, entityID, function string, value any) (ent EntityRecord, service string, data map[string]any, needsProof bool, err error) {
	ent, err = s.store.GetEntity(ctx, entityID)
	if err != nil {
		return EntityRecord{}, "", nil, false, err
	}
	if IsCameraDomain(ent.Domain) {
		return EntityRecord{}, "", nil, false, errorf(ErrorCodeCameraLocked, "cameras are permanently locked")
	}
	if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl {
		return EntityRecord{}, "", nil, false, errorf(ErrorCodeReadOnlyEntity, "entity %q is not allowed for control", entityID)
	}
	service, data, _, err = mapUIFunctionToService(&ent, function, value)
	if err != nil {
		return EntityRecord{}, "", nil, false, err
	}
	cfg := s.Config()
	if strings.EqualFold(ent.Domain, "climate") && climateExceedsComfortBounds(service, data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC) {
		return ent, service, data, true, errorf(ErrorCodeComfortLimitExceeded, "temperature is outside comfort limits")
	}
	needsProof = RequiresUIUnlockProof(&ent, service, data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC)
	return ent, service, data, needsProof, nil
}

func (s *Service) EnsureHomeUIActuateNotPaused(ctx context.Context) error {
	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return errorf(ErrorCodeConstitutionHalted, "Aura is stopped")
		}
	}
	return nil
}

func (s *Service) CanUseTools() bool {
	if s == nil {
		return false
	}
	cfg := s.Config()
	if !cfg.Enabled {
		return false
	}
	return s.Bridge() != nil
}

func (s *Service) ComfortLimitDetails(ctx context.Context) ComfortLimitDetails {
	cfg := s.Config()
	meta, _, _ := s.store.GetConnectionMeta(ctx)
	return ComfortLimitPayload(cfg.ComfortTempMinC, cfg.ComfortTempMaxC, meta.EffectiveUnit())
}

func (s *Service) NewPendingCount(ctx context.Context) int {
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{IncludePending: true, Unlimited: true})
	if err != nil {
		return 0
	}
	count := 0
	for i := range entities {
		if entities[i].Status == EntityStatusPending {
			count++
		}
	}
	return count
}

func (s *Service) RefreshEntityLiveStateForActuate(ctx context.Context, entityID string) (string, error) {
	ent, err := s.store.GetEntity(ctx, entityID)
	if err != nil {
		return "", err
	}
	liveState := ent.LastState
	if bridge := s.Bridge(); bridge != nil {
		if snap, snapErr := bridge.GetEntityState(ctx, ent.EntityID); snapErr == nil {
			liveState = snap.State
		}
	}
	return liveState, nil
}

func (s *Service) NotifyNotPerformedIfNeeded(err error) error {
	if err == nil {
		return nil
	}
	return operation.NotPerformed(ErrorCodeInvalidArgument, err)
}
