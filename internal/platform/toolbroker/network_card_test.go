package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestTheApprovalCardReportsNetworkAccessFromWhatTheOperationDeclares(t *testing.T) {
	cases := []struct {
		name       string
		definition tools.Definition
		allowed    bool
		want       bool
	}{
		{name: "an operation that reaches the network", definition: tools.Definition{Operation: "kb.add", ReachesNetwork: true}, want: true},
		{name: "an operation that stays on the host", definition: tools.Definition{Operation: "cron.add"}},
		{name: "an operation that is a sink without reaching the network", definition: tools.Definition{Operation: "cron.add", ExternalSink: true}},
		{name: "a legacy sink", definition: tools.Definition{ExternalSink: true}},
		{name: "a built-in tool that reaches the network", definition: tools.Definition{ExternalSink: true, ReachesNetwork: true}, want: true},
		{name: "a sandbox constraint", definition: tools.Definition{Operation: "kb.add"}, allowed: true, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			broker := newFixtureBroker(t, &Options{})
			tc.definition.Name, tc.definition.Version, tc.definition.Risk = "aura_probe", tools.Version, tools.RiskChange
			call := &authorization{
				canonical:  &ToolRequest{ToolName: "aura_probe", ToolVersion: tools.Version, Arguments: json.RawMessage(`{}`)},
				definition: &tc.definition,
				decision:   approval.PolicyDecision{Constraints: approval.Constraints{AllowNetwork: tc.allowed}},
			}

			prompt, err := broker.buildApprovalPrompt(call)

			if err != nil {
				t.Fatalf("buildApprovalPrompt: %v", err)
			}
			if prompt.Network != tc.want {
				t.Errorf("Network = %v, want %v", prompt.Network, tc.want)
			}
		})
	}
}

func TestBuiltinPreviewer(t *testing.T) {
	validator := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	schema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"target":{"type":"string"}},"additionalProperties":false}`)

	t.Run("rejects previewer without exact display", func(t *testing.T) {
		broker := newFixtureBroker(t, &Options{})
		def := tools.Definition{
			Name:             "builtin_no_exact",
			Version:          tools.Version,
			Schema:           schema,
			RequiresApproval: true,
			ExactDisplay:     false,
			Validator:        validator,
		}
		err := broker.RegisterProvider(stubOperations{{
			Definition: def,
			Adapter:    unusedAdapter,
			Rule:       DefaultRule(&def),
			Preview:    defaultPreview,
		}})
		if !fault.HasCode(err, ResultInvalidArgument) {
			t.Fatalf("RegisterProvider = %v, want %s", err, ResultInvalidArgument)
		}
	})

	t.Run("renders preview lines and binds preview digest for approved built-in tool", func(t *testing.T) {
		executor := newBrokerEffectExecutor(t)
		var capturedPrompt ApprovalPrompt
		var capturedDigest string
		broker := newFixtureBroker(t, &Options{
			Effects: executor,
			ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
				capturedPrompt = *prompt
				return true, nil
			},
		})
		def := tools.Definition{
			Name:             "git_push_probe",
			Version:          tools.Version,
			Schema:           schema,
			RequiresApproval: true,
			Effectful:        true,
			StateChanging:    true,
			ExternalSink:     true,
			ReachesNetwork:   true,
			NoStandingGrant:  true,
			ExactDisplay:     true,
			Display:          []string{"target"},
			Validator:        validator,
		}
		err := broker.RegisterProvider(stubOperations{{
			Definition: def,
			Rule:       DefaultRule(&def),
			Preview: func(_ context.Context, _ *ToolRequest) (Preview, error) {
				return Preview{
					Lines:  []string{"remote: origin", "branch: main"},
					Digest: "digest-abc123",
				}, nil
			},
			Adapter: func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				capturedDigest = req.PreviewDigest
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"pushed":true}`)}, nil
			},
		}})
		if err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}

		res, err := broker.Execute(t.Context(), &ToolRequest{
			ToolName:       "git_push_probe",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"target":"main"}`),
			SessionID:      "session-1",
			TurnID:         "turn-1",
			RequestID:      "req-1",
			EventSequence:  1,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Trust:          approval.TrustOwnerInput,
			Origin:         turn.OriginTerminal,
			IdempotencyKey: "idem-1",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("Class = %s, want ok", res.Class)
		}
		if !capturedPrompt.Network {
			t.Error("ApprovalPrompt.Network = false, want true")
		}
		if capturedPrompt.PreviewDigest != "digest-abc123" {
			t.Errorf("ApprovalPrompt.PreviewDigest = %q, want digest-abc123", capturedPrompt.PreviewDigest)
		}
		if !strings.Contains(capturedPrompt.Arguments, "remote: origin") || !strings.Contains(capturedPrompt.Arguments, "branch: main") {
			t.Errorf("ApprovalPrompt.Arguments missing preview lines: %q", capturedPrompt.Arguments)
		}
		if capturedDigest != "digest-abc123" {
			t.Errorf("adapter PreviewDigest = %q, want digest-abc123", capturedDigest)
		}
	})

	t.Run("empty preview completes without approval prompt or adapter", func(t *testing.T) {
		executor := newBrokerEffectExecutor(t)
		approverCalled := false
		adapterCalled := false
		broker := newFixtureBroker(t, &Options{
			Effects: executor,
			ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				approverCalled = true
				return true, nil
			},
		})
		def := tools.Definition{
			Name:             "git_commit_probe",
			Version:          tools.Version,
			Schema:           schema,
			RequiresApproval: true,
			Effectful:        true,
			StateChanging:    true,
			ExactDisplay:     true,
			Display:          []string{"target"},
			Validator:        validator,
		}
		err := broker.RegisterProvider(stubOperations{{
			Definition: def,
			Rule:       DefaultRule(&def),
			Preview: func(_ context.Context, _ *ToolRequest) (Preview, error) {
				return Preview{Empty: true, WorkspaceTainted: true}, nil
			},
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				adapterCalled = true
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
			},
		}})
		if err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		res, err := broker.Execute(t.Context(), &ToolRequest{
			ToolName:       "git_commit_probe",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"target":"x"}`),
			SessionID:      "session-1",
			TurnID:         "turn-2",
			RequestID:      "req-2",
			EventSequence:  1,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Trust:          approval.TrustOwnerInput,
			Origin:         turn.OriginTerminal,
			IdempotencyKey: "idem-2",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("Class = %s, want ok", res.Class)
		}
		if !res.WorkspaceTainted || !res.Untrusted {
			t.Errorf("empty preview dropped WorkspaceTainted/Untrusted: %+v", res)
		}
		if approverCalled {
			t.Error("approver was called for an empty preview")
		}
		if adapterCalled {
			t.Error("adapter was called for an empty preview")
		}
	})

	t.Run("unattended tainted call refuses without invoking built-in previewer", func(t *testing.T) {
		executor := newBrokerEffectExecutor(t)
		previewCalled := false
		broker := newFixtureBroker(t, &Options{Effects: executor})
		def := tools.Definition{
			Name:             "git_push_tainted_probe",
			Version:          tools.Version,
			Schema:           schema,
			RequiresApproval: true,
			Effectful:        true,
			StateChanging:    true,
			ExternalSink:     true,
			ReachesNetwork:   true,
			NoStandingGrant:  true,
			ExactDisplay:     true,
			Display:          []string{"target"},
			Validator:        validator,
		}
		err := broker.RegisterProvider(stubOperations{{
			Definition: def,
			Rule:       DefaultRule(&def),
			Preview: func(_ context.Context, _ *ToolRequest) (Preview, error) {
				previewCalled = true
				return Preview{Lines: []string{"should not run"}, Digest: "d"}, nil
			},
			Adapter: unusedAdapter,
		}})
		if err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		_, err = broker.Execute(t.Context(), &ToolRequest{
			ToolName:       "git_push_tainted_probe",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"target":"main"}`),
			SessionID:      "session-1",
			TurnID:         "turn-3",
			RequestID:      "req-3",
			EventSequence:  1,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Trust:          approval.TrustOwnerInput,
			Origin:         turn.OriginSchedule,
			Unattended:     true,
			Tainted:        true,
			TaintSource:    "web_fetch",
			IdempotencyKey: "idem-3",
		})
		if !fault.HasCode(err, ResultUntrustedInputNoApprover) {
			t.Fatalf("Execute = %v, want %s", err, ResultUntrustedInputNoApprover)
		}
		if previewCalled {
			t.Error("previewer was invoked for an unattended tainted call")
		}
	})
}
