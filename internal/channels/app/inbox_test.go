package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testInboxService struct {
	mu      sync.Mutex
	open    []appchannel.InboxItem
	settled []appchannel.InboxItem
	subs    []func(string)
	unsubs  int
}

func (s *testInboxService) Open(_ context.Context, req appchannel.InboxListRequest) (appchannel.InboxListResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.View == "done" {
		return appchannel.InboxListResponse{
			View:  "done",
			Needs: len(s.open),
			Items: append([]appchannel.InboxItem(nil), s.settled...),
		}, nil
	}
	var out []appchannel.InboxItem
	for i := range s.open {
		if req.SessionID == "" || s.open[i].SessionID == req.SessionID {
			out = append(out, s.open[i])
		}
	}
	if out == nil {
		out = []appchannel.InboxItem{}
	}
	return appchannel.InboxListResponse{
		View:  "needs",
		Needs: len(s.open),
		Items: out,
	}, nil
}

func (s *testInboxService) Count(_ context.Context, _ string) (appchannel.InboxCounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return appchannel.InboxCounts{Needs: len(s.open)}, nil
}

func (s *testInboxService) Get(_ context.Context, _, kind, id string) (appchannel.InboxItemResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.open {
		if s.open[i].Kind == kind && s.open[i].ID == id {
			cp := s.open[i]
			return appchannel.InboxItemResponse{Item: &cp, Settled: false}, nil
		}
	}
	for i := range s.settled {
		if s.settled[i].Kind == kind && s.settled[i].ID == id {
			cp := s.settled[i]
			return appchannel.InboxItemResponse{Item: &cp, Settled: true}, nil
		}
	}
	return appchannel.InboxItemResponse{}, fault.New(appchannel.ErrorCodeNotFound, "not found")
}

func (s *testInboxService) SessionNeedsCounts(_ context.Context, _ string) (map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int)
	for i := range s.open {
		if s.open[i].SessionID != "" {
			out[s.open[i].SessionID]++
		}
	}
	return out, nil
}

func (s *testInboxService) Subscribe(fn func(ownerID string)) func() {
	s.mu.Lock()
	s.subs = append(s.subs, fn)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.unsubs++
		s.mu.Unlock()
	}
}

func TestInboxEndpointsEffectsMarkAndWSCapabilityFiltering(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "inbox_app.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema(), effect.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ss := turnstore.NewSessionService(db)
	ts := turnstore.NewTurnStore(db)
	sess := &turn.Session{
		ID:      "sess-inbox-1",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  "app",
	}
	if err := ss.Create(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: ts, Clock: durable.RealClock()})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	prepared, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      sess.ID,
		TurnID:         "turn-unsure-1",
		EventSequence:  1,
		ToolCallID:     "call-1",
		IdempotencyKey: "idem-unsure-1",
		Provider:       "email",
		Operation:      "send",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"to":"bob@example.com"}`),
	})
	if err != nil {
		t.Fatalf("journal.Prepare: %v", err)
	}
	started, err := journal.Start(ctx, prepared.ID)
	if err != nil {
		t.Fatalf("journal.Start: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, started.ID, started.LeaseToken); err != nil {
		t.Fatalf("journal.MarkUnknown: %v", err)
	}
	oldTime := now.Add(-5 * time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, oldTime, oldTime, prepared.ID); err != nil {
		t.Fatalf("backdate effect: %v", err)
	}

	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	p256DER, err := x509.MarshalPKIXPublicKey(&p256Priv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	approverDev, approverTok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Phone Approver",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(p256DER),
		Capabilities: []string{appdevice.CapabilityApprovals, appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("create approver device: %v", err)
	}
	chatPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	chatDER, _ := x509.MarshalPKIXPublicKey(&chatPriv.PublicKey)
	chatDev, chatOnlyTok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Chat Only",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(chatDER),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("create chat-only device: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET capabilities_json = '["chat"]' WHERE id = ?`, chatDev.ID); err != nil {
		t.Fatalf("restrict chat-only device caps: %v", err)
	}

	d := now.Add(-time.Hour)
	inboxSvc := &testInboxService{
		open: []appchannel.InboxItem{
			{
				ID:        prepared.ID,
				Kind:      "unsure",
				Group:     "problem",
				Status:    "open",
				Title:     "Could not tell if email send finished",
				SessionID: sess.ID,
				CreatedAt: now.Add(-5 * time.Minute),
				Unsure: &appchannel.InboxUnsureDetail{
					IntentID: prepared.ID,
					ToolName: "email.send",
					State:    string(effect.StateUnknown),
				},
			},
		},
		settled: []appchannel.InboxItem{
			{
				ID:        "tok-done-1",
				Kind:      "permission",
				Group:     "waits",
				Status:    "approved",
				Title:     "Edited file",
				SessionID: sess.ID,
				CreatedAt: d,
				DecidedAt: &d,
			},
		},
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:       &cfg,
		Store:        devStore,
		Hub:          hub,
		Sessions:     &testSessionStore{db: db, ss: ss, ts: ts},
		Inbox:        inboxSvc,
		InboxEffects: journal,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	forbiddenReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox", http.NoBody)
	forbiddenReq.Header.Set("Authorization", "Bearer "+chatOnlyTok)
	forbiddenRec := httptest.NewRecorder()
	h.ServeHTTP(forbiddenRec, forbiddenReq)
	if forbiddenRec.Code != http.StatusForbidden {
		t.Fatalf("chat-only GET /v1/app/inbox status = %d, want 403", forbiddenRec.Code)
	}

	listReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox?session_id="+sess.ID, http.NoBody)
	listReq.Header.Set("Authorization", "Bearer "+approverTok)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/inbox status = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp appchannel.InboxListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode inbox list: %v", err)
	}
	if listResp.Needs != 1 || len(listResp.Items) != 1 || listResp.Items[0].ID != prepared.ID {
		t.Fatalf("unexpected inbox list: %+v", listResp)
	}

	sessReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/sessions", http.NoBody)
	sessReq.Header.Set("Authorization", "Bearer "+approverTok)
	sessRec := httptest.NewRecorder()
	h.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions status = %d", sessRec.Code)
	}
	var sessResp struct {
		Sessions []struct {
			ID       string `json:"id"`
			NeedsYou int    `json:"needs_you"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessResp); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(sessResp.Sessions) != 1 || sessResp.Sessions[0].NeedsYou != 1 {
		t.Fatalf("sessions needs_you = %+v, want 1", sessResp.Sessions)
	}

	getReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox/permission/tok-done-1", http.NoBody)
	getReq.Header.Set("Authorization", "Bearer "+approverTok)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/inbox/permission/tok-done-1 status = %d body=%s", getRec.Code, getRec.Body.String())
	}

	missingReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox/permission/tok-expired-old", http.NoBody)
	missingReq.Header.Set("Authorization", "Bearer "+approverTok)
	missingRec := httptest.NewRecorder()
	h.ServeHTTP(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("GET missing item status = %d, want 404", missingRec.Code)
	}

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/app/realtime"

	chatConn, chatResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + chatOnlyTok}},
	})
	if chatResp != nil && chatResp.Body != nil {
		_ = chatResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial chatOnly WS: %v", err)
	}
	t.Cleanup(func() { _ = chatConn.CloseNow() })

	appConn, appResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + approverTok}},
	})
	if appResp != nil && appResp.Body != nil {
		_ = appResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial approver WS: %v", err)
	}
	t.Cleanup(func() { _ = appConn.CloseNow() })

	noProofReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/effects/"+prepared.ID+"/mark", bytes.NewReader(mustJSON(t, map[string]any{
		"outcome": "succeeded",
	})))
	noProofReq.Header.Set("Authorization", "Bearer "+approverTok)
	noProofRec := httptest.NewRecorder()
	h.ServeHTTP(noProofRec, noProofReq)
	if noProofRec.Code != http.StatusForbidden {
		t.Fatalf("mark without unlock_proof status = %d, want 403", noProofRec.Code)
	}

	chalReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/effects/"+prepared.ID+"/challenge", bytes.NewReader(mustJSON(t, map[string]any{
		"outcome": "succeeded",
	})))
	chalReq.Header.Set("Authorization", "Bearer "+approverTok)
	chalRec := httptest.NewRecorder()
	h.ServeHTTP(chalRec, chalReq)
	if chalRec.Code != http.StatusOK {
		t.Fatalf("effect challenge status = %d body=%s", chalRec.Code, chalRec.Body.String())
	}
	var chal struct {
		Nonce         string `json:"nonce"`
		RequestDigest string `json:"request_digest"`
		PreviewDigest string `json:"preview_digest"`
	}
	if err := json.Unmarshal(chalRec.Body.Bytes(), &chal); err != nil {
		t.Fatalf("decode effect challenge: %v", err)
	}
	msg, err := appdevice.BuildOperationUnlockMessage("inbox.effect.mark", approverDev.ID, chal.RequestDigest, chal.PreviewDigest, chal.Nonce)
	if err != nil {
		t.Fatalf("BuildOperationUnlockMessage: %v", err)
	}
	msgHash := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p256Priv, msgHash[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}

	markReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/effects/"+prepared.ID+"/mark", bytes.NewReader(mustJSON(t, map[string]any{
		"outcome":        "succeeded",
		"request_digest": chal.RequestDigest,
		"preview_digest": chal.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         chal.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": base64.StdEncoding.EncodeToString(sig),
		},
	})))
	markReq.Header.Set("Authorization", "Bearer "+approverTok)
	markRec := httptest.NewRecorder()
	h.ServeHTTP(markRec, markReq)
	if markRec.Code != http.StatusOK {
		t.Fatalf("mark effect status = %d body=%s", markRec.Code, markRec.Body.String())
	}

	var reason string
	if err := db.QueryRowContext(ctx, `SELECT reason FROM effect_approval WHERE intent_id = ?`, prepared.ID).Scan(&reason); err != nil {
		t.Fatalf("query effect_approval: %v", err)
	}
	if reason != "owner checked" {
		t.Fatalf("effect_approval reason = %q, want %q", reason, "owner checked")
	}

	reMarkReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/effects/"+prepared.ID+"/mark", bytes.NewReader(mustJSON(t, map[string]any{
		"outcome": "succeeded",
		"unlock_proof": map[string]any{
			"nonce":         chal.Nonce,
			"sig_format":    appdevice.SigFormatASN1DER,
			"signature_b64": base64.StdEncoding.EncodeToString(sig),
		},
	})))
	reMarkReq.Header.Set("Authorization", "Bearer "+approverTok)
	reMarkRec := httptest.NewRecorder()
	h.ServeHTTP(reMarkRec, reMarkReq)
	if reMarkRec.Code != http.StatusConflict {
		t.Fatalf("re-mark settled effect status = %d, want 409", reMarkRec.Code)
	}

	readInboxChanged := func(c *websocket.Conn) turn.HubFrame {
		rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
		defer rcancel()
		for {
			_, raw, err := c.Read(rctx)
			if err != nil {
				t.Fatalf("read ws frame: %v", err)
			}
			var fr turn.HubFrame
			if err := json.Unmarshal(raw, &fr); err != nil {
				t.Fatalf("decode ws frame: %v", err)
			}
			if fr.Type == "resumed" {
				continue
			}
			return fr
		}
	}

	appFrame := readInboxChanged(appConn)
	chatFrame := readInboxChanged(chatConn)
	if appFrame.Stream != turn.HubStreamSystem || appFrame.Type != "inbox.changed" {
		t.Fatalf("app WS frame = %+v, want system inbox.changed", appFrame)
	}
	if chatFrame.Stream != turn.HubStreamSystem || chatFrame.Type != "inbox.changed" {
		t.Fatalf("chat WS frame = %+v, want system inbox.changed", chatFrame)
	}
	var appPayload, chatPayload map[string]int
	_ = json.Unmarshal(appFrame.Payload, &appPayload)
	_ = json.Unmarshal(chatFrame.Payload, &chatPayload)
	if appPayload["needs"] != 1 {
		t.Fatalf("approver device needs = %d, want 1", appPayload["needs"])
	}
	if chatPayload["needs"] != 0 {
		t.Fatalf("chat-only device received non-zero needs = %d", chatPayload["needs"])
	}

	foreignSess := &turn.Session{
		ID:      "sess-foreign-inbox",
		OwnerID: "foreign-owner",
		AgentID: "main",
		Origin:  "discord",
	}
	if err := ss.Create(ctx, foreignSess); err != nil {
		t.Fatalf("create foreign session: %v", err)
	}
	foreignPrep, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      foreignSess.ID,
		TurnID:         "turn-foreign",
		EventSequence:  1,
		ToolCallID:     "call-foreign",
		IdempotencyKey: "idem-foreign",
		Provider:       "email",
		Operation:      "send",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"to":"x@example.com"}`),
	})
	if err != nil {
		t.Fatalf("prepare foreign effect: %v", err)
	}
	foreignStarted, err := journal.Start(ctx, foreignPrep.ID)
	if err != nil {
		t.Fatalf("start foreign effect: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, foreignStarted.ID, foreignStarted.LeaseToken); err != nil {
		t.Fatalf("mark unknown foreign effect: %v", err)
	}
	foreignChalReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/effects/"+foreignPrep.ID+"/challenge", bytes.NewReader(mustJSON(t, map[string]any{
		"outcome": "succeeded",
	})))
	foreignChalReq.Header.Set("Authorization", "Bearer "+approverTok)
	foreignChalRec := httptest.NewRecorder()
	h.ServeHTTP(foreignChalRec, foreignChalReq)
	if foreignChalRec.Code != http.StatusForbidden {
		t.Fatalf("foreign effect challenge status = %d, want 403", foreignChalRec.Code)
	}

	h.Close()
	h.Close()
	inboxSvc.mu.Lock()
	unsubs := inboxSvc.unsubs
	inboxSvc.mu.Unlock()
	if unsubs != 1 {
		t.Fatalf("Handler.Close() called inboxUnsub %d times, want 1", unsubs)
	}
}
