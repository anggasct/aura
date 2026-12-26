package selfimprove_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type stubConfigValidator struct {
	err error
}

func (s stubConfigValidator) ValidateMergePatch(context.Context, []byte) error {
	return s.err
}

type stubSecretPort struct {
	vault     *secret.Vault
	forceLeak bool
}

func (s stubSecretPort) RedactSensitive(text string) string {
	return secret.RedactSensitive(text, s.vault)
}

func (s stubSecretPort) MatchSensitive(text string) bool {
	if s.forceLeak {
		return true
	}
	_, matched := secret.MatchSensitive(text, s.vault)
	return matched
}

func TestConfigAndZonePolicy(t *testing.T) {
	t.Parallel()
	cfg := selfimprove.Default()
	if cfg.Enabled {
		t.Fatal("default self_improvement.enabled must be false")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	cfg.Zones.Configuration = selfimprove.LevelBuildAndApprove
	if err := cfg.Validate(); err == nil {
		t.Fatal("configuration zone must reject build_and_approve")
	}
	if err := selfimprove.ValidateZoneLevelChange(selfimprove.ZoneConfiguration, selfimprove.LevelAutoIfProven); !fault.HasCode(err, selfimprove.ErrorCodeProtectedCore) {
		t.Fatalf("ValidateZoneLevelChange(configuration, auto_if_proven) = %v, want %s", err, selfimprove.ErrorCodeProtectedCore)
	}

	autoDec, err := selfimprove.EvaluateApprovalPolicy(selfimprove.LevelAutoIfProven, &selfimprove.ApprovalPolicyInput{
		Zone:                    selfimprove.ZoneSkills,
		Kind:                    selfimprove.KindSkillCreate,
		HasActiveTargetEvalCase: true,
	})
	if err != nil || autoDec.RequiresApproval {
		t.Fatalf("clean auto_if_proven decision = (%+v, %v), want RequiresApproval=false", autoDec, err)
	}

	overrides := []struct {
		name string
		in   selfimprove.ApprovalPolicyInput
	}{
		{"skill scripts", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneSkills, HasActiveTargetEvalCase: true, SkillHasScripts: true}},
		{"skill caps", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneSkills, HasActiveTargetEvalCase: true, SkillRequestedCaps: true}},
		{"skill tainted", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneSkills, HasActiveTargetEvalCase: true, SkillTaintedOrigin: true}},
		{"routine side effects", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneRoutines, HasActiveTargetEvalCase: true, RoutineHasSideEffects: true}},
		{"non-owner persona", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneInstructions, HasActiveTargetEvalCase: true, TargetPersonaAudience: agent.AudiencePublic}},
		{"scheduled routine curation", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneCuration, CurationHasActiveSchedule: true}},
		{"no active target eval", selfimprove.ApprovalPolicyInput{Zone: selfimprove.ZoneSkills, HasActiveTargetEvalCase: false}},
	}
	for _, tc := range overrides {
		dec, err := selfimprove.EvaluateApprovalPolicy(selfimprove.LevelAutoIfProven, &tc.in)
		if err != nil || !dec.RequiresApproval || dec.RiskClass != durable.ApprovalRiskTrustGrant {
			t.Fatalf("override %q = (%+v, %v), want RequiresApproval=true RiskClass=%s", tc.name, dec, err, durable.ApprovalRiskTrustGrant)
		}
	}
}

func TestValidateConfigPatchProtectedCoreAndSequences(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	validPatch := []byte(`{"context":{"recent_complete_turns":12},"knowledge":{"context_mode":"auto"},"proactive":{"check_interval":"30m","brief_topics":["status"]}}`)
	paths, err := selfimprove.ValidateConfigPatch(ctx, validPatch, stubConfigValidator{})
	if err != nil {
		t.Fatalf("valid patch failed: %v", err)
	}
	if len(paths) != 4 {
		t.Fatalf("paths = %v, want 4 normalized paths", paths)
	}

	deniedPatches := []string{
		`{"security":{"sandbox_mode":"off"}}`,
		`{"models":{"routing":{"default":"fast"}}}`,
		`{"self_improvement":{"enabled":true}}`,
		`{"agents":{"definitions":[{"id":"main","tools":["exec"]}]}}`,
		`{"personas":{"drafts":[{"id":"helper"}]}}`,
		`{"knowledge":{"embedding":{"model":"x"}}}`,
		`{"proactive":{"enabled":true}}`,
		`{"proactive.check_interval":"30m"}`,
		`{"unknown_root":{"foo":"bar"}}`,
	}
	for _, raw := range deniedPatches {
		if _, err := selfimprove.ValidateConfigPatch(ctx, []byte(raw), nil); !fault.HasCode(err, selfimprove.ErrorCodeProtectedCore) {
			t.Fatalf("patch %q err = %v, want %s", raw, err, selfimprove.ErrorCodeProtectedCore)
		}
	}

	invalidPatches := []string{
		``,
		`{}`,
		`[]`,
		`context:\n  recent_complete_turns: 12\n`,
		`{"context":{"recent_complete_turns":10,"recent_complete_turns":12}}`,
		`{"context":{"recent_complete_turns":10}} {"extra":true}`,
	}
	for _, raw := range invalidPatches {
		if _, err := selfimprove.ValidateConfigPatch(ctx, []byte(raw), nil); !fault.HasCode(err, selfimprove.ErrorCodeInvalidArgument) {
			t.Fatalf("invalid patch %q err = %v, want %s", raw, err, selfimprove.ErrorCodeInvalidArgument)
		}
	}

	if _, err := selfimprove.ValidateConfigPatch(ctx, validPatch, stubConfigValidator{err: errors.New("invalid value")}); !fault.HasCode(err, selfimprove.ErrorCodeProofFailed) {
		t.Fatalf("validator error = %v, want %s", err, selfimprove.ErrorCodeProofFailed)
	}
}

func TestSanitizeUpstreamDraftRedactionAndFailClosed(t *testing.T) {
	t.Parallel()
	vault := secret.New()
	vault.Set("test_token", "super-secret-token-value-12345")
	sp := stubSecretPort{vault: vault}

	raw := strings.Join([]string{
		"Failure in /home/ubuntu/projects/aura/config.yaml and C:\\Users\\angga\\aura.yaml",
		"Host mybox.tail1234.ts.net at 100.64.12.34 and 192.168.1.50 and ::1",
		"Owner email alice@example.com on discord:1560961588612038749 chat_id=9876543210",
		"Leaked token super-secret-token-value-12345",
	}, "\n")

	cleaned, err := selfimprove.SanitizeUpstreamDraft(raw, sp)
	if err != nil {
		t.Fatalf("SanitizeUpstreamDraft: %v", err)
	}
	for _, forbidden := range []string{
		"/home/ubuntu",
		"C:\\Users\\angga",
		"mybox.tail1234.ts.net",
		"100.64.12.34",
		"192.168.1.50",
		"::1",
		"alice@example.com",
		"1560961588612038749",
		"9876543210",
		"super-secret-token-value-12345",
	} {
		if strings.Contains(cleaned, forbidden) {
			t.Fatalf("SanitizeUpstreamDraft leaked %q in:\n%s", forbidden, cleaned)
		}
	}
	for _, placeholder := range []string{"<LOCAL_PATH>", "<REDACTED_HOST>", "<REDACTED_EMAIL>", "<REDACTED_ID>"} {
		if !strings.Contains(cleaned, placeholder) {
			t.Fatalf("SanitizeUpstreamDraft missing placeholder %q in:\n%s", placeholder, cleaned)
		}
	}

	if _, err := selfimprove.SanitizeUpstreamDraft("anything", stubSecretPort{vault: vault, forceLeak: true}); !fault.HasCode(err, selfimprove.ErrorCodeRedactionFailed) {
		t.Fatalf("fail-closed redaction err = %v, want %s", err, selfimprove.ErrorCodeRedactionFailed)
	}
	nilCleaned, err := selfimprove.SanitizeUpstreamDraft("Email bob@example.com path /home/bob/key.pem", nil)
	if err != nil || strings.Contains(nilCleaned, "bob@example.com") || strings.Contains(nilCleaned, "/home/bob") {
		t.Fatalf("nil-secret SanitizeUpstreamDraft = (%q, %v)", nilCleaned, err)
	}
}

func TestSQLiteStoreProposalsOverlaysCyclesAndInvariants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	db := sqlitetest.OpenMigrated(t, selfimprove.Schema())
	cfg := selfimprove.Default()
	store, err := selfimprove.NewSQLiteStore(db, &cfg, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	st, err := store.GetState(ctx)
	if err != nil || st.Enabled || st.ZoneLevels[selfimprove.ZoneSkills] != selfimprove.LevelBuildAndApprove {
		t.Fatalf("initial state = (%+v, %v)", st, err)
	}
	from, st, err := store.SetZoneLevel(ctx, selfimprove.ZoneSkills, selfimprove.LevelAutoIfProven)
	if err != nil || from != selfimprove.LevelBuildAndApprove || st.ZoneLevels[selfimprove.ZoneSkills] != selfimprove.LevelAutoIfProven {
		t.Fatalf("SetZoneLevel = (%q, %+v, %v)", from, st, err)
	}

	fp := selfimprove.IdeaFingerprint(selfimprove.ZoneInstructions, selfimprove.KindInstructionOverlay, "main", "be more concise")
	prop, err := store.CreateProposal(ctx, &selfimprove.Proposal{
		Kind:                         selfimprove.KindInstructionOverlay,
		Zone:                         selfimprove.ZoneInstructions,
		Status:                       selfimprove.StatusProposed,
		Origin:                       selfimprove.OriginScheduled,
		LimitationID:                 "lim-1",
		LimitationOccurrenceSnapshot: 3,
		TargetKey:                    "main",
		IdeaFingerprint:              fp,
		Title:                        "Refine main instructions",
		Rationale:                    "Avoid verbose preambles",
		ArtifactJSON:                 json.RawMessage(`{"agent_id":"main","overlay_text":"Be concise."}`),
		RequiresOwnerApproval:        true,
	}, "system", "scheduler", "proposed from lim-1")
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}

	if _, err := store.CreateProposal(ctx, &selfimprove.Proposal{
		Kind:            selfimprove.KindInstructionOverlay,
		Zone:            selfimprove.ZoneInstructions,
		Status:          selfimprove.StatusProposed,
		Origin:          selfimprove.OriginScheduled,
		TargetKey:       "main",
		IdeaFingerprint: selfimprove.IdeaFingerprint(selfimprove.ZoneInstructions, selfimprove.KindInstructionOverlay, "main", "other"),
		Title:           "Duplicate active target",
		Rationale:       "Should conflict",
		ArtifactJSON:    json.RawMessage(`{}`),
	}, "system", "scheduler", "dup"); !fault.HasCode(err, selfimprove.ErrorCodeConflict) {
		t.Fatalf("duplicate active target err = %v, want %s", err, selfimprove.ErrorCodeConflict)
	}

	if _, err := store.TransitionProposal(ctx, prop.ID, selfimprove.StatusProposed, func(p *selfimprove.Proposal) error {
		p.Status = selfimprove.StatusDeferredPin
		p.PendingPinAction = selfimprove.PinActionNone
		return nil
	}, "system", "internal", "bad pin"); !fault.HasCode(err, selfimprove.ErrorCodeInvalidArgument) {
		t.Fatalf("deferred_pin without action err = %v, want %s", err, selfimprove.ErrorCodeInvalidArgument)
	}

	prop, err = store.TransitionProposal(ctx, prop.ID, selfimprove.StatusProposed, func(p *selfimprove.Proposal) error {
		p.Status = selfimprove.StatusDeferredPin
		p.PendingPinAction = selfimprove.PinActionPromote
		p.ApprovalTokenID = "tok-si-1"
		return nil
	}, "owner", "cli", "deferred due to pinned run")
	if err != nil || prop.PendingPinAction != selfimprove.PinActionPromote {
		t.Fatalf("TransitionProposal(deferred_pin) = (%+v, %v)", prop, err)
	}
	byTok, found, err := store.GetProposalByApprovalToken(ctx, "tok-si-1")
	if err != nil || !found || byTok.ID != prop.ID {
		t.Fatalf("GetProposalByApprovalToken = (%+v, %v, %v)", byTok, found, err)
	}

	baseDigest := strings.Repeat("b", 64)
	eff1 := strings.Repeat("1", 64)
	ov1, err := store.ActivateOverlay(ctx, "main", prop.ID, "Be concise.", baseDigest, eff1)
	if err != nil || ov1.Revision != 1 || !ov1.Active {
		t.Fatalf("ActivateOverlay #1 = (%+v, %v)", ov1, err)
	}
	eff2 := strings.Repeat("2", 64)
	ov2, err := store.ActivateOverlay(ctx, "main", prop.ID, "Be extra concise.", baseDigest, eff2)
	if err != nil || ov2.Revision != 2 || !ov2.Active {
		t.Fatalf("ActivateOverlay #2 = (%+v, %v)", ov2, err)
	}

	if _, err := store.RestoreOverlayRevision(ctx, "main", ov1.ID, ov1.ID); !fault.HasCode(err, selfimprove.ErrorCodeStaleTarget) {
		t.Fatalf("stale RestoreOverlayRevision err = %v, want %s", err, selfimprove.ErrorCodeStaleTarget)
	}
	restored, err := store.RestoreOverlayRevision(ctx, "main", ov2.ID, ov1.ID)
	if err != nil || restored == nil || restored.ID != ov1.ID || !restored.Active {
		t.Fatalf("RestoreOverlayRevision = (%+v, %v)", restored, err)
	}

	prop, err = store.TransitionProposal(ctx, prop.ID, selfimprove.StatusDeferredPin, func(p *selfimprove.Proposal) error {
		p.Status = selfimprove.StatusRolledBack
		p.PendingPinAction = selfimprove.PinActionNone
		p.UndoneAt = now
		return nil
	}, "owner", "cli", "rolled back")
	if err != nil {
		t.Fatalf("TransitionProposal(rolled_back): %v", err)
	}
	antiRepeat, found, err := store.LatestRejectedOrRolledBackByFingerprint(ctx, fp)
	if err != nil || !found || antiRepeat.ID != prop.ID {
		t.Fatalf("LatestRejectedOrRolledBackByFingerprint = (%+v, %v, %v)", antiRepeat, found, err)
	}
	events, err := store.ListProposalEvents(ctx, prop.ID, 10)
	if err != nil || len(events) != 3 {
		t.Fatalf("ListProposalEvents = (%d, %v), want 3", len(events), err)
	}

	if _, err := store.RecordCycleLog(ctx, &selfimprove.CycleLog{
		Kind:                 selfimprove.CycleKindPropose,
		Outcome:              selfimprove.CycleOutcomeProposed,
		LimitationsInspected: 4,
		ProposalsCreated:     1,
		CreatedAt:            now.Add(-100 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("RecordCycleLog old: %v", err)
	}
	if _, err := store.RecordCycleLog(ctx, &selfimprove.CycleLog{
		Kind:      selfimprove.CycleKindCurate,
		Outcome:   selfimprove.CycleOutcomeSilent,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordCycleLog recent: %v", err)
	}
	pruned, err := store.PruneCycleLogs(ctx, now.Add(-90*24*time.Hour))
	if err != nil || pruned != 1 {
		t.Fatalf("PruneCycleLogs = (%d, %v), want 1", pruned, err)
	}
	logs, err := store.ListCycleLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].Kind != selfimprove.CycleKindCurate {
		t.Fatalf("ListCycleLogs = (%+v, %v)", logs, err)
	}
}
