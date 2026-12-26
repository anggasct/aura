package securityops

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCatalogIsOwnerOnlyAndGeneratesNoAgentTools(t *testing.T) {
	cat := Catalog()
	if err := operation.ValidateCatalogs([]operation.Catalog{cat}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	if len(cat.Descriptors) != 4 {
		t.Fatalf("len(Descriptors) = %d, want 4", len(cat.Descriptors))
	}
	for i := range cat.Descriptors {
		d := &cat.Descriptors[i]
		if d.Exposure != operation.ExposureOwner {
			t.Errorf("%s exposure = %q, want owner", d.ID, d.Exposure)
		}
		if d.GeneratesTool() {
			t.Errorf("%s must never generate an agent tool", d.ID)
		}
	}
}

func TestOperationsRoundTripPersistsAndUpdatesPolicy(t *testing.T) {
	db := operationtest.OpenDatabase(t, security.Schema())
	fixedNow := time.Date(2026, 12, 3, 18, 30, 0, 0, time.UTC)
	policy, err := security.NewPolicy(security.Default(), security.NewStore(db, func() time.Time { return fixedNow }), func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}
	ops := NewOperations(policy)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	reg := rig.Registry

	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	decodeStatus := func(raw json.RawMessage) security.Status {
		t.Helper()
		var st security.Status
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatalf("unmarshal status %s: %v", string(raw), err)
		}
		return st
	}

	res, err := reg.Invoke(t.Context(), operationSecurityStatus, &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("security.status: %v", err)
	}
	if st := decodeStatus(res.Data); st.ApprovalMode != security.ApprovalModeAutoSafe || st.SandboxMode != security.SandboxModeEnforce {
		t.Fatalf("initial status = %+v", st)
	}

	res, err = reg.Invoke(t.Context(), operationSecurityApproval, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"bypass"}`),
	})
	if err != nil {
		t.Fatalf("security.approval: %v", err)
	}
	if st := decodeStatus(res.Data); st.ApprovalMode != security.ApprovalModeBypass || st.ApprovalSource != security.SourceOverride {
		t.Fatalf("after approval bypass = %+v", st)
	}
	if got := policy.ApprovalModeFor(t.Context(), principal.ClassOwner, turn.OriginTerminal); got != security.ApprovalModeBypass {
		t.Fatalf("policy.ApprovalModeFor = %q, want bypass", got)
	}

	res, err = reg.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"none"}`),
	})
	if err != nil {
		t.Fatalf("security.sandbox: %v", err)
	}
	if st := decodeStatus(res.Data); st.SandboxMode != security.SandboxModeNone || st.SandboxSource != security.SourceOverride {
		t.Fatalf("after sandbox none = %+v", st)
	}
	if !policy.UnconfinedFor(t.Context(), principal.ClassOwner, turn.OriginTerminal) {
		t.Fatal("expected policy.UnconfinedFor = true after security.sandbox none")
	}

	res, err = reg.Invoke(t.Context(), operationSecurityReset, &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("security.reset: %v", err)
	}
	if st := decodeStatus(res.Data); st.ApprovalMode != security.ApprovalModeAutoSafe || st.SandboxMode != security.SandboxModeEnforce || st.ApprovalSource != security.SourceConfig {
		t.Fatalf("after reset = %+v", st)
	}
}

func TestSecuritySandboxTTLAndOnChangeCallback(t *testing.T) {
	db := operationtest.OpenDatabase(t, security.Schema())
	fixedNow := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	policy, err := security.NewPolicy(security.Default(), security.NewStore(db, func() time.Time { return fixedNow }), func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}
	var notifications []security.Status
	ops := NewOperationsWithOnChange(policy, func(_ context.Context, st security.Status) {
		notifications = append(notifications, st)
	})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	res, err := rig.Registry.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"none","ttl":"15m"}`),
	})
	if err != nil {
		t.Fatalf("security.sandbox ttl=15m: %v", err)
	}
	var st security.Status
	if err := json.Unmarshal(res.Data, &st); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantExp := fixedNow.Add(15 * time.Minute).Format(time.RFC3339Nano)
	if st.SandboxMode != security.SandboxModeNone || st.SandboxExpiresAt != wantExp {
		t.Fatalf("status = %+v, want none + expiry %s", st, wantExp)
	}
	if len(notifications) != 1 || notifications[0].SandboxExpiresAt != wantExp {
		t.Fatalf("notifications = %+v, want 1 with expiry", notifications)
	}

	if _, err := rig.Registry.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"none","ttl":"30s"}`),
	}); !fault.HasCode(err, security.ErrorCodeInvalidArgument) {
		t.Fatalf("short ttl err = %v, want invalid_argument", err)
	}

	res, err = rig.Registry.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"enforce"}`),
	})
	if err != nil {
		t.Fatalf("security.sandbox enforce: %v", err)
	}
	if err := json.Unmarshal(res.Data, &st); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if st.SandboxMode != security.SandboxModeEnforce || st.SandboxExpiresAt != "" {
		t.Fatalf("after enforce = %+v, want enforce + cleared expiry", st)
	}
	if len(notifications) != 2 {
		t.Fatalf("notifications count = %d, want 2", len(notifications))
	}
}

func TestMessengerLooseningRefusedAndTighteningAllowed(t *testing.T) {
	db := operationtest.OpenDatabase(t, security.Schema())
	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	policy, err := security.NewPolicy(
		security.Config{ApprovalMode: security.ApprovalModeBypass, SandboxMode: security.SandboxModeNone},
		security.NewStore(db, func() time.Time { return fixedNow }),
		func() time.Time { return fixedNow },
	)
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}
	ops := NewOperations(policy)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	for _, ch := range []string{"telegram", "discord"} {
		t.Run(ch, func(t *testing.T) {
			dmCaller := operation.Caller{
				Surface:     operation.SurfaceChat,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				Channel:     ch,
				Origin:      ch + ":main",
				Direct:      true,
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecurityApproval, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{"mode":"strict"}`),
			}); err != nil {
				t.Fatalf("tightening approval to strict on %s failed: %v", ch, err)
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{"mode":"enforce"}`),
			}); err != nil {
				t.Fatalf("tightening sandbox to enforce on %s failed: %v", ch, err)
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecurityApproval, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{"mode":"bypass"}`),
			}); !fault.HasCode(err, security.ErrorCodeLooseningRefused) {
				t.Fatalf("approval bypass on %s err = %v, want security_loosening_refused", ch, err)
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecurityApproval, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{"mode":"auto_safe"}`),
			}); !fault.HasCode(err, security.ErrorCodeLooseningRefused) {
				t.Fatalf("loosening strict->auto_safe on %s err = %v, want security_loosening_refused", ch, err)
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecuritySandbox, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{"mode":"none"}`),
			}); !fault.HasCode(err, security.ErrorCodeLooseningRefused) {
				t.Fatalf("sandbox none on %s err = %v, want security_loosening_refused", ch, err)
			}

			if _, err := rig.Registry.Invoke(t.Context(), operationSecurityReset, &operation.Call{
				Caller: dmCaller,
				Input:  json.RawMessage(`{}`),
			}); !fault.HasCode(err, security.ErrorCodeLooseningRefused) {
				t.Fatalf("loosening reset on %s err = %v, want security_loosening_refused", ch, err)
			}
		})
	}
}
