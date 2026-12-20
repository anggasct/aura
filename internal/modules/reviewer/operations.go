package reviewer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

func previewWithDigest(lines ...string) operation.Preview {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return operation.Preview{
		Lines:  lines,
		Digest: hex.EncodeToString(sum[:]),
	}
}

const (
	GroupName = "reviewer"

	OpStatus            = "reviewer.status"
	OpRuleList          = "reviewer.rule.list"
	OpRuleShow          = "reviewer.rule.show"
	OpRuleAdd           = "reviewer.rule.add"
	OpRuleUpdate        = "reviewer.rule.update"
	OpRuleDelete        = "reviewer.rule.delete"
	OpRuleUndo          = "reviewer.rule.undo"
	OpPause             = "reviewer.pause"
	OpResume            = "reviewer.resume"
	OpDecisions         = "reviewer.decisions"
	OpDigest            = "reviewer.digest.show"
	OpDigestSend        = "reviewer.digest.send"
	OpSuggestions       = "reviewer.suggestions"
	OpSuggestionDismiss = "reviewer.suggestion.dismiss"
)

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "when enabled, an independent zero-tool reviewer approves eligible low-risk actions under owner rules and sends daily digests",
		},
	}
}

func enumValues(values ...string) []operation.EnumValue {
	out := make([]operation.EnumValue, len(values))
	for i, v := range values {
		out[i] = operation.EnumValue{Value: v}
	}
	return out
}

func ptrInt64(v int64) *int64 {
	return &v
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage independent action reviewer rules and digests",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OpStatus,
				Summary:     "Show action reviewer state, active rules, and budget",
				Description: "Reports whether the action reviewer is enabled or paused, active rule count, reviewer budget pool spend, and last digest time.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "enabled"},
						{Name: "paused"},
						{Name: "paused_at"},
						{Name: "active_rules"},
						{Name: "last_digest_at"},
						{Name: "pool_spend_day_micros"},
						{Name: "pool_cap_day_micros"},
					},
				},
			},
			{
				ID:          OpRuleList,
				Summary:     "List owner reviewer rules and daily hit counts",
				Description: "Lists owner-authored reviewer rules with optional effect and enabled filters plus daily hit counts.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "effect", Kind: operation.KindEnum, Enum: enumValues("allow", "escalate", "deny"), Summary: "filter by rule effect"},
					{Name: "enabled_only", Kind: operation.KindBoolean, Summary: "return only enabled rules"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "effect"},
						{Name: "enabled"},
						{Name: "version"},
						{Name: "daily_hits"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          OpRuleShow,
				Summary:     "Show one reviewer rule and its revision history",
				Description: "Shows a reviewer rule's canonical scope, limits, SHA-256 digest, and immutable revision history.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MaxLength: 64, Summary: "rule ID"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "description"},
						{Name: "effect"},
						{Name: "enabled"},
						{Name: "version"},
						{Name: "rule_sha256"},
						{Name: "scope"},
						{Name: "limits"},
						{Name: "revisions"},
					},
				},
			},
			{
				ID:            OpRuleAdd,
				Summary:       "Create a bounded owner reviewer rule",
				Description:   "Validates concrete targets, argument constraints, and rate limits, then creates an owner reviewer rule after fresh owner confirmation.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Required: true, MaxLength: 120, Summary: "short rule name"},
					{Name: "description", Kind: operation.KindString, Required: true, MaxLength: 1000, Summary: "plain-language rule description"},
					{Name: "effect", Kind: operation.KindEnum, Required: true, Enum: enumValues("allow", "escalate", "deny"), Summary: "rule effect"},
					{Name: "scope", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "JSON scope with targets, argument_constraints, domain_keywords, semantic_condition"},
					{Name: "limits", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "JSON limits with max_approvals_per_day, max_approvals_per_session, allowed_origins"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "version"},
						{Name: "effect"},
						{Name: "rule_sha256"},
					},
				},
			},
			{
				ID:            OpRuleUpdate,
				Summary:       "Update an existing owner reviewer rule",
				Description:   "Updates a reviewer rule, increments its version, and appends an immutable revision after fresh owner confirmation.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MaxLength: 64, Summary: "rule ID"},
					{Name: "name", Kind: operation.KindString, Required: true, MaxLength: 120, Summary: "updated rule name"},
					{Name: "description", Kind: operation.KindString, Required: true, MaxLength: 1000, Summary: "updated rule description"},
					{Name: "effect", Kind: operation.KindEnum, Required: true, Enum: enumValues("allow", "escalate", "deny"), Summary: "rule effect"},
					{Name: "enabled", Kind: operation.KindBoolean, Default: json.RawMessage(`true`), Summary: "whether the rule is enabled"},
					{Name: "scope", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "updated JSON scope"},
					{Name: "limits", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "updated JSON limits"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "version"},
						{Name: "effect"},
						{Name: "enabled"},
						{Name: "rule_sha256"},
					},
				},
			},
			{
				ID:            OpRuleDelete,
				Summary:       "Delete an owner reviewer rule",
				Description:   "Disables and marks a reviewer rule deleted, recording an immutable delete revision after fresh owner confirmation.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MaxLength: 64, Summary: "rule ID"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "version"},
						{Name: "enabled"},
						{Name: "revoked_at"},
					},
				},
			},
			{
				ID:          OpRuleUndo,
				Summary:     "Immediately undo a reviewer rule by rule or decision ID",
				Description: "One-action owner revoke that disables the rule immediately, invalidates the cache, and records an undo revision.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "rule_id", Kind: operation.KindString, Position: 1, MaxLength: 64, Summary: "rule ID to undo"},
					{Name: "decision_id", Kind: operation.KindString, MaxLength: 64, Summary: "decision ID whose rule should be undone"},
					{Name: "reason", Kind: operation.KindString, MaxLength: 200, Summary: "optional undo reason"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "rule_id"},
						{Name: "enabled"},
						{Name: "revoked_at"},
					},
				},
			},
			{
				ID:          OpPause,
				Summary:     "Immediately pause action reviewer auto-approval",
				Description: "Pauses the action reviewer immediately so every approval-requiring tool call goes directly to the owner.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "paused"},
						{Name: "paused_at"},
					},
				},
			},
			{
				ID:            OpResume,
				Summary:       "Resume action reviewer auto-approval",
				Description:   "Resumes action reviewer auto-approval after fresh owner confirmation.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "paused"},
					},
				},
			},
			{
				ID:          OpDecisions,
				Summary:     "List recent action reviewer decisions",
				Description: "Lists recent reviewer decisions with verdicts, matched rules, linked effect intents, fallback reasons, and cost.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(200), Default: json.RawMessage(`20`), Summary: "maximum decisions to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "tool_name"},
						{Name: "verdict"},
						{Name: "rule_id"},
						{Name: "effect_intent_id"},
						{Name: "fallback_reason"},
						{Name: "cost_micros"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:          OpDigest,
				Summary:     "Render the current action reviewer digest",
				Description: "Renders the undigested reviewer actions and pending rule suggestions without sending or marking them sent.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "empty"},
						{Name: "total_count"},
						{Name: "text"},
					},
				},
			},
			{
				ID:          OpDigestSend,
				Summary:     "Deliver the action reviewer digest now",
				Description: "Immediately delivers the undigested reviewer digest to the configured owner destination and marks decisions digested.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternal,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "empty"},
						{Name: "total_count"},
						{Name: "text"},
					},
				},
			},
			{
				ID:          OpSuggestions,
				Summary:     "List pending reviewer rule suggestions",
				Description: "Lists rule suggestions recorded from repeated clean manual owner approvals.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "draft_name"},
						{Name: "evidence_count"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:          OpSuggestionDismiss,
				Summary:     "Dismiss a reviewer rule suggestion with cooldown",
				Description: "Dismisses a pending rule suggestion and applies a 90-day cooldown before suggesting the same pattern again.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MaxLength: 64, Summary: "suggestion ID"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
					},
				},
			},
		},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (m *Module) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OpStatus, Handle: m.opStatus},
		{ID: OpRuleList, Handle: m.opRuleList},
		{ID: OpRuleShow, Handle: m.opRuleShow},
		{ID: OpRuleAdd, Handle: m.opRuleAdd, Preview: m.previewRuleAdd},
		{ID: OpRuleUpdate, Handle: m.opRuleUpdate, Preview: m.previewRuleUpdate},
		{ID: OpRuleDelete, Handle: m.opRuleDelete, Preview: m.previewRuleDelete},
		{ID: OpRuleUndo, Handle: m.opRuleUndo},
		{ID: OpPause, Handle: m.opPause},
		{ID: OpResume, Handle: m.opResume, Preview: m.previewResume},
		{ID: OpDecisions, Handle: m.opDecisions},
		{ID: OpDigest, Handle: m.opDigest},
		{ID: OpDigestSend, Handle: m.opDigestSend},
		{ID: OpSuggestions, Handle: m.opSuggestions},
		{ID: OpSuggestionDismiss, Handle: m.opSuggestionDismiss},
	}
}

func (m *Module) opStatus(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	snap, err := m.Status(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"enabled":               snap.Enabled,
		"paused":                snap.Paused,
		"paused_at":             snap.PausedAt,
		"active_rules":          snap.ActiveRules,
		"last_digest_at":        snap.LastDigestAt,
		"pool_spend_day_micros": snap.PoolSpendMicro,
		"pool_cap_day_micros":   snap.PoolCapMicro,
	})
}

func (m *Module) opRuleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Effect      string `json:"effect"`
		EnabledOnly *bool  `json:"enabled_only"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	rules, err := m.store.ListRules(ctx, in.Effect, in.EnabledOnly)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	hits, err := m.store.RuleDailyHitCounts(ctx, m.currentRuntimeConfig().ownerLoc, m.clock.Now().UTC())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(rules))
	for i := range rules {
		r := rules[i]
		rows = append(rows, map[string]any{
			"id":         r.ID,
			"name":       r.Name,
			"effect":     string(r.Effect),
			"enabled":    r.Enabled,
			"version":    r.Version,
			"daily_hits": hits[r.ID],
			"updated_at": fmtTime(r.UpdatedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) opRuleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	r, found, err := m.store.GetRule(ctx, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !found {
		return operation.Result{}, moduleFailure(errf(ErrorCodeNotFound, "reviewer: rule %q not found", in.ID))
	}
	revs, err := m.store.ListRuleRevisions(ctx, r.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":          r.ID,
		"name":        r.Name,
		"description": r.Description,
		"effect":      string(r.Effect),
		"enabled":     r.Enabled,
		"version":     r.Version,
		"rule_sha256": r.RuleSHA256,
		"scope":       r.Scope,
		"limits":      r.Limits,
		"revisions":   revs,
	})
}

type ruleMutationInput struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Effect      string          `json:"effect"`
	Enabled     *bool           `json:"enabled"`
	Scope       json.RawMessage `json:"scope"`
	Limits      json.RawMessage `json:"limits"`
}

func parseRuleMutation(in *ruleMutationInput) (*Rule, error) {
	var scope RuleScope
	if err := json.Unmarshal(in.Scope, &scope); err != nil {
		return nil, errf(ErrorCodeInvalidArgument, "reviewer: invalid scope JSON")
	}
	var limits RuleLimits
	if err := json.Unmarshal(in.Limits, &limits); err != nil {
		return nil, errf(ErrorCodeInvalidArgument, "reviewer: invalid limits JSON")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return &Rule{
		ID:          in.ID,
		Name:        in.Name,
		Description: in.Description,
		Effect:      RuleEffect(in.Effect),
		Enabled:     enabled,
		Scope:       scope,
		Limits:      limits,
	}, nil
}

func (m *Module) previewRuleAdd(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in ruleMutationInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	rule, err := parseRuleMutation(&in)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if err := ValidateRule(rule, m.catalog); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return previewWithDigest(
		fmt.Sprintf("Create reviewer %s rule %q", rule.Effect, rule.Name),
		"Targets: "+strings.Join(rule.Scope.Targets, ", "),
		fmt.Sprintf("Limits: %d/day, %d/session, origins=%s", rule.Limits.MaxApprovalsPerDay, rule.Limits.MaxApprovalsPerSession, strings.Join(rule.Limits.AllowedOrigins, ",")),
	), nil
}

func (m *Module) opRuleAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ruleMutationInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	rule, err := parseRuleMutation(&in)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rule.OwnerID = call.Caller.PrincipalID
	if rule.OwnerID == "" {
		rule.OwnerID = "owner"
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		created, addErr := m.AddRule(ctx, rule, call.Caller.PrincipalID)
		if addErr != nil {
			return operation.Result{}, moduleFailure(addErr)
		}
		return operation.JSONResult(map[string]any{
			"id":          created.ID,
			"version":     created.Version,
			"effect":      string(created.Effect),
			"rule_sha256": created.RuleSHA256,
		})
	})
}

func (m *Module) previewRuleUpdate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in ruleMutationInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	rule, err := parseRuleMutation(&in)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if err := ValidateRule(rule, m.catalog); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	existing, found, err := m.store.GetRule(ctx, rule.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !found {
		return operation.Preview{}, moduleFailure(errf(ErrorCodeNotFound, "reviewer: rule %q not found", rule.ID))
	}
	return previewWithDigest(
		fmt.Sprintf("Update reviewer rule %s (%q -> %q, v%d -> v%d)", existing.ID, existing.Name, rule.Name, existing.Version, existing.Version+1),
		fmt.Sprintf("Effect: %s, enabled=%t", rule.Effect, rule.Enabled),
	), nil
}

func (m *Module) opRuleUpdate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ruleMutationInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	rule, err := parseRuleMutation(&in)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		updated, updErr := m.UpdateRule(ctx, rule, call.Caller.PrincipalID)
		if updErr != nil {
			return operation.Result{}, moduleFailure(updErr)
		}
		return operation.JSONResult(map[string]any{
			"id":          updated.ID,
			"version":     updated.Version,
			"effect":      string(updated.Effect),
			"enabled":     updated.Enabled,
			"rule_sha256": updated.RuleSHA256,
		})
	})
}

func (m *Module) previewRuleDelete(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	existing, found, err := m.store.GetRule(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !found {
		return operation.Preview{}, moduleFailure(errf(ErrorCodeNotFound, "reviewer: rule %q not found", in.ID))
	}
	return previewWithDigest(
		fmt.Sprintf("Delete reviewer rule %s (%q)", existing.ID, existing.Name),
	), nil
}

func (m *Module) opRuleDelete(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		deleted, delErr := m.DeleteRule(ctx, in.ID, call.Caller.PrincipalID, "")
		if delErr != nil {
			return operation.Result{}, moduleFailure(delErr)
		}
		return operation.JSONResult(map[string]any{
			"id":         deleted.ID,
			"version":    deleted.Version,
			"enabled":    deleted.Enabled,
			"revoked_at": deleted.RevokedAt,
		})
	})
}

func (m *Module) opRuleUndo(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		RuleID     string `json:"rule_id"`
		DecisionID string `json:"decision_id"`
		Reason     string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		undone, err := m.UndoRule(ctx, in.RuleID, in.DecisionID, in.Reason, call.Caller.PrincipalID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{
			"rule_id":    undone.ID,
			"enabled":    undone.Enabled,
			"revoked_at": undone.RevokedAt,
		})
	})
}

func (m *Module) opPause(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := m.Pause(ctx, call.Caller.PrincipalID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{
			"paused":    st.Paused,
			"paused_at": st.PausedAt,
		})
	})
}

func (m *Module) previewResume(_ context.Context, _ *operation.Call) (operation.Preview, error) {
	return previewWithDigest("Resume action reviewer auto-approval under active owner rules"), nil
}

func (m *Module) opResume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := m.Resume(ctx, call.Caller.PrincipalID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{
			"paused": st.Paused,
		})
	})
}

func (m *Module) opDecisions(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	list, err := m.store.ListDecisions(ctx, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(list))
	for i := range list {
		d := list[i]
		rows = append(rows, map[string]any{
			"id":               d.ID,
			"tool_name":        d.ToolName,
			"verdict":          d.Verdict,
			"rule_id":          d.RuleID,
			"effect_intent_id": d.EffectIntentID,
			"fallback_reason":  d.FallbackReason,
			"cost_micros":      d.CostMicros,
			"created_at":       fmtTime(d.CreatedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) opDigest(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	digest, err := m.BuildDigest(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"empty":       digest.Empty,
		"total_count": digest.TotalCount,
		"text":        digest.Text,
	})
}

func (m *Module) opDigestSend(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		digest, err := m.SendDigest(ctx)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{
			"empty":       digest.Empty,
			"total_count": digest.TotalCount,
			"text":        digest.Text,
		})
	})
}

func (m *Module) opSuggestions(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	sugs, err := m.store.ListSuggestions(ctx, "pending")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(sugs))
	for i := range sugs {
		s := sugs[i]
		var draftScope RuleScope
		if s.DraftScopeJSON != "" {
			if uErr := json.Unmarshal([]byte(s.DraftScopeJSON), &draftScope); uErr != nil {
				return operation.Result{}, moduleFailure(errf(ErrorCodeStorage, "reviewer: invalid suggestion draft_scope_json"))
			}
		}
		if len(draftScope.ArgumentConstraints) == 0 && s.PatternKey != "" {
			shapeJSON, pErr := m.store.PatternShape(ctx, s.PatternKey)
			if pErr != nil {
				return operation.Result{}, moduleFailure(pErr)
			}
			draftScope.ArgumentConstraints = constraintsFromPatternShape(shapeJSON)
		}
		var draftLimits RuleLimits
		if s.DraftLimitsJSON != "" {
			if uErr := json.Unmarshal([]byte(s.DraftLimitsJSON), &draftLimits); uErr != nil {
				return operation.Result{}, moduleFailure(errf(ErrorCodeStorage, "reviewer: invalid suggestion draft_limits_json"))
			}
		}
		rows = append(rows, map[string]any{
			"id":                s.ID,
			"status":            s.Status,
			"draft_name":        s.DraftName,
			"draft_description": s.DraftDescription,
			"draft_scope":       draftScope,
			"draft_limits":      draftLimits,
			"evidence_count":    s.EvidenceCount,
			"created_at":        fmtTime(s.CreatedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) opSuggestionDismiss(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := m.store.DismissSuggestion(ctx, in.ID, defaultSuggestionCooldown, m.clock.Now().UTC()); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{
			"id":     in.ID,
			"status": "dismissed",
		})
	})
}
