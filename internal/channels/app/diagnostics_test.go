package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testDiagnosticsService struct {
	store     *diagnostics.Store
	scrubber  *diagnostics.Scrubber
	mu        sync.Mutex
	promoted  map[string]string
	lastNote  string
	lastDevID string
}

func (s *testDiagnosticsService) Ingest(ctx context.Context, deviceID string, events []diagnostics.Report) (*appchannel.DiagnosticsIngestResult, error) {
	s.mu.Lock()
	s.lastDevID = deviceID
	s.mu.Unlock()
	out := &appchannel.DiagnosticsIngestResult{
		GroupIDs: make([]string, 0, len(events)),
		Outcomes: make([]diagnostics.IngestOutcome, 0, len(events)),
	}
	seen := map[string]struct{}{}
	for i := range events {
		oc, err := s.store.Record(ctx, deviceID, &events[i], s.scrubber)
		if err != nil {
			return nil, err
		}
		out.Accepted++
		if oc.Deduplicated {
			out.Deduplicated++
		}
		if _, exists := seen[oc.Group.ID]; !exists {
			seen[oc.Group.ID] = struct{}{}
			out.GroupIDs = append(out.GroupIDs, oc.Group.ID)
		}
		out.Outcomes = append(out.Outcomes, oc)
	}
	if sum, err := s.store.Summary(ctx, false); err == nil {
		out.OpenGroupsCount = sum.OpenGroups
	}
	return out, nil
}

func (s *testDiagnosticsService) List(ctx context.Context, filter diagnostics.ListFilter) (*appchannel.DiagnosticsListResponse, error) {
	page, err := s.store.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	summary, err := s.store.Summary(ctx, false)
	if err != nil {
		return nil, err
	}
	return &appchannel.DiagnosticsListResponse{
		Summary:        summary,
		HealthFindings: []health.Finding{{Component: health.ComponentClientErrors, Code: "ok", Status: health.StatusUp}},
		Groups:         page.Groups,
		NextCursor:     page.NextCursor,
	}, nil
}

func (s *testDiagnosticsService) Get(ctx context.Context, groupID string) (*appchannel.DiagnosticsDetailResponse, error) {
	g, evs, err := s.store.Get(ctx, groupID)
	if err != nil {
		return nil, err
	}
	return &appchannel.DiagnosticsDetailResponse{Group: g, Events: evs}, nil
}

func (s *testDiagnosticsService) SetStatus(ctx context.Context, groupID, status string) (diagnostics.ErrorGroup, int, error) {
	g, err := s.store.SetStatus(ctx, groupID, status)
	if err != nil {
		return diagnostics.ErrorGroup{}, 0, err
	}
	sum, _ := s.store.Summary(ctx, false)
	return g, sum.OpenGroups, nil
}

func (s *testDiagnosticsService) PromoteLimitation(ctx context.Context, groupID, note string) (diagnostics.ErrorGroup, string, error) {
	s.mu.Lock()
	s.lastNote = note
	if s.promoted == nil {
		s.promoted = map[string]string{}
	}
	entryID := "lim_" + groupID
	s.promoted[groupID] = entryID
	s.mu.Unlock()
	g, err := s.store.SetLimitationEntryID(ctx, groupID, entryID)
	if err != nil {
		return diagnostics.ErrorGroup{}, "", err
	}
	return g, entryID, nil
}

func (s *testDiagnosticsService) Delete(ctx context.Context, groupID string) (int, error) {
	if err := s.store.Delete(ctx, groupID); err != nil {
		return 0, err
	}
	sum, _ := s.store.Summary(ctx, false)
	return sum.OpenGroups, nil
}

type diagnosticsHTTPFixture struct {
	handler         *appchannel.Handler
	diagSvc         *testDiagnosticsService
	hub             *turn.SessionHub
	adminToken      string
	chatToken       string
	trustedToken    string
	notifyOnlyToken string
}

func newDiagnosticsHTTPFixture(t *testing.T, clock func() time.Time) *diagnosticsHTTPFixture {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema(), turnstore.Schema(), diagnostics.Schema())
	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clock})
	diagStore, err := diagnostics.NewStore(db, &diagnostics.StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("diagnostics.NewStore: %v", err)
	}
	diagSvc := &testDiagnosticsService{
		store:    diagStore,
		scrubber: diagnostics.NewScrubber(nil),
	}
	hub := turn.NewSessionHub(turn.SessionHubOptions{Clock: clock})
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.RequestsPerMinute = 100

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:      &cfg,
		Store:       devStore,
		Sessions:    &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Hub:         hub,
		Diagnostics: diagSvc,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	adminToken := issueTestDeviceToken(t, db, devStore, "owner-admin", string(principal.ClassOwner), []string{
		appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin,
	})
	chatToken := issueTestDeviceToken(t, db, devStore, "owner-chat", string(principal.ClassOwner), []string{
		appdevice.CapabilityChat,
	})
	trustedToken := issueTestDeviceToken(t, db, devStore, "trusted-user", string(principal.ClassTrusted), []string{
		appdevice.CapabilityChat,
	})
	notifyOnlyToken := issueTestDeviceToken(t, db, devStore, "owner-notify", string(principal.ClassOwner), []string{
		appdevice.CapabilityNotifications,
	})
	return &diagnosticsHTTPFixture{
		handler:         handler,
		diagSvc:         diagSvc,
		hub:             hub,
		adminToken:      adminToken,
		chatToken:       chatToken,
		trustedToken:    trustedToken,
		notifyOnlyToken: notifyOnlyToken,
	}
}

func issueTestDeviceToken(t *testing.T, db *sql.DB, store *appdevice.Store, ownerID, principalClass string, caps []string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	dev, tok, err := store.CreateBootstrapOwnerDevice(t.Context(), &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      ownerID,
		DeviceName:   ownerID,
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice(%s): %v", ownerID, err)
	}
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		t.Fatalf("marshal caps: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE app_device SET principal_class = ?, capabilities_json = ? WHERE id = ?`, principalClass, string(capsJSON), dev.ID); err != nil {
		t.Fatalf("update test device: %v", err)
	}
	return tok
}

func doDiagReq(t *testing.T, handler http.Handler, method, target, token string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestDiagnosticsHTTPEndpointsAuthCapsAndRateLimitIsolation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	fix := newDiagnosticsHTTPFixture(t, clock)
	handler, diagSvc, hub := fix.handler, fix.diagSvc, fix.hub
	adminToken, chatToken, trustedToken, notifyOnlyToken := fix.adminToken, fix.chatToken, fix.trustedToken, fix.notifyOnlyToken

	sub := hub.Subscribe(t.Context(), "owner-admin", "", 0)
	defer sub.Close()
	select {
	case <-sub.Frames():
	case <-time.After(time.Second):
		t.Fatal("expected initial resumed frame")
	}

	validPayload := []byte(`{"events":[{"client_platform":"web","kind":"render_crash","severity":"fatal","title":"White screen","message":"crash in settings"}]}`)

	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", "", validPayload); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", trustedToken, validPayload); rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-owner status = %d, want 401", rec.Code)
	}
	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", notifyOnlyToken, validPayload); rec.Code != http.StatusForbidden {
		t.Fatalf("owner without chat/config_admin status = %d, want 403", rec.Code)
	}

	oversized := `{"events":[{"client_platform":"web","kind":"api_error","severity":"error","title":"big","message":"` + strings.Repeat("a", 34<<10) + `"}]}`
	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", chatToken, []byte(oversized)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rec.Code)
	}

	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", chatToken, []byte(`{"events":[]}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty batch status = %d, want 400", rec.Code)
	}

	eleven := make([]diagnostics.Report, 11)
	for i := range eleven {
		eleven[i] = diagnostics.Report{
			ClientPlatform: diagnostics.PlatformWeb,
			Kind:           diagnostics.KindAPIError,
			Severity:       diagnostics.SeverityError,
			Title:          "err",
			Message:        "msg",
		}
	}
	elevenBytes, err := json.Marshal(appchannel.DiagnosticsIngestRequest{Events: eleven})
	if err != nil {
		t.Fatalf("marshal eleven batch: %v", err)
	}
	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", chatToken, elevenBytes); rec.Code != http.StatusBadRequest {
		t.Fatalf(">10 batch status = %d, want 400", rec.Code)
	}

	spoofed := []byte(`{"events":[{"device_id":"spoofed-dev","client_platform":"web","kind":"api_error","severity":"error","title":"spoof","message":"x"}]}`)
	if rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", chatToken, spoofed); rec.Code != http.StatusBadRequest {
		t.Fatalf("spoofed device_id field status = %d, want 400", rec.Code)
	}

	rec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", adminToken, validPayload)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	var ingestResp appchannel.DiagnosticsIngestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ingestResp); err != nil {
		t.Fatalf("decode ingest response: %v", err)
	}
	if ingestResp.Accepted != 1 || len(ingestResp.GroupIDs) != 1 {
		t.Fatalf("ingestResp = %+v", ingestResp)
	}
	groupID := ingestResp.GroupIDs[0]

	diagSvc.mu.Lock()
	recordedDevID := diagSvc.lastDevID
	diagSvc.mu.Unlock()
	if recordedDevID == "" || recordedDevID == "spoofed-dev" {
		t.Fatalf("expected server-derived device_id, got %q", recordedDevID)
	}

	select {
	case frame := <-sub.Frames():
		if frame.Stream != turn.HubStreamSystem || frame.Type != "diagnostics.client_error" {
			t.Fatalf("unexpected WS frame: stream=%s type=%s", frame.Stream, frame.Type)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("expected initial diagnostics.client_error WS broadcast")
	}

	for range 9 {
		r := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", adminToken, validPayload)
		if r.Code != http.StatusAccepted {
			t.Fatalf("burst ingest status = %d, want 202", r.Code)
		}
	}

	// Frames arrive in order, so a throttled broadcast would come before this one.
	hub.Publish("owner-admin", &turn.HubFrame{Stream: turn.HubStreamSystem, Type: "test.after_burst"})
	select {
	case frame := <-sub.Frames():
		if frame.Type != "test.after_burst" {
			t.Fatalf("expected throttled WS broadcast within 60s, got extra frame: %+v", frame)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no frame arrived after the burst")
	}

	if r := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", adminToken, validPayload); r.Code != http.StatusTooManyRequests {
		t.Fatalf("post-burst ingest status = %d, want 429", r.Code)
	}

	if sessRec := doDiagReq(t, handler, http.MethodGet, "/v1/app/sessions", adminToken, nil); sessRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions must not be starved by diagnosticsLimiter, got %d body=%s", sessRec.Code, sessRec.Body.String())
	}

	if listChatRec := doDiagReq(t, handler, http.MethodGet, "/v1/app/diagnostics/client-errors", chatToken, nil); listChatRec.Code != http.StatusForbidden {
		t.Fatalf("chat-only device listing diagnostics = %d, want 403", listChatRec.Code)
	}

	listRec := doDiagReq(t, handler, http.MethodGet, "/v1/app/diagnostics/client-errors?status=open&platform=web", adminToken, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET list status = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp appchannel.DiagnosticsListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Groups) != 1 || listResp.Groups[0].ID != groupID || len(listResp.HealthFindings) == 0 {
		t.Fatalf("listResp = %+v", listResp)
	}

	detailRec := doDiagReq(t, handler, http.MethodGet, "/v1/app/diagnostics/client-errors/"+groupID, adminToken, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET detail status = %d", detailRec.Code)
	}

	patchRec := doDiagReq(t, handler, http.MethodPatch, "/v1/app/diagnostics/client-errors/"+groupID, adminToken, []byte(`{"status":"resolved"}`))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d body=%s", patchRec.Code, patchRec.Body.String())
	}
	select {
	case frame := <-sub.Frames():
		if !strings.Contains(string(frame.Payload), `"status_changed"`) {
			t.Fatalf("expected status_changed WS frame, got %s", string(frame.Payload))
		}
	case <-time.After(time.Second):
		t.Fatal("expected status_changed WS broadcast")
	}

	advance(10 * time.Second)
	reopenRec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors", adminToken, validPayload)
	if reopenRec.Code != http.StatusAccepted {
		t.Fatalf("reopen ingest status = %d", reopenRec.Code)
	}
	select {
	case frame := <-sub.Frames():
		if !strings.Contains(string(frame.Payload), `"reopened"`) {
			t.Fatalf("expected reopened WS frame, got %s", string(frame.Payload))
		}
	case <-time.After(time.Second):
		t.Fatal("expected reopened WS broadcast")
	}

	promoteRec := doDiagReq(t, handler, http.MethodPost, "/v1/app/diagnostics/client-errors/"+groupID+"/promote-limitation", adminToken, []byte(`{"note":"reproduced on desktop"}`))
	if promoteRec.Code != http.StatusOK {
		t.Fatalf("promote status = %d body=%s", promoteRec.Code, promoteRec.Body.String())
	}
	var promoteResp appchannel.DiagnosticsPromoteResponse
	if err := json.Unmarshal(promoteRec.Body.Bytes(), &promoteResp); err != nil {
		t.Fatalf("decode promote response: %v", err)
	}
	if promoteResp.LimitationEntryID == "" || promoteResp.Group.LimitationEntryID != promoteResp.LimitationEntryID {
		t.Fatalf("promoteResp = %+v", promoteResp)
	}

	delRec := doDiagReq(t, handler, http.MethodDelete, "/v1/app/diagnostics/client-errors/"+groupID, adminToken, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d", delRec.Code)
	}
	select {
	case frame := <-sub.Frames():
		if !strings.Contains(string(frame.Payload), `"deleted"`) {
			t.Fatalf("expected deleted WS frame, got %s", string(frame.Payload))
		}
	case <-time.After(time.Second):
		t.Fatal("expected deleted WS broadcast")
	}
}
