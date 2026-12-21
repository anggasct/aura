package toolbroker

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type mapScopeResolver struct {
	overrides map[string]security.ScopedOverrides
}

func (m *mapScopeResolver) LoadScopeOverrides(_ context.Context, scope security.Scope) (security.ScopedOverrides, error) {
	if ov, ok := m.overrides[scope.SessionID]; ok {
		return ov, nil
	}
	return security.ScopedOverrides{}, nil
}

func TestBrokerScopedSecurityIsolatesConcurrentSessions(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	exp := now.Add(15 * time.Minute)
	resolver := &mapScopeResolver{
		overrides: map[string]security.ScopedOverrides{
			"sess-admin": {
				SessionApprovalMode:     security.ApprovalModeBypass,
				SessionSandboxMode:      security.SandboxModeNone,
				SessionSandboxExpiresAt: &exp,
			},
			"sess-safe": {
				SessionApprovalMode: security.ApprovalModeStrict,
				SessionSandboxMode:  security.SandboxModeEnforce,
			},
		},
	}
	policy, err := security.NewPolicyWithScope(security.Default(), nil, resolver, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewPolicyWithScope: %v", err)
	}

	var deciderCalls atomic.Int32
	var observedUnconfined atomic.Bool
	broker, err := New(&Options{
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			deciderCalls.Add(1)
			return false, nil
		},
		ApprovalMode: policy.ApprovalModeFor,
		Unconfined:   policy.UnconfinedFor,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := tools.Definition{
		Name:             "scoped_tool",
		Version:          tools.Version,
		RequiresApproval: true,
		StateChanging:    true,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
		Definition: def,
		Rule:       DefaultRule(&def),
		Adapter: func(ctx context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			observedUnconfined.Store(policy.UnconfinedFor(ctx, req.PrincipalClass, req.Origin))
			return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	if _, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-admin-1",
		ToolName:       "scoped_tool",
		ToolVersion:    tools.Version,
		SessionID:      "sess-admin",
		TurnID:         "turn-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("sess-admin Execute: %v", err)
	}
	if !observedUnconfined.Load() {
		t.Fatal("expected sess-admin adapter to observe unconfined=true")
	}
	if deciderCalls.Load() != 0 {
		t.Fatalf("sess-admin deciderCalls = %d, want 0", deciderCalls.Load())
	}

	observedUnconfined.Store(true)
	if _, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-safe-1",
		ToolName:       "scoped_tool",
		ToolVersion:    tools.Version,
		SessionID:      "sess-safe",
		TurnID:         "turn-2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected sess-safe to require approval (denied by decider)")
	}
	if deciderCalls.Load() != 1 {
		t.Fatalf("sess-safe deciderCalls = %d, want 1", deciderCalls.Load())
	}

	if _, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-sched-1",
		ToolName:       "scoped_tool",
		ToolVersion:    tools.Version,
		SessionID:      "sess-admin",
		TurnID:         "turn-3",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected scheduled origin to never bypass even on sess-admin")
	}
}

type stubDynamicProjectResolver struct {
	target *turn.ExecutionTarget
}

func (r *stubDynamicProjectResolver) ResolveProject(_ context.Context, _ *ToolRequest) (*turn.ExecutionTarget, bool, error) {
	return r.target.Clone(), true, nil
}

type projectMapScopeResolver struct {
	byProject map[string]security.ScopedOverrides
}

func (r *projectMapScopeResolver) LoadScopeOverrides(_ context.Context, scope security.Scope) (security.ScopedOverrides, error) {
	if ov, ok := r.byProject[scope.ProjectID]; ok {
		return ov, nil
	}
	return security.ScopedOverrides{}, nil
}

func TestBrokerDynamicProjectResolutionTightensGlobalBypassAndUnconfined(t *testing.T) {
	globalCfg := security.Config{
		ApprovalMode: security.ApprovalModeBypass,
		SandboxMode:  security.SandboxModeNone,
	}
	scopeResolver := &projectMapScopeResolver{
		byProject: map[string]security.ScopedOverrides{
			"proj-locked": {
				ProjectApprovalMode: security.ApprovalModeStrict,
				ProjectSandboxMode:  security.SandboxModeEnforce,
			},
		},
	}
	policy, err := security.NewPolicyWithScope(globalCfg, nil, scopeResolver, nil)
	if err != nil {
		t.Fatalf("NewPolicyWithScope: %v", err)
	}

	var deciderCalls atomic.Int32
	var observedUnconfined atomic.Bool
	broker, err := New(&Options{
		ApprovalDecider: func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			deciderCalls.Add(1)
			return true, nil
		},
		ApprovalMode: policy.ApprovalModeFor,
		Unconfined:   policy.UnconfinedFor,
		ProjectResolver: &stubDynamicProjectResolver{
			target: &turn.ExecutionTarget{
				ProjectID: "proj-locked",
				Mode:      turn.ExecutionTargetModeStation,
				Folders: []turn.ResolvedProjectFolder{{
					ID:        "fld-1",
					Alias:     "main",
					Location:  "station",
					RootPath:  t.TempDir(),
					IsPrimary: true,
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := tools.Definition{
		Name:             "write_file",
		Version:          tools.Version,
		StateChanging:    true,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
		Definition: def,
		Rule:       DefaultRule(&def),
		Adapter: func(ctx context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			observedUnconfined.Store(policy.UnconfinedFor(ctx, req.PrincipalClass, req.Origin))
			return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	observedUnconfined.Store(true)
	if _, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-dyn-1",
		ToolName:       "write_file",
		ToolVersion:    tools.Version,
		SessionID:      "sess-dyn",
		TurnID:         "turn-dyn",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"path":"notes.txt"}`),
	}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if deciderCalls.Load() != 1 {
		t.Fatalf("deciderCalls = %d, want 1 (project strict must override global bypass)", deciderCalls.Load())
	}
	if observedUnconfined.Load() {
		t.Fatal("observedUnconfined = true, want false (project enforce must override global none)")
	}
}
