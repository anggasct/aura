package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

type stubReviewerControl struct {
	mu      sync.Mutex
	rules   map[string]bool
	paused  bool
	revoked map[string]string
}

func (s *stubReviewerControl) UndoRule(_ context.Context, ruleID, _, _ string) (appchannel.ReviewerRuleUndoResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rules[ruleID]; !ok {
		return appchannel.ReviewerRuleUndoResult{}, fault.New(appchannel.ErrorCodeNotFound, "rule not found")
	}
	s.rules[ruleID] = false
	revokedAt := "2026-06-15T12:00:00Z"
	s.revoked[ruleID] = revokedAt
	return appchannel.ReviewerRuleUndoResult{
		RuleID:    ruleID,
		Enabled:   false,
		RevokedAt: revokedAt,
	}, nil
}

func (s *stubReviewerControl) Pause(_ context.Context, _ string) (appchannel.ReviewerPauseResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = true
	return appchannel.ReviewerPauseResult{
		Paused:   true,
		PausedAt: "2026-06-15T12:00:00Z",
	}, nil
}

func (s *stubReviewerControl) Resume(_ context.Context, _ string) (appchannel.ReviewerPauseResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = false
	return appchannel.ReviewerPauseResult{Paused: false}, nil
}

func TestAppAPIReviewerUndoAndPause(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newTestRig(t)
	ctrl := &stubReviewerControl{
		rules:   map[string]bool{"rvr_1": true},
		revoked: map[string]string{},
	}
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &appchannel.Config{Enabled: true, RequestsPerMinute: 120, MaxWSPerDevice: 4},
		Identity:         rig.identity,
		Store:            rig.store,
		ApprovalResolver: rig.resolver,
		Reviewer:         ctrl,
		Clock:            func() time.Time { return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	devID, cred, priv := rig.pairDevice(t, []string{appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin})

	undoReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/rules/rvr_1/undo", bytes.NewReader([]byte(`{"reason":"too broad"}`)))
	undoReq.Header.Set("Authorization", "Bearer "+cred)
	undoResp, err := http.DefaultClient.Do(undoReq)
	if err != nil {
		t.Fatalf("POST undo: %v", err)
	}
	var undoOut appchannel.ReviewerRuleUndoResult
	_ = json.NewDecoder(undoResp.Body).Decode(&undoOut)
	_ = undoResp.Body.Close()
	if undoResp.StatusCode != http.StatusOK || undoOut.RuleID != "rvr_1" || undoOut.Enabled {
		t.Fatalf("undo status=%d out=%+v", undoResp.StatusCode, undoOut)
	}

	missingReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/rules/rvr_missing/undo", http.NoBody)
	missingReq.Header.Set("Authorization", "Bearer "+cred)
	missingResp, err := http.DefaultClient.Do(missingReq)
	if err != nil {
		t.Fatalf("POST undo missing: %v", err)
	}
	_ = missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusNotFound {
		t.Fatalf("undo missing status=%d, want 404", missingResp.StatusCode)
	}

	pauseReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/pause", http.NoBody)
	pauseReq.Header.Set("Authorization", "Bearer "+cred)
	pauseResp, err := http.DefaultClient.Do(pauseReq)
	if err != nil {
		t.Fatalf("POST pause: %v", err)
	}
	var pauseOut appchannel.ReviewerPauseResult
	_ = json.NewDecoder(pauseResp.Body).Decode(&pauseOut)
	_ = pauseResp.Body.Close()
	if pauseResp.StatusCode != http.StatusOK || !pauseOut.Paused {
		t.Fatalf("pause status=%d out=%+v", pauseResp.StatusCode, pauseOut)
	}

	resumeNoProof, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/resume", http.NoBody)
	resumeNoProof.Header.Set("Authorization", "Bearer "+cred)
	noProofResp, err := http.DefaultClient.Do(resumeNoProof)
	if err != nil {
		t.Fatalf("POST resume without proof: %v", err)
	}
	_ = noProofResp.Body.Close()
	if noProofResp.StatusCode != http.StatusForbidden {
		t.Fatalf("resume without proof status=%d, want 403", noProofResp.StatusCode)
	}

	chalReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/resume/challenge", http.NoBody)
	chalReq.Header.Set("Authorization", "Bearer "+cred)
	chalResp, err := http.DefaultClient.Do(chalReq)
	if err != nil {
		t.Fatalf("POST resume challenge: %v", err)
	}
	var chal struct {
		DeviceID string `json:"device_id"`
		Nonce    string `json:"nonce"`
	}
	_ = json.NewDecoder(chalResp.Body).Decode(&chal)
	_ = chalResp.Body.Close()
	if chalResp.StatusCode != http.StatusOK || chal.Nonce == "" {
		t.Fatalf("resume challenge status=%d chal=%+v", chalResp.StatusCode, chal)
	}

	msg := []byte("aura-reviewer-resume-v1\x00" + devID + "\x00" + chal.Nonce)
	sig := ed25519.Sign(priv, msg)
	resumeBody, err := json.Marshal(struct {
		UnlockProof durable.ApprovalUnlockProof `json:"unlock_proof"`
	}{
		UnlockProof: durable.ApprovalUnlockProof{
			Nonce:        chal.Nonce,
			SigFormat:    appdevice.SigFormatEd25519,
			SignatureB64: base64.StdEncoding.EncodeToString(sig),
		},
	})
	if err != nil {
		t.Fatalf("marshal resumeBody: %v", err)
	}
	resumeReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/resume", bytes.NewReader(resumeBody))
	resumeReq.Header.Set("Authorization", "Bearer "+cred)
	resumeResp, err := http.DefaultClient.Do(resumeReq)
	if err != nil {
		t.Fatalf("POST resume with proof: %v", err)
	}
	var resumeOut appchannel.ReviewerPauseResult
	_ = json.NewDecoder(resumeResp.Body).Decode(&resumeOut)
	_ = resumeResp.Body.Close()
	if resumeResp.StatusCode != http.StatusOK || resumeOut.Paused {
		t.Fatalf("resume status=%d out=%+v", resumeResp.StatusCode, resumeOut)
	}

	replayReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/reviewer/resume", bytes.NewReader(resumeBody))
	replayReq.Header.Set("Authorization", "Bearer "+cred)
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("POST resume replay: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusForbidden {
		t.Fatalf("replayed resume status=%d, want 403", replayResp.StatusCode)
	}
}
