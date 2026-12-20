package ambient

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "ambient operations require service")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAmbientNodesList, Handle: o.handleNodesList},
		{ID: operationAmbientNodesApprove, Handle: o.handleNodesApprove, Preview: o.previewNodesApprove},
		{ID: operationAmbientNodesRevoke, Handle: o.handleNodesRevoke},
		{ID: operationAmbientRulesUpsert, Handle: o.handleRulesUpsert, Preview: o.previewRulesUpsert},
		{ID: operationAmbientRulesList, Handle: o.handleRulesList},
		{ID: operationAmbientActuate, Handle: o.handleActuate, Preview: o.previewActuate},
		{ID: operationAmbientActuateCritical, Handle: o.handleActuateCritical, Preview: o.previewActuateCritical},
	}
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "Evaluates signed ambient device and spatial node events with deterministic zero-LLM rules and lease-bound actuation safety interlocks",
		},
	}
}

func (o *Operations) Behaviors() []operation.Behavior {
	if !o.service.cfg.Enabled {
		return nil
	}
	return Behaviors()
}

func requireOwnerCaller(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeOwnerOnly, "ambient operations require an owner caller")
	}
	if call.Caller.Surface == operation.SurfaceCLI && call.Caller.Class == "" {
		ownerID := strings.TrimSpace(call.Caller.PrincipalID)
		if ownerID == "" {
			ownerID = defaultOwnerID
		}
		return ownerID, nil
	}
	if call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeOwnerOnly, "ambient operations are restricted to owner personas")
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = defaultOwnerID
	}
	return ownerID, nil
}

func marshalResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, wrapError(ErrorCodeUnavailable, "marshal ambient operation result", err)
	}
	return operation.Result{Data: raw}, nil
}

func wrapPreDispatchNotPerformed(err error) error {
	if err == nil {
		return nil
	}
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case ErrorCodeInvalidArgument,
		ErrorCodeNotFound,
		ErrorCodeOwnerOnly,
		ErrorCodeNodeInactive,
		ErrorCodeCapabilitiesMismatch,
		ErrorCodeOSPermissionDenied,
		ErrorCodeHazardClassMismatch,
		ErrorCodeFreshApprovalRequired,
		ErrorCodeTaintedRefused,
		ErrorCodePreconditionUntrusted,
		ErrorCodePreconditionFailed,
		ErrorCodeNodeUnreachable,
		ErrorCodeConstitutionHalted:
		return operation.NotPerformed(code, err)
	default:
		return err
	}
}

func (o *Operations) handleNodesList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		NodeClass string `json:"node_class"`
		Status    string `json:"status"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.nodes-list input", err)
		}
	}
	nodes, err := o.service.ListNodes(ctx, &NodeListFilter{
		OwnerID:   ownerID,
		NodeClass: NodeClass(in.NodeClass),
		Status:    NodeStatus(in.Status),
	})
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		rows = append(rows, map[string]any{
			"id":                    n.ID,
			"name":                  n.Name,
			"node_class":            n.NodeClass,
			"pubkey_alg":            n.PubKeyAlg,
			"status":                n.Status,
			"capabilities_sha256":   n.CapabilitiesSHA256,
			"last_seen_at":          formatTime(n.LastSeenAt),
			"online":                o.service.NodeOnline(ctx, n),
			"os_permission_granted": nodeOSPermissionGranted(n),
			"hazard_classes":        nodeHazardClasses(n),
			"actuators":             actuatorDescriptorRows(n.Capabilities.Actuators),
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

func nodeOSPermissionGranted(node *NodeRecord) bool {
	if node == nil {
		return false
	}
	if len(node.Capabilities.Actuators) == 0 && len(node.Capabilities.Sensors) == 0 {
		return true
	}
	for i := range node.Capabilities.Actuators {
		if node.Capabilities.Actuators[i].OSPermissionGranted {
			return true
		}
	}
	for i := range node.Capabilities.Sensors {
		if node.Capabilities.Sensors[i].OSPermissionGranted {
			return true
		}
	}
	return false
}

func nodeHazardClasses(node *NodeRecord) []string {
	if node == nil || len(node.Capabilities.Actuators) == 0 {
		return []string{}
	}
	classes := make([]string, 0, len(node.Capabilities.Actuators))
	for i := range node.Capabilities.Actuators {
		hc := string(node.Capabilities.Actuators[i].HazardClass)
		if hc != "" && !slices.Contains(classes, hc) {
			classes = append(classes, hc)
		}
	}
	return classes
}

func actuatorDescriptorRows(actuators []ActuatorDescriptor) []map[string]any {
	rows := make([]map[string]any, 0, len(actuators))
	for i := range actuators {
		act := &actuators[i]
		row := map[string]any{
			"id":                    act.ID,
			"actuator_id":           act.ID,
			"hazard_class":          act.HazardClass,
			"os_permission_granted": act.OSPermissionGranted,
		}
		if actions := extractSupportedActions(act.ActionSchema); len(actions) > 0 {
			row["supported_actions"] = actions
		}
		if len(act.ActionSchema) > 0 && json.Valid(act.ActionSchema) {
			row["action_schema"] = act.ActionSchema
		}
		rows = append(rows, row)
	}
	return rows
}

func extractSupportedActions(schema json.RawMessage) []string {
	if len(schema) == 0 {
		return nil
	}
	var parsed struct {
		Actions    []string `json:"actions"`
		Enum       []string `json:"enum"`
		Properties struct {
			Action struct {
				Enum []string `json:"enum"`
			} `json:"action"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		return nil
	}
	raw := parsed.Actions
	if len(raw) == 0 {
		raw = parsed.Properties.Action.Enum
	}
	if len(raw) == 0 {
		raw = parsed.Enum
	}
	out := make([]string, 0, len(raw))
	for _, a := range raw {
		trimmed := strings.TrimSpace(a)
		if trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

func (o *Operations) previewNodesApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		NodeID             string `json:"node_id"`
		CapabilitiesSHA256 string `json:"capabilities_sha256"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.nodes-approve input", err)
	}
	node, err := o.service.GetNode(ctx, in.NodeID)
	if err != nil {
		return operation.Preview{}, err
	}
	if node.OwnerID != ownerID {
		return operation.Preview{}, errorf(ErrorCodeOwnerOnly, "ambient node %q does not belong to owner", node.ID)
	}
	expected := strings.ToLower(strings.TrimSpace(in.CapabilitiesSHA256))
	if len(expected) != 64 || node.CapabilitiesSHA256 != expected {
		return operation.Preview{}, errorf(ErrorCodeCapabilitiesMismatch, "capabilities_sha256 mismatch for node %q", node.ID)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("Approve ambient node %s (%s, class=%s)", tools.EscapeDisplayText(node.ID), tools.EscapeDisplayText(node.Name), node.NodeClass),
			"Pin capabilities_sha256=" + expected,
		},
		Digest: SHA256Hex([]byte("approve|" + node.ID + "|" + expected)),
	}, nil
}

func (o *Operations) handleNodesApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		NodeID             string `json:"node_id"`
		CapabilitiesSHA256 string `json:"capabilities_sha256"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.nodes-approve input", err)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		node, approveErr := o.service.ApproveNode(txCtx, ownerID, in.NodeID, in.CapabilitiesSHA256)
		if approveErr != nil {
			return operation.Result{}, approveErr
		}
		return marshalResult(map[string]any{
			"id":                  node.ID,
			"name":                node.Name,
			"status":              node.Status,
			"capabilities_sha256": node.CapabilitiesSHA256,
		})
	})
}

func (o *Operations) handleNodesRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		NodeID string `json:"node_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.nodes-revoke input", err)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		node, revokeErr := o.service.RevokeNode(txCtx, ownerID, in.NodeID)
		if revokeErr != nil {
			return operation.Result{}, revokeErr
		}
		return marshalResult(map[string]any{
			"id":     node.ID,
			"status": node.Status,
		})
	})
}

type ruleUpsertInput struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	EventKind       string           `json:"event_kind"`
	ActionKind      ActionKind       `json:"action_kind"`
	NodeFilter      NodeFilter       `json:"node_filter"`
	Predicate       RuleCondition    `json:"predicate"`
	ActionConfig    RuleActionConfig `json:"action_config"`
	ScriptSkillRef  string           `json:"script_skill_ref"`
	CooldownSeconds *int             `json:"cooldown_seconds"`
	Enabled         *bool            `json:"enabled"`
}

func (o *Operations) previewRulesUpsert(_ context.Context, call *operation.Call) (operation.Preview, error) {
	if _, err := requireOwnerCaller(call); err != nil {
		return operation.Preview{}, err
	}
	var in ruleUpsertInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.rules-upsert input", err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("Upsert ambient rule %q (event_kind=%s, action_kind=%s)", tools.EscapeDisplayText(in.Name), tools.EscapeDisplayText(in.EventKind), in.ActionKind),
		},
		Digest: SHA256Hex(call.Input),
	}, nil
}

func (o *Operations) handleRulesUpsert(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in ruleUpsertInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.rules-upsert input", err)
	}
	cooldown := 60
	if in.CooldownSeconds != nil {
		cooldown = *in.CooldownSeconds
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		saved, upsertErr := o.service.UpsertRule(txCtx, &RuleRecord{
			ID:              in.ID,
			OwnerID:         ownerID,
			Name:            in.Name,
			NodeFilter:      in.NodeFilter,
			EventKind:       in.EventKind,
			Predicate:       in.Predicate,
			ScriptSkillRef:  in.ScriptSkillRef,
			ActionKind:      in.ActionKind,
			ActionConfig:    in.ActionConfig,
			CooldownSeconds: cooldown,
			Enabled:         enabled,
		})
		if upsertErr != nil {
			return operation.Result{}, upsertErr
		}
		return marshalResult(map[string]any{
			"id":          saved.ID,
			"name":        saved.Name,
			"event_kind":  saved.EventKind,
			"action_kind": saved.ActionKind,
			"enabled":     saved.Enabled,
		})
	})
}

func (o *Operations) handleRulesList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		EventKind   string `json:"event_kind"`
		EnabledOnly bool   `json:"enabled_only"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.rules-list input", err)
		}
	}
	rules, err := o.service.ListRules(ctx, ownerID, in.EventKind, in.EnabledOnly)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(rules))
	for i := range rules {
		r := &rules[i]
		rows = append(rows, map[string]any{
			"id":               r.ID,
			"name":             r.Name,
			"event_kind":       r.EventKind,
			"action_kind":      r.ActionKind,
			"cooldown_seconds": r.CooldownSeconds,
			"enabled":          r.Enabled,
			"node_filter":      r.NodeFilter,
			"action_config":    r.ActionConfig,
			"target_node_id":   r.ActionConfig.TargetNodeID,
			"actuator_id":      r.ActionConfig.ActuatorID,
			"action":           r.ActionConfig.Action,
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

func (o *Operations) previewActuate(_ context.Context, call *operation.Call) (operation.Preview, error) {
	if _, err := requireOwnerCaller(call); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		NodeID     string         `json:"node_id"`
		ActuatorID string         `json:"actuator_id"`
		Action     string         `json:"action"`
		Params     map[string]any `json:"params"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.actuate input", err)
	}
	digest, err := CanonicalActionDigest(in.NodeID, in.ActuatorID, in.Action, in.Params)
	if err != nil {
		return operation.Preview{}, err
	}
	lines := []string{
		fmt.Sprintf("Actuate %s/%s action=%s", tools.EscapeDisplayText(in.NodeID), tools.EscapeDisplayText(in.ActuatorID), tools.EscapeDisplayText(in.Action)),
	}
	if len(in.Params) > 0 {
		if rawParams, marshalErr := json.Marshal(in.Params); marshalErr == nil {
			lines = append(lines, "Params: "+tools.EscapeDisplayText(string(rawParams)))
		}
	}
	return operation.Preview{
		Lines:  lines,
		Digest: digest,
	}, nil
}

func (o *Operations) handleActuate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(err)
	}
	var in struct {
		NodeID     string         `json:"node_id"`
		ActuatorID string         `json:"actuator_id"`
		Action     string         `json:"action"`
		Params     map[string]any `json:"params"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(wrapError(ErrorCodeInvalidArgument, "decode ambient.actuate input", err))
	}
	resp, err := o.service.Actuate(ctx, &ActuationRequest{
		OwnerID:        ownerID,
		NodeID:         in.NodeID,
		ActuatorID:     in.ActuatorID,
		Action:         in.Action,
		Params:         in.Params,
		Critical:       false,
		Tainted:        call.Caller.Tainted,
		SessionID:      call.Caller.SessionID,
		TurnID:         call.Caller.TurnID,
		EffectIntentID: call.EffectIntentID,
		IdempotencyKey: call.IdempotencyKey,
	})
	if err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(err)
	}
	return marshalResult(map[string]any{
		"intent_id":    resp.IntentID,
		"lease_id":     resp.LeaseID,
		"node_id":      resp.NodeID,
		"actuator_id":  resp.ActuatorID,
		"hazard_class": resp.HazardClass,
		"status":       resp.Status,
	})
}

func (o *Operations) previewActuateCritical(_ context.Context, call *operation.Call) (operation.Preview, error) {
	if _, err := requireOwnerCaller(call); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		NodeID        string         `json:"node_id"`
		ActuatorID    string         `json:"actuator_id"`
		Action        string         `json:"action"`
		Params        map[string]any `json:"params"`
		PreConditions []PreCondition `json:"preconditions"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode ambient.actuate-critical input", err)
	}
	canonicalRaw, err := json.Marshal(struct {
		NodeID        string         `json:"node_id"`
		ActuatorID    string         `json:"actuator_id"`
		Action        string         `json:"action"`
		Params        map[string]any `json:"params,omitempty"`
		PreConditions []PreCondition `json:"preconditions,omitempty"`
	}{
		NodeID:        in.NodeID,
		ActuatorID:    in.ActuatorID,
		Action:        in.Action,
		Params:        in.Params,
		PreConditions: in.PreConditions,
	})
	if err != nil {
		return operation.Preview{}, wrapError(ErrorCodeUnavailable, "marshal critical actuation preview", err)
	}
	lines := []string{
		fmt.Sprintf("CRITICAL ACTUATION: %s/%s action=%s (requires fresh owner biometric approval)", tools.EscapeDisplayText(in.NodeID), tools.EscapeDisplayText(in.ActuatorID), tools.EscapeDisplayText(in.Action)),
	}
	if len(in.Params) > 0 {
		if rawParams, marshalErr := json.Marshal(in.Params); marshalErr == nil {
			lines = append(lines, "Params: "+tools.EscapeDisplayText(string(rawParams)))
		}
	}
	if len(in.PreConditions) > 0 {
		lines = append(lines, fmt.Sprintf("Pre-conditions: %d independent assertion(s)", len(in.PreConditions)))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: SHA256Hex(canonicalRaw),
	}, nil
}

// freshApprovalSatisfied derives fresh owner approval exclusively from the
// host/broker approval surface rather than caller-controlled input JSON.
func freshApprovalSatisfied(call *operation.Call) bool {
	if call == nil || call.Caller.GrantID != "" {
		return false
	}
	switch call.Caller.Surface {
	case operation.SurfaceAgent:
		return call.PreviewDigest != "" || call.EffectIntentID != ""
	case operation.SurfaceChat:
		return call.PreviewDigest != "" || call.Confirmation != ""
	case operation.SurfaceCLI:
		return call.PreviewDigest != "" || call.Confirmation != "" || !call.Caller.Tainted
	default:
		return false
	}
}

func (o *Operations) handleActuateCritical(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(err)
	}
	var in struct {
		NodeID        string         `json:"node_id"`
		ActuatorID    string         `json:"actuator_id"`
		Action        string         `json:"action"`
		Params        map[string]any `json:"params"`
		PreConditions []PreCondition `json:"preconditions"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(wrapError(ErrorCodeInvalidArgument, "decode ambient.actuate-critical input", err))
	}
	resp, err := o.service.Actuate(ctx, &ActuationRequest{
		OwnerID:                ownerID,
		NodeID:                 in.NodeID,
		ActuatorID:             in.ActuatorID,
		Action:                 in.Action,
		Params:                 in.Params,
		Critical:               true,
		Tainted:                call.Caller.Tainted,
		FreshBiometricApproved: freshApprovalSatisfied(call),
		StandingGrantUsed:      call.Caller.GrantID != "",
		PreConditions:          in.PreConditions,
		SessionID:              call.Caller.SessionID,
		TurnID:                 call.Caller.TurnID,
		EffectIntentID:         call.EffectIntentID,
		IdempotencyKey:         call.IdempotencyKey,
	})
	if err != nil {
		return operation.Result{}, wrapPreDispatchNotPerformed(err)
	}
	return marshalResult(map[string]any{
		"intent_id":    resp.IntentID,
		"lease_id":     resp.LeaseID,
		"node_id":      resp.NodeID,
		"actuator_id":  resp.ActuatorID,
		"hazard_class": resp.HazardClass,
		"status":       resp.Status,
	})
}
