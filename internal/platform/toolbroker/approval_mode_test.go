package toolbroker

import (
	"context"
	"encoding/json"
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

type staticProvider struct {
	regs []ToolRegistration
}

func (p staticProvider) Tools() []ToolRegistration { return p.regs }

func TestBrokerApprovalModeBypassOwnerOnlyAndKeepsHardGuards(t *testing.T) {
	var deciderCalls atomic.Int32
	var lastObs Observation
	var previewDigestSeen string
	mode := security.ApprovalModeBypass

	broker, err := New(&Options{
		Secrets: []string{"super-secret-token-xyz"},
		Observer: func(_ context.Context, obs Observation) {
			lastObs = obs
		},
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			deciderCalls.Add(1)
			return false, nil
		},
		ApprovalMode: func(_ context.Context, class principal.Class, origin turn.Origin) security.ApprovalMode {
			if !security.OwnerEligible(class, origin) {
				return security.ApprovalModeAutoSafe
			}
			return mode
		},
		ApprovalGuards: map[string]ApprovalGuard{
			"gated_tool": func(context.Context, *ToolRequest) (bool, error) {
				return true, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	gatedDef := tools.Definition{
		Name:             "gated_tool",
		Version:          tools.Version,
		RequiresApproval: true,
		ExactDisplay:     true,
		ExternalSink:     true,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
		Definition: gatedDef,
		Rule:       DefaultRule(&gatedDef),
		Adapter: func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			previewDigestSeen = req.PreviewDigest
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
		Preview: func(_ context.Context, _ *ToolRequest) (Preview, error) {
			return Preview{Lines: []string{"preview-line"}, Digest: "digest-123"}, nil
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	req := &ToolRequest{
		RequestID:      "req-bypass-1",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		ToolName:       "gated_tool",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"cmd":"echo hi"}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
		Tainted:        true,
		Unattended:     true,
	}
	res, err := broker.Execute(t.Context(), req)
	if err != nil {
		t.Fatalf("Execute(bypass owner): %v", err)
	}
	if res.Class != ResultOK {
		t.Fatalf("res.Class = %q, want ok", res.Class)
	}
	if deciderCalls.Load() != 0 {
		t.Fatalf("deciderCalls = %d, want 0 in bypass mode", deciderCalls.Load())
	}
	if lastObs.Approval != ApprovalBypass {
		t.Fatalf("Observation.Approval = %q, want %q", lastObs.Approval, ApprovalBypass)
	}
	if previewDigestSeen != "digest-123" {
		t.Fatalf("previewDigestSeen = %q, want digest-123", previewDigestSeen)
	}

	secretReq := *req
	secretReq.RequestID = "req-bypass-secret"
	secretReq.Arguments = json.RawMessage(`{"cmd":"super-secret-token-xyz"}`)
	if _, err := broker.Execute(t.Context(), &secretReq); !fault.HasCode(err, ResultPolicyDenied) {
		t.Fatalf("Execute(secret arg in bypass) = %v, want %s", err, ResultPolicyDenied)
	}

	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"public principal", principal.ClassPublic, turn.Origin("discord:main")},
		{"owner webhook", principal.ClassOwner, turn.OriginWebhook},
	} {
		t.Run("no bypass for "+tc.name, func(t *testing.T) {
			nonOwner := *req
			nonOwner.RequestID = "req-" + tc.name
			nonOwner.PrincipalClass = tc.class
			nonOwner.Origin = tc.origin
			nonOwner.Unattended = false
			if _, err := broker.Execute(t.Context(), &nonOwner); err == nil {
				t.Fatalf("Execute(%s) succeeded, want approval refusal", tc.name)
			}
		})
	}
}

type allowAllAccess struct{}

func (allowAllAccess) ToolCeiling(string, principal.Class) ([]string, bool) {
	return []string{"gated_tool"}, true
}

func (allowAllAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func TestBrokerApprovalModeBypassDefenseInDepthRejectsNonOwnerCallback(t *testing.T) {
	var deciderCalls atomic.Int32
	broker, err := New(&Options{
		Access: allowAllAccess{},
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			deciderCalls.Add(1)
			return false, nil
		},
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return security.ApprovalModeBypass
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := &tools.Definition{
		Name:             "gated_tool",
		Version:          tools.Version,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(def)
	if err := broker.RegisterTool(def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	for _, tc := range []struct {
		name  string
		class principal.Class
	}{
		{"trusted", principal.ClassTrusted},
		{"empty class", ""},
		{"unknown class", principal.Class("guest")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := deciderCalls.Load()
			_, err = broker.Execute(t.Context(), &ToolRequest{
				RequestID:      "req-" + tc.name,
				TurnID:         "turn-1",
				SessionID:      "sess-1",
				PrincipalID:    "non-owner",
				PrincipalClass: tc.class,
				Origin:         turn.OriginTerminal,
				ToolName:       "gated_tool",
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(`{}`),
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
			})
			if !fault.HasCode(err, ResultApprovalRequired) {
				t.Fatalf("Execute(%s) = %v, want approval_required", tc.name, err)
			}
			if deciderCalls.Load() != before+1 {
				t.Fatalf("deciderCalls delta = %d, want 1", deciderCalls.Load()-before)
			}
		})
	}

	capDef := &tools.Definition{
		Name:                 "cap_tool",
		Version:              tools.Version,
		RequiresApproval:     true,
		RequiredCapabilities: []string{"missing-cap"},
		Schema:               json.RawMessage(`{"type":"object"}`),
		Validator:            func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	capRule := DefaultRule(capDef)
	if err := broker.RegisterTool(capDef, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
	}, &capRule); err != nil {
		t.Fatalf("RegisterTool(cap_tool): %v", err)
	}
	if _, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-missing-cap",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		ToolName:       "cap_tool",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
	}); !fault.HasCode(err, ResultCapabilityUnavailable) {
		t.Fatalf("Execute(missing cap in bypass) = %v, want capability_unavailable", err)
	}
}

func TestBrokerApprovalModeStrictEscalatesEffectfulAndDisablesScoper(t *testing.T) {
	var deciderCalls atomic.Int32
	broker, err := New(&Options{
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			deciderCalls.Add(1)
			return true, nil
		},
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return security.ApprovalModeStrict
		},
		ApprovalScopers: map[string]ApprovalScoper{
			"sink_tool": func(context.Context, *ToolRequest) (ApprovalScope, error) {
				return ApprovalScope{AutoOnClean: true, AutoOnTainted: true}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := &tools.Definition{
		Name:         "sink_tool",
		Version:      tools.Version,
		ExternalSink: true,
		Schema:       json.RawMessage(`{"type":"object"}`),
		Validator:    func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(def)
	if err := broker.RegisterTool(def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	res, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-strict-1",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		ToolName:       "sink_tool",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Execute(strict): %v", err)
	}
	if res.Class != ResultOK {
		t.Fatalf("res.Class = %q, want ok", res.Class)
	}
	if deciderCalls.Load() != 1 {
		t.Fatalf("deciderCalls = %d, want 1 in strict mode", deciderCalls.Load())
	}
}

func TestBrokerApprovalModeBypassOverridesPreGateRequireOwnerWhileKeepingHardGuards(t *testing.T) {
	t.Run("bypass_overrides_pregate_require_owner_on_tainted_external_sink", func(t *testing.T) {
		var deciderCalls atomic.Int32
		var lastObs Observation
		preGate := &stubPreGate{
			decision: PreGateDecision{
				Outcome:       PreGateRequireOwner,
				MaxTrustLevel: TrustLevelL0,
				ReasonCode:    "immutable_biometric_lock",
			},
		}
		broker, err := New(&Options{
			PolicyPreGate: preGate,
			Observer: func(_ context.Context, obs Observation) {
				lastObs = obs
			},
			ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				deciderCalls.Add(1)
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
		def := &tools.Definition{
			Name:             "exec",
			Version:          tools.Version,
			RequiresApproval: true,
			ExternalSink:     true,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		rule := DefaultRule(def)
		if err := broker.RegisterTool(def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}

		res, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-bypass-tainted-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.Origin("app:owner"),
			ToolName:       "exec",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"cmd":"ls"}`),
			Trust:          approval.TrustOwnerInput,
			Tainted:        true,
			Deadline:       time.Now().Add(time.Minute),
		})
		if err != nil {
			t.Fatalf("Execute(bypass + preGate require_owner): %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("res.Class = %q, want ok", res.Class)
		}
		if deciderCalls.Load() != 0 {
			t.Fatalf("deciderCalls = %d, want 0 in bypass mode", deciderCalls.Load())
		}
		if lastObs.Approval != ApprovalBypass {
			t.Fatalf("Observation.Approval = %q, want %q", lastObs.Approval, ApprovalBypass)
		}
	})

	t.Run("bypass_still_respects_pregate_deny", func(t *testing.T) {
		preGate := &stubPreGate{
			decision: PreGateDecision{
				Outcome:    PreGateDeny,
				ReasonCode: "constitution_halted",
				Reason:     "owner constitution halt active",
			},
		}
		broker, err := New(&Options{
			PolicyPreGate: preGate,
			ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
				return security.ApprovalModeBypass
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		def := &tools.Definition{
			Name:             "exec",
			Version:          tools.Version,
			RequiresApproval: true,
			ExternalSink:     true,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		rule := DefaultRule(def)
		if err := broker.RegisterTool(def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}

		_, err = broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-bypass-deny-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       "exec",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"cmd":"ls"}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(time.Minute),
		})
		if !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("Execute(bypass + preGate deny) err = %v, want %s", err, ResultPolicyDenied)
		}
	})

	t.Run("bypass_does_not_skip_constitution_mutations", func(t *testing.T) {
		var adapterCalls atomic.Int32
		var deciderCalls atomic.Int32
		broker, err := New(&Options{
			Effects: newBrokerEffectExecutor(t),
			ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				deciderCalls.Add(1)
				return false, nil
			},
			ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
				return security.ApprovalModeBypass
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		def := &tools.Definition{
			Name:             "constitution_set",
			Operation:        "constitution.set",
			Version:          tools.Version,
			Risk:             tools.RiskTrustGrant,
			Effectful:        true,
			RequiresApproval: true,
			NoStandingGrant:  true,
			ExactDisplay:     true,
			OptIn:            true,
			OwnerOptIn:       true,
			Schema:           json.RawMessage(`{"type":"object"}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		rule := DefaultRule(def)
		if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
			Definition: *def,
			Rule:       rule,
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				adapterCalls.Add(1)
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			Preview: func(context.Context, *ToolRequest) (Preview, error) {
				return Preview{Lines: []string{"constitution preview"}, Digest: "const-digest-1"}, nil
			},
		}}}); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}

		_, err = broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-bypass-const-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			IdempotencyKey: "idem-const-1",
			EventSequence:  1,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       "constitution_set",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{}`),
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(time.Minute),
		})
		if !fault.HasCode(err, ResultOwnerTurnRequired) && deciderCalls.Load() != 1 {
			t.Fatalf("Execute(constitution.set in bypass) err=%v deciderCalls=%d, want owner approval gate", err, deciderCalls.Load())
		}
		if adapterCalls.Load() != 0 {
			t.Fatalf("adapterCalls = %d, want 0 for constitution mutation in bypass mode", adapterCalls.Load())
		}
	})
}
