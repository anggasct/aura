package smarthome

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome operations require service")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationHomeConnect, Handle: o.handleConnect, Preview: o.previewConnect},
		{ID: operationHomeDisconnect, Handle: o.handleDisconnect, Preview: o.previewDisconnect},
		{ID: operationHomeStatus, Handle: o.handleStatus},
		{ID: operationHomeList, Handle: o.handleList},
		{ID: operationHomeActuate, Handle: o.handleActuate, DynamicPolicy: o.dynamicPolicyActuate},
		{ID: operationHomeSecurityActuate, Handle: o.handleSecurityActuate, Preview: o.previewSecurityActuate},
		{ID: operationHomeRulesList, Handle: o.handleRulesList},
		{ID: operationHomeDevicesSync, Handle: o.handleDevicesSync},
		{ID: operationHomeDevicesAllow, Handle: o.handleDevicesAllow, Preview: o.previewDevicesAllow},
		{ID: operationHomeDevicesRevoke, Handle: o.handleDevicesRevoke},
		{ID: operationHomeRulesUpsert, Handle: o.handleRulesUpsert, Preview: o.previewRulesUpsert},
		{ID: operationHomeRulesDelete, Handle: o.handleRulesDelete, Preview: o.previewRulesDelete},
	}
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "Evaluates Home Assistant events with deterministic zero-LLM rules and bounded escalation",
		},
	}
}

func (o *Operations) Behaviors() []operation.Behavior {
	if o.service == nil || !o.service.CanUseTools() {
		return nil
	}
	return Behaviors()
}

func (o *Operations) previewConnect(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in ConnectRequest
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode home.connect input", err)
	}
	baseURL := strings.TrimSpace(in.BaseURL)
	if baseURL == "" {
		return operation.Preview{}, errorf(ErrorCodeInvalidArgument, "base_url is required")
	}
	sum := sha256.Sum256([]byte("connect|" + baseURL + "|" + strconv.FormatBool(strings.TrimSpace(in.TLSCAPEM) != "")))
	return operation.Preview{
		Lines:  []string{"Connect Home Assistant at " + tools.EscapeDisplayText(baseURL)},
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleConnect(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ConnectRequest
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "decode home.connect input", err))
	}
	res, err := o.service.Connect(ctx, &in)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) previewDisconnect(_ context.Context, _ *operation.Call) (operation.Preview, error) {
	baseURL := o.service.Config().BaseURL
	sum := sha256.Sum256([]byte("disconnect|" + baseURL))
	return operation.Preview{
		Lines:  []string{"Disconnect Home Assistant and delete the stored key (rules kept for 30 days)"},
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleDisconnect(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.service.Disconnect(txCtx)
		if err != nil {
			return operation.Result{}, err
		}
		return marshalResult(map[string]any{
			"disconnected":    res.Disconnected,
			"retention_until": formatTime(res.RetentionUntil),
		})
	})
}

func (o *Operations) dynamicPolicyActuate(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in actuateInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{Outcome: operation.PolicyDeny, DenyErr: operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "decode home.actuate input", err))}, nil
	}
	ent, getErr := o.service.store.GetEntity(ctx, strings.TrimSpace(in.EntityID))
	allowed := getErr == nil && ent.Status == EntityStatusAllowed && ent.AccessMode == AccessModeControl
	if !allowed {
		return operation.PolicyDecision{
			Outcome: operation.PolicyDeny,
			DenyErr: operation.NotPerformed(ErrorCodeEntityNotAllowed, errorf(ErrorCodeEntityNotAllowed, "entity is not allowed for control")),
		}, nil
	}
	cfg := o.service.Config()
	eff := EffectiveActuationHazard(&ent, in.Service, in.Data, cfg.ComfortTempMinC, cfg.ComfortTempMaxC)
	if call.Caller.Tainted || IsHighHazard(eff) {
		reason := "tainted_smart_home_actuate"
		if !call.Caller.Tainted {
			reason = "smart_home_asks_me"
		}
		return operation.PolicyDecision{
			Outcome:         operation.PolicyRequireApproval,
			ReasonCode:      reason,
			FreshApproval:   true,
			NoStandingGrant: true,
			ApprovalTTL:     smartHomeApprovalTTL,
			PreviewLines: []string{
				fmt.Sprintf("Control %s (%s): %s.%s", tools.EscapeDisplayText(ent.DisplayName()), ent.EntityID, ent.Domain, tools.EscapeDisplayText(in.Service)),
				"Current state: " + tools.EscapeDisplayText(ent.LastState),
			},
		}, nil
	}
	return operation.PolicyDecision{Outcome: operation.PolicyAllow}, nil
}

func marshalResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, wrapError(ErrorCodeUnavailable, "marshal operation result", err)
	}
	return operation.Result{Data: raw}, nil
}

func (o *Operations) handleStatus(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	o.service.EnsureOnlineOrProbe(ctx)
	status := o.service.BridgeStatus()
	presence := o.service.CurrentPresence(ctx)
	entities, err := o.service.store.ListEntities(ctx, &EntityListFilter{Limit: 500})
	if err != nil {
		return operation.Result{}, err
	}
	rules, err := o.service.store.ListRules(ctx, true)
	if err != nil {
		return operation.Result{}, err
	}

	openDoors := make([]string, 0)
	unlockedLocks := make([]string, 0)
	if status.Online {
		for i := range entities {
			ent := &entities[i]
			if ent.Domain == "lock" && strings.EqualFold(ent.LastState, "unlocked") {
				unlockedLocks = append(unlockedLocks, ent.EntityID)
			}
			if ent.Domain == "cover" && IsHighHazard(ent.HazardClass) && strings.EqualFold(ent.LastState, "open") {
				openDoors = append(openDoors, ent.EntityID)
			}
		}
	}

	return marshalResult(map[string]any{
		"online":           status.Online,
		"offline_since":    formatTime(status.OfflineSince),
		"reason":           status.Reason,
		"ha_version":       status.HAVersion,
		"presence":         presence,
		"open_doors":       openDoors,
		"unlocked_locks":   unlockedLocks,
		"allowed_entities": len(entities),
		"active_rules":     len(rules),
	})
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Area           string `json:"area"`
		Domain         string `json:"domain"`
		HazardClass    string `json:"hazard_class"`
		State          string `json:"state"`
		IncludePending bool   `json:"include_pending"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode home.list input", err)
		}
	}
	includePending := in.IncludePending && call.Caller.Surface != operation.SurfaceAgent
	entities, err := o.service.store.ListEntities(ctx, &EntityListFilter{
		AreaID:         in.Area,
		Domain:         in.Domain,
		HazardClass:    HazardClass(in.HazardClass),
		State:          in.State,
		IncludePending: includePending,
	})
	if err != nil {
		return operation.Result{}, err
	}

	o.service.EnsureOnlineOrProbe(ctx)
	online := o.service.BridgeStatus().Online
	rows := make([]map[string]any, 0, len(entities))
	for i := range entities {
		ent := &entities[i]
		avail := online && ent.Available && ent.MissingSince.IsZero()
		rows = append(rows, map[string]any{
			"entity_id":       ent.EntityID,
			"friendly_name":   tools.EscapeDisplayText(ent.DisplayName()),
			"area_name":       tools.EscapeDisplayText(ent.AreaName),
			"state":           ent.LastState,
			"last_state":      ent.LastState,
			"last_changed_at": formatTime(ent.LastChangedAt),
			"available":       avail,
			"hazard_class":    ent.HazardClass,
			"hazard_floor":    ent.HazardFloor,
			"access_mode":     ent.AccessMode,
			"status":          ent.Status,
			"online":          online,
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

type actuateInput struct {
	EntityID string         `json:"entity_id"`
	Service  string         `json:"service"`
	Domain   string         `json:"domain"`
	Data     map[string]any `json:"data"`
}

func (o *Operations) handleActuate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in actuateInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "decode home.actuate input", err))
	}
	res, err := o.service.Actuate(ctx, call.IdempotencyKey, call.Caller.PrincipalID, &ServiceCall{
		Domain:   in.Domain,
		Service:  in.Service,
		EntityID: in.EntityID,
		Data:     in.Data,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) previewSecurityActuate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in actuateInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode home.security-actuate input", err)
	}
	if !o.service.EnsureOnlineOrProbe(ctx) {
		return operation.Preview{}, operation.NotPerformed(ErrorCodeBridgeOffline, errorf(ErrorCodeBridgeOffline, "home assistant bridge is offline"))
	}
	ent, err := o.service.store.GetEntity(ctx, in.EntityID)
	if err != nil {
		return operation.Preview{}, err
	}
	if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl {
		return operation.Preview{}, errorf(ErrorCodeEntityNotAllowed, "entity %q is not allowed for control", in.EntityID)
	}
	dom := strings.ToLower(strings.TrimSpace(in.Domain))
	if dom == "" {
		dom = ent.Domain
	} else if dom != ent.Domain {
		return operation.Preview{}, errorf(ErrorCodeInvalidArgument, "domain %q does not match entity %q", dom, ent.EntityID)
	}
	liveState := ent.LastState
	if bridge := o.service.Bridge(); bridge != nil {
		if live, liveErr := bridge.GetEntityState(ctx, ent.EntityID); liveErr == nil {
			liveState = live.State
		}
	}
	canonicalData := "{}"
	if len(in.Data) > 0 {
		rawData, marshalErr := json.Marshal(in.Data)
		if marshalErr != nil {
			return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "marshal service data", marshalErr)
		}
		canonicalData = string(rawData)
	}
	digestRaw := fmt.Sprintf("%s|%s|%s|%s|%s|%s", ent.EntityID, dom, in.Service, liveState, ent.HazardClass, canonicalData)
	sum := sha256.Sum256([]byte(digestRaw))
	lines := []string{
		fmt.Sprintf("Security actuation: %s.%s on %s (%s)", dom, in.Service, ent.EntityID, tools.EscapeDisplayText(ent.FriendlyName)),
		fmt.Sprintf("Current state: %s | Hazard class: %s", tools.EscapeDisplayText(liveState), ent.HazardClass),
	}
	if canonicalData != "{}" {
		lines = append(lines, "Service data: "+tools.EscapeDisplayText(canonicalData))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleSecurityActuate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in actuateInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "decode home.security-actuate input", err))
	}
	res, err := o.service.SecurityActuate(ctx, call.IdempotencyKey, call.Caller.PrincipalID, &ServiceCall{
		Domain:   in.Domain,
		Service:  in.Service,
		EntityID: in.EntityID,
		Data:     in.Data,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) handleRulesList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	rules, err := o.service.store.ListRules(ctx, false)
	if err != nil {
		return operation.Result{}, err
	}
	overrides, err := o.service.store.ListActiveOverrides(ctx, o.service.now().UTC())
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(map[string]any{
		"rules":     rules,
		"overrides": overrides,
	})
}

func (o *Operations) handleDevicesSync(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	added, updated, total, err := o.service.SyncDevices(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(map[string]any{
		"added":   added,
		"updated": updated,
		"total":   total,
	})
}

type allowDevicesInput struct {
	EntityID    string `json:"entity_id"`
	AreaID      string `json:"area_id"`
	AccessMode  string `json:"access_mode"`
	HazardClass string `json:"hazard_class"`
}

func (o *Operations) resolveAllowTargets(ctx context.Context, in *allowDevicesInput) ([]EntityRecord, error) {
	if strings.TrimSpace(in.EntityID) == "" && strings.TrimSpace(in.AreaID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "either entity_id or area_id must be specified")
	}
	if strings.TrimSpace(in.EntityID) != "" {
		ent, err := o.service.store.GetEntity(ctx, strings.TrimSpace(in.EntityID))
		if err != nil {
			return nil, err
		}
		return []EntityRecord{ent}, nil
	}
	ents, err := o.service.store.ListEntities(ctx, &EntityListFilter{
		AreaID:         strings.TrimSpace(in.AreaID),
		IncludePending: true,
		IncludeRevoked: true,
	})
	if err != nil {
		return nil, err
	}
	if len(ents) == 0 {
		return nil, errorf(ErrorCodeNotFound, "no entities found in area %q", in.AreaID)
	}
	return ents, nil
}

func (o *Operations) previewDevicesAllow(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in allowDevicesInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode home.devices-allow input", err)
	}
	targets, err := o.resolveAllowTargets(ctx, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	lines := make([]string, 0, len(targets)+1)
	lines = append(lines, fmt.Sprintf("Allow %d entity(ies) with access_mode=%s:", len(targets), in.AccessMode))
	var digestBuilder strings.Builder
	for i := range targets {
		ent := &targets[i]
		targetHazard := ent.HazardClass
		if in.HazardClass != "" {
			if err := ValidateHazardClass(ent.HazardFloor, HazardClass(in.HazardClass)); err != nil {
				return operation.Preview{}, err
			}
			targetHazard = HazardClass(in.HazardClass)
		}
		lines = append(lines, fmt.Sprintf("- %s (%s): hazard=%s (floor=%s)", ent.EntityID, tools.EscapeDisplayText(ent.FriendlyName), targetHazard, ent.HazardFloor))
		digestBuilder.WriteString(ent.EntityID + "|" + in.AccessMode + "|" + string(targetHazard) + ";")
	}
	sum := sha256.Sum256([]byte(digestBuilder.String()))
	return operation.Preview{
		Lines:  lines,
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleDevicesAllow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in allowDevicesInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode home.devices-allow input", err)
	}
	actor := strings.TrimSpace(call.Caller.PrincipalID)
	if actor == "" {
		actor = "owner"
	}
	now := o.service.now().UTC()
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		targets, err := o.resolveAllowTargets(txCtx, &in)
		if err != nil {
			return operation.Result{}, err
		}
		allowed := make([]EntityRecord, 0, len(targets))
		for i := range targets {
			rec, allowErr := o.service.store.AllowEntity(txCtx, targets[i].EntityID, AccessMode(in.AccessMode), HazardClass(in.HazardClass), actor, now)
			if allowErr != nil {
				return operation.Result{}, allowErr
			}
			allowed = append(allowed, rec)
		}
		return marshalResult(map[string]any{
			"allowed_count": len(allowed),
			"entities":      allowed,
		})
	})
	if err != nil {
		return res, err
	}
	_ = o.service.RefreshCanvas(ctx, false)
	return res, nil
}

func (o *Operations) handleDevicesRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		EntityID string `json:"entity_id"`
		AreaID   string `json:"area_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode home.devices-revoke input", err)
	}
	if strings.TrimSpace(in.EntityID) == "" && strings.TrimSpace(in.AreaID) == "" {
		return operation.Result{}, errorf(ErrorCodeInvalidArgument, "either entity_id or area_id must be specified")
	}
	now := o.service.now().UTC()
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if strings.TrimSpace(in.EntityID) != "" {
			if err := o.service.store.RevokeEntity(txCtx, strings.TrimSpace(in.EntityID), now); err != nil {
				return operation.Result{}, err
			}
			return marshalResult(map[string]any{"revoked_count": 1})
		}
		n, err := o.service.store.RevokeArea(txCtx, strings.TrimSpace(in.AreaID), now)
		if err != nil {
			return operation.Result{}, err
		}
		return marshalResult(map[string]any{"revoked_count": n})
	})
	if err != nil {
		return res, err
	}
	_ = o.service.RefreshCanvas(ctx, false)
	return res, nil
}

func (o *Operations) previewRulesUpsert(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode home.rules-upsert input", err)
	}
	sum := sha256.Sum256(call.Input)
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Save smart home rule %q", tools.EscapeDisplayText(in.Name))},
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleRulesUpsert(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID                      string                 `json:"id"`
		Name                    string                 `json:"name"`
		Priority                int                    `json:"priority"`
		StopOnMatch             *bool                  `json:"stop_on_match"`
		TriggerKind             string                 `json:"trigger_kind"`
		TriggerConfig           *HomeRuleTriggerConfig `json:"trigger_config"`
		Conditions              *HomeRuleConditions    `json:"conditions"`
		Actions                 []HomeRuleAction       `json:"actions"`
		EntityFilter            RuleEntityFilter       `json:"entity_filter"`
		EventKind               string                 `json:"event_kind"`
		Predicate               RuleCondition          `json:"predicate"`
		ScriptSkillRef          string                 `json:"script_skill_ref"`
		ScriptRelPath           string                 `json:"script_rel_path"`
		ScriptSHA256            string                 `json:"script_sha256"`
		ActionKind              string                 `json:"action_kind"`
		ActionConfig            RuleActionConfig       `json:"action_config"`
		CooldownSeconds         int                    `json:"cooldown_seconds"`
		DebounceSeconds         int                    `json:"debounce_seconds"`
		OverrideCooldownSeconds *int                   `json:"override_cooldown_seconds"`
		UrgentNightRing         bool                   `json:"urgent_night_ring"`
		Enabled                 *bool                  `json:"enabled"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode home.rules-upsert input", err)
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = randomID("hr_")
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = "owner"
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	stopOnMatch := false
	if in.StopOnMatch != nil {
		stopOnMatch = *in.StopOnMatch
	} else if len(in.Actions) == 0 && in.ActionKind != "" {
		stopOnMatch = true
	}
	overrideCooldown := defaultOverrideCooldown
	if in.OverrideCooldownSeconds != nil {
		overrideCooldown = *in.OverrideCooldownSeconds
	}
	scriptSHA := strings.TrimSpace(in.ScriptSHA256)
	if strings.TrimSpace(in.ScriptSkillRef) != "" && o.service.triggerPin != nil {
		pinned, pinErr := o.service.triggerPin.ResolveTriggerPin(ctx, strings.TrimSpace(in.ScriptSkillRef), strings.TrimSpace(in.ScriptRelPath))
		if pinErr != nil {
			return operation.Result{}, pinErr
		}
		if scriptSHA != "" && !strings.EqualFold(scriptSHA, pinned) {
			return operation.Result{}, errorf(ErrorCodeConflict, "script_sha256 does not match accepted skill script digest")
		}
		scriptSHA = pinned
	}
	trigKind := TriggerKind(strings.TrimSpace(in.TriggerKind))
	if trigKind == "" {
		trigKind = TriggerKindStateChanged
	}
	var trigCfg HomeRuleTriggerConfig
	if in.TriggerConfig != nil {
		trigCfg = *in.TriggerConfig
	} else {
		ek := strings.TrimSpace(in.EventKind)
		if ek == "" {
			ek = EventKindState
		}
		trigCfg = HomeRuleTriggerConfig{
			EntityFilter: in.EntityFilter,
			EventKind:    ek,
		}
	}
	var conds HomeRuleConditions
	if in.Conditions != nil {
		conds = *in.Conditions
	} else {
		conds = HomeRuleConditions{
			Match:            in.Predicate.Match,
			Predicates:       in.Predicate.Predicates,
			Presence:         in.Predicate.Presence,
			LocalTimeBetween: in.Predicate.LocalTimeBetween,
			Timezone:         in.Predicate.Timezone,
		}
	}
	actions := in.Actions
	if len(actions) == 0 && strings.TrimSpace(in.ActionKind) != "" {
		actions = []HomeRuleAction{{
			ActionKind:   RuleActionKind(in.ActionKind),
			ActionConfig: in.ActionConfig,
		}}
	}
	hr := HomeRule{
		ID:                      id,
		OwnerID:                 ownerID,
		Name:                    strings.TrimSpace(in.Name),
		SourceOrigin:            RuleSourceUnified,
		Priority:                in.Priority,
		StopOnMatch:             stopOnMatch,
		TriggerKind:             trigKind,
		TriggerConfig:           trigCfg,
		Conditions:              conds,
		ScriptSkillRef:          strings.TrimSpace(in.ScriptSkillRef),
		ScriptRelPath:           strings.TrimSpace(in.ScriptRelPath),
		ScriptSHA256:            scriptSHA,
		Actions:                 actions,
		CooldownSeconds:         in.CooldownSeconds,
		DebounceSeconds:         in.DebounceSeconds,
		OverrideCooldownSeconds: overrideCooldown,
		UrgentNightRing:         in.UrgentNightRing,
		Enabled:                 enabled,
	}
	now := o.service.now().UTC()
	cfg := o.service.Config()
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if err := ValidateHomeRule(txCtx, &hr, o.service.store, cfg.ComfortTempMinC, cfg.ComfortTempMaxC); err != nil {
			return operation.Result{}, err
		}
		saved, err := o.service.store.UpsertHomeRule(txCtx, &hr, now)
		if err != nil {
			return operation.Result{}, err
		}
		firstActionKind := ""
		if len(saved.Actions) > 0 {
			firstActionKind = string(saved.Actions[0].ActionKind)
		}
		return marshalResult(map[string]any{
			"id":          saved.ID,
			"name":        saved.Name,
			"action_kind": firstActionKind,
			"enabled":     saved.Enabled,
		})
	})
}

func (o *Operations) previewRulesDelete(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode home.rules-delete input", err)
	}
	rule, err := o.service.store.GetRule(ctx, strings.TrimSpace(in.ID))
	if err != nil {
		return operation.Preview{}, err
	}
	sum := sha256.Sum256([]byte(rule.ID + "|" + rule.Name))
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Delete smart home rule %s (%s)", rule.ID, tools.EscapeDisplayText(rule.Name))},
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

func (o *Operations) handleRulesDelete(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode home.rules-delete input", err)
	}
	id := strings.TrimSpace(in.ID)
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if err := o.service.store.DeleteRule(txCtx, id); err != nil {
			return operation.Result{}, err
		}
		return marshalResult(map[string]any{
			"id":      id,
			"deleted": true,
		})
	})
}
