package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

type viewsTestImagePort struct {
	pngData []byte
}

func (p *viewsTestImagePort) Protocol() imagegen.Protocol { return imagegen.ProtocolOpenAIImages }
func (p *viewsTestImagePort) SupportsEdit() bool          { return true }
func (p *viewsTestImagePort) Generate(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
	return &imagegen.ProviderResponse{
		Provider: "openai",
		Protocol: imagegen.ProtocolOpenAIImages,
		ModelID:  "gpt-image-1",
		Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: p.pngData, DeclaredMIME: "image/png"}},
	}, nil
}
func (p *viewsTestImagePort) Edit(_ context.Context, _ *imagegen.EditRequest, _, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
	return &imagegen.ProviderResponse{
		Provider: "openai",
		Protocol: imagegen.ProtocolOpenAIImages,
		ModelID:  "gpt-image-1",
		Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: p.pngData, DeclaredMIME: "image/png"}},
	}, nil
}

func viewsTestSamplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := range 24 {
		for x := range 24 {
			img.Set(x, y, color.RGBA{R: 90, G: 170, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type viewsHTTPTestRig struct {
	handler    *appchannel.Handler
	ownerToken string
	guestToken string
	canvasSvc  *canvas.Service
	imgSvc     *imagegen.DefaultService
	turnStore  *turnstore.TurnStore
	db         *sql.DB
}

func pairTestDeviceForViews(t *testing.T, h *appchannel.Handler, store *appdevice.Store, cards *durablesqlite.ApprovalCardStore, resolver *durablesqlite.ApprovalResolver, caps []string) (deviceID, token string) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	body, err := json.Marshal(map[string]any{
		"setup_code":             setupCode,
		"device_name":            "Test Phone",
		"platform":               "ios",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": caps,
		"match":                  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	redeemReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/pair/redeem", bytes.NewReader(body))
	redeemReq.Header.Set("Content-Type", "application/json")
	redeemRec := httptest.NewRecorder()
	h.ServeHTTP(redeemRec, redeemReq)
	if redeemRec.Code != http.StatusAccepted {
		t.Fatalf("pair redeem status=%d body=%s", redeemRec.Code, redeemRec.Body.String())
	}
	var redeemBody struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(redeemRec.Body.Bytes(), &redeemBody); err != nil {
		t.Fatalf("unmarshal redeem: %v", err)
	}
	openCards, err := cards.ListOpenCards(ctx, "", 10)
	if err != nil || len(openCards) == 0 {
		t.Fatalf("ListOpenCards: len=%d err=%v", len(openCards), err)
	}
	pairCard := &openCards[0]
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		DeviceLabel:     "CLI",
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing: %v", err)
	}
	stReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/pair/status/"+redeemBody.RequestID, http.NoBody)
	stReq.Header.Set("Authorization", "Bearer "+redeemBody.PollToken)
	stRec := httptest.NewRecorder()
	h.ServeHTTP(stRec, stReq)
	var statusBody struct {
		State      string `json:"state"`
		DeviceID   string `json:"device_id"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(stRec.Body.Bytes(), &statusBody); err != nil || statusBody.State != "approved" || statusBody.Credential == "" {
		t.Fatalf("pair status=%d body=%s", stRec.Code, stRec.Body.String())
	}
	return statusBody.DeviceID, statusBody.Credential
}

func newViewsHTTPTestRig(t *testing.T) *viewsHTTPTestRig {
	t.Helper()
	ctx := t.Context()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "app-views-images.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), usage.Schema(), appdevice.Schema(), imagegen.Schema(), canvas.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES ('app/main/s1', ?, 'main', 'app', '{}', ?, ?)`, principal.OwnerID, nowStr, nowStr); err != nil {
		t.Fatal(err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(tmp)
	if err != nil {
		t.Fatal(err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: devStore,
		SettlementHook: devStore,
	})

	artifacts := storage.NewArtifactStore(db, filepath.Join(tmp, "artifacts"), 50<<20)
	vLimits := vision.Limits{
		MaxEncodedBytes:      2 << 20,
		MaxPixels:            1024 * 1024,
		MaxDimension:         1024,
		DecodeTimeout:        5 * time.Second,
		MaxDecodeConcurrency: 4,
		MaxTransformMemory:   16 << 20,
		StripMetadata:        true,
		OrientNormalize:      true,
		TransformVersion:     vision.CurrentTransformVersion,
		Now:                  func() time.Time { return now },
	}
	visionSvc, err := vision.NewService(&vLimits)
	if err != nil {
		t.Fatal(err)
	}
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "gpt-image-1",
		Currency:           "USD",
		MicrosPerImage:     40000,
		MaxReservationRate: 100,
		EffectiveFrom:      time.Unix(0, 0),
	}); err != nil {
		t.Fatal(err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Currency: "USD",
		Pools: &usage.PoolCaps{
			ImageGenDailyMicros:       500000,
			ImageGenMonthlyMicros:     5000000,
			ImageGenDailyCount:        20,
			ImageGenMaxMicrosPerImage: 250000,
			ImageGenMaxPerRequest:     4,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "gpt-image-1",
			Endpoint:     "https://api.openai.com",
			Protocol:     imagegen.ProtocolOpenAIImages,
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: true,
			Adapter:      &viewsTestImagePort{pngData: viewsTestSamplePNG(t)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	imgStore, err := imagegen.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	imgCfg := imagegen.Default()
	imgCfg.Enabled = true
	imgSvc, err := imagegen.NewService(&imagegen.ServiceDeps{
		Config:      imgCfg,
		Router:      router,
		Store:       imgStore,
		Artifacts:   artifacts,
		Vision:      visionSvc,
		Ledger:      ledger,
		Signer:      identity,
		StorageRoot: filepath.Join(tmp, "artifacts"),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	canvasStore, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	canvasSvc, err := canvas.NewService(&canvas.ServiceDeps{
		Store: canvasStore,
		Now:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	ts := turnstore.NewTurnStore(db)
	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            devStore,
		Sessions:         &appSessionStoreAdapter{db: db, ss: turnstore.NewSessionService(db), ts: ts},
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Attachments: &appchannel.AttachmentDeps{
			Store:     devStore,
			Artifacts: artifacts,
			Vision:    visionSvc,
		},
		Views:  newAppViewsServiceAdapter(canvasSvc),
		Images: imgSvc,
		Clock:  func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	_, ownerToken := pairTestDeviceForViews(t, h, devStore, approvalStore, resolver, []string{appdevice.CapabilityChat, appdevice.CapabilityCanvas})
	guestDevID, guestToken := pairTestDeviceForViews(t, h, devStore, approvalStore, resolver, []string{appdevice.CapabilityChat, appdevice.CapabilityCanvas})
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET principal_class = 'trusted' WHERE id = ?`, guestDevID); err != nil {
		t.Fatalf("update non-owner device class: %v", err)
	}

	return &viewsHTTPTestRig{
		handler:    h,
		ownerToken: ownerToken,
		guestToken: guestToken,
		canvasSvc:  canvasSvc,
		imgSvc:     imgSvc,
		turnStore:  ts,
		db:         db,
	}
}

func (r *viewsHTTPTestRig) do(t *testing.T, method, path, token string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != nil {
		req = httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.handler.ServeHTTP(rec, req)
	return rec
}

func TestSavedViewsListPayloadBudgetAndETag(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newViewsHTTPTestRig(t)

	for i := range 200 {
		if _, err := rig.canvasSvc.KeepView(ctx, &canvas.KeepSavedViewInput{
			OwnerID:   principal.OwnerID,
			Title:     fmt.Sprintf("View %03d", i),
			Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","headers":["A","B"],"rows":[["x","1"],["y","2"]]}}`),
		}); err != nil {
			t.Fatalf("KeepView %d: %v", i, err)
		}
	}

	rec := rig.do(t, http.MethodGet, "/v1/app/views?limit=200", rig.ownerToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/views = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= 65536 {
		t.Fatalf("200 views list JSON size = %d bytes, want < 65536", rec.Body.Len())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected strong ETag header on GET /v1/app/views")
	}

	req2 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/views?limit=200", http.NoBody)
	req2.Header.Set("Authorization", "Bearer "+rig.ownerToken)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	rig.handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("GET /v1/app/views with matching If-None-Match = %d, want 304", rec2.Code)
	}
}

func TestImageThumbnailPipelineAndCacheHeaders(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newViewsHTTPTestRig(t)

	results, err := rig.imgSvc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "app/main/s1",
		Prompt:         "bright sun logo",
		Count:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	imgID := results[0].Record.ID

	rec := rig.do(t, http.MethodGet, "/v1/app/images/"+imgID+"/thumbnail", rig.ownerToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET thumbnail = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=3600, immutable" {
		t.Fatalf("thumbnail Cache-Control = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("thumbnail X-Content-Type-Options = %q", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("thumbnail ETag missing")
	}

	reqCross := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/images/"+imgID+"/thumbnail", http.NoBody)
	reqCross.Header.Set("Authorization", "Bearer "+rig.ownerToken)
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	recCross := httptest.NewRecorder()
	rig.handler.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site thumbnail GET = %d, want 403", recCross.Code)
	}

	req304 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/images/"+imgID+"/thumbnail", http.NoBody)
	req304.Header.Set("Authorization", "Bearer "+rig.ownerToken)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	rig.handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("thumbnail conditional GET = %d, want 304", rec304.Code)
	}

	listRec := rig.do(t, http.MethodGet, "/v1/app/images?q=sun", rig.ownerToken, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/images?q=sun = %d: %s", listRec.Code, listRec.Body.String())
	}
	if !strings.Contains(listRec.Body.String(), `"thumbnail_url":"/v1/app/images/`+imgID+`/thumbnail"`) || !strings.Contains(listRec.Body.String(), `"prompt_text":"bright sun logo"`) {
		t.Fatalf("extended imageGalleryCard fields missing: %s", listRec.Body.String())
	}
}

func TestGeneratedImageSurvivesChatDeleteAndAllowsDownloadEditRegenerate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newViewsHTTPTestRig(t)

	results, err := rig.imgSvc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "app/main/s1",
		Prompt:         "watercolor forest",
		Count:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	imgRec := results[0].Record

	if _, err := rig.turnStore.DeleteOwnerSession(ctx, &turnstore.DeleteSessionRequest{
		OwnerID:   principal.OwnerID,
		SessionID: "app/main/s1",
	}); err != nil {
		t.Fatalf("DeleteOwnerSession: %v", err)
	}

	fileRec := rig.do(t, http.MethodGet, "/v1/app/images/"+imgRec.ID+"/file", rig.ownerToken, nil)
	if fileRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/images/{id}/file after chat delete = %d: %s", fileRec.Code, fileRec.Body.String())
	}

	attRec := rig.do(t, http.MethodGet, "/v1/app/attachments/"+imgRec.ArtifactID, rig.ownerToken, nil)
	if attRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/attachments/{artifact_id} fallback after chat delete = %d: %s", attRec.Code, attRec.Body.String())
	}

	editRec := rig.do(t, http.MethodPost, "/v1/app/images/"+imgRec.ID+"/edit", rig.ownerToken, []byte(`{"prompt":"make it darker"}`))
	if editRec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/app/images/{id}/edit after chat delete = %d: %s", editRec.Code, editRec.Body.String())
	}

	regenRec := rig.do(t, http.MethodPost, "/v1/app/images/"+imgRec.ID+"/regenerate", rig.ownerToken, []byte(`{}`))
	if regenRec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/app/images/{id}/regenerate after chat delete = %d: %s", regenRec.Code, regenRec.Body.String())
	}
}

func TestImageGenOwnerOnlyACLAndViewExportHeaders(t *testing.T) {
	t.Parallel()
	rig := newViewsHTTPTestRig(t)

	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/app/images"},
		{http.MethodGet, "/v1/app/images/estimate"},
		{http.MethodGet, "/v1/app/views"},
		{http.MethodPost, "/v1/app/views"},
	} {
		rec := rig.do(t, ep.method, ep.path, rig.guestToken, nil)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Fatalf("non-owner %s %s = %d, want 401 or 403", ep.method, ep.path, rec.Code)
		}
	}

	estRec := rig.do(t, http.MethodGet, "/v1/app/images/estimate?operation=generate&count=1", rig.ownerToken, nil)
	if estRec.Code != http.StatusOK {
		t.Fatalf("owner GET /v1/app/images/estimate = %d: %s", estRec.Code, estRec.Body.String())
	}
	if !strings.Contains(estRec.Body.String(), `"estimated_cost_micros"`) {
		t.Fatalf("estimate response missing fields: %s", estRec.Body.String())
	}

	expView, err := rig.canvasSvc.KeepView(t.Context(), &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Export Check",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"table","headers":["Col"],"rows":[["=1+1"]]}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	expRec := rig.do(t, http.MethodGet, "/v1/app/views/"+expView.View.ID+"/export?format=csv", rig.ownerToken, nil)
	if expRec.Code != http.StatusOK {
		t.Fatalf("GET export csv = %d: %s", expRec.Code, expRec.Body.String())
	}
	if !strings.Contains(expRec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("export missing Content-Disposition attachment: %q", expRec.Header().Get("Content-Disposition"))
	}
	if expRec.Header().Get("X-Content-Type-Options") != "nosniff" || expRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("export headers wrong: nosniff=%q cache=%q", expRec.Header().Get("X-Content-Type-Options"), expRec.Header().Get("Cache-Control"))
	}
}
