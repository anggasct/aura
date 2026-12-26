package security_test

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestSecurityExceptionStoreCRUDValidationAndPrecedence(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	history, err := sqlite.History(security.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	store := security.NewExceptionStore(db, func() time.Time { return now })

	if _, err := store.Add(ctx, &security.AddExceptionRequest{
		OwnerID: principal.OwnerID,
		Action:  tools.SafetyGroupAppTool,
		AppID:   "",
		Effect:  security.ExceptionEffectNever,
	}); err == nil {
		t.Fatal("expected app_tool without app_id to be rejected")
	}
	if _, err := store.Add(ctx, &security.AddExceptionRequest{
		OwnerID: principal.OwnerID,
		Action:  tools.SafetyGroupMessaging,
		AppID:   "slack",
		Effect:  security.ExceptionEffectAlwaysAsk,
	}); err == nil {
		t.Fatal("expected non-app_tool with app_id to be rejected")
	}

	addedAsk, err := store.Add(ctx, &security.AddExceptionRequest{
		OwnerID:   principal.OwnerID,
		Action:    tools.SafetyGroupDeletion,
		Effect:    security.ExceptionEffectAlwaysAsk,
		CreatedOn: "dev-phone",
	})
	if err != nil {
		t.Fatalf("Add always_ask: %v", err)
	}
	eff, id, err := store.Evaluate(ctx, principal.OwnerID, tools.SafetyGroupDeletion, "")
	if err != nil || eff != security.ExceptionEffectAlwaysAsk || id != addedAsk.ID {
		t.Fatalf("Evaluate(deletion) = (%q, %q, %v), want (%q, %q, nil)", eff, id, err, security.ExceptionEffectAlwaysAsk, addedAsk.ID)
	}

	addedNever, err := store.Add(ctx, &security.AddExceptionRequest{
		OwnerID:   principal.OwnerID,
		Action:    tools.SafetyGroupDeletion,
		Effect:    security.ExceptionEffectNever,
		CreatedOn: "dev-phone",
	})
	if err != nil {
		t.Fatalf("Add never upgrade: %v", err)
	}
	eff, _, err = store.Evaluate(ctx, principal.OwnerID, tools.SafetyGroupDeletion, "")
	if err != nil || eff != security.ExceptionEffectNever {
		t.Fatalf("Evaluate(deletion after upgrade) = (%q, %v), want (%q, nil)", eff, err, security.ExceptionEffectNever)
	}

	addedApp, err := store.Add(ctx, &security.AddExceptionRequest{
		OwnerID:   principal.OwnerID,
		Action:    tools.SafetyGroupAppTool,
		AppID:     "github-mcp",
		Effect:    security.ExceptionEffectNever,
		CreatedOn: "dev-web",
	})
	if err != nil {
		t.Fatalf("Add app_tool: %v", err)
	}
	eff, _, err = store.Evaluate(ctx, principal.OwnerID, tools.SafetyGroupAppTool, "github-mcp")
	if err != nil || eff != security.ExceptionEffectNever {
		t.Fatalf("Evaluate(app_tool/github-mcp) = (%q, %v), want never", eff, err)
	}
	eff, _, err = store.Evaluate(ctx, principal.OwnerID, tools.SafetyGroupAppTool, "other-app")
	if err != nil || eff != "" {
		t.Fatalf("Evaluate(app_tool/other-app) = (%q, %v), want empty", eff, err)
	}

	list, err := store.List(ctx, principal.OwnerID)
	if err != nil || len(list) != 2 {
		t.Fatalf("List() = %+v (err=%v), want 2 items", list, err)
	}

	removed, err := store.Remove(ctx, principal.OwnerID, addedNever.ID)
	if err != nil || !removed {
		t.Fatalf("Remove(deletion) = (%v, %v), want (true, nil)", removed, err)
	}
	removed, err = store.Remove(ctx, principal.OwnerID, addedApp.ID)
	if err != nil || !removed {
		t.Fatalf("Remove(app_tool) = (%v, %v), want (true, nil)", removed, err)
	}
}
