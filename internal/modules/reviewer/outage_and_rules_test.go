package reviewer_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestReviewerTimeoutPersistsOutageAcrossRestartAndClearsOnRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "reviewer.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	history, err := sqlite.History(reviewer.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	clock := durabletest.NewManualClock(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	var hang atomic.Bool
	hang.Store(true)
	models := &stubModelPort{
		fn: func(callCtx context.Context, _ *reviewer.ModelCallRequest) (reviewer.ModelCallResult, error) {
			if hang.Load() {
				<-callCtx.Done()
				return reviewer.ModelCallResult{}, callCtx.Err()
			}
			return reviewer.ModelCallResult{
				Text:              `{"verdict":"approve","rule_id":"rvr_cal","confidence":"high","violation_code":"","reason":"matches rule","assessment":{"signal":"routine","summary":"ok"}}`,
				ModelDefinitionID: "fast-model",
				CostMicros:        50,
			}, nil
		},
	}

	cfg := reviewer.Default()
	cfg.Enabled = true
	cfg.Timeout = configkit.Duration(time.Second)

	mod, err := reviewer.New(&reviewer.Deps{
		DB:         db,
		Config:     cfg,
		Models:     models,
		InstallKey: []byte("0123456789abcdef0123456789abcdef"),
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}
	if _, err := mod.AddRule(ctx, sampleAllowRule("rvr_cal", "calendar.create", 10, 5), "owner"); err != nil {
		t.Fatalf("AddRule: %v", err)
	}

	reviewReq := sampleReviewRequest("calendar.create", "", `{"calendar":"personal","title":"standup"}`, toolbroker.TrustLevelL1, false)

	start := time.Now()
	res, err := mod.Review(ctx, reviewReq)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Review on timeout returned error %v, want escalate result", err)
	}
	if res.Verdict != toolbroker.ReviewerErrorFallback || res.FallbackReason != "timeout" {
		t.Fatalf("verdict = (%s, %s), want (error_fallback, timeout)", res.Verdict, res.FallbackReason)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("timeout escalation took %v, want fast fail-closed bound", elapsed)
	}

	st, err := mod.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.UnavailableReason != "timeout" || st.UnavailableSince == "" {
		t.Fatalf("status after timeout = %+v, want unavailable_reason=timeout", st)
	}
	_ = db.Close()

	db2, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })
	mod2, err := reviewer.New(&reviewer.Deps{
		DB:         db2,
		Config:     cfg,
		Models:     models,
		InstallKey: []byte("0123456789abcdef0123456789abcdef"),
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("reviewer.New after reopen: %v", err)
	}
	st2, err := mod2.Status(ctx)
	if err != nil {
		t.Fatalf("Status after reopen: %v", err)
	}
	if st2.UnavailableReason != "timeout" || st2.UnavailableSince != st.UnavailableSince {
		t.Fatalf("status after restart = %+v, want persisted outage %+v", st2, st)
	}

	hang.Store(false)
	res2, err := mod2.Review(ctx, reviewReq)
	if err != nil || res2.Verdict != toolbroker.ReviewerApprove {
		t.Fatalf("recovered Review = (%+v, %v), want approve", res2, err)
	}
	st3, err := mod2.Status(ctx)
	if err != nil {
		t.Fatalf("Status after recovery: %v", err)
	}
	if st3.UnavailableReason != "" || st3.UnavailableSince != "" {
		t.Fatalf("status after recovery = %+v, want cleared outage", st3)
	}
}

func TestReviewerBudgetExhaustedAndPausePersistOutageState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	models := &stubModelPort{
		fn: func(context.Context, *reviewer.ModelCallRequest) (reviewer.ModelCallResult, error) {
			return reviewer.ModelCallResult{}, fault.New(usage.ErrorCodePoolBudgetExceeded, "reviewer budget exhausted")
		},
	}
	mod, _ := newTestModule(t, models, nil, nil)
	if _, err := mod.AddRule(ctx, sampleAllowRule("rvr_b", "calendar.create", 10, 5), "owner"); err != nil {
		t.Fatalf("AddRule: %v", err)
	}

	res, err := mod.Review(ctx, sampleReviewRequest("calendar.create", "", `{"calendar":"personal"}`, toolbroker.TrustLevelL1, false))
	if err != nil || res.Verdict != toolbroker.ReviewerErrorFallback || res.FallbackReason != "usage_budget_exceeded" {
		t.Fatalf("Review on budget error = (%+v, %v), want error_fallback/usage_budget_exceeded", res, err)
	}
	st, err := mod.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.UnavailableReason != "budget_exhausted" || st.UnavailableSince == "" {
		t.Fatalf("status after budget error = %+v, want budget_exhausted", st)
	}

	if _, err := mod.Pause(ctx, "owner"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	stPaused, err := mod.Status(ctx)
	if err != nil {
		t.Fatalf("Status paused: %v", err)
	}
	if !stPaused.Paused || stPaused.UnavailableReason != "paused" {
		t.Fatalf("paused status = %+v, want paused + unavailable_reason=paused", stPaused)
	}

	if _, err := mod.Resume(ctx, "owner"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	stResumed, err := mod.Status(ctx)
	if err != nil {
		t.Fatalf("Status resumed: %v", err)
	}
	if stResumed.Paused || stResumed.UnavailableReason != "" {
		t.Fatalf("resumed status = %+v, want unpaused and cleared outage", stResumed)
	}
}

func TestReviewerDismissalCooldown90DaysAndAcceptSuggestion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, reviewer.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	cfg := reviewer.Default()
	cfg.Enabled = true
	cfg.Suggestions.Enabled = true
	cfg.Suggestions.Threshold = 3
	mod, err := reviewer.New(&reviewer.Deps{
		DB:         db,
		Config:     cfg,
		Models:     &stubModelPort{},
		InstallKey: []byte("0123456789abcdef0123456789abcdef"),
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}

	recordThree := func() {
		for range 3 {
			mod.ObserveOwnerDecision(ctx, &toolbroker.ApprovalPrompt{
				ToolName:  "calendar.create",
				Arguments: `{"calendar":"personal"}`,
			}, true)
		}
	}

	recordThree()
	ov, err := mod.Overview(ctx)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(ov.Suggestions) != 1 || strings.TrimSpace(ov.Suggestions[0].DraftSentence) == "" {
		t.Fatalf("suggestions = %+v, want 1 with draft sentence", ov.Suggestions)
	}
	sugID := ov.Suggestions[0].ID

	if err := mod.DismissSuggestion(ctx, sugID); err != nil {
		t.Fatalf("DismissSuggestion: %v", err)
	}

	clock.Advance(89 * 24 * time.Hour)
	recordThree()
	ov89, err := mod.Overview(ctx)
	if err != nil {
		t.Fatalf("Overview at 89d: %v", err)
	}
	if len(ov89.Suggestions) != 0 {
		t.Fatalf("suggestions within 90d cooldown = %d, want 0", len(ov89.Suggestions))
	}

	clock.Advance(2 * 24 * time.Hour)
	recordThree()
	ov91, err := mod.Overview(ctx)
	if err != nil {
		t.Fatalf("Overview at 91d: %v", err)
	}
	if len(ov91.Suggestions) != 1 {
		t.Fatalf("suggestions after 90d cooldown = %d, want 1", len(ov91.Suggestions))
	}

	accepted, err := mod.AcceptSuggestion(ctx, ov91.Suggestions[0].ID, "owner", nil)
	if err != nil {
		t.Fatalf("AcceptSuggestion: %v", err)
	}
	if strings.TrimSpace(accepted.Sentence) == "" || !accepted.Enabled || accepted.Origin != reviewer.RuleOriginSuggestionAccepted {
		t.Fatalf("accepted rule = %+v, want enabled suggestion_accepted rule with sentence", accepted)
	}

	_, l0Err := mod.AddRule(ctx, sampleAllowRule("rvr_l0", "email_send", 5, 2), "owner")
	if l0Err == nil || !fault.HasCode(l0Err, reviewer.ErrorCodeRuleIneligible) {
		t.Fatalf("AddRule(email_send) = %v, want %s", l0Err, reviewer.ErrorCodeRuleIneligible)
	}
}

func TestReviewerIsRuleLoosening(t *testing.T) {
	t.Parallel()
	base := &reviewer.Rule{
		ID:      "rvr_1",
		Name:    "Calendar",
		Effect:  reviewer.RuleEffectAllow,
		Enabled: true,
		Scope: reviewer.RuleScope{
			Targets: []string{"calendar.create"},
			ArgumentConstraints: []reviewer.ArgumentConstraint{
				{Field: "calendar", Op: "equals", Value: "personal"},
			},
		},
		Limits: reviewer.RuleLimits{
			MaxApprovalsPerDay:     5,
			MaxApprovalsPerSession: 2,
			AllowedOrigins:         []string{"chat"},
		},
	}

	narrowed := *base
	narrowed.Limits.MaxApprovalsPerDay = 3
	if reviewer.IsRuleLoosening(base, &narrowed) {
		t.Fatal("lowering max_approvals_per_day should not be loosening")
	}

	disabled := *base
	disabled.Enabled = false
	if reviewer.IsRuleLoosening(base, &disabled) {
		t.Fatal("disabling rule should not be loosening")
	}
	if !reviewer.IsRuleLoosening(&disabled, base) {
		t.Fatal("re-enabling rule must be loosening")
	}

	higherCap := *base
	higherCap.Limits.MaxApprovalsPerDay = 10
	if !reviewer.IsRuleLoosening(base, &higherCap) {
		t.Fatal("raising max_approvals_per_day must be loosening")
	}

	addedTarget := *base
	addedTarget.Scope.Targets = []string{"calendar.create", "calendar.update"}
	if !reviewer.IsRuleLoosening(base, &addedTarget) {
		t.Fatal("adding target must be loosening")
	}

	removedConstraint := *base
	removedConstraint.Scope.ArgumentConstraints = nil
	if !reviewer.IsRuleLoosening(base, &removedConstraint) {
		t.Fatal("removing argument constraint must be loosening")
	}

	withKW := *base
	withKW.Scope.DomainKeywords = []string{"calendar", "meeting"}
	if reviewer.IsRuleLoosening(base, &withKW) {
		t.Fatal("adding domain keywords to unrestricted allow rule should be tightening")
	}
	clearedKW := withKW
	clearedKW.Scope.DomainKeywords = nil
	if !reviewer.IsRuleLoosening(&withKW, &clearedKW) {
		t.Fatal("clearing domain keywords on allow rule must be loosening")
	}
	removedOneKW := withKW
	removedOneKW.Scope.DomainKeywords = []string{"calendar"}
	if !reviewer.IsRuleLoosening(&withKW, &removedOneKW) {
		t.Fatal("removing a domain keyword on allow rule must be loosening")
	}
	widenedKW := withKW
	widenedKW.Scope.DomainKeywords = []string{"calendar", "meeting", "billing"}
	if !reviewer.IsRuleLoosening(&withKW, &widenedKW) {
		t.Fatal("widening domain keywords on allow rule must be loosening")
	}

	denyBase := &reviewer.Rule{
		ID:      "rvr_deny",
		Name:    "Block Finance",
		Effect:  reviewer.RuleEffectDeny,
		Enabled: true,
		Scope: reviewer.RuleScope{
			Targets:           []string{"calendar.create"},
			DomainKeywords:    []string{"wire"},
			SemanticCondition: "any wire transfer",
			ArgumentConstraints: []reviewer.ArgumentConstraint{
				{Field: "calendar", Op: "equals", Value: "finance"},
			},
		},
	}
	denyAddExp := *denyBase
	denyAddExp.ExpiresAt = "2027-01-01T00:00:00Z"
	if !reviewer.IsRuleLoosening(denyBase, &denyAddExp) {
		t.Fatal("adding expiry to permanent deny rule must be loosening")
	}
	denyShortExp := denyAddExp
	denyShortExp.ExpiresAt = "2026-09-01T00:00:00Z"
	if !reviewer.IsRuleLoosening(&denyAddExp, &denyShortExp) {
		t.Fatal("shortening expiry on deny rule must be loosening")
	}
	denyLongExp := denyAddExp
	denyLongExp.ExpiresAt = "2028-01-01T00:00:00Z"
	if reviewer.IsRuleLoosening(&denyAddExp, &denyLongExp) {
		t.Fatal("extending expiry on deny rule should be tightening")
	}
	denyModKW := *denyBase
	denyModKW.Scope.DomainKeywords = []string{"wire", "urgent"}
	if !reviewer.IsRuleLoosening(denyBase, &denyModKW) {
		t.Fatal("modifying domain keywords on deny rule must be loosening")
	}
	denyModSem := *denyBase
	denyModSem.Scope.SemanticCondition = "only international wires"
	if !reviewer.IsRuleLoosening(denyBase, &denyModSem) {
		t.Fatal("modifying semantic condition on deny rule must be loosening")
	}
	denyModConstraint := *denyBase
	denyModConstraint.Scope.ArgumentConstraints = []reviewer.ArgumentConstraint{
		{Field: "calendar", Op: "equals", Value: "other"},
	}
	if !reviewer.IsRuleLoosening(denyBase, &denyModConstraint) {
		t.Fatal("replacing argument constraint value on deny rule must be loosening")
	}
	denyAddConstraint := *denyBase
	denyAddConstraint.Scope.ArgumentConstraints = []reviewer.ArgumentConstraint{
		{Field: "calendar", Op: "equals", Value: "finance"},
		{Field: "title", Op: "contains", Value: "secret"},
	}
	if !reviewer.IsRuleLoosening(denyBase, &denyAddConstraint) {
		t.Fatal("adding argument constraint to deny rule must be loosening")
	}
	denyRemoveConstraint := *denyBase
	denyRemoveConstraint.Scope.ArgumentConstraints = nil
	if reviewer.IsRuleLoosening(denyBase, &denyRemoveConstraint) {
		t.Fatal("removing argument constraint from deny rule should be tightening")
	}

	modelErr := errors.New("upstream 503")
	if modelErr == nil {
		t.Fatal("unexpected nil")
	}
}
