package app

import (
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestUnifiedSafetyExceptionsAggregatesAllFourSourcesAndDeletesAtSource(t *testing.T) {
	ctx := t.Context()
	db := openAppHaltTestDB(t)
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)

	secPolicy, err := security.NewPolicy(security.Default(), security.NewStore(db, func() time.Time { return now }), func() time.Time { return now })
	if err != nil {
		t.Fatalf("security.NewPolicy: %v", err)
	}
	haltSvc, err := halt.NewService(&halt.ServiceOptions{
		Store: halt.NewStore(db, func() time.Time { return now }),
	})
	if err != nil {
		t.Fatalf("halt.NewService: %v", err)
	}
	excStore := security.NewExceptionStore(db, func() time.Time { return now })
	execAllow := shellexec.NewAllowStore(db)
	grants := principal.NewStandingGrantStore(db)
	revCfg := reviewer.Default()
	revCfg.Enabled = true
	revMod, err := reviewer.New(&reviewer.Deps{
		Config: revCfg,
		DB:     db,
	})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}

	svc := &appSafetyService{
		securityPolicy: secPolicy,
		haltSvc:        haltSvc,
		exceptions:     excStore,
		execAllow:      execAllow,
		reviewerMod:    revMod,
		grants:         grants,
		now:            func() time.Time { return now },
	}

	secView, err := svc.AddException(ctx, principal.OwnerID, "dev-phone", &appchannel.AddSafetyExceptionRequest{
		Effect: "never",
		Group:  string(tools.SafetyGroupDeletion),
	})
	if err != nil {
		t.Fatalf("AddException: %v", err)
	}

	allowRule, _, err := execAllow.Add(ctx, "git status", principal.OwnerID, now)
	if err != nil {
		t.Fatalf("execAllow.Add: %v", err)
	}

	revRule, err := revMod.Store().CreateRule(ctx, &reviewer.Rule{
		ID:          "rev-rule-1",
		OwnerID:     principal.OwnerID,
		Version:     1,
		Name:        "Allow read checks",
		Description: "Auto allow read checks",
		Effect:      reviewer.RuleEffectAllow,
		Enabled:     true,
		Scope:       reviewer.RuleScope{Targets: []string{"web_fetch"}},
		RuleSHA256:  "deadbeef",
		Origin:      reviewer.RuleOriginOwner,
		CreatedAt:   now,
	}, principal.OwnerID, now)
	if err != nil {
		t.Fatalf("reviewer CreateRule: %v", err)
	}

	if _, err := grants.Grant(ctx, &principal.StandingGrant{
		ID:          "grant-1",
		PrincipalID: "guest-alice",
		AgentID:     "main",
		ToolName:    "web_search",
		GrantedAt:   now,
		ExpiresAt:   now.Add(24 * time.Hour),
		GrantedBy:   principal.OwnerID,
	}); err != nil {
		t.Fatalf("grants.Grant: %v", err)
	}

	ov, err := svc.Overview(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(ov.Exceptions) != 4 {
		t.Fatalf("Overview exceptions count = %d, want 4 (got %+v)", len(ov.Exceptions), ov.Exceptions)
	}
	sources := map[string]string{}
	for _, ex := range ov.Exceptions {
		sources[ex.Source] = ex.ID
	}
	if sources["security_exception"] != secView.ID ||
		sources["exec_allow_rule"] != "exec:"+allowRule.ID ||
		sources["reviewer_rule"] != "rev:"+revRule.ID ||
		sources["standing_grant"] != "grant:grant-1" {
		t.Fatalf("Overview exception sources = %+v, want all 4 sources", sources)
	}

	for _, id := range []string{secView.ID, "exec:" + allowRule.ID, "rev:" + revRule.ID, "grant:grant-1"} {
		if err := svc.RemoveException(ctx, principal.OwnerID, id); err != nil {
			t.Fatalf("RemoveException(%s): %v", id, err)
		}
	}

	ovAfter, err := svc.Overview(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Overview after removals: %v", err)
	}
	if len(ovAfter.Exceptions) != 0 {
		t.Fatalf("Overview exceptions after removing all 4 = %+v, want empty", ovAfter.Exceptions)
	}
	if activeExec, _ := execAllow.ListActive(ctx); len(activeExec) != 0 {
		t.Fatalf("exec_allow_rule still active after RemoveException: %+v", activeExec)
	}
	if activeGrants, _ := grants.List(ctx, "", now); len(activeGrants) != 0 {
		t.Fatalf("standing_grant still active after RemoveException: %+v", activeGrants)
	}
}

func TestAppChatOptionsCatalogHonestPacesAvailability(t *testing.T) {
	cfg := appconfig.Default()
	cfg.Models = model.Config{
		Definitions: map[string]model.Definition{
			"simple": {
				Model:        "gpt-4o-mini",
				Capabilities: model.Capabilities{Reasoning: false, EgressZone: model.EgressZoneCloud},
			},
			"thinker": {
				Model:        "o3-mini",
				Capabilities: model.Capabilities{Reasoning: true, EgressZone: model.EgressZoneCloud},
			},
		},
	}
	cat := newAppChatOptionsCatalog(&cfg, nil, nil)

	pacesSimple := cat.PacesAvailable(t.Context(), "main", "simple")
	if len(pacesSimple) != 1 || pacesSimple[0] != "balanced" {
		t.Fatalf("PacesAvailable(non-reasoning single model) = %v, want [balanced]", pacesSimple)
	}

	pacesThinker := cat.PacesAvailable(t.Context(), "main", "thinker")
	if len(pacesThinker) != 3 {
		t.Fatalf("PacesAvailable(reasoning model) = %v, want [fast balanced thorough]", pacesThinker)
	}
}
