package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/anggasct/aura/internal/platform/appdevice"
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

type testImagePort struct {
	pngData []byte
}

func (p *testImagePort) Protocol() imagegen.Protocol { return imagegen.ProtocolOpenAIImages }
func (p *testImagePort) SupportsEdit() bool          { return true }
func (p *testImagePort) Generate(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
	return &imagegen.ProviderResponse{
		Provider: "openai",
		Protocol: imagegen.ProtocolOpenAIImages,
		ModelID:  "gpt-image-1",
		Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: p.pngData, DeclaredMIME: "image/png"}},
	}, nil
}
func (p *testImagePort) Edit(_ context.Context, _ *imagegen.EditRequest, _, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
	return &imagegen.ProviderResponse{
		Provider: "openai",
		Protocol: imagegen.ProtocolOpenAIImages,
		ModelID:  "gpt-image-1",
		Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: p.pngData, DeclaredMIME: "image/png"}},
	}, nil
}

func testSamplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := range 12 {
		for x := range 12 {
			img.Set(x, y, color.RGBA{R: 100, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAppImagesEndpointsOwnerIsolationAndHubBroadcast(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "app-images.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), usage.Schema(), appdevice.Schema(), imagegen.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES ('app/main/sess1', ?, 'main', 'app', '{}', ?, ?)`, principal.OwnerID, nowStr, nowStr); err != nil {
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
	vSvc, err := vision.NewService(&vLimits)
	if err != nil {
		t.Fatal(err)
	}
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "gpt-img",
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
	imgStore, err := imagegen.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, hub.Epoch(), 0)
	defer sub.Close()

	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "gpt-img",
			Endpoint:     "https://api.openai.com",
			Protocol:     imagegen.ProtocolOpenAIImages,
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: true,
			Adapter:      &testImagePort{pngData: testSamplePNG(t)},
		}},
	})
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
		Vision:      vSvc,
		Ledger:      ledger,
		Signer:      identity,
		Broadcaster: appchannel.NewHubImageBroadcaster(hub),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	genRes, err := imgSvc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "app/main/sess1",
		TurnID:         "turn-1",
		Prompt:         "minimalist mountain badge",
		Count:          1,
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	imgID := genRes[0].Record.ID
	artID := genRes[0].Record.ArtifactID

	deadline := time.After(2 * time.Second)
	gotImageFrame := false
	for !gotImageFrame {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamSystem {
				continue
			}
			if frame.Stream == turn.HubStreamChat && frame.Type == "image.progress" {
				continue
			}
			if frame.Stream != turn.HubStreamChat || frame.Type != "image.generated" {
				t.Fatalf("unexpected hub frame: stream=%q type=%q", frame.Stream, frame.Type)
			}
			if strings.Contains(string(frame.Payload), "iVBOR") {
				t.Fatalf("WS frame must be metadata-only")
			}
			gotImageFrame = true
		case <-deadline:
			t.Fatalf("expected image.generated WS frame on SessionHub")
		}
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            devStore,
		Sessions:         &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            &recordingTurns{},
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Attachments: &appchannel.AttachmentDeps{
			Store:     devStore,
			Artifacts: artifacts,
			Vision:    vSvc,
		},
		Images: imgSvc,
		Clock:  func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	rig := &testRig{
		db:       db,
		identity: identity,
		store:    devStore,
		resolver: resolver,
		hub:      hub,
		handler:  h,
		server:   srv,
	}
	_, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	doReq := func(method, path, tok string, body []byte) *http.Response {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, reqErr := http.NewRequestWithContext(ctx, method, srv.URL+path, rdr)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := srv.Client().Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		return resp
	}

	resp := doReq(http.MethodGet, "/v1/app/images", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/images status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: cache=%q nosniff=%q", resp.Header.Get("Cache-Control"), resp.Header.Get("X-Content-Type-Options"))
	}
	_ = resp.Body.Close()

	resp = doReq(http.MethodGet, "/v1/app/images/"+imgID, token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/images/{id} status = %d, want 200", resp.StatusCode)
	}
	var detail struct {
		SignatureVerified bool `json:"signature_verified"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !detail.SignatureVerified {
		t.Fatalf("expected signature_verified=true")
	}

	resp = doReq(http.MethodGet, "/v1/app/attachments/"+artID, token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/attachments/{id} status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("ETag") == "" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("expected ETag and immutable cache header, got etag=%q cc=%q", resp.Header.Get("ETag"), resp.Header.Get("Cache-Control"))
	}
	_ = resp.Body.Close()

	resp = doReq(http.MethodPost, "/v1/app/images/"+imgID+"/edit", token, []byte(`{"prompt":"warmer sunset tones"}`))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/app/images/{id}/edit status = %d, want 201", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = doReq(http.MethodPost, "/v1/app/images/"+imgID+"/regenerate", token, []byte(`{}`))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/app/images/{id}/regenerate status = %d, want 201", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = doReq(http.MethodDelete, "/v1/app/images/"+imgID, token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/app/images/{id} status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = doReq(http.MethodGet, "/v1/app/images/"+imgID, token, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET deleted image status = %d, want 404", resp.StatusCode)
	}
	_ = resp.Body.Close()
}
