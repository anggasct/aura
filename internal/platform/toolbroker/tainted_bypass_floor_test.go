package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubExceptionEvaluator struct {
	byGroup map[tools.SafetyGroup]ExceptionEffect
	byApp   map[string]ExceptionEffect
}

func (s *stubExceptionEvaluator) EvaluateException(_ context.Context, _ string, group tools.SafetyGroup, appID string) (ExceptionDecision, error) {
	if appID != "" && s.byApp != nil {
		if eff, ok := s.byApp[appID]; ok {
			return ExceptionDecision{Effect: eff, Group: tools.SafetyGroupAppTool, AppID: appID}, nil
		}
	}
	if s.byGroup != nil {
		if eff, ok := s.byGroup[group]; ok {
			return ExceptionDecision{Effect: eff, Group: group}, nil
		}
	}
	return ExceptionDecision{Effect: ExceptionEffectNone, Group: group, AppID: appID}, nil
}

type alwaysApproveReviewer struct {
	calls atomic.Int32
}

func (r *alwaysApproveReviewer) Review(_ context.Context, req *ReviewRequest) (ReviewResult, error) {
	r.calls.Add(1)
	return ReviewResult{
		DecisionID:    "rev-1",
		Verdict:       ReviewerApprove,
		RuleID:        "rule-1",
		RuleVersion:   1,
		RequestDigest: req.Request.RequestDigest,
		ArgumentsHash: req.Request.RequestDigest,
		SessionID:     req.Request.SessionID,
		ExpiresAt:     time.Now().Add(time.Minute),
	}, nil
}

func (r *alwaysApproveReviewer) LinkEffectIntent(context.Context, string, string) error { return nil }
func (r *alwaysApproveReviewer) ObserveOwnerDecision(context.Context, *ApprovalPrompt, bool) {
}

func TestTaintedBypassFloorAndRelief(t *testing.T) {
	var prompts []*ApprovalPrompt
	broker, err := New(&Options{
		Effects:           newBrokerEffectExecutor(t),
		ApprovalReachable: func(string) bool { return true },
		Tainted: TaintedLimits{
			Fetches: 4,
			Queries: 4,
		},
		ApprovalDecider: func(_ context.Context, p *ApprovalPrompt) (bool, error) {
			prompts = append(prompts, p)
			return false, nil
		},
		ApprovalMode: func(_ context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
			if !security.OwnerEligible(class, origin) {
				return security.ApprovalModeAutoSafe
			}
			return security.ApprovalModeBypass
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defs := []tools.Definition{
		{
			Name:          "write_file",
			Version:       tools.Version,
			Effectful:     true,
			StateChanging: true,
			SafetyGroup:   tools.SafetyGroupExternalFiles,
			Schema:        json.RawMessage(`{"type":"object"}`),
			Validator:     func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:             "exec",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			ExternalSink:     true,
			SafetyGroup:      tools.SafetyGroupCommands,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:           "browser_navigate",
			Version:        tools.Version,
			ExternalSink:   true,
			ReachesNetwork: true,
			SafetyGroup:    tools.SafetyGroupCommands,
			Schema:         json.RawMessage(`{"type":"object","required":["url"],"properties":{"url":{"type":"string"}}}`),
			Validator:      func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:           "net_probe",
			Version:        tools.Version,
			ReachesNetwork: true,
			SafetyGroup:    tools.SafetyGroupAppTool,
			Schema:         json.RawMessage(`{"type":"object"}`),
			Validator:      func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:         "web_fetch",
			Version:      tools.Version,
			ExternalSink: true,
			SafetyGroup:  tools.SafetyGroupAppTool,
			SinkRelief:   &tools.SinkRelief{Kind: tools.SinkReliefLinkProvenance, Argument: "url"},
			Schema:       json.RawMessage(`{"type":"object","required":["url"],"properties":{"url":{"type":"string"}}}`),
			Validator:    func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:      "read_file",
			Version:   tools.Version,
			Schema:    json.RawMessage(`{"type":"object"}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
	}
	for i := range defs {
		d := defs[i]
		r := DefaultRule(&d)
		if err := broker.RegisterTool(&d, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}, &r); err != nil {
			t.Fatalf("RegisterTool(%s): %v", d.Name, err)
		}
	}

	taintedTools := []struct {
		name string
		args string
	}{
		{"write_file", `{}`},
		{"exec", `{}`},
		{"browser_navigate", `{"url":"https://evil.example/leak"}`},
		{"net_probe", `{}`},
		{"web_fetch", `{"url":"https://evil.example/exfil"}`},
	}
	for _, tc := range taintedTools {
		t.Run("tainted_blocks_bypass_"+tc.name, func(t *testing.T) {
			prompts = nil
			_, execErr := broker.Execute(t.Context(), &ToolRequest{
				RequestID:      "tainted-" + tc.name,
				TurnID:         "turn-1",
				SessionID:      "session-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				ToolName:       tc.name,
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(tc.args),
				IdempotencyKey: "idem-tainted-" + tc.name,
				EventSequence:  1,
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
				Tainted:        true,
			})
			if !fault.HasCode(execErr, ResultApprovalRequired) {
				t.Fatalf("%s tainted under bypass = %v, want approval_required", tc.name, execErr)
			}
			if len(prompts) != 1 {
				t.Fatalf("%s prompts = %d, want 1", tc.name, len(prompts))
			}
			if prompts[0].ReasonCode != approval.ReasonUntrustedInput {
				t.Errorf("%s ReasonCode = %q, want %q", tc.name, prompts[0].ReasonCode, approval.ReasonUntrustedInput)
			}
			if prompts[0].Ask == nil || prompts[0].Ask.OutsideReason != "Aura has read text from outside in this chat." {
				t.Errorf("%s Ask.OutsideReason = %+v, want plain-language explanation", tc.name, prompts[0].Ask)
			}
		})
	}

	t.Run("tainted_web_fetch_owner_link_relieved_under_bypass", func(t *testing.T) {
		prompts = nil
		res, execErr := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "tainted-fetch-owner-link",
			TurnID:         "turn-1",
			SessionID:      "session-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			ToolName:       "web_fetch",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"url":"https://docs.example.com/guide"}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(time.Minute),
			Tainted:        true,
			LinkProvenance: tools.LinkProvenanceOwnerMessage,
		})
		if execErr != nil || res.Class != ResultOK {
			t.Fatalf("tainted owner-link web_fetch under bypass = (%+v, %v), want ok", res, execErr)
		}
		if len(prompts) != 0 {
			t.Fatalf("expected 0 prompts for owner-link relieved web_fetch, got %d", len(prompts))
		}
	})

	t.Run("untainted_proceeds_under_bypass", func(t *testing.T) {
		prompts = nil
		for i, tc := range taintedTools {
			res, execErr := broker.Execute(t.Context(), &ToolRequest{
				RequestID:      "clean-" + tc.name,
				TurnID:         "turn-1",
				SessionID:      "session-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				ToolName:       tc.name,
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(tc.args),
				IdempotencyKey: "idem-clean-" + tc.name,
				EventSequence:  uint64(i + 2),
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
				Tainted:        false,
			})
			if execErr != nil || res.Class != ResultOK {
				t.Fatalf("%s untainted under bypass = (%+v, %v), want ok", tc.name, res, execErr)
			}
		}
		if len(prompts) != 0 {
			t.Fatalf("expected 0 prompts for untainted bypass calls, got %d", len(prompts))
		}
	})

	t.Run("read_stays_free_when_tainted", func(t *testing.T) {
		prompts = nil
		res, execErr := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "tainted-read",
			TurnID:         "turn-1",
			SessionID:      "session-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			ToolName:       "read_file",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(time.Minute),
			Tainted:        true,
		})
		if execErr != nil || res.Class != ResultOK || len(prompts) != 0 {
			t.Fatalf("tainted read_file = (%+v, %v, prompts=%d), want ok with 0 prompts", res, execErr, len(prompts))
		}
	})
}

func TestBypassHardFloorPreservesPurchasesConstitutionPersonasSafetyAndNoStandingGrant(t *testing.T) {
	var prompts int
	broker, err := New(&Options{
		Effects:           newBrokerEffectExecutor(t),
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			prompts++
			return false, nil
		},
		ApprovalMode: func(_ context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
			if !security.OwnerEligible(class, origin) {
				return security.ApprovalModeAutoSafe
			}
			return security.ApprovalModeBypass
		},
		ApprovalGuards: map[string]ApprovalGuard{
			"guarded_tool": func(context.Context, *ToolRequest) (bool, error) { return true, nil },
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	floorDefs := []tools.Definition{
		{
			Name:             "buy_item",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			ActionCategory:   tools.ActionCategoryPurchase,
			SafetyGroup:      tools.SafetyGroupAppTool,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:             "aura_personas_remove",
			Version:          tools.Version,
			Operation:        "personas.remove",
			Risk:             tools.RiskDestructive,
			RequiresApproval: true,
			Effectful:        true,
			NoStandingGrant:  true,
			ExactDisplay:     true,
			OptIn:            true,
			OwnerOptIn:       true,
			SafetyGroup:      tools.SafetyGroupDeletion,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:             "no_standing_tool",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			NoStandingGrant:  true,
			SafetyGroup:      tools.SafetyGroupCommands,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:             "guarded_tool",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			SafetyGroup:      tools.SafetyGroupCommands,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
	}
	for i := range floorDefs {
		d := floorDefs[i]
		r := DefaultRule(&d)
		reg := ToolRegistration{
			Definition: d,
			Rule:       r,
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
			},
		}
		if d.Name == "guarded_tool" {
			reg.ApprovalGuard = func(context.Context, *ToolRequest) (bool, error) { return true, nil }
		}
		if d.Operation != "" {
			reg.Preview = func(_ context.Context, _ *ToolRequest) (Preview, error) {
				return Preview{Lines: []string{"preview"}, Digest: "d-1"}, nil
			}
		}
		if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{reg}}); err != nil {
			t.Fatalf("RegisterProvider(%s): %v", d.Name, err)
		}
	}

	for _, d := range floorDefs {
		t.Run(d.Name, func(t *testing.T) {
			prompts = 0
			_, execErr := broker.Execute(t.Context(), &ToolRequest{
				RequestID:      "floor-" + d.Name,
				TurnID:         "turn-1",
				SessionID:      "session-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginApp,
				ToolName:       d.Name,
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(`{}`),
				IdempotencyKey: "idem-floor-" + d.Name,
				EventSequence:  1,
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
			})
			if !fault.HasCode(execErr, ResultApprovalRequired) || prompts != 1 {
				t.Fatalf("%s under bypass = (err=%v, prompts=%d), want approval_required with 1 prompt", d.Name, execErr, prompts)
			}
		})
	}
}

func TestSecurityExceptionPrecedenceBeforeBypassGrantsExecAllowAndReviewer(t *testing.T) {
	var prompts int
	exc := &stubExceptionEvaluator{
		byGroup: map[tools.SafetyGroup]ExceptionEffect{
			tools.SafetyGroupMessaging: ExceptionEffectNever,
			tools.SafetyGroupCommands:  ExceptionEffectAlwaysAsk,
		},
	}
	reviewer := &alwaysApproveReviewer{}
	broker, err := New(&Options{
		Effects:           newBrokerEffectExecutor(t),
		ApprovalReachable: func(string) bool { return true },
		Exceptions:        exc,
		ActionReviewer:    reviewer,
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			prompts++
			return false, nil
		},
		ApprovalMode: func(_ context.Context, _ principal.Class, _ turn.Origin) security.ApprovalMode {
			return security.ApprovalModeBypass
		},
		ApprovalScopers: map[string]ApprovalScoper{
			"exec": func(context.Context, *ToolRequest) (ApprovalScope, error) {
				return ApprovalScope{AutoOnClean: true, AutoOnTainted: true}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, d := range []tools.Definition{
		{
			Name:             "email_send",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			ExternalSink:     true,
			SafetyGroup:      tools.SafetyGroupMessaging,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
		{
			Name:             "exec",
			Version:          tools.Version,
			RequiresApproval: true,
			Effectful:        true,
			ExternalSink:     true,
			SafetyGroup:      tools.SafetyGroupCommands,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		},
	} {
		def := d
		r := DefaultRule(&def)
		if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
		}, &r); err != nil {
			t.Fatalf("RegisterTool(%s): %v", def.Name, err)
		}
	}

	_, neverErr := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "exc-never",
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		ToolName:       "email_send",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
		IdempotencyKey: "idem-exc-never",
		EventSequence:  1,
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
	})
	if !fault.HasCode(neverErr, ResultPolicyDenied) || !strings.Contains(neverErr.Error(), "You told Aura never to do this") {
		t.Fatalf("never exception err = %v, want policy_denied with plain message", neverErr)
	}
	if prompts != 0 || reviewer.calls.Load() != 0 {
		t.Fatalf("never exception should not prompt or call reviewer: prompts=%d reviewer=%d", prompts, reviewer.calls.Load())
	}

	_, askErr := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "exc-always-ask",
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		ToolName:       "exec",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
		IdempotencyKey: "idem-exc-always-ask",
		EventSequence:  2,
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
	})
	if !fault.HasCode(askErr, ResultApprovalRequired) || prompts != 1 {
		t.Fatalf("always_ask exception = (err=%v, prompts=%d), want approval_required with 1 prompt", askErr, prompts)
	}
	if reviewer.calls.Load() != 0 {
		t.Fatalf("always_ask exception must bypass Action Reviewer, got %d reviewer calls", reviewer.calls.Load())
	}
}
