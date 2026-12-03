package security

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestConfigDefaultAndValidate(t *testing.T) {
	cfg := Default()
	if cfg.ApprovalMode != ApprovalModeAutoSafe || cfg.SandboxMode != SandboxModeEnforce {
		t.Fatalf("Default() = %+v, want auto_safe + enforce", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}
	for _, valid := range []Config{
		{ApprovalMode: ApprovalModeStrict, SandboxMode: SandboxModeEnforce},
		{ApprovalMode: ApprovalModeAutoSafe, SandboxMode: SandboxModeNone},
		{ApprovalMode: ApprovalModeBypass, SandboxMode: SandboxModeNone},
	} {
		if err := valid.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []Config{
		{ApprovalMode: "", SandboxMode: SandboxModeEnforce},
		{ApprovalMode: "yolo", SandboxMode: SandboxModeEnforce},
		{ApprovalMode: ApprovalModeAutoSafe, SandboxMode: ""},
		{ApprovalMode: ApprovalModeAutoSafe, SandboxMode: "off"},
	} {
		if err := invalid.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", invalid)
		}
	}
}

func TestPolicySQLitePersistenceAndOwnerGate(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	fixedNow := time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { return fixedNow }

	store := NewStore(db, clock)
	policy, err := NewPolicy(Default(), store, clock)
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}

	st, err := policy.Status(t.Context())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.ApprovalMode != ApprovalModeAutoSafe || st.ApprovalSource != SourceConfig {
		t.Fatalf("initial approval status = %+v", st)
	}
	if st.SandboxMode != SandboxModeEnforce || st.SandboxSource != SourceConfig {
		t.Fatalf("initial sandbox status = %+v", st)
	}

	st, err = policy.SetApprovalMode(t.Context(), ApprovalModeBypass, principal.OwnerID)
	if err != nil {
		t.Fatalf("SetApprovalMode: %v", err)
	}
	if st.ApprovalMode != ApprovalModeBypass || st.ApprovalSource != SourceOverride || st.SandboxSource != SourceConfig {
		t.Fatalf("after approval override = %+v", st)
	}

	st, err = policy.SetSandboxMode(t.Context(), SandboxModeNone, principal.OwnerID)
	if err != nil {
		t.Fatalf("SetSandboxMode: %v", err)
	}
	if st.SandboxMode != SandboxModeNone || st.SandboxSource != SourceOverride || st.ApprovalMode != ApprovalModeBypass {
		t.Fatalf("after sandbox override = %+v", st)
	}

	reloaded, err := NewPolicy(Default(), NewStore(db, clock), clock)
	if err != nil {
		t.Fatalf("reloaded NewPolicy: %v", err)
	}
	ownerModes := reloaded.Effective(t.Context(), principal.ClassOwner, turn.OriginTerminal)
	if ownerModes.ApprovalMode != ApprovalModeBypass || ownerModes.SandboxMode != SandboxModeNone {
		t.Fatalf("reloaded owner effective = %+v, want bypass + none", ownerModes)
	}
	if !reloaded.UnconfinedFor(t.Context(), principal.ClassOwner, turn.Origin("telegram:main")) {
		t.Fatal("expected owner telegram origin to be unconfined")
	}

	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"public principal", principal.ClassPublic, turn.Origin("discord:main")},
		{"empty principal", "", turn.OriginTerminal},
		{"owner webhook", principal.ClassOwner, turn.OriginWebhook},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := reloaded.Effective(t.Context(), tc.class, tc.origin)
			if got.ApprovalMode != ApprovalModeAutoSafe {
				t.Errorf("ApprovalMode = %q, want auto_safe", got.ApprovalMode)
			}
			if got.SandboxMode != SandboxModeEnforce {
				t.Errorf("SandboxMode = %q, want enforce", got.SandboxMode)
			}
		})
	}

	st, err = reloaded.Reset(t.Context())
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if st.ApprovalMode != ApprovalModeAutoSafe || st.ApprovalSource != SourceConfig || st.SandboxMode != SandboxModeEnforce || st.SandboxSource != SourceConfig {
		t.Fatalf("after reset = %+v", st)
	}
}

func TestPolicyFailsClosedOnStorageError(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store := NewStore(db, nil)
	policy, err := NewPolicy(Config{ApprovalMode: ApprovalModeBypass, SandboxMode: SandboxModeNone}, store, nil)
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}
	got := policy.Effective(t.Context(), principal.ClassOwner, turn.OriginTerminal)
	if got.ApprovalMode != ApprovalModeAutoSafe {
		t.Errorf("fail-closed ApprovalMode = %q, want auto_safe", got.ApprovalMode)
	}
	if got.SandboxMode != SandboxModeEnforce {
		t.Errorf("fail-closed SandboxMode = %q, want enforce", got.SandboxMode)
	}
}
