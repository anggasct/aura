package security

import (
	"context"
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

type stubScopeResolver struct {
	overrides map[Scope]ScopedOverrides
	err       error
}

func (r *stubScopeResolver) LoadScopeOverrides(_ context.Context, scope Scope) (ScopedOverrides, error) {
	if r.err != nil {
		return ScopedOverrides{}, r.err
	}
	if ov, ok := r.overrides[scope]; ok {
		return ov, nil
	}
	return ScopedOverrides{}, nil
}

func TestPolicySandboxTTLExpiryAndReset(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	policy, err := NewPolicy(Default(), NewStore(db, clock), clock)
	if err != nil {
		t.Fatalf("NewPolicy: %v", err)
	}

	if _, err := policy.SetSandboxModeWithTTL(t.Context(), SandboxModeNone, 30*time.Second, principal.OwnerID); err == nil {
		t.Fatal("expected error for ttl < 1m")
	}
	if _, err := policy.SetSandboxModeWithTTL(t.Context(), SandboxModeNone, 25*time.Hour, principal.OwnerID); err == nil {
		t.Fatal("expected error for ttl > 24h")
	}

	st, err := policy.SetSandboxModeWithTTL(t.Context(), SandboxModeNone, 15*time.Minute, principal.OwnerID)
	if err != nil {
		t.Fatalf("SetSandboxModeWithTTL: %v", err)
	}
	wantExp := now.Add(15 * time.Minute).Format(time.RFC3339Nano)
	if st.SandboxMode != SandboxModeNone || st.SandboxSource != SourceOverride || st.SandboxExpiresAt != wantExp {
		t.Fatalf("after ttl set = %+v, want none + expiry %s", st, wantExp)
	}

	if _, err := policy.SetApprovalMode(t.Context(), ApprovalModeStrict, principal.OwnerID); err != nil {
		t.Fatalf("SetApprovalMode: %v", err)
	}
	stAfterApproval, err := policy.Status(t.Context())
	if err != nil {
		t.Fatalf("Status after approval change: %v", err)
	}
	if stAfterApproval.SandboxExpiresAt != wantExp {
		t.Fatalf("approval change wiped sandbox_expires_at: got %q, want %q", stAfterApproval.SandboxExpiresAt, wantExp)
	}

	now = now.Add(14 * time.Minute)
	beforeExp := policy.Effective(t.Context(), principal.ClassOwner, turn.OriginApp)
	if beforeExp.SandboxMode != SandboxModeNone || beforeExp.SandboxSource != SourceOverride || beforeExp.SandboxExpiresAt == nil {
		t.Fatalf("before expiry = %+v, want none", beforeExp)
	}

	now = now.Add(time.Minute)
	reloaded, err := NewPolicy(Default(), NewStore(db, clock), clock)
	if err != nil {
		t.Fatalf("reloaded NewPolicy: %v", err)
	}
	atExp := reloaded.Effective(t.Context(), principal.ClassOwner, turn.OriginApp)
	if atExp.SandboxMode != SandboxModeEnforce || atExp.SandboxSource != SourceConfig || atExp.SandboxExpiresAt != nil {
		t.Fatalf("at expiry = %+v, want fail-closed enforce", atExp)
	}
	stExpired, err := reloaded.Status(t.Context())
	if err != nil {
		t.Fatalf("Status at expiry: %v", err)
	}
	if stExpired.SandboxMode != SandboxModeEnforce || stExpired.SandboxExpiresAt != "" {
		t.Fatalf("Status at expiry = %+v, want enforce + empty expiry", stExpired)
	}

	if _, err := reloaded.SetSandboxModeWithTTL(t.Context(), SandboxModeNone, 30*time.Minute, principal.OwnerID); err != nil {
		t.Fatalf("SetSandboxModeWithTTL 30m: %v", err)
	}
	stLocked, err := reloaded.SetSandboxMode(t.Context(), SandboxModeEnforce, principal.OwnerID)
	if err != nil {
		t.Fatalf("SetSandboxMode enforce: %v", err)
	}
	if stLocked.SandboxMode != SandboxModeEnforce || stLocked.SandboxExpiresAt != "" {
		t.Fatalf("after lock = %+v, want enforce + empty expiry", stLocked)
	}
}

func TestPolicyThreeLayerScopePrecedenceAndAutomationGuards(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	sessExp := now.Add(15 * time.Minute)
	scopeA := Scope{SessionID: "sess-a", OwnerID: principal.OwnerID, ProjectID: "proj-1"}
	scopeB := Scope{SessionID: "sess-b", OwnerID: principal.OwnerID, ProjectID: "proj-1"}
	scopeGeneral := Scope{SessionID: "sess-gen", OwnerID: principal.OwnerID}

	resolver := &stubScopeResolver{
		overrides: map[Scope]ScopedOverrides{
			scopeA: {
				ProjectApprovalMode:     ApprovalModeStrict,
				ProjectSandboxMode:      SandboxModeEnforce,
				SessionApprovalMode:     ApprovalModeBypass,
				SessionSandboxMode:      SandboxModeNone,
				SessionSandboxExpiresAt: &sessExp,
			},
			scopeB: {
				ProjectApprovalMode: ApprovalModeStrict,
				ProjectSandboxMode:  SandboxModeNone,
			},
		},
	}

	policy, err := NewPolicyWithScope(Default(), NewStore(db, clock), resolver, clock)
	if err != nil {
		t.Fatalf("NewPolicyWithScope: %v", err)
	}

	effA := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scopeA)
	if effA.ApprovalMode != ApprovalModeBypass || effA.ApprovalSource != SourceSession {
		t.Fatalf("scopeA approval = %+v, want bypass (session)", effA)
	}
	if effA.SandboxMode != SandboxModeNone || effA.SandboxSource != SourceSession || effA.SandboxExpiresAt == nil {
		t.Fatalf("scopeA sandbox = %+v, want none (session + expiry)", effA)
	}

	effB := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scopeB)
	if effB.ApprovalMode != ApprovalModeStrict || effB.ApprovalSource != SourceProject {
		t.Fatalf("scopeB approval = %+v, want strict (project)", effB)
	}
	if effB.SandboxMode != SandboxModeNone || effB.SandboxSource != SourceProject || effB.SandboxExpiresAt != nil {
		t.Fatalf("scopeB sandbox = %+v, want none (project)", effB)
	}

	effGen := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scopeGeneral)
	if effGen.ApprovalMode != ApprovalModeAutoSafe || effGen.ApprovalSource != SourceConfig {
		t.Fatalf("scopeGeneral approval = %+v, want auto_safe (config)", effGen)
	}
	if effGen.SandboxMode != SandboxModeEnforce || effGen.SandboxSource != SourceConfig {
		t.Fatalf("scopeGeneral sandbox = %+v, want enforce (config)", effGen)
	}

	now = now.Add(15 * time.Minute)
	effAExpired := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scopeA)
	if effAExpired.SandboxMode != SandboxModeEnforce || effAExpired.SandboxSource != SourceProject || effAExpired.SandboxExpiresAt != nil {
		t.Fatalf("scopeA after session TTL expiry = %+v, want fallback to project enforce", effAExpired)
	}

	for _, origin := range []turn.Origin{turn.OriginWebhook, turn.OriginSchedule, turn.OriginProactive} {
		t.Run("automation_"+string(origin), func(t *testing.T) {
			now = time.Date(2026, 12, 21, 10, 5, 0, 0, time.UTC)
			got := policy.EffectiveForScope(t.Context(), principal.ClassOwner, origin, scopeA)
			if got.ApprovalMode == ApprovalModeBypass {
				t.Errorf("origin %q unexpectedly bypassed", origin)
			}
			if got.SandboxMode != SandboxModeEnforce {
				t.Errorf("origin %q sandbox = %q, want enforce", origin, got.SandboxMode)
			}
		})
	}

	resolver.err = Errorf(ErrorCodeStorageFailed, "boom")
	failClosed := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scopeA)
	if failClosed.ApprovalMode != ApprovalModeAutoSafe || failClosed.SandboxMode != SandboxModeEnforce {
		t.Fatalf("resolver error = %+v, want fail-closed auto_safe + enforce", failClosed)
	}
}

func TestOwnerEligibleExcludesUnattendedWorkflowSelfImproveAndChildOrigins(t *testing.T) {
	disallowed := []turn.Origin{
		turn.OriginWebhook,
		turn.OriginSchedule,
		turn.OriginProactive,
		turn.OriginWorkflow,
		turn.OriginSelfImprove,
		turn.OriginChild,
	}
	for _, origin := range disallowed {
		if OwnerEligible(principal.ClassOwner, origin) {
			t.Errorf("OwnerEligible(owner, %q) = true, want false", origin)
		}
	}
	allowed := []turn.Origin{
		turn.OriginTerminal,
		turn.OriginApp,
		turn.OriginHTTP,
		turn.Origin("telegram:main"),
		turn.Origin("discord:main"),
	}
	for _, origin := range allowed {
		if !OwnerEligible(principal.ClassOwner, origin) {
			t.Errorf("OwnerEligible(owner, %q) = false, want true", origin)
		}
	}
	for _, parent := range []turn.Origin{
		turn.OriginSchedule,
		turn.Origin("goal"),
		turn.OriginWorkflow,
		turn.OriginWebhook,
		turn.OriginProactive,
		turn.OriginSelfImprove,
		turn.OriginInternal,
	} {
		if OwnerEligibleWithParent(principal.ClassOwner, turn.OriginApp, parent) {
			t.Errorf("OwnerEligibleWithParent(owner, app, %q) = true, want false", parent)
		}
	}
}

func TestApprovalExpiryEvaluatedPerCallAndEmitsEvent(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	serverExp := now.Add(30 * time.Minute)
	projExp := now.Add(20 * time.Minute)
	sessExp := now.Add(10 * time.Minute)

	scope := Scope{SessionID: "sess-exp", OwnerID: principal.OwnerID, ProjectID: "proj-exp"}
	resolver := &stubScopeResolver{
		overrides: map[Scope]ScopedOverrides{
			scope: {
				ProjectApprovalMode:      ApprovalModeBypass,
				ProjectApprovalExpiresAt: &projExp,
				SessionApprovalMode:      ApprovalModeBypass,
				SessionApprovalExpiresAt: &sessExp,
			},
		},
	}

	var notices []ExpiredNotice
	store := NewStore(db, clock)
	policy, err := NewPolicyWithOptions(PolicyOptions{
		Configured: Default(),
		Store:      store,
		Resolver:   resolver,
		Now:        clock,
		OnExpired: func(_ context.Context, n ExpiredNotice) {
			notices = append(notices, n)
		},
	})
	if err != nil {
		t.Fatalf("NewPolicyWithOptions: %v", err)
	}
	if _, err := policy.SetApprovalModeWithExpiry(t.Context(), ApprovalModeBypass, &serverExp, principal.OwnerID); err != nil {
		t.Fatalf("SetApprovalModeWithExpiry: %v", err)
	}

	eff0 := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scope)
	if eff0.ApprovalMode != ApprovalModeBypass || eff0.ApprovalSource != SourceSession || eff0.ApprovalExpiresAt == nil || !eff0.ApprovalExpiresAt.Equal(sessExp) {
		t.Fatalf("t=0 effective = %+v, want session bypass exp %s", eff0, sessExp)
	}
	if len(notices) != 0 {
		t.Fatalf("t=0 notices = %+v, want none", notices)
	}

	now = now.Add(11 * time.Minute)
	eff1 := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scope)
	if eff1.ApprovalMode != ApprovalModeBypass || eff1.ApprovalSource != SourceProject || eff1.ApprovalExpiresAt == nil || !eff1.ApprovalExpiresAt.Equal(projExp) {
		t.Fatalf("t=11m effective = %+v, want fallback to project bypass exp %s", eff1, projExp)
	}
	if len(notices) != 1 || notices[0].Scope != SourceSession || notices[0].Kind != "approval" {
		t.Fatalf("t=11m notices = %+v, want 1 session approval expired notice", notices)
	}

	_ = policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scope)
	if len(notices) != 1 {
		t.Fatalf("duplicate notice emitted on repeat call: %+v", notices)
	}

	now = now.Add(10 * time.Minute)
	eff2 := policy.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scope)
	if eff2.ApprovalMode != ApprovalModeBypass || eff2.ApprovalSource != SourceOverride || eff2.ApprovalExpiresAt == nil || !eff2.ApprovalExpiresAt.Equal(serverExp) {
		t.Fatalf("t=21m effective = %+v, want fallback to server override exp %s", eff2, serverExp)
	}
	if len(notices) != 2 || notices[1].Scope != SourceProject {
		t.Fatalf("t=21m notices = %+v, want project expired notice", notices)
	}

	now = now.Add(10 * time.Minute)
	reloaded, err := NewPolicyWithOptions(PolicyOptions{
		Configured: Default(),
		Store:      NewStore(db, clock),
		Resolver:   resolver,
		Now:        clock,
		OnExpired: func(_ context.Context, n ExpiredNotice) {
			notices = append(notices, n)
		},
	})
	if err != nil {
		t.Fatalf("reloaded policy: %v", err)
	}
	eff3 := reloaded.EffectiveForScope(t.Context(), principal.ClassOwner, turn.OriginApp, scope)
	if eff3.ApprovalMode != ApprovalModeAutoSafe || eff3.ApprovalSource != SourceConfig || eff3.ApprovalExpiresAt != nil {
		t.Fatalf("t=31m after restart effective = %+v, want config auto_safe", eff3)
	}
}

func TestPlainLanguageLabelsAndParseApprovalExpiry(t *testing.T) {
	if got := ApprovalModeStrict.Label(); got != "Ask about everything" {
		t.Errorf("strict label = %q", got)
	}
	if got := ApprovalModeAutoSafe.Label(); got != "Ask about risky things" {
		t.Errorf("auto_safe label = %q", got)
	}
	if got := ApprovalModeBypass.Label(); got != "Don't ask" {
		t.Errorf("bypass label = %q", got)
	}

	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	exp, perm, err := ParseApprovalExpiry("until_tonight", now, time.UTC)
	if err != nil || perm || exp == nil || exp.Hour() != 23 || exp.Minute() != 59 {
		t.Fatalf("until_tonight = (%v, %v, %v)", exp, perm, err)
	}
	exp, perm, err = ParseApprovalExpiry("until_changed", now, time.UTC)
	if err != nil || !perm || exp != nil {
		t.Fatalf("until_changed = (%v, %v, %v)", exp, perm, err)
	}
	exp, perm, err = ParseApprovalExpiry("1h", now, time.UTC)
	if err != nil || perm || exp == nil || !exp.Equal(now.Add(time.Hour)) {
		t.Fatalf("1h = (%v, %v, %v)", exp, perm, err)
	}
}
