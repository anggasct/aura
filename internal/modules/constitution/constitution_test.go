package constitution_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func openConstitutionDB(t *testing.T, extra ...sqlite.SchemaOwner) *sql.DB {
	t.Helper()
	owners := append([]sqlite.SchemaOwner{constitution.Schema()}, extra...)
	migs, err := sqlite.History(owners...)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "constitution.db"), sqlite.Options{}, migs)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type stubCanceller struct {
	calls int
}

func (s *stubCanceller) CancelOwnerInFlight(_ context.Context, _, _ string) (constitution.InFlightCancelResult, error) {
	s.calls++
	return constitution.InFlightCancelResult{
		DurableRunsCancelled: 2,
		ExecJobsCancelled:    1,
		ChildRunsCancelled:   3,
	}, nil
}

type stubArchivePort struct {
	events  []string
	exports []string
	forgets []string
}

func (s *stubArchivePort) ExportPreserveCircles(_ context.Context, _, outputPath string, circles []string, bindings []constitution.ResourceBindingRecord) (string, error) {
	s.events = append(s.events, "export")
	out := outputPath
	if out == "" {
		out = "/tmp/estate-preserve.aura-archive"
	}
	s.exports = append(s.exports, out+":"+slices.Clone(circles)[0])
	for _, b := range bindings {
		if b.Circle == constitution.CirclePrivateSelf {
			panic("private_self resource leaked into preserve_circles export")
		}
	}
	return out, nil
}

func (s *stubArchivePort) ForgetResource(_ context.Context, _, targetKind, targetID, _ string) error {
	s.events = append(s.events, "forget")
	s.forgets = append(s.forgets, targetKind+":"+targetID)
	return nil
}

type stubTrusteeNotifier struct {
	alerts []string
}

func (s *stubTrusteeNotifier) NotifyTrustees(_ context.Context, ownerID, reason string) error {
	s.alerts = append(s.alerts, ownerID+":"+reason)
	return nil
}

func TestConstitutionSignedChainRollbackAndGate(t *testing.T) {
	db := openConstitutionDB(t)
	dataRoot := t.TempDir()
	clock := &fakeClock{now: time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)}

	cfg := constitution.Default()
	cfg.Enabled = true
	cfg.Required = true

	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   cfg,
		DataRoot: dataRoot,
		DB:       db,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	// Required constitution fails closed when not configured.
	if err := svc.VerifyBoot(ctx, principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("VerifyBoot without constitution = %v, want constitution_rollback_detected", err)
	}

	// 1. Version 1 signed with ed25519.
	edKey, err := svc.Keys().GenerateKey("owner-ed25519", constitution.SigAlgEd25519)
	if err != nil {
		t.Fatalf("GenerateKey ed25519: %v", err)
	}
	doc1 := constitution.OwnerConstitution{
		FormatVersion:       constitution.DocumentFormatVersion,
		SpendLimits:         constitution.SpendLimits{MaxTxUSD: 50, MaxDailySpendUSD: 200},
		ForbiddenDomains:    []string{"evil.example"},
		ForbiddenRecipients: []string{"blocked@example.com"},
		NeverCrossCircle:    true,
		QuietWindows:        []constitution.QuietWindow{{StartHHMM: "22:00", EndHHMM: "07:00", Timezone: "UTC"}},
		Circles: []constitution.CircleRule{
			{Circle: constitution.CircleSpouseFamily, Members: []string{"spouse"}},
		},
	}
	res1, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document:    doc1,
		SigAlg:      constitution.SigAlgEd25519,
		SignerKeyID: edKey.KeyID,
	})
	if err != nil {
		t.Fatalf("SetConstitution v1 (ed25519): %v", err)
	}
	if res1.Version != 1 || res1.PrevVersionSHA256 != "" {
		t.Fatalf("res1 = %+v, want v1 with empty prev hash", res1)
	}

	// Verify 0600 anchor file permissions.
	info, err := os.Stat(svc.Anchor().Path())
	if err != nil {
		t.Fatalf("stat anchor: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("anchor permissions = %o, want 0600", perm)
	}

	// 2. Version 2 signed externally with hardware-style ecdsa_p256 (raw 64-byte r||s signature).
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&p256Priv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	if err := svc.Keys().RegisterPublicKey("hw-enclave-p256", constitution.SigAlgECDSAP256, pubDER); err != nil {
		t.Fatalf("RegisterPublicKey: %v", err)
	}
	doc2 := doc1
	doc2.SpendLimits.MaxTxUSD = 75
	canon2, err := constitution.CanonicalJSON(doc2)
	if err != nil {
		t.Fatalf("CanonicalJSON: %v", err)
	}
	sum2 := sha256.Sum256(canon2)
	doc2SHA := base64.StdEncoding.EncodeToString(sum2[:])
	_ = doc2SHA
	preview2, err := svc.PreviewSet(ctx, principal.OwnerID, &constitution.SetRequest{Document: doc2, SigAlg: constitution.SigAlgECDSAP256})
	if err != nil {
		t.Fatalf("PreviewSet: %v", err)
	}
	payload2, err := constitution.ConstitutionSigningPayload(principal.OwnerID, preview2.Version, preview2.PrevVersionSHA256, preview2.DocumentSHA256)
	if err != nil {
		t.Fatalf("ConstitutionSigningPayload: %v", err)
	}
	digest2 := sha256.Sum256(payload2)
	rVal, sVal, err := ecdsa.Sign(rand.Reader, p256Priv, digest2[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	rawRS := make([]byte, 64)
	rVal.FillBytes(rawRS[:32])
	sVal.FillBytes(rawRS[32:])
	res2, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document:     doc2,
		SigAlg:       constitution.SigAlgECDSAP256,
		SignerKeyID:  "hw-enclave-p256",
		SignatureB64: base64.StdEncoding.EncodeToString(rawRS),
	})
	if err != nil {
		t.Fatalf("SetConstitution v2 (ecdsa_p256): %v", err)
	}
	if res2.Version != 2 || res2.PrevVersionSHA256 != res1.DocumentSHA256 {
		t.Fatalf("res2 = %+v, want v2 chained to v1", res2)
	}

	// 3. Evaluate gate invariants & ToolBrokerPreGate.
	preGate := constitution.NewToolBrokerPreGate(svc, principal.OwnerID)

	// Spend limit exceeded -> deny.
	dec, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		PrincipalID: principal.OwnerID,
		Arguments:   json.RawMessage(`{"amount_usd":120}`),
	}, &tools.Definition{Name: "pay", Risk: tools.RiskChange})
	if err != nil || dec.Outcome != toolbroker.PreGateDeny || dec.ReasonCode != "spend_limit_exceeded" {
		t.Fatalf("spend limit decision = %+v, %v; want deny/spend_limit_exceeded", dec, err)
	}

	// Forbidden domain -> deny.
	dec, err = preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		PrincipalID: principal.OwnerID,
		Arguments:   json.RawMessage(`{"url":"https://sub.evil.example/api"}`),
	}, &tools.Definition{Name: "fetch", Risk: tools.RiskRead, ReachesNetwork: true})
	if err != nil || dec.Outcome != toolbroker.PreGateDeny || dec.ReasonCode != "forbidden_domain" {
		t.Fatalf("forbidden domain decision = %+v, %v; want deny/forbidden_domain", dec, err)
	}

	// Destructive / trust_grant / tainted external sink -> ALWAYS pinned at L0 + RequireOwner.
	for _, tc := range []struct {
		name string
		req  *toolbroker.ToolRequest
		def  *tools.Definition
	}{
		{"destructive", &toolbroker.ToolRequest{PrincipalID: principal.OwnerID}, &tools.Definition{Name: "rm", Risk: tools.RiskDestructive}},
		{"trust_grant", &toolbroker.ToolRequest{PrincipalID: principal.OwnerID}, &tools.Definition{Name: "grant", Risk: tools.RiskTrustGrant}},
		{"tainted_sink", &toolbroker.ToolRequest{PrincipalID: principal.OwnerID, Tainted: true}, &tools.Definition{Name: "send_mail", Risk: tools.RiskChange, ExternalSink: true}},
	} {
		d, evalErr := preGate.EvaluatePreGate(ctx, tc.req, tc.def)
		if evalErr != nil || d.Outcome != toolbroker.PreGateRequireOwner || d.MaxTrustLevel != toolbroker.TrustLevelL0 {
			t.Fatalf("%s: got %+v, %v; want require_owner/L0", tc.name, d, evalErr)
		}
	}

	// Quiet window active at 23:00 UTC -> external sink denied.
	clock.now = time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	dec, err = preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{PrincipalID: principal.OwnerID}, &tools.Definition{Name: "email", Risk: tools.RiskChange, ExternalSink: true})
	if err != nil || dec.Outcome != toolbroker.PreGateDeny || dec.ReasonCode != "quiet_window_active" {
		t.Fatalf("quiet window decision = %+v, %v; want deny/quiet_window_active", dec, err)
	}
	clock.now = time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)

	// 4. Rollback attack: delete v2 row -> fails closed with constitution_rollback_detected.
	if _, err := db.ExecContext(ctx, `DELETE FROM constitution_version WHERE owner_id = ? AND version = 2`, principal.OwnerID); err != nil {
		t.Fatalf("delete v2: %v", err)
	}
	if err := svc.VerifyBoot(ctx, principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("VerifyBoot after deleting v2 = %v, want constitution_rollback_detected", err)
	}
	v, err := svc.Evaluate(ctx, constitution.ActionContext{OwnerID: principal.OwnerID, OperationID: "read", Risk: "read"})
	if err == nil || v.Allowed || v.ReasonCode != string(constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("Evaluate after rollback = %+v, %v; want denied/constitution_rollback_detected", v, err)
	}

	// 5. Table truncation attack -> still fails closed with constitution_rollback_detected.
	if _, err := db.ExecContext(ctx, `DELETE FROM constitution_version WHERE owner_id = ?`, principal.OwnerID); err != nil {
		t.Fatalf("truncate constitution_version: %v", err)
	}
	if err := svc.VerifyBoot(ctx, principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("VerifyBoot after table wipe = %v, want constitution_rollback_detected", err)
	}
}

func TestConstitutionHaltLedgerResumeAndInFlightCancel(t *testing.T) {
	db := openConstitutionDB(t, delegation.Schema())
	dataRoot := t.TempDir()
	canceller := &stubCanceller{}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:    constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot:  dataRoot,
		DB:        db,
		Canceller: canceller,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	edKey, err := svc.Keys().GenerateKey("owner-biometric", constitution.SigAlgEd25519)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	// Activate emergency halt.
	haltRes, err := svc.Halt(ctx, principal.OwnerID, &constitution.HaltRequest{Reason: "panic_button"})
	if err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if haltRes.DurableRunsCancelled != 2 || haltRes.ExecJobsCancelled != 1 || haltRes.ChildRunsCancelled != 3 || canceller.calls != 1 {
		t.Fatalf("in-flight cancel result = %+v (calls=%d)", haltRes, canceller.calls)
	}

	// 1. ToolBrokerPreGate blocks.
	preGate := constitution.NewToolBrokerPreGate(svc, principal.OwnerID)
	dec, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{PrincipalID: principal.OwnerID}, &tools.Definition{Name: "read_file", Risk: tools.RiskRead})
	if err != nil || dec.Outcome != toolbroker.PreGateDeny || dec.ReasonCode != string(constitution.ErrorCodeHalted) {
		t.Fatalf("toolbroker pregate while halted = %+v, %v", dec, err)
	}

	// 2. delegation.Store blocks.
	delStore, err := delegation.NewStore(&delegation.StoreOptions{
		DB:       db,
		Config:   delegation.Default(),
		HaltGate: svc,
	})
	if err != nil {
		t.Fatalf("delegation.NewStore: %v", err)
	}
	if _, err := delStore.IssueGrant(ctx, &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent-1",
		Audience: "gmail",
		Scopes:   []string{"read"},
	}); err == nil {
		t.Fatal("delegation.Store.IssueGrant succeeded while halted")
	}

	// 3. Direct SQLite deletion of halt row fails closed via anchor.
	if _, err := db.ExecContext(ctx, `DELETE FROM constitution_halt_event WHERE id = ?`, haltRes.EventID); err != nil {
		t.Fatalf("delete halt row: %v", err)
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); !halted || !constitution.IsCode(err, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("IsHalted after DB delete = (%v, %v), want (true, constitution_rollback_detected)", halted, err)
	}

	// Restore halt row to test forged resume row & valid biometric resume.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO constitution_halt_event (id, owner_id, seq, event_kind, halt_event_id, challenge_nonce, reason, created_at)
		VALUES (?, ?, ?, 'halt', ?, ?, 'panic_button', ?)
	`, haltRes.EventID, principal.OwnerID, haltRes.Seq, haltRes.EventID, haltRes.ChallengeNonce, haltRes.CreatedAt); err != nil {
		t.Fatalf("restore halt row: %v", err)
	}

	// Unsigned / wrong-nonce resume rejected.
	if _, err := svc.Resume(ctx, principal.OwnerID, &constitution.ResumeRequest{
		HaltEventID:    haltRes.EventID,
		ChallengeNonce: "wrong-nonce",
		SigAlg:         constitution.SigAlgEd25519,
		SignerKeyID:    edKey.KeyID,
		SignatureB64:   "AAAA",
	}); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("Resume with wrong nonce = %v, want signature_invalid", err)
	}

	// Valid owner biometric signature over (owner_id, halt_event_id, challenge_nonce) succeeds!
	resumePayload, err := constitution.ResumeSigningPayload(principal.OwnerID, haltRes.EventID, haltRes.ChallengeNonce)
	if err != nil {
		t.Fatalf("ResumeSigningPayload: %v", err)
	}
	privRaw, _ := base64.StdEncoding.DecodeString(edKey.PrivateKeyB64)
	sig := ed25519.Sign(ed25519.PrivateKey(privRaw), resumePayload)
	resumeRes, err := svc.Resume(ctx, principal.OwnerID, &constitution.ResumeRequest{
		HaltEventID:    haltRes.EventID,
		ChallengeNonce: haltRes.ChallengeNonce,
		SigAlg:         constitution.SigAlgEd25519,
		SignerKeyID:    edKey.KeyID,
		SignatureB64:   base64.StdEncoding.EncodeToString(sig),
		Reason:         "verified_owner_return",
	})
	if err != nil {
		t.Fatalf("Resume valid: %v", err)
	}
	if resumeRes.EventKind != constitution.HaltEventResume || resumeRes.Seq != haltRes.Seq+1 {
		t.Fatalf("resumeRes = %+v", resumeRes)
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); err != nil || halted {
		t.Fatalf("IsHalted after valid resume = (%v, %v), want (false, nil)", halted, err)
	}

	// 7. Replay attack: trigger a 2nd halt, then replay the 1st halt's signed resume row at seq 4 -> must fail closed!
	halt2, err := svc.Halt(ctx, principal.OwnerID, &constitution.HaltRequest{Reason: "second_halt"})
	if err != nil {
		t.Fatalf("second Halt: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO constitution_halt_event (id, owner_id, seq, event_kind, halt_event_id, challenge_nonce, reason, sig_alg, signer_key_id, signature_b64, created_at)
		VALUES ('replayed-resume', ?, ?, 'resume', ?, ?, 'replay', ?, ?, ?, '2026-12-19T16:00:00Z')
	`, principal.OwnerID, halt2.Seq+1, haltRes.EventID, haltRes.ChallengeNonce, constitution.SigAlgEd25519, edKey.KeyID, base64.StdEncoding.EncodeToString(sig)); err != nil {
		t.Fatalf("insert replayed resume: %v", err)
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); !halted || !constitution.IsCode(err, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("IsHalted after replayed resume = (%v, %v), want (true, constitution_rollback_detected)", halted, err)
	}
}

func TestConstitutionTrustLadderSignedPromotionAndAutoDemote(t *testing.T) {
	db := openConstitutionDB(t)
	clock := &fakeClock{now: time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot: t.TempDir(),
		DB:       db,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	edKey, err := svc.Keys().GenerateKey("owner-trust", constitution.SigAlgEd25519)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	privRaw, _ := base64.StdEncoding.DecodeString(edKey.PrivateKeyB64)

	setRes, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			FormatVersion:   constitution.DocumentFormatVersion,
			TrustThresholds: constitution.TrustThresholds{L1MinCleanRuns: 3, L2MinCleanRuns: 5},
		},
		SigAlg:      constitution.SigAlgEd25519,
		SignerKeyID: edKey.KeyID,
	})
	if err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}

	// Permanent L0 pin for destructive / trust_grant / tainted_external_sink.
	for _, pinned := range []string{"destructive", "trust_grant", "tainted_external_sink"} {
		if _, err := svc.TrustPromote(ctx, principal.OwnerID, &constitution.TrustPromoteRequest{
			OperationClass: pinned,
			TargetLevel:    constitution.TrustLevelL1,
			ReplayPassed:   true,
		}); !constitution.IsCode(err, constitution.ErrorCodeForbidden) {
			t.Fatalf("promote %s = %v, want forbidden", pinned, err)
		}
	}

	// Record 2 clean runs -> below L1 threshold (3).
	for range 2 {
		if _, err := svc.RecordRunOutcome(ctx, principal.OwnerID, "memory.read", false); err != nil {
			t.Fatalf("RecordRunOutcome: %v", err)
		}
	}
	promotedAt := clock.Now().UTC().Format(time.RFC3339Nano)
	payload, _ := constitution.TrustPromotionSigningPayload(principal.OwnerID, "memory.read", constitution.TrustLevelL1, setRes.Version, promotedAt)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.PrivateKey(privRaw), payload))

	if _, err := svc.TrustPromote(ctx, principal.OwnerID, &constitution.TrustPromoteRequest{
		OperationClass: "memory.read",
		TargetLevel:    constitution.TrustLevelL1,
		ReplayPassed:   true,
		SigAlg:         constitution.SigAlgEd25519,
		SignerKeyID:    edKey.KeyID,
		SignatureB64:   sig,
		PromotedAt:     promotedAt,
	}); !constitution.IsCode(err, constitution.ErrorCodeConflict) {
		t.Fatalf("promote below threshold = %v, want conflict", err)
	}

	// 3rd clean run meets L1 threshold.
	if _, err := svc.RecordRunOutcome(ctx, principal.OwnerID, "memory.read", false); err != nil {
		t.Fatalf("RecordRunOutcome 3: %v", err)
	}
	// Missing signature fails.
	if _, err := svc.TrustPromote(ctx, principal.OwnerID, &constitution.TrustPromoteRequest{
		OperationClass: "memory.read",
		TargetLevel:    constitution.TrustLevelL1,
		ReplayPassed:   true,
		SigAlg:         constitution.SigAlgEd25519,
		SignerKeyID:    edKey.KeyID,
		PromotedAt:     promotedAt,
	}); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("promote without signature = %v, want signature_invalid", err)
	}

	// Signed promotion to L1 succeeds.
	if _, err := svc.TrustPromote(ctx, principal.OwnerID, &constitution.TrustPromoteRequest{
		OperationClass: "memory.read",
		TargetLevel:    constitution.TrustLevelL1,
		ReplayPassed:   true,
		SigAlg:         constitution.SigAlgEd25519,
		SignerKeyID:    edKey.KeyID,
		SignatureB64:   sig,
		PromotedAt:     promotedAt,
	}); err != nil {
		t.Fatalf("TrustPromote L1: %v", err)
	}
	lvl, err := svc.EffectiveTrustLevel(ctx, principal.OwnerID, "memory.read", "read", false, false)
	if err != nil || lvl != constitution.TrustLevelL1 {
		t.Fatalf("EffectiveTrustLevel = %q, %v; want L1", lvl, err)
	}

	// Direct SQLite tampering: set level='L2' without valid signature -> fails closed to L0!
	if _, err := db.ExecContext(ctx, `UPDATE trust_ladder_state SET level = 'L2' WHERE owner_id = ? AND operation_class = 'memory.read'`, principal.OwnerID); err != nil {
		t.Fatalf("tamper SQLite level: %v", err)
	}
	lvl, err = svc.EffectiveTrustLevel(ctx, principal.OwnerID, "memory.read", "read", false, false)
	if err != nil || lvl != constitution.TrustLevelL0 {
		t.Fatalf("EffectiveTrustLevel after SQLite tamper = %q, %v; want L0", lvl, err)
	}

	// Restore valid L1 and trigger policy breach -> auto-demotes to L0.
	if _, err := db.ExecContext(ctx, `UPDATE trust_ladder_state SET level = 'L1' WHERE owner_id = ? AND operation_class = 'memory.read'`, principal.OwnerID); err != nil {
		t.Fatalf("restore L1: %v", err)
	}
	demoted, err := svc.RecordRunOutcome(ctx, principal.OwnerID, "memory.read", true)
	if err != nil {
		t.Fatalf("RecordRunOutcome violation: %v", err)
	}
	if demoted.Level != constitution.TrustLevelL0 || demoted.ViolationCount != 1 || demoted.CleanRuns != 0 {
		t.Fatalf("demoted state = %+v, want L0/violations=1/clean=0", demoted)
	}
}

func TestConstitutionCirclesBindingAndShamirEstateRecovery(t *testing.T) {
	db := openConstitutionDB(t)
	clock := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	archPort := &stubArchivePort{}
	trusteePort := &stubTrusteeNotifier{}

	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot: t.TempDir(),
		DB:       db,
		Archive:  archPort,
		Trustees: trusteePort,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	ctx := t.Context()

	_, err = svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			FormatVersion:    constitution.DocumentFormatVersion,
			NeverCrossCircle: true,
			Circles: []constitution.CircleRule{
				{Circle: constitution.CircleSpouseFamily, Members: []string{"spouse-1"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}

	// 1. Untagged resources default to private_self and cross-circle reads fail closed.
	circle, err := svc.ResolveResourceCircle(ctx, principal.OwnerID, constitution.ResourceKindMemoryDoc, "doc-untagged")
	if err != nil || circle != constitution.CirclePrivateSelf {
		t.Fatalf("untagged circle = %q, %v; want private_self", circle, err)
	}
	canRead, _, err := svc.CanReadResource(ctx, principal.OwnerID, "spouse-1", constitution.ResourceKindMemoryDoc, "doc-untagged")
	if err != nil || canRead {
		t.Fatalf("spouse read untagged private_self = %v, %v; want false", canRead, err)
	}

	// Bind family doc to spouse_family and private diary to private_self.
	if err := svc.BindResourceCircle(ctx, principal.OwnerID, constitution.ResourceKindMemoryDoc, "doc-family", constitution.CircleSpouseFamily); err != nil {
		t.Fatalf("BindResourceCircle family: %v", err)
	}
	if err := svc.BindResourceCircle(ctx, principal.OwnerID, constitution.ResourceKindMemoryDoc, "doc-private", constitution.CirclePrivateSelf); err != nil {
		t.Fatalf("BindResourceCircle private: %v", err)
	}
	if canRead, _, err := svc.CanReadResource(ctx, principal.OwnerID, "spouse-1", constitution.ResourceKindMemoryDoc, "doc-family"); err != nil || !canRead {
		t.Fatalf("spouse read spouse_family = %v, %v; want true", canRead, err)
	}
	if canRead, _, err := svc.CanReadResource(ctx, principal.OwnerID, "outsider", constitution.ResourceKindMemoryDoc, "doc-family"); err != nil || canRead {
		t.Fatalf("outsider read spouse_family = %v, %v; want false", canRead, err)
	}

	// 2. Configure 2-of-3 estate policy with 14-day dead-man window.
	estRes, err := svc.ConfigureEstate(ctx, principal.OwnerID, &constitution.EstateConfigureRequest{
		ThresholdK:        2,
		TotalN:            3,
		DeadManWindowDays: 14,
		PreserveCircles:   []string{constitution.CircleSpouseFamily},
		ShredCircles:      []string{constitution.CirclePrivateSelf},
	})
	if err != nil {
		t.Fatalf("ConfigureEstate: %v", err)
	}
	if len(estRes.Shares) != 3 || estRes.PostMortemSimulation != constitution.PostMortemForbid {
		t.Fatalf("estRes = %+v", estRes)
	}

	// 3. Direct SQLite tampering of estate_policy fails signature verification!
	if _, err := db.ExecContext(ctx, `UPDATE estate_policy SET post_mortem_simulation = 'archive_only' WHERE owner_id = ?`, principal.OwnerID); err != nil {
		t.Fatalf("tamper estate_policy: %v", err)
	}
	if _, err := svc.LoadVerifiedEstatePolicy(ctx, principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("LoadVerifiedEstatePolicy after tamper = %v, want signature_invalid", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE estate_policy SET post_mortem_simulation = 'forbid' WHERE owner_id = ?`, principal.OwnerID); err != nil {
		t.Fatalf("restore estate_policy: %v", err)
	}

	// 4. Dead-man switch state machine: 14d -> challenge_pending; +72h -> halted_awaiting_quorum (ZERO auto-shred!).
	clock.Advance(14 * 24 * time.Hour)
	dm1, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID)
	if err != nil || dm1.State != constitution.DeadManStateChallengePending {
		t.Fatalf("dead-man 14d = %+v, %v; want challenge_pending", dm1, err)
	}
	clock.Advance(72 * time.Hour)
	dm2, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID)
	if err != nil || dm2.State != constitution.DeadManStateHaltedAwaitingQuorum || !dm2.Halted || !dm2.Notified {
		t.Fatalf("dead-man +72h = %+v, %v; want halted_awaiting_quorum/halted/notified", dm2, err)
	}
	if !svc.CircleKeys().HasOwnerDEK(principal.OwnerID, constitution.CirclePrivateSelf) {
		t.Fatal("dead-man expiry prematurely shredded private_self DEK!")
	}
	if len(archPort.forgets) != 0 || len(archPort.exports) != 0 {
		t.Fatalf("dead-man expiry executed side effects: exports=%v forgets=%v", archPort.exports, archPort.forgets)
	}

	// 5. Verify estate_preserve_kek CANNOT unwrap shred_circles DEKs.
	raw1, err := constitution.DecodeAndVerifyShareEnvelope(&estRes.Shares[0], estRes.PolicySHA256, 2, 3)
	if err != nil {
		t.Fatalf("decode share 1: %v", err)
	}
	raw3, err := constitution.DecodeAndVerifyShareEnvelope(&estRes.Shares[2], estRes.PolicySHA256, 2, 3)
	if err != nil {
		t.Fatalf("decode share 3: %v", err)
	}
	kek, err := constitution.ShamirCombine([]constitution.RawShare{raw1, raw3}, 2)
	if err != nil {
		t.Fatalf("ShamirCombine: %v", err)
	}
	defer clear(kek)
	if _, err := svc.CircleKeys().UnwrapCircleDEK(principal.OwnerID, constitution.CirclePrivateSelf, kek); !constitution.IsCode(err, constitution.ErrorCodeForbidden) {
		t.Fatalf("UnwrapCircleDEK(private_self) with preserve KEK = %v, want forbidden", err)
	}
	preservedDEK, err := svc.CircleKeys().UnwrapCircleDEK(principal.OwnerID, constitution.CircleSpouseFamily, kek)
	if err != nil || len(preservedDEK) != constitution.CircleDEKBytes {
		t.Fatalf("UnwrapCircleDEK(spouse_family) = len=%d, err=%v", len(preservedDEK), err)
	}
	clear(preservedDEK)

	// 6. k-1 shares or corrupted share fails BEFORE any export/shred.
	if _, err := svc.EstateRecover(ctx, principal.OwnerID, &constitution.EstateRecoverRequest{
		Shares: []constitution.ShareEnvelope{estRes.Shares[0]},
	}); !constitution.IsCode(err, constitution.ErrorCodeEstateQuorumError) {
		t.Fatalf("k-1 recovery = %v, want estate_quorum_failed", err)
	}
	corrupted := estRes.Shares[1]
	badBytes, _ := base64.StdEncoding.DecodeString(corrupted.ShareB64)
	badBytes[0] ^= 0xff
	corrupted.ShareB64 = base64.StdEncoding.EncodeToString(badBytes)
	if _, err := svc.EstateRecover(ctx, principal.OwnerID, &constitution.EstateRecoverRequest{
		Shares: []constitution.ShareEnvelope{estRes.Shares[0], corrupted},
	}); !constitution.IsCode(err, constitution.ErrorCodeEstateQuorumError) {
		t.Fatalf("corrupted share recovery = %v, want estate_quorum_failed", err)
	}
	if len(archPort.forgets) != 0 || len(archPort.exports) != 0 {
		t.Fatalf("failed recovery executed side effects: exports=%v forgets=%v", archPort.exports, archPort.forgets)
	}

	// 7. Verified k-of-n recovery executes preserve export, shred DEK destruction, tombstones, and halt.
	recRes, err := svc.EstateRecover(ctx, principal.OwnerID, &constitution.EstateRecoverRequest{
		Shares:     []constitution.ShareEnvelope{estRes.Shares[0], estRes.Shares[2]},
		ExportPath: "/tmp/family-legacy.aura",
	})
	if err != nil {
		t.Fatalf("EstateRecover valid: %v", err)
	}
	if recRes.DeadManState != constitution.DeadManStateActivated || recRes.TombstonedResources != 1 || recRes.ExportOutput != "/tmp/family-legacy.aura" {
		t.Fatalf("recRes = %+v", recRes)
	}
	if svc.CircleKeys().HasOwnerDEK(principal.OwnerID, constitution.CirclePrivateSelf) {
		t.Fatal("private_self DEK still present after estate recovery!")
	}
	if len(archPort.forgets) != 1 || archPort.forgets[0] != "memory_document:doc-private" {
		t.Fatalf("forgets = %v, want [memory_document:doc-private]", archPort.forgets)
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); err != nil || !halted {
		t.Fatalf("IsHalted after estate recovery = (%v, %v), want (true, nil)", halted, err)
	}
	// Verify shred/forget executed BEFORE preserve export.
	if len(archPort.events) < 2 || archPort.events[0] != "forget" || archPort.events[1] != "export" {
		t.Fatalf("estate recovery order = %v, want [forget export]", archPort.events)
	}
	// Verify re-entry is rejected after activation.
	if _, err := svc.EstateRecover(ctx, principal.OwnerID, &constitution.EstateRecoverRequest{
		Shares: []constitution.ShareEnvelope{estRes.Shares[0], estRes.Shares[2]},
	}); !constitution.IsCode(err, constitution.ErrorCodeConflict) {
		t.Fatalf("re-entrant EstateRecover = %v, want conflict", err)
	}
	// Verify RFC 8785 JCS preserves <, >, & unescaped.
	jcs, err := constitution.CanonicalJSON(map[string]any{"expr": "a < b && c > d", "big": int64(9007199254740993)})
	if err != nil {
		t.Fatalf("CanonicalJSON: %v", err)
	}
	if string(jcs) != `{"big":9007199254740993,"expr":"a < b && c > d"}` {
		t.Fatalf("JCS = %s, want unescaped HTML chars and exact int64", string(jcs))
	}
}

func TestConstitutionSchemaMigrationAndCatalogGolden(t *testing.T) {
	db := openConstitutionDB(t)
	ctx := t.Context()

	// Verify CHECK constraints on estate_policy (dead_man_window_days = 7 rejected, threshold_k = 1 rejected).
	if _, err := db.ExecContext(ctx, `
		INSERT INTO estate_policy (
			owner_id, constitution_version, threshold_k, total_n, dead_man_window_days,
			preserve_circles_json, shred_circles_json, key_check_tag_b64,
			policy_sha256, sig_alg, signer_key_id, signature_b64, updated_at
		) VALUES ('owner', 1, 2, 3, 7, '[]', '[]', 'tag', ?, 'ed25519', 'k1', 'sig', '2026-12-19T00:00:00Z')
	`, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"); err == nil {
		t.Fatal("expected CHECK constraint failure for dead_man_window_days = 7")
	}

	cat := constitution.Catalog()
	if cat.Group.Name != constitution.GroupName || len(cat.Descriptors) != 9 {
		t.Fatalf("catalog = %s (%d descriptors), want constitution (9)", cat.Group.Name, len(cat.Descriptors))
	}
	mod, err := constitution.New(&constitution.ModuleDeps{DB: db, DataRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	if _, err := operation.NewOfflineInvoker([]operation.Catalog{cat}, mod.Bindings()); err != nil {
		t.Fatalf("operation.NewOfflineInvoker: %v", err)
	}
	if len(mod.Bindings()) != 9 {
		t.Fatalf("bindings = %d, want 9", len(mod.Bindings()))
	}
}

type stubChallengeNotifier struct {
	ownerIDs []string
	nonces   []string
}

func (n *stubChallengeNotifier) NotifyEstateChallenge(_ context.Context, ownerID, challengeNonce string) error {
	n.ownerIDs = append(n.ownerIDs, ownerID)
	n.nonces = append(n.nonces, challengeNonce)
	return nil
}

func TestConstitutionEstateCheckinResetAndQuorumGuard(t *testing.T) {
	db := openConstitutionDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	notifier := &stubChallengeNotifier{}
	mod, err := constitution.New(&constitution.ModuleDeps{
		DB:                db,
		DataRoot:          t.TempDir(),
		ChallengeNotifier: notifier,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	if _, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			FormatVersion:    constitution.DocumentFormatVersion,
			NeverCrossCircle: true,
		},
	}); err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}
	if _, err := svc.ConfigureEstate(ctx, principal.OwnerID, &constitution.EstateConfigureRequest{
		ThresholdK:           2,
		TotalN:               3,
		DeadManWindowDays:    14,
		PreserveCircles:      []string{constitution.CircleSpouseFamily},
		ShredCircles:         []string{constitution.CirclePrivateSelf},
		PostMortemSimulation: constitution.PostMortemForbid,
	}); err != nil {
		t.Fatalf("ConfigureEstate: %v", err)
	}

	now = now.Add(15 * 24 * time.Hour)
	evalRes, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("EvaluateDeadManSwitch idle->challenge: %v", err)
	}
	if evalRes.State != constitution.DeadManStateChallengePending || evalRes.ChallengeNonce == "" || !evalRes.Notified {
		t.Fatalf("evalRes = %+v, want challenge_pending with nonce and notified=true", evalRes)
	}
	if len(notifier.nonces) != 1 || notifier.nonces[0] != evalRes.ChallengeNonce {
		t.Fatalf("notifier.nonces = %v, want [%s]", notifier.nonces, evalRes.ChallengeNonce)
	}

	if _, err := svc.EstateCheckinTx(ctx, principal.OwnerID, &constitution.EstateCheckinRequest{
		ChallengeNonce: "wrong-nonce",
	}); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("wrong nonce checkin = %v, want signature_invalid", err)
	}

	checkinRes, err := svc.EstateCheckinTx(ctx, principal.OwnerID, &constitution.EstateCheckinRequest{
		ChallengeNonce: evalRes.ChallengeNonce,
	})
	if err != nil {
		t.Fatalf("EstateCheckinTx valid: %v", err)
	}
	if checkinRes.DeadManState != constitution.DeadManStateIdle || checkinRes.LastCheckinAt == "" || checkinRes.NextCheckinDueAt == "" {
		t.Fatalf("checkinRes = %+v, want idle with timestamps", checkinRes)
	}

	showRes, err := svc.Show(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if showRes.Estate == nil || showRes.Estate.DeadManState != constitution.DeadManStateIdle || showRes.Estate.ChallengeNonce != "" {
		t.Fatalf("showRes.Estate = %+v, want idle with cleared nonce", showRes.Estate)
	}

	now = now.Add(15 * 24 * time.Hour)
	if _, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID); err != nil {
		t.Fatalf("EvaluateDeadManSwitch second trigger: %v", err)
	}
	now = now.Add(73 * time.Hour)
	expiredRes, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("EvaluateDeadManSwitch expire->quorum: %v", err)
	}
	if expiredRes.State != constitution.DeadManStateHaltedAwaitingQuorum {
		t.Fatalf("expiredRes.State = %q, want halted_awaiting_quorum", expiredRes.State)
	}
	if _, err := svc.EstateCheckinTx(ctx, principal.OwnerID, &constitution.EstateCheckinRequest{}); !constitution.IsCode(err, constitution.ErrorCodeEstateQuorumRequired) {
		t.Fatalf("checkin while halted_awaiting_quorum = %v, want estate_quorum_required", err)
	}
}

func TestConstitutionPreGateAndAnchorFailClosedWhenUninitialized(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var nilGate *constitution.ToolBrokerPreGate
	dec, err := nilGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{ToolName: "exec"}, &tools.Definition{Name: "exec"})
	if !constitution.IsCode(err, constitution.ErrorCodeUnavailable) || dec.Outcome != toolbroker.PreGateDeny || dec.MaxTrustLevel != toolbroker.TrustLevelL0 {
		t.Fatalf("nil pre-gate decision = (%+v, %v), want fail-closed deny at L0 with unavailable error", dec, err)
	}

	emptyGate := constitution.NewToolBrokerPreGate(nil, principal.OwnerID)
	dec, err = emptyGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{ToolName: "exec"}, &tools.Definition{Name: "exec"})
	if !constitution.IsCode(err, constitution.ErrorCodeUnavailable) || dec.Outcome != toolbroker.PreGateDeny || dec.MaxTrustLevel != toolbroker.TrustLevelL0 {
		t.Fatalf("uninitialized pre-gate decision = (%+v, %v), want fail-closed deny at L0 with unavailable error", dec, err)
	}

	var nilAnchor *constitution.TrustAnchor
	if _, _, err := nilAnchor.LoadOwner(principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeUnavailable) {
		t.Fatalf("nil anchor LoadOwner err = %v, want constitution_unavailable", err)
	}
	if err := nilAnchor.UpdateConstitutionHead(principal.OwnerID, 1, "abc", "k1"); !constitution.IsCode(err, constitution.ErrorCodeUnavailable) {
		t.Fatalf("nil anchor UpdateConstitutionHead err = %v, want constitution_unavailable", err)
	}
	if err := nilAnchor.UpdateHaltHead(principal.OwnerID, "e1", 1, "halt", "k1"); !constitution.IsCode(err, constitution.ErrorCodeUnavailable) {
		t.Fatalf("nil anchor UpdateHaltHead err = %v, want constitution_unavailable", err)
	}
}

func TestConstitutionBiometricBridgeResumeAndTrustPromote(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, constitution.Schema())
	clock := &fakeClock{now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot: t.TempDir(),
		DB:       db,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	svc := mod.Service()
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{constitution.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	ctx := t.Context()

	setRes, err := svc.SetConstitution(ctx, principal.OwnerID, &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			FormatVersion:   constitution.DocumentFormatVersion,
			TrustThresholds: constitution.TrustThresholds{L1MinCleanRuns: 2, L2MinCleanRuns: 4},
		},
	})
	if err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}
	for range 2 {
		if _, err := svc.RecordRunOutcome(ctx, principal.OwnerID, "memory.read", false); err != nil {
			t.Fatalf("RecordRunOutcome: %v", err)
		}
	}

	haltRes, err := svc.Halt(ctx, principal.OwnerID, &constitution.HaltRequest{Reason: "mobile_panic"})
	if err != nil {
		t.Fatalf("Halt: %v", err)
	}
	resumeInput, err := json.Marshal(map[string]any{
		"halt_event_id":   haltRes.EventID,
		"challenge_nonce": haltRes.ChallengeNonce,
		"reason":          "owner biometric resume from mobile",
	})
	if err != nil {
		t.Fatalf("marshal resume input: %v", err)
	}

	appCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Channel:     "app",
		Direct:      true,
	}

	t.Run("unsigned resume fails closed on non-app and unconfirmed callers", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			caller operation.Caller
			digest string
			code   string
		}{
			{
				name: "cli_unsigned",
				caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
				},
			},
			{
				name: "telegram_unsigned",
				caller: operation.Caller{
					Surface:     operation.SurfaceChat,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Channel:     "telegram",
					Direct:      true,
				},
			},
			{
				name: "http_unsigned",
				caller: operation.Caller{
					Surface:     operation.SurfaceChat,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Channel:     principal.ChannelHTTP,
					Direct:      true,
				},
			},
			{
				name:   "app_unconfirmed_missing_digest_and_code",
				caller: appCaller,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, invErr := rig.Registry.Invoke(ctx, "constitution.resume", &operation.Call{
					Caller:        tc.caller,
					Input:         resumeInput,
					PreviewDigest: tc.digest,
					Confirmation:  tc.code,
				}); invErr == nil {
					t.Fatalf("Invoke(constitution.resume) succeeded for %s, want fail-closed error", tc.name)
				}
				if tc.caller.Channel != "app" {
					if _, prevErr := rig.Registry.Preview(ctx, "constitution.resume", &operation.Call{
						Caller: tc.caller,
						Input:  resumeInput,
					}); !fault.HasCode(prevErr, constitution.ErrorCodeSignatureInvalid) {
						t.Fatalf("Preview(constitution.resume) for %s = %v, want constitution_signature_invalid", tc.name, prevErr)
					}
				}
			})
		}

		if _, directErr := svc.Resume(ctx, principal.OwnerID, &constitution.ResumeRequest{
			HaltEventID:    haltRes.EventID,
			ChallengeNonce: haltRes.ChallengeNonce,
		}); !constitution.IsCode(directErr, constitution.ErrorCodeSignatureInvalid) {
			t.Fatalf("direct Service.Resume unsigned = %v, want constitution_signature_invalid", directErr)
		}

		tamperedInput, mErr := json.Marshal(map[string]any{
			"halt_event_id":   haltRes.EventID,
			"challenge_nonce": haltRes.ChallengeNonce,
			"sig_alg":         constitution.SigAlgEd25519,
			"signer_key_id":   setRes.SignerKeyID,
			"signature_b64":   base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
		})
		if mErr != nil {
			t.Fatalf("marshal tampered resume: %v", mErr)
		}
		tamperedPreview, prevErr := rig.Registry.Preview(ctx, "constitution.resume", &operation.Call{
			Caller: appCaller,
			Input:  tamperedInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(tampered resume): %v", prevErr)
		}
		if _, invErr := rig.Registry.Invoke(ctx, "constitution.resume", &operation.Call{
			Caller:        appCaller,
			Input:         tamperedInput,
			PreviewDigest: tamperedPreview.Digest,
			Confirmation:  tamperedPreview.Code,
		}); !fault.HasCode(invErr, constitution.ErrorCodeSignatureInvalid) {
			t.Fatalf("Invoke(tampered resume) = %v, want constitution_signature_invalid", invErr)
		}

		if halted, hErr := svc.IsHalted(ctx, principal.OwnerID); hErr != nil || !halted {
			t.Fatalf("IsHalted after rejected resumes = (%v, %v), want (true, nil)", halted, hErr)
		}
	})

	t.Run("tainted and standing-grant app callers fail closed on resume", func(t *testing.T) {
		validPreview, prevErr := rig.Registry.Preview(ctx, "constitution.resume", &operation.Call{
			Caller: appCaller,
			Input:  resumeInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(constitution.resume) baseline: %v", prevErr)
		}
		taintedAppCaller := appCaller
		taintedAppCaller.Tainted = true
		grantAppCaller := appCaller
		grantAppCaller.GrantID = "grant-1"
		for _, tc := range []struct {
			name   string
			caller operation.Caller
		}{
			{name: "app_tainted", caller: taintedAppCaller},
			{name: "app_standing_grant", caller: grantAppCaller},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, pErr := rig.Registry.Preview(ctx, "constitution.resume", &operation.Call{
					Caller: tc.caller,
					Input:  resumeInput,
				}); !fault.HasCode(pErr, constitution.ErrorCodeSignatureInvalid) {
					t.Fatalf("Preview(constitution.resume) for %s = %v, want constitution_signature_invalid", tc.name, pErr)
				}
				if _, invErr := rig.Registry.Invoke(ctx, "constitution.resume", &operation.Call{
					Caller:        tc.caller,
					Input:         resumeInput,
					PreviewDigest: validPreview.Digest,
					Confirmation:  validPreview.Code,
				}); !fault.HasCode(invErr, constitution.ErrorCodeSignatureInvalid) {
					t.Fatalf("Invoke(constitution.resume) for %s = %v, want constitution_signature_invalid", tc.name, invErr)
				}
			})
		}
		if halted, hErr := svc.IsHalted(ctx, principal.OwnerID); hErr != nil || !halted {
			t.Fatalf("IsHalted after tainted/grant resume attempts = (%v, %v), want (true, nil)", halted, hErr)
		}
	})

	t.Run("verified mobile biometric resume succeeds and persists valid signature", func(t *testing.T) {
		preview, prevErr := rig.Registry.Preview(ctx, "constitution.resume", &operation.Call{
			Caller: appCaller,
			Input:  resumeInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(constitution.resume): %v", prevErr)
		}
		if preview.Digest == "" || preview.Code == "" {
			t.Fatalf("preview missing digest or code: %+v", preview)
		}

		res, invErr := rig.Registry.Invoke(ctx, "constitution.resume", &operation.Call{
			Caller:        appCaller,
			Input:         resumeInput,
			PreviewDigest: preview.Digest,
			Confirmation:  preview.Code,
		})
		if invErr != nil {
			t.Fatalf("Invoke(constitution.resume) with verified biometric unlock: %v", invErr)
		}
		var out constitution.ResumeResult
		if uErr := json.Unmarshal(res.Data, &out); uErr != nil {
			t.Fatalf("unmarshal resume result: %v", uErr)
		}
		if out.EventKind != constitution.HaltEventResume || out.HaltEventID != haltRes.EventID || out.SignerKeyID == "" || out.SigAlg == "" {
			t.Fatalf("unexpected resume result: %+v", out)
		}
		if halted, hErr := svc.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			t.Fatalf("IsHalted after biometric resume = (%v, %v), want (false, nil)", halted, hErr)
		}
		if vErr := svc.VerifyBoot(ctx, principal.OwnerID); vErr != nil {
			t.Fatalf("VerifyBoot after biometric resume: %v", vErr)
		}
	})

	promoteInput, err := json.Marshal(map[string]any{
		"operation_class": "memory.read",
		"target_level":    constitution.TrustLevelL1,
		"replay_passed":   true,
	})
	if err != nil {
		t.Fatalf("marshal trust-promote input: %v", err)
	}

	t.Run("unsigned trust-promote fails closed on non-app and unconfirmed callers", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			caller operation.Caller
		}{
			{
				name: "cli_unsigned",
				caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
				},
			},
			{
				name: "telegram_unsigned",
				caller: operation.Caller{
					Surface:     operation.SurfaceChat,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Channel:     "telegram",
					Direct:      true,
				},
			},
			{
				name:   "app_unconfirmed_missing_preview_digest",
				caller: appCaller,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, invErr := rig.Registry.Invoke(ctx, "constitution.trust-promote", &operation.Call{
					Caller: tc.caller,
					Input:  promoteInput,
				}); !fault.HasCode(invErr, constitution.ErrorCodeSignatureInvalid) {
					t.Fatalf("Invoke(constitution.trust-promote) for %s = %v, want constitution_signature_invalid", tc.name, invErr)
				}
			})
		}

		if _, directErr := svc.TrustPromote(ctx, principal.OwnerID, &constitution.TrustPromoteRequest{
			OperationClass: "memory.read",
			TargetLevel:    constitution.TrustLevelL1,
			ReplayPassed:   true,
		}); !constitution.IsCode(directErr, constitution.ErrorCodeSignatureInvalid) {
			t.Fatalf("direct Service.TrustPromote unsigned = %v, want constitution_signature_invalid", directErr)
		}

		tamperedInput, mErr := json.Marshal(map[string]any{
			"operation_class": "memory.read",
			"target_level":    constitution.TrustLevelL1,
			"replay_passed":   true,
			"sig_alg":         constitution.SigAlgEd25519,
			"signer_key_id":   setRes.SignerKeyID,
			"signature_b64":   base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
		})
		if mErr != nil {
			t.Fatalf("marshal tampered trust-promote: %v", mErr)
		}
		tamperedPreview, prevErr := rig.Registry.Preview(ctx, "constitution.trust-promote", &operation.Call{
			Caller: appCaller,
			Input:  tamperedInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(tampered trust-promote): %v", prevErr)
		}
		if _, invErr := rig.Registry.Invoke(ctx, "constitution.trust-promote", &operation.Call{
			Caller:        appCaller,
			Input:         tamperedInput,
			PreviewDigest: tamperedPreview.Digest,
		}); !fault.HasCode(invErr, constitution.ErrorCodeSignatureInvalid) {
			t.Fatalf("Invoke(tampered trust-promote) = %v, want constitution_signature_invalid", invErr)
		}
	})

	t.Run("tainted and standing-grant app callers fail closed on trust-promote", func(t *testing.T) {
		validPreview, prevErr := rig.Registry.Preview(ctx, "constitution.trust-promote", &operation.Call{
			Caller: appCaller,
			Input:  promoteInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(constitution.trust-promote) baseline: %v", prevErr)
		}
		taintedAppCaller := appCaller
		taintedAppCaller.Tainted = true
		grantAppCaller := appCaller
		grantAppCaller.GrantID = "grant-1"
		for _, tc := range []struct {
			name   string
			caller operation.Caller
		}{
			{name: "app_tainted", caller: taintedAppCaller},
			{name: "app_standing_grant", caller: grantAppCaller},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, pErr := rig.Registry.Preview(ctx, "constitution.trust-promote", &operation.Call{
					Caller: tc.caller,
					Input:  promoteInput,
				}); !fault.HasCode(pErr, constitution.ErrorCodeSignatureInvalid) {
					t.Fatalf("Preview(constitution.trust-promote) for %s = %v, want constitution_signature_invalid", tc.name, pErr)
				}
				if _, invErr := rig.Registry.Invoke(ctx, "constitution.trust-promote", &operation.Call{
					Caller:        tc.caller,
					Input:         promoteInput,
					PreviewDigest: validPreview.Digest,
				}); !fault.HasCode(invErr, constitution.ErrorCodeSignatureInvalid) {
					t.Fatalf("Invoke(constitution.trust-promote) for %s = %v, want constitution_signature_invalid", tc.name, invErr)
				}
			})
		}
	})

	t.Run("verified mobile biometric trust-promote succeeds and verifies signature", func(t *testing.T) {
		preview, prevErr := rig.Registry.Preview(ctx, "constitution.trust-promote", &operation.Call{
			Caller: appCaller,
			Input:  promoteInput,
		})
		if prevErr != nil {
			t.Fatalf("Preview(constitution.trust-promote): %v", prevErr)
		}
		if preview.Digest == "" {
			t.Fatalf("preview missing digest: %+v", preview)
		}
		res, invErr := rig.Registry.Invoke(ctx, "constitution.trust-promote", &operation.Call{
			Caller:        appCaller,
			Input:         promoteInput,
			PreviewDigest: preview.Digest,
		})
		if invErr != nil {
			t.Fatalf("Invoke(constitution.trust-promote) with verified biometric unlock: %v", invErr)
		}
		var out constitution.TrustPromoteResult
		if uErr := json.Unmarshal(res.Data, &out); uErr != nil {
			t.Fatalf("unmarshal trust promote result: %v", uErr)
		}
		if out.Level != constitution.TrustLevelL1 || out.SignerKeyID == "" || out.SigAlg == "" {
			t.Fatalf("unexpected trust promote result: %+v", out)
		}
		rows, statusErr := svc.TrustStatus(ctx, principal.OwnerID)
		if statusErr != nil || len(rows) != 1 || !rows[0].SignatureValid || rows[0].EffectiveLevel != constitution.TrustLevelL1 {
			t.Fatalf("TrustStatus = (%+v, %v), want valid L1 row", rows, statusErr)
		}
		eff, effErr := svc.EffectiveTrustLevel(ctx, principal.OwnerID, "memory.read", "read", false, false)
		if effErr != nil || eff != constitution.TrustLevelL1 {
			t.Fatalf("EffectiveTrustLevel = (%q, %v), want (L1, nil)", eff, effErr)
		}
	})
}

func TestConstitutionSetAndShowRoundTripSpendLimitsAndQuietWindows(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, constitution.Schema())
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot: t.TempDir(),
		DB:       db,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{constitution.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Channel:     "app",
		Direct:      true,
	}
	setInput := json.RawMessage(`{
		"document": {
			"format_version": "constitution.v1",
			"spend_limits": {
				"max_tx_usd": 42.5,
				"max_daily_spend_usd": 175.0
			},
			"forbidden_domains": ["evil.example"],
			"forbidden_recipients": ["blocked@example.com"],
			"never_cross_circle": true,
			"quiet_windows": [
				{"start_hhmm": "22:00", "end_hhmm": "07:00", "timezone": "UTC"}
			]
		}
	}`)
	preview, err := rig.Registry.Preview(t.Context(), "constitution.set", &operation.Call{
		Caller: caller,
		Input:  setInput,
	})
	if err != nil {
		t.Fatalf("Preview(constitution.set): %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "constitution.set", &operation.Call{
		Caller:        caller,
		Input:         setInput,
		PreviewDigest: preview.Digest,
	}); err != nil {
		t.Fatalf("Invoke(constitution.set): %v", err)
	}
	showRes, err := rig.Registry.Invoke(t.Context(), "constitution.show", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke(constitution.show): %v", err)
	}
	var shown constitution.ShowResult
	if err := json.Unmarshal(showRes.Data, &shown); err != nil {
		t.Fatalf("unmarshal show result: %v", err)
	}
	if shown.Document == nil {
		t.Fatal("shown.Document is nil")
	}
	if shown.Document.SpendLimits.MaxTxUSD != 42.5 || shown.Document.SpendLimits.MaxDailySpendUSD != 175.0 {
		t.Fatalf("spend_limits = %+v, want {42.5 175}", shown.Document.SpendLimits)
	}
	if len(shown.Document.QuietWindows) != 1 ||
		shown.Document.QuietWindows[0].StartHHMM != "22:00" ||
		shown.Document.QuietWindows[0].EndHHMM != "07:00" ||
		shown.Document.QuietWindows[0].Timezone != "UTC" {
		t.Fatalf("quiet_windows = %+v, want 22:00-07:00 UTC", shown.Document.QuietWindows)
	}
}

func TestKeyStoreReloadsPeerProcessKeysWithoutClobbering(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "constitution-keys")
	serverKS, err := constitution.NewKeyStore(dir, nil)
	if err != nil {
		t.Fatalf("NewKeyStore(server): %v", err)
	}
	cliKS, err := constitution.NewKeyStore(dir, nil)
	if err != nil {
		t.Fatalf("NewKeyStore(cli): %v", err)
	}
	cliKey, err := cliKS.EnsureDefaultKey(constitution.SigAlgEd25519)
	if err != nil {
		t.Fatalf("cli EnsureDefaultKey: %v", err)
	}
	lookedUp, ok := serverKS.Lookup(cliKey.KeyID)
	if !ok || lookedUp.PublicKeyB64 != cliKey.PublicKeyB64 {
		t.Fatalf("server Lookup after peer write = (%+v, %v), want pub %q", lookedUp, ok, cliKey.PublicKeyB64)
	}
	serverKey, err := serverKS.EnsureDefaultKey(constitution.SigAlgEd25519)
	if err != nil {
		t.Fatalf("server EnsureDefaultKey: %v", err)
	}
	if serverKey.KeyID != cliKey.KeyID || serverKey.PublicKeyB64 != cliKey.PublicKeyB64 {
		t.Fatalf("server EnsureDefaultKey overwrote peer key: got %+v, want %+v", serverKey, cliKey)
	}

	if err := serverKS.RegisterPublicKey("external-key-1", constitution.SigAlgEd25519, make([]byte, 32)); err != nil {
		t.Fatalf("RegisterPublicKey: %v", err)
	}
	reloadedKS, err := constitution.NewKeyStore(dir, nil)
	if err != nil {
		t.Fatalf("NewKeyStore(reloaded): %v", err)
	}
	if got, ok := reloadedKS.Lookup(cliKey.KeyID); !ok || got.PublicKeyB64 != cliKey.PublicKeyB64 {
		t.Fatalf("RegisterPublicKey clobbered peer key: (%+v, %v)", got, ok)
	}
	if _, ok := reloadedKS.Lookup("external-key-1"); !ok {
		t.Fatal("RegisterPublicKey did not persist external-key-1")
	}

	concurrentDir := filepath.Join(t.TempDir(), "concurrent-keys")
	ksA, err := constitution.NewKeyStore(concurrentDir, nil)
	if err != nil {
		t.Fatalf("NewKeyStore(A): %v", err)
	}
	ksB, err := constitution.NewKeyStore(concurrentDir, nil)
	if err != nil {
		t.Fatalf("NewKeyStore(B): %v", err)
	}
	const workers = 8
	gotKeys := make([]constitution.SignerKey, workers)
	gotErrs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			target := ksA
			if idx%2 == 1 {
				target = ksB
			}
			gotKeys[idx], gotErrs[idx] = target.EnsureDefaultKey(constitution.SigAlgEd25519)
		}(i)
	}
	wg.Wait()
	for i := range workers {
		if gotErrs[i] != nil {
			t.Fatalf("worker %d EnsureDefaultKey: %v", i, gotErrs[i])
		}
		if gotKeys[i].PublicKeyB64 != gotKeys[0].PublicKeyB64 || gotKeys[i].KeyID != gotKeys[0].KeyID {
			t.Fatalf("worker %d got divergent key %+v, want %+v", i, gotKeys[i], gotKeys[0])
		}
	}

	var nilKS *constitution.KeyStore
	if _, err := nilKS.EnsureDefaultKey(constitution.SigAlgEd25519); err == nil {
		t.Fatal("nil KeyStore.EnsureDefaultKey must fail closed")
	}
	if _, err := nilKS.GenerateKey("k", constitution.SigAlgEd25519); err == nil {
		t.Fatal("nil KeyStore.GenerateKey must fail closed")
	}
	if err := nilKS.RegisterPublicKey("k", constitution.SigAlgEd25519, make([]byte, 32)); err == nil {
		t.Fatal("nil KeyStore.RegisterPublicKey must fail closed")
	}
}
