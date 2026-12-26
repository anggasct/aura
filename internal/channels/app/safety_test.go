package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testSafetyService struct {
	policy *security.Policy
	halt   *halt.Service
}

func (s *testSafetyService) Overview(ctx context.Context, ownerID string) (appchannel.SafetyOverviewResponse, error) {
	out := appchannel.SafetyOverviewResponse{
		Exceptions: []appchannel.SafetyExceptionView{},
		Stopped:    appchannel.SafetyStoppedView{Ended: []halt.StopItem{}},
	}
	if s.policy != nil {
		st, err := s.policy.Status(ctx)
		if err != nil {
			return appchannel.SafetyOverviewResponse{}, err
		}
		out.Level = appchannel.SafetyLevelView{
			Mode:      string(st.ApprovalMode),
			Text:      st.ApprovalMode.Label(),
			Source:    st.ApprovalSource,
			ExpiresAt: st.ApprovalExpiresAt,
		}
		out.FullAccess = appchannel.SafetyFullAccessView{
			On:        st.SandboxMode == security.SandboxModeNone,
			ExpiresAt: st.SandboxExpiresAt,
		}
	}
	if s.halt != nil {
		hst, err := s.halt.Status(ctx, ownerID)
		if err != nil {
			return appchannel.SafetyOverviewResponse{}, err
		}
		out.Stopped = appchannel.SafetyStoppedView{
			On:             hst.Halted,
			ConstitutionOn: hst.ConstitutionHalted,
			At:             hst.HaltedAt,
			Ended:          hst.Ended,
		}
	}
	return out, nil
}

func (s *testSafetyService) Stop(ctx context.Context, ownerID, haltedOn, reason string) (halt.StopResult, error) {
	return s.halt.Stop(ctx, ownerID, haltedOn, reason)
}

func (s *testSafetyService) Resume(ctx context.Context, ownerID string) (halt.ResumeResult, error) {
	return s.halt.Resume(ctx, ownerID)
}

func (s *testSafetyService) AddException(_ context.Context, _, _ string, _ *appchannel.AddSafetyExceptionRequest) (appchannel.SafetyExceptionView, error) {
	return appchannel.SafetyExceptionView{}, halt.Errorf(halt.ErrorCodeUnavailable, "not configured")
}

func (s *testSafetyService) RemoveException(_ context.Context, _, _ string) error {
	return halt.Errorf(halt.ErrorCodeUnavailable, "not configured")
}

func openTestHaltDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open halt db: %v", err)
	}
	history, err := sqlite.History(halt.Schema())
	if err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Compose halt db: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, history); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate halt db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestAppSafetyStopBlocksMutationsStoresHaltedOwnerMessageAndRequiresProofToResume(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	haltDB := openTestHaltDB(t)
	haltStore := halt.NewStore(haltDB, func() time.Time { return now })
	haltGate := halt.NewCompositeGate(haltStore, nil)
	haltSvc, err := halt.NewService(&halt.ServiceOptions{
		Store: haltStore,
		Gate:  haltGate,
	})
	if err != nil {
		t.Fatalf("halt.NewService: %v", err)
	}

	var rigPolicy *security.Policy
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		p, pErr := security.NewPolicyWithScope(security.Default(), nil, nil, func() time.Time { return now })
		if pErr != nil {
			t.Fatalf("NewPolicyWithScope: %v", pErr)
		}
		rigPolicy = p
		opts.SecurityPolicy = p
		opts.HaltGate = haltGate
		opts.Safety = &testSafetyService{policy: rigPolicy, halt: haltSvc}
	})

	devID, tok, priv := rig.pairDevice(t, []string{"chat", "approvals", "config_admin"})

	createSessStatus, _, createSessRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"agent_id": "main",
	}, nil)
	if createSessStatus != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions status = %d body=%s", createSessStatus, createSessRaw)
	}
	var createdSess struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(createSessRaw, &createdSess); err != nil {
		t.Fatalf("decode session: %v", err)
	}

	stopStatus, _, stopRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/safety/stop", tok, map[string]any{
		"reason": "owner_panic",
	}, nil)
	if stopStatus != http.StatusOK {
		t.Fatalf("POST /v1/app/safety/stop status = %d, want 200 (body=%s)", stopStatus, stopRaw)
	}

	ovStatus, _, ovRaw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/safety", tok, nil, nil)
	if ovStatus != http.StatusOK {
		t.Fatalf("GET /v1/app/safety status = %d, want 200 (body=%s)", ovStatus, ovRaw)
	}
	var ov appchannel.SafetyOverviewResponse
	if err := json.Unmarshal(ovRaw, &ov); err != nil {
		t.Fatalf("decode safety overview: %v", err)
	}
	if !ov.Stopped.On {
		t.Fatalf("GET /v1/app/safety stopped.on = false, want true")
	}
	if ov.Level.Mode != "auto_safe" || ov.Level.Text != "Ask about risky things" {
		t.Fatalf("GET /v1/app/safety level = %+v, want auto_safe / Ask about risky things", ov.Level)
	}

	mutStatus, _, mutRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"agent_id": "main",
	}, nil)
	if mutStatus != http.StatusLocked {
		t.Fatalf("POST /v1/app/sessions while halted status = %d, want 423 (body=%s)", mutStatus, mutRaw)
	}
	var errBody struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(mutRaw, &errBody); err != nil {
		t.Fatalf("decode locked error: %v", err)
	}
	if errBody.Error.Code != string(appchannel.ErrorCodeAuraStopped) {
		t.Fatalf("locked error code = %q, want %q", errBody.Error.Code, appchannel.ErrorCodeAuraStopped)
	}

	msgStatus, _, msgRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+createdSess.Session.ID+"/messages", tok, map[string]any{
		"text": "Are you still running?",
	}, nil)
	if msgStatus != http.StatusLocked {
		t.Fatalf("POST message while halted status = %d, want 423 (body=%s)", msgStatus, msgRaw)
	}
	rig.turns.mu.Lock()
	submitted := len(rig.turns.submitted)
	rig.turns.mu.Unlock()
	if submitted != 0 {
		t.Fatalf("turns submitted while halted = %d, want 0", submitted)
	}

	events, err := turnstore.NewSessionService(rig.db).ListEvents(t.Context(), createdSess.Session.ID, 0, 20)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	foundStoppedReply := false
	for _, ev := range events {
		if ev.Kind == turn.EventKindMessageCompleted && string(ev.Payload) != "" {
			var p struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(ev.Payload, &p) == nil && p.Text == halt.OwnerStoppedReply {
				foundStoppedReply = true
			}
		}
	}
	if !foundStoppedReply {
		t.Fatalf("expected fixed non-LLM stopped reply %q to be recorded in session history, got events=%+v", halt.OwnerStoppedReply, events)
	}

	noProofStatus, _, noProofRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/safety/resume", tok, map[string]any{}, nil)
	if noProofStatus != http.StatusForbidden {
		t.Fatalf("POST /v1/app/safety/resume without proof status = %d, want 403 (body=%s)", noProofStatus, noProofRaw)
	}

	issueResumeProof := func(t *testing.T, dID, cred string, key ed25519.PrivateKey) any {
		t.Helper()
		sha, shaErr := appchannel.ComputeSafetyResumePayloadSHA256(principal.OwnerID)
		if shaErr != nil {
			t.Fatalf("ComputeSafetyResumePayloadSHA256: %v", shaErr)
		}
		chalStatus, _, chalRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+appchannel.SafetyResumeOp+"/challenge", cred, map[string]any{
			"payload_sha256": sha,
		}, nil)
		if chalStatus != http.StatusOK {
			t.Fatalf("resume challenge while halted status = %d, want 200 (body=%s)", chalStatus, chalRaw)
		}
		var chal struct {
			Nonce string `json:"nonce"`
		}
		if err := json.Unmarshal(chalRaw, &chal); err != nil || chal.Nonce == "" {
			t.Fatalf("decode resume challenge: %v (%s)", err, chalRaw)
		}
		return signOperationUnlock(t, key, appchannel.SafetyResumeOp, dID, sha, sha, chal.Nonce)
	}

	resumeProof := issueResumeProof(t, devID, tok, priv)
	resumeStatus, _, resumeRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/safety/resume", tok, map[string]any{
		"unlock_proof": resumeProof,
	}, nil)
	if resumeStatus != http.StatusOK {
		t.Fatalf("POST /v1/app/safety/resume with proof status = %d, want 200 (body=%s)", resumeStatus, resumeRaw)
	}

	afterStatus, _, afterRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"agent_id": "main",
	}, nil)
	if afterStatus != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions after resume status = %d, want 201 (body=%s)", afterStatus, afterRaw)
	}
}

type stubConstitutionHaltedBridge struct {
	halted bool
}

func (b *stubConstitutionHaltedBridge) IsHalted(_ context.Context, _ string) (bool, error) {
	return b.halted, nil
}

func (b *stubConstitutionHaltedBridge) Halt(_ context.Context, _, _ string) error {
	b.halted = true
	return nil
}

func (b *stubConstitutionHaltedBridge) Resume(_ context.Context, _ string) (bool, error) {
	b.halted = false
	return false, nil
}

func TestSafetyResumeRequiresConfigAdminWhenConstitutionHalted(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	haltDB := openTestHaltDB(t)
	haltStore := halt.NewStore(haltDB, func() time.Time { return now })
	bridge := &stubConstitutionHaltedBridge{halted: true}
	haltGate := halt.NewCompositeGate(haltStore, bridge)
	haltSvc, err := halt.NewService(&halt.ServiceOptions{
		Store:        haltStore,
		Gate:         haltGate,
		Constitution: bridge,
	})
	if err != nil {
		t.Fatalf("halt.NewService: %v", err)
	}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Clock = func() time.Time { return now }
		opts.HaltGate = haltGate
		opts.Safety = &testSafetyService{halt: haltSvc}
	})
	_, approvalsOnlyTok, _ := rig.pairDevice(t, []string{"chat", "approvals"})
	st, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/safety/resume", approvalsOnlyTok, map[string]any{}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("POST /v1/app/safety/resume without config_admin while constitution halted = %d %s, want 403", st, raw)
	}
}
