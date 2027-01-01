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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testInboxService struct {
	mu      sync.Mutex
	open    []appchannel.InboxItem
	settled []appchannel.InboxItem
	updates []appchannel.InboxItem
	about   map[string]appchannel.InboxAboutContext
	subs    []func(string)
	unsubs  int
	// holdMark makes MarkAnnounced last until its deadline, as behind a lock.
	holdMark bool
}

func (s *testInboxService) Open(_ context.Context, req appchannel.InboxListRequest) (appchannel.InboxListResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unseen := 0
	for i := range s.updates {
		if s.updates[i].Update != nil && s.updates[i].Update.Unseen {
			unseen++
		}
	}
	if req.View == "updates" {
		return appchannel.InboxListResponse{
			View:          "updates",
			Needs:         len(s.open),
			UpdatesUnseen: unseen,
			Items:         append([]appchannel.InboxItem(nil), s.updates...),
		}, nil
	}
	if req.View == "done" {
		return appchannel.InboxListResponse{
			View:          "done",
			Needs:         len(s.open),
			UpdatesUnseen: unseen,
			Items:         append([]appchannel.InboxItem(nil), s.settled...),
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
		View:          "needs",
		Needs:         len(s.open),
		UpdatesUnseen: unseen,
		Items:         out,
	}, nil
}

func (s *testInboxService) Count(ctx context.Context, _ string) (appchannel.InboxCounts, error) {
	if ctx.Err() != nil {
		return appchannel.InboxCounts{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unseen := 0
	for i := range s.updates {
		if s.updates[i].Update != nil && s.updates[i].Update.Unseen {
			unseen++
		}
	}
	return appchannel.InboxCounts{Needs: len(s.open), UpdatesUnseen: unseen}, nil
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
	for i := range s.updates {
		if s.updates[i].Kind == kind && s.updates[i].ID == id {
			cp := s.updates[i]
			settled := cp.Update != nil && !cp.Update.Unseen
			return appchannel.InboxItemResponse{Item: &cp, Settled: settled}, nil
		}
	}
	return appchannel.InboxItemResponse{}, fault.New(appchannel.ErrorCodeNotFound, "not found")
}

func (s *testInboxService) MarkUpdatesSeen(_ context.Context, ownerID string, ids []string, allBefore *time.Time) (int64, error) {
	s.mu.Lock()
	var changed int64
	now := time.Now().UTC()
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	for i := range s.updates {
		u := s.updates[i].Update
		if u == nil || !u.Unseen {
			continue
		}
		var match bool
		if allBefore != nil {
			match = !s.updates[i].CreatedAt.After(*allBefore)
		} else {
			_, match = idSet[s.updates[i].ID]
		}
		if match {
			u.Unseen = false
			u.SeenAt = &now
			s.updates[i].Status = "seen"
			changed++
		}
	}
	subs := slices.Clone(s.subs)
	s.mu.Unlock()
	if changed > 0 {
		for _, fn := range subs {
			fn(ownerID)
		}
	}
	return changed, nil
}

func (s *testInboxService) ResolveAbout(_ context.Context, ownerID, inboxUpdateID, automationID string) (appchannel.InboxAboutContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ownerID + ":update:" + inboxUpdateID
	if automationID != "" {
		key = ownerID + ":automation:" + automationID
	}
	ctx, ok := s.about[key]
	if !ok {
		return appchannel.InboxAboutContext{}, fault.New(appchannel.ErrorCodeNotFound, "referenced item not found")
	}
	return ctx, nil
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

func (s *testInboxService) MarkAnnounced(ctx context.Context, _ string) {
	if s.holdMark {
		<-ctx.Done()
	}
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

// awaitSubscribed waits until the server has subscribed a new socket. The dial
// returns before that, and a frame published in between does not reach it.
func awaitSubscribed(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("wait for the socket to be subscribed: %v", err)
		}
		var frame turn.HubFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("decode ws frame: %v", err)
		}
		if frame.Type == turn.HubTypeResumed {
			return
		}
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
	awaitSubscribed(t, chatConn)
	awaitSubscribed(t, appConn)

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
		rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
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

func TestInboxUpdatesSeenAndAboutMessages(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "inbox_updates_app.db")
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
		ID:      "main/app/about-sess-1",
		OwnerID: principal.OwnerID,
		AgentID: "main",
		Origin:  string(turn.OriginApp),
	}
	if err := ss.Create(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	chatPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	chatDER, _ := x509.MarshalPKIXPublicKey(&chatPriv.PublicKey)
	chatDev, chatTok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Chat Device",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(chatDER),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("create chat device: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET capabilities_json = '["chat"]' WHERE id = ?`, chatDev.ID); err != nil {
		t.Fatalf("restrict chat device caps: %v", err)
	}

	approvePriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approveDER, _ := x509.MarshalPKIXPublicKey(&approvePriv.PublicKey)
	approveDev, approveOnlyTok, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Approvals Only",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(approveDER),
		Capabilities: []string{appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("create approvals-only device: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET capabilities_json = '["approvals"]' WHERE id = ?`, approveDev.ID); err != nil {
		t.Fatalf("restrict approvals-only device caps: %v", err)
	}

	inboxSvc := &testInboxService{
		open: []appchannel.InboxItem{
			{
				ID:        "meeting_expiring:m-1",
				Kind:      "meeting_expiring",
				Group:     "update",
				Status:    "open",
				Title:     "Meeting notes expiring soon",
				Summary:   "Notes for Design Review expire soon.",
				CreatedAt: now,
			},
		},
		updates: []appchannel.InboxItem{
			{
				ID:        "upd_clean",
				Kind:      "update",
				Group:     "update",
				Status:    "open",
				Title:     "Your morning brief",
				Summary:   "Private full brief text",
				CreatedAt: now.Add(-10 * time.Minute),
				Update: &appchannel.InboxUpdateDetail{
					Kind:    "brief",
					Text:    "Private full brief text",
					Private: true,
					Unseen:  true,
				},
			},
			{
				ID:             "upd_outside",
				Kind:           "update",
				Group:          "update",
				Status:         "open",
				Title:          "Watch alert",
				Summary:        "External content alert",
				OutsideContent: true,
				CreatedAt:      now.Add(-5 * time.Minute),
				Update: &appchannel.InboxUpdateDetail{
					Kind:   "notice",
					Text:   "External content alert",
					Unseen: true,
				},
			},
		},
		about: map[string]appchannel.InboxAboutContext{
			principal.OwnerID + ":update:upd_clean": {
				Text:    "Referenced update\nTitle: Your morning brief\nContent:\nPrivate full brief text",
				Detail:  "inbox_update:upd_clean",
				Tainted: false,
			},
			principal.OwnerID + ":update:upd_outside": {
				Text:        "Referenced update\nTitle: Watch alert\nContent:\nExternal content alert",
				Detail:      "inbox_update:upd_outside",
				Tainted:     true,
				TaintSource: string(turn.TaintSourceInboxUpdate),
			},
			principal.OwnerID + ":automation:job_clean": {
				Text:    "Referenced automation\nName: Backup\nLast error: timeout",
				Detail:  "automation:job_clean",
				Tainted: false,
			},
			principal.OwnerID + ":automation:job_tainted": {
				Text:        "Referenced automation\nName: Digest\nLast error: fetch_failed",
				Detail:      "automation:job_tainted",
				Tainted:     true,
				TaintSource: string(turn.TaintSourceScheduleOrigin),
			},
		},
	}

	turns := &recordingTurns{}
	cmdReg, err := command.NewRegistry(command.Catalog(), command.Binding{
		Channel: appchannel.CommandChannel,
		Style:   command.StyleMessenger,
		Names:   []string{"help"},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	cmdDisp, err := command.NewDispatcher(cmdReg, &command.Ports{
		Sessions: fixedSessions{},
		Skills:   namedSkills{},
	}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Store:    devStore,
		Hub:      hub,
		Sessions: &testSessionStore{db: db, ss: ss, ts: ts},
		Turns:    turns,
		Commands: cmdDisp,
		Inbox:    inboxSvc,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(func() { h.Close() })

	updReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/inbox?view=updates", http.NoBody)
	updReq.Header.Set("Authorization", "Bearer "+chatTok)
	updRec := httptest.NewRecorder()
	h.ServeHTTP(updRec, updReq)
	if updRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/inbox?view=updates status = %d body=%s", updRec.Code, updRec.Body.String())
	}
	var listResp appchannel.InboxListResponse
	if err := json.Unmarshal(updRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal updates response: %v", err)
	}
	if listResp.UpdatesUnseen != 2 || len(listResp.Items) != 2 || listResp.Items[0].Update.Text != "Private full brief text" {
		t.Fatalf("unexpected updates list: %+v", listResp)
	}

	for _, itemPath := range []string{"/v1/app/inbox/update/upd_clean", "/v1/app/inbox/meeting_expiring/meeting_expiring:m-1"} {
		forbidReq := httptest.NewRequestWithContext(ctx, http.MethodGet, itemPath, http.NoBody)
		forbidReq.Header.Set("Authorization", "Bearer "+approveOnlyTok)
		forbidRec := httptest.NewRecorder()
		h.ServeHTTP(forbidRec, forbidReq)
		if forbidRec.Code != http.StatusForbidden {
			t.Fatalf("GET %s without chat cap status = %d, want 403", itemPath, forbidRec.Code)
		}

		allowReq := httptest.NewRequestWithContext(ctx, http.MethodGet, itemPath, http.NoBody)
		allowReq.Header.Set("Authorization", "Bearer "+chatTok)
		allowRec := httptest.NewRecorder()
		h.ServeHTTP(allowRec, allowReq)
		if allowRec.Code != http.StatusOK {
			t.Fatalf("GET %s with chat cap status = %d, want 200 body=%s", itemPath, allowRec.Code, allowRec.Body.String())
		}
	}

	seenForbiddenReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/seen", bytes.NewReader(mustJSON(t, map[string]any{
		"ids": []string{"upd_clean"},
	})))
	seenForbiddenReq.Header.Set("Authorization", "Bearer "+approveOnlyTok)
	seenForbiddenRec := httptest.NewRecorder()
	h.ServeHTTP(seenForbiddenRec, seenForbiddenReq)
	if seenForbiddenRec.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/app/inbox/seen without chat cap status = %d, want 403", seenForbiddenRec.Code)
	}

	seenBadBothReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/seen", bytes.NewReader(mustJSON(t, map[string]any{
		"ids":        []string{"upd_clean"},
		"all_before": now.Format(time.RFC3339Nano),
	})))
	seenBadBothReq.Header.Set("Authorization", "Bearer "+chatTok)
	seenBadBothRec := httptest.NewRecorder()
	h.ServeHTTP(seenBadBothRec, seenBadBothReq)
	if seenBadBothRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /v1/app/inbox/seen both ids and all_before status = %d, want 400", seenBadBothRec.Code)
	}

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/app/realtime"
	chatConn, chatResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + chatTok}}})
	if chatResp != nil && chatResp.Body != nil {
		_ = chatResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial chat ws: %v", err)
	}
	t.Cleanup(func() { _ = chatConn.Close(websocket.StatusNormalClosure, "") })
	approveConn, approveResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + approveOnlyTok}}})
	if approveResp != nil && approveResp.Body != nil {
		_ = approveResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial approve ws: %v", err)
	}
	t.Cleanup(func() { _ = approveConn.Close(websocket.StatusNormalClosure, "") })
	_, _, _ = chatConn.Read(ctx)
	_, _, _ = approveConn.Read(ctx)

	seenReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/inbox/seen", bytes.NewReader(mustJSON(t, map[string]any{
		"ids": []string{"upd_clean"},
	})))
	seenReq.Header.Set("Authorization", "Bearer "+chatTok)
	seenRec := httptest.NewRecorder()
	h.ServeHTTP(seenRec, seenReq)
	if seenRec.Code != http.StatusNoContent {
		t.Fatalf("POST /v1/app/inbox/seen status = %d body=%s", seenRec.Code, seenRec.Body.String())
	}

	readFrame := func(conn *websocket.Conn) turn.HubFrame {
		t.Helper()
		rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for {
			_, data, rErr := conn.Read(rCtx)
			if rErr != nil {
				t.Fatalf("read ws frame: %v", rErr)
			}
			var f turn.HubFrame
			if json.Unmarshal(data, &f) == nil && f.Stream == turn.HubStreamSystem && f.Type == "inbox.changed" {
				return f
			}
		}
	}
	chatFrame := readFrame(chatConn)
	approveFrame := readFrame(approveConn)
	var chatPayload, approvePayload map[string]int
	_ = json.Unmarshal(chatFrame.Payload, &chatPayload)
	_ = json.Unmarshal(approveFrame.Payload, &approvePayload)
	if chatPayload["updates_unseen"] != 1 {
		t.Fatalf("chat device updates_unseen = %d, want 1", chatPayload["updates_unseen"])
	}
	if approvePayload["updates_unseen"] != 0 {
		t.Fatalf("approvals-only device received non-zero updates_unseen = %d", approvePayload["updates_unseen"])
	}

	sendMsg := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/sessions/"+sess.ID+"/messages", bytes.NewReader(mustJSON(t, body)))
		req.Header.Set("Authorization", "Bearer "+chatTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := sendMsg(map[string]any{"text": "", "about": map[string]any{"inbox_update": "upd_clean"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty text with about status = %d, want 400", rec.Code)
	}
	if rec := sendMsg(map[string]any{"text": "hi", "about": map[string]any{"inbox_update": "upd_clean", "automation": "job_clean"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("both about keys status = %d, want 400", rec.Code)
	}
	if rec := sendMsg(map[string]any{"text": "hi", "about": map[string]any{}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty about object status = %d, want 400", rec.Code)
	}
	if rec := sendMsg(map[string]any{"text": "hi", "about": map[string]any{"inbox_update": "missing_id"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("missing about id status = %d, want 404", rec.Code)
	}

	orphanSessID := "main/app/orphan-about-check"
	for _, tc := range []struct {
		body map[string]any
		want int
	}{
		{body: map[string]any{"text": "", "about": map[string]any{"inbox_update": "upd_clean"}}, want: http.StatusBadRequest},
		{body: map[string]any{"text": "hi", "about": map[string]any{"inbox_update": "missing_id"}}, want: http.StatusNotFound},
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/sessions/"+orphanSessID+"/messages", bytes.NewReader(mustJSON(t, tc.body)))
		req.Header.Set("Authorization", "Bearer "+chatTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("orphan check status = %d, want %d body=%s", rec.Code, tc.want, rec.Body.String())
		}
		if _, gErr := ss.Get(ctx, orphanSessID); gErr == nil {
			t.Fatalf("invalid/missing about unexpectedly created orphan session %q", orphanSessID)
		}
	}

	if rec := sendMsg(map[string]any{"text": "/help explain this brief", "about": map[string]any{"inbox_update": "upd_clean"}}); rec.Code != http.StatusAccepted {
		t.Fatalf("slash text with about status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	if rec := sendMsg(map[string]any{"text": "What changed?", "about": map[string]any{"inbox_update": "upd_outside"}}); rec.Code != http.StatusAccepted {
		t.Fatalf("outside update about status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	if rec := sendMsg(map[string]any{"text": "Why did it fail?", "about": map[string]any{"automation": "job_clean"}}); rec.Code != http.StatusAccepted {
		t.Fatalf("clean automation about status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	if rec := sendMsg(map[string]any{"text": "Fix this schedule", "about": map[string]any{"automation": "job_tainted"}}); rec.Code != http.StatusAccepted {
		t.Fatalf("tainted automation about status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}

	turns.mu.Lock()
	submitted := append([]*turn.TurnRequest(nil), turns.submitted...)
	turns.mu.Unlock()
	if len(submitted) != 4 {
		t.Fatalf("submitted turns = %d, want 4", len(submitted))
	}

	if submitted[0].InputTainted || submitted[0].InputTaintSource != "" {
		t.Fatalf("clean update turn unexpectedly tainted: %+v", submitted[0])
	}
	if len(submitted[0].Parts) != 2 || submitted[0].Parts[0].Text != "/help explain this brief" || submitted[0].Parts[0].Source != "" || submitted[0].Parts[1].Source != runtimeingress.PartSourceInboxContext {
		t.Fatalf("unexpected clean update turn parts: %+v", submitted[0].Parts)
	}

	if !submitted[1].InputTainted || submitted[1].InputTaintSource != turn.TaintSourceInboxUpdate {
		t.Fatalf("outside update turn taint = (%v, %q), want (true, inbox_update)", submitted[1].InputTainted, submitted[1].InputTaintSource)
	}
	if submitted[1].Parts[0].Text != "What changed?" || submitted[1].Parts[1].Source != runtimeingress.PartSourceInboxContext {
		t.Fatalf("unexpected outside update turn parts: %+v", submitted[1].Parts)
	}

	if submitted[2].InputTainted || submitted[2].InputTaintSource != "" {
		t.Fatalf("clean automation turn unexpectedly tainted: %+v", submitted[2])
	}
	if !submitted[3].InputTainted || submitted[3].InputTaintSource != turn.TaintSourceScheduleOrigin {
		t.Fatalf("tainted automation turn taint = (%v, %q), want (true, schedule_origin)", submitted[3].InputTainted, submitted[3].InputTaintSource)
	}
}

func TestInboxChangedKeepsCountsWhenMarkAnnouncedIsHeldUp(t *testing.T) {
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true
	inboxSvc := &testInboxService{open: []appchannel.InboxItem{{ID: "waiting"}}, holdMark: true}
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{Config: &cfg, Hub: hub, Inbox: inboxSvc})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(func() { h.Close() })
	frames := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	t.Cleanup(frames.Close)

	inboxSvc.mu.Lock()
	subs := slices.Clone(inboxSvc.subs)
	inboxSvc.mu.Unlock()
	for _, notify := range subs {
		notify(principal.OwnerID)
	}

	timeout := time.After(5 * time.Second)
	for {
		select {
		case frame := <-frames.Frames():
			if frame.Type != "inbox.changed" {
				continue
			}
			if !strings.Contains(string(frame.Payload), `"needs":1`) {
				t.Fatalf("inbox.changed payload = %s, want needs 1", frame.Payload)
			}
			return
		case <-timeout:
			t.Fatal("no inbox.changed frame")
		}
	}
}
