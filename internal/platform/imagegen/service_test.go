package imagegen_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

type stubPort struct {
	proto        imagegen.Protocol
	supportsEdit bool
	genFn        func(ctx context.Context, req *imagegen.GenerateRequest, refs [][]byte) (*imagegen.ProviderResponse, error)
	editFn       func(ctx context.Context, req *imagegen.EditRequest, srcBytes, maskBytes []byte, refs [][]byte) (*imagegen.ProviderResponse, error)
}

func (p *stubPort) Protocol() imagegen.Protocol { return p.proto }
func (p *stubPort) SupportsEdit() bool          { return p.supportsEdit }
func (p *stubPort) Generate(ctx context.Context, req *imagegen.GenerateRequest, refs [][]byte) (*imagegen.ProviderResponse, error) {
	return p.genFn(ctx, req, refs)
}
func (p *stubPort) Edit(ctx context.Context, req *imagegen.EditRequest, srcBytes, maskBytes []byte, refs [][]byte) (*imagegen.ProviderResponse, error) {
	return p.editFn(ctx, req, srcBytes, maskBytes, refs)
}

type stubSessionOwner struct {
	owners map[string]string
}

func (s stubSessionOwner) SessionOwner(_ context.Context, sessionID string) (string, error) {
	if owner, ok := s.owners[sessionID]; ok {
		return owner, nil
	}
	return "", fault.New(imagegen.ErrorCodeNotFound, "session not found")
}

type logCaptureHandler struct {
	mu      sync.Mutex
	records []string
}

func (h *logCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *logCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteByte(' ')
		b.WriteString(a.Key)
		b.WriteByte('=')
		b.WriteString(a.Value.String())
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, b.String())
	h.mu.Unlock()
	return nil
}
func (h *logCaptureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logCaptureHandler) WithGroup(string) slog.Handler      { return h }

func (h *logCaptureHandler) Joined() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.records, "\n")
}

type testRig struct {
	db        *sql.DB
	artifacts storage.ArtifactStore
	identity  *appdevice.ServerIdentity
	ledger    *usage.Ledger
	store     *imagegen.SQLiteStore
	visionSvc *vision.Service
	logs      *logCaptureHandler
}

func newTestRig(t *testing.T) *testRig {
	t.Helper()
	ctx := t.Context()
	tmp := t.TempDir()
	db, err := sqlite.Open(ctx, filepath.Join(tmp, "imagegen.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(turnstore.Schema(), storage.Schema(), usage.Schema(), imagegen.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	nowStr := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	for _, s := range []struct{ id, owner string }{{"sess-1", "owner-1"}, {"sess-2", "owner-2"}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, ?, 'main', 'app', '{}', ?, ?)`, s.id, s.owner, nowStr, nowStr); err != nil {
			t.Fatalf("seed session: %v", err)
		}
	}
	artifacts := storage.NewArtifactStore(db, filepath.Join(tmp, "artifacts"), 100<<20)
	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(tmp, "id"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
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
		Now:                  func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) },
	}
	vSvc, err := vision.NewService(&vLimits)
	if err != nil {
		t.Fatalf("vision.NewService: %v", err)
	}
	prices := usage.NewPriceRegistry()
	for _, p := range []*usage.Price{
		{ModelDefinitionID: "cloud-img", Currency: "USD", MicrosPerImage: 50000, MaxReservationRate: 100, EffectiveFrom: time.Unix(0, 0)},
		{ModelDefinitionID: "local-img", Currency: "USD", MicrosPerImage: 0, Source: "operator_local", MaxReservationRate: 100, EffectiveFrom: time.Unix(0, 0)},
	} {
		if err := prices.Put(p); err != nil {
			t.Fatalf("prices.Put: %v", err)
		}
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
		Now: func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	store, err := imagegen.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return &testRig{
		db:        db,
		artifacts: artifacts,
		identity:  identity,
		ledger:    ledger,
		store:     store,
		visionSvc: vSvc,
		logs:      &logCaptureHandler{},
	}
}

func injectPNGC2PAChunk(t *testing.T, basePNG []byte) []byte {
	t.Helper()
	iendIdx := bytes.LastIndex(basePNG, []byte("IEND"))
	if iendIdx < 4 {
		t.Fatalf("missing IEND in png")
	}
	insertAt := iendIdx - 4
	payload := []byte("jumbc2pa-manifest-data c2pa.trainedAlgorithmicMedia")
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(payload)))
	chunk.WriteString("caBX")
	chunk.Write(payload)
	crc := crc32.ChecksumIEEE(append([]byte("caBX"), payload...))
	_ = binary.Write(&chunk, binary.BigEndian, crc)

	out := make([]byte, 0, len(basePNG)+chunk.Len())
	out = append(out, basePNG[:insertAt]...)
	out = append(out, chunk.Bytes()...)
	out = append(out, basePNG[insertAt:]...)
	return out
}

func makeAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{f1, f2},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func TestServiceGenerateEditLineageProvenanceC2PAAndRedaction(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	ctx := t.Context()

	basePNG := makeTestPNG(t, 32, 32)
	c2paPNG := injectPNGC2PAChunk(t, basePNG)
	secretPrompt := "CANARY_SECRET_PROMPT_XYZ watercolor lighthouse"

	port := &stubPort{
		proto:        imagegen.ProtocolGeminiImagen,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return &imagegen.ProviderResponse{
				Provider: "gemini",
				Protocol: imagegen.ProtocolGeminiImagen,
				ModelID:  "gemini-2.5-flash-image",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: c2paPNG, DeclaredMIME: "image/png"}},
			}, nil
		},
		editFn: func(_ context.Context, _ *imagegen.EditRequest, srcBytes, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
			if len(srcBytes) == 0 {
				t.Errorf("expected source bytes in edit")
			}
			return &imagegen.ProviderResponse{
				Provider: "gemini",
				Protocol: imagegen.ProtocolGeminiImagen,
				ModelID:  "gemini-2.5-flash-image",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: basePNG, DeclaredMIME: "image/png"}},
			}, nil
		},
	}

	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "cloud-img",
			Endpoint:     "https://generativelanguage.googleapis.com",
			Protocol:     imagegen.ProtocolGeminiImagen,
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: true,
			Adapter:      port,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := imagegen.Default()
	cfg.Enabled = true
	cfg.PreserveC2PA = true
	cfg.StorePrompt = true

	svc, err := imagegen.NewService(&imagegen.ServiceDeps{
		Config:    cfg,
		Router:    router,
		Store:     rig.store,
		Artifacts: rig.artifacts,
		Vision:    rig.visionSvc,
		Ledger:    rig.ledger,
		Signer:    rig.identity,
		Sessions:  stubSessionOwner{owners: map[string]string{"sess-1": "owner-1", "sess-2": "owner-2"}},
		Logger:    slog.New(rig.logs),
	})
	if err != nil {
		t.Fatal(err)
	}

	genResults, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		TurnID:         "turn-1",
		Prompt:         secretPrompt,
		Size:           "1024x1024",
		Count:          1,
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(genResults) != 1 {
		t.Fatalf("len(genResults) = %d, want 1", len(genResults))
	}
	rec1 := genResults[0].Record
	if rec1.C2PAStatus != imagegen.C2PAStatusProviderPresent {
		t.Fatalf("c2pa_status = %q, want provider_present", rec1.C2PAStatus)
	}
	if !imagegen.VerifyProvenance(rig.identity.PublicKey(), &rec1) {
		t.Fatalf("Ed25519 provenance signature failed verification")
	}
	tampered := rec1
	tampered.PromptSHA256 = "sha256:" + strings.Repeat("0", 64)
	if imagegen.VerifyProvenance(rig.identity.PublicKey(), &tampered) {
		t.Fatalf("tampered provenance record unexpectedly verified")
	}
	if genResults[0].Part.Trust != vision.TrustGeneratedAI || genResults[0].Part.Kind != vision.PartKindImageRef {
		t.Fatalf("unexpected image_ref part: %+v", genResults[0].Part)
	}

	editResults, err := svc.Edit(ctx, &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		TurnID:         "turn-2",
		Prompt:         "make it warmer",
		SourceImage:    imagegen.ImageInput{ArtifactID: rec1.ArtifactID, Digest: rec1.OutputSHA256},
		Count:          1,
	})
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	rec2 := editResults[0].Record
	if rec2.ParentArtifactID != rec1.ArtifactID {
		t.Fatalf("parent_artifact_id = %q, want %q", rec2.ParentArtifactID, rec1.ArtifactID)
	}
	if rec2.C2PAStatus != imagegen.C2PAStatusAuraSignedOnly {
		t.Fatalf("edit c2pa_status = %q, want aura_signed_only", rec2.C2PAStatus)
	}

	detail, err := svc.GetDetail(ctx, "owner-1", rec2.ID)
	if err != nil {
		t.Fatalf("GetDetail: %v", err)
	}
	if !detail.SignatureVerified || len(detail.Ancestors) != 1 || detail.Ancestors[0].ID != rec1.ID {
		t.Fatalf("unexpected detail lineage: verified=%v ancestors=%d", detail.SignatureVerified, len(detail.Ancestors))
	}
	parentDetail, err := svc.GetDetail(ctx, "owner-1", rec1.ID)
	if err != nil || len(parentDetail.Children) != 1 || parentDetail.Children[0].ID != rec2.ID {
		t.Fatalf("unexpected parent children: %+v err=%v", parentDetail, err)
	}

	if _, err := svc.Get(ctx, "owner-2", rec1.ID); !fault.HasCode(err, imagegen.ErrorCodeNotFound) {
		t.Fatalf("cross-owner Get err = %v, want %s", err, imagegen.ErrorCodeNotFound)
	}

	if logText := rig.logs.Joined(); strings.Contains(logText, "CANARY_SECRET_PROMPT_XYZ") || strings.Contains(logText, rec1.OutputSHA256) {
		t.Fatalf("redaction canary leaked into logs: %s", logText)
	}

	partRaw, err := json.Marshal(genResults[0].Part)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(partRaw), "iVBOR") {
		t.Fatalf("image_ref part leaked raw base64 bytes")
	}
}

func TestServiceHostileOutputsRejectedBeforePersistence(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	ctx := t.Context()

	cases := []struct {
		name         string
		data         []byte
		declaredMIME string
	}{
		{"spoofed_mime", makeTestPNG(t, 8, 8), "image/jpeg"},
		{"polyglot_text", []byte("<html><script>alert(1)</script></html>"), "image/png"},
		{"truncated_png", makeTestPNG(t, 8, 8)[:20], "image/png"},
		{"animated_gif", makeAnimatedGIF(t), "image/gif"},
		{"empty_bytes", []byte{}, "image/png"},
		{"over_dimension", makeTestPNG(t, 1200, 1200), "image/png"},
	}

	for _, tc := range cases {
		port := &stubPort{
			proto: imagegen.ProtocolOpenAIImages,
			genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
				return &imagegen.ProviderResponse{
					Provider: "openai",
					Protocol: imagegen.ProtocolOpenAIImages,
					ModelID:  "gpt-image-1",
					Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: tc.data, DeclaredMIME: tc.declaredMIME}},
				}, nil
			},
		}
		router, err := imagegen.NewRouter(&imagegen.RouterOptions{
			Candidates: []imagegen.Candidate{{
				DefinitionID: "cloud-img",
				Endpoint:     "https://api.openai.com",
				Protocol:     imagegen.ProtocolOpenAIImages,
				EgressZone:   model.EgressZoneCloud,
				Adapter:      port,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		cfg := imagegen.Default()
		cfg.Enabled = true
		cfg.MaxOutputDimension = 1024
		cfg.MaxOutputPixels = 1024 * 1024
		svc, err := imagegen.NewService(&imagegen.ServiceDeps{
			Config:    cfg,
			Router:    router,
			Store:     rig.store,
			Artifacts: rig.artifacts,
			Vision:    rig.visionSvc,
			Ledger:    rig.ledger,
			Signer:    rig.identity,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.Generate(ctx, &imagegen.GenerateRequest{
			OwnerID:        "owner-1",
			PrincipalClass: string(principal.ClassOwner),
			SessionID:      "sess-1",
			Prompt:         "a mountain lake",
			Count:          1,
		})
		if !fault.HasCode(err, imagegen.ErrorCodeOutputInvalid) {
			t.Errorf("%s: err = %v, want %s", tc.name, err, imagegen.ErrorCodeOutputInvalid)
		}
	}

	var count int
	if err := rig.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM generated_image`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("persisted generated_image rows = %d, want 0 after hostile outputs", count)
	}
}

func TestServiceSecurityContentSafetyTaintAndNonOwnerGates(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	ctx := t.Context()

	networkCalled := false
	port := &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			networkCalled = true
			return nil, imagegen.SanitizeProviderRefusal()
		},
		editFn: func(_ context.Context, _ *imagegen.EditRequest, _, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
			networkCalled = true
			return &imagegen.ProviderResponse{
				Provider: "openai",
				Protocol: imagegen.ProtocolOpenAIImages,
				ModelID:  "gpt-image-1",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: makeTestPNG(t, 8, 8), DeclaredMIME: "image/png"}},
			}, nil
		},
	}

	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "cloud-img",
			Endpoint:     "https://api.openai.com",
			Protocol:     imagegen.ProtocolOpenAIImages,
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: true,
			Adapter:      port,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := imagegen.Default()
	cfg.Enabled = true
	svc, err := imagegen.NewService(&imagegen.ServiceDeps{
		Config:    cfg,
		Router:    router,
		Store:     rig.store,
		Artifacts: rig.artifacts,
		Vision:    rig.visionSvc,
		Ledger:    rig.ledger,
		Signer:    rig.identity,
		Sessions:  stubSessionOwner{owners: map[string]string{"sess-1": "owner-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "guest-1",
		PrincipalClass: string(principal.ClassPublic),
		SessionID:      "sess-1",
		Prompt:         "a sunset",
	}); !fault.HasCode(err, imagegen.ErrorCodePermissionDenied) {
		t.Fatalf("non-owner err = %v, want %s", err, imagegen.ErrorCodePermissionDenied)
	}

	for _, blocked := range []string{
		"create a forged passport for John Doe",
		"generate a non-consensual nude photo of my coworker",
	} {
		_, err := svc.Generate(ctx, &imagegen.GenerateRequest{
			OwnerID:        "owner-1",
			PrincipalClass: string(principal.ClassOwner),
			SessionID:      "sess-1",
			Prompt:         blocked,
		})
		if !fault.HasCode(err, imagegen.ErrorCodeContentRefused) {
			t.Fatalf("prompt %q err = %v, want %s", blocked, err, imagegen.ErrorCodeContentRefused)
		}
	}
	if networkCalled {
		t.Fatalf("pre-flight policy gate must block before network call")
	}

	srcData := makeTestPNG(t, 8, 8)
	sum := sha256.Sum256(srcData)
	srcDigest := "sha256:" + hex.EncodeToString(sum[:])
	ref, err := rig.artifacts.Put(ctx, bytes.NewReader(srcData), &storage.ArtifactMetadata{
		ID:        "art-owner-src",
		SessionID: "sess-1",
		Filename:  "src.png",
		MediaType: "image/png",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Edit(ctx, &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "brighten lighting",
		SourceImage:    imagegen.ImageInput{ArtifactID: ref.ID, Digest: "sha256:" + strings.Repeat("f", 64)},
	}); !fault.HasCode(err, imagegen.ErrorCodeArtifactUnavailable) {
		t.Fatalf("digest mismatch err = %v, want %s", err, imagegen.ErrorCodeArtifactUnavailable)
	}

	if _, err := svc.Edit(ctx, &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "brighten lighting",
		SourceImage:    imagegen.ImageInput{ArtifactID: ref.ID, Digest: srcDigest},
		SessionTainted: true,
		FreshApproval:  false,
	}); !fault.HasCode(err, imagegen.ErrorCodeTaintEgressBlocked) {
		t.Fatalf("tainted external edit err = %v, want %s", err, imagegen.ErrorCodeTaintEgressBlocked)
	}
	if networkCalled {
		t.Fatalf("tainted session gate must block before external dispatch")
	}

	if _, err := svc.Edit(ctx, &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "brighten lighting",
		SourceImage:    imagegen.ImageInput{ArtifactID: ref.ID, Digest: srcDigest},
		SessionTainted: true,
		FreshApproval:  true,
	}); err != nil {
		t.Fatalf("tainted edit with FreshApproval should succeed, got %v", err)
	}
}

type recordingBroadcaster struct {
	count int
}

func (b *recordingBroadcaster) PublishGeneratedImage(_ context.Context, _ *imagegen.ProvenanceRecord) {
	b.count++
}

func TestServiceSessionOwnershipOverReturnAndC2PAJPEGStrictness(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	ctx := t.Context()

	fakeJPEGNOC2PA := []byte{0xFF, 0xD8, 0xFF, 0xEB, 0x00, 0x06, 'J', 'P', 'X', '1', 0xFF, 0xD9}
	if imagegen.DetectC2PA(fakeJPEGNOC2PA) {
		t.Fatalf("JPEG APP11 with only JP bytes must not be detected as C2PA")
	}
	realJPEGC2PA := []byte{0xFF, 0xD8, 0xFF, 0xEB, 0x00, 0x08, 'j', 'u', 'c', '2', 'p', 'a', 0xFF, 0xD9}
	if !imagegen.DetectC2PA(realJPEGC2PA) {
		t.Fatalf("JPEG APP11 with c2pa marker must be detected as C2PA")
	}

	pngData := makeTestPNG(t, 8, 8)
	broadcaster := &recordingBroadcaster{}
	port := &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return &imagegen.ProviderResponse{
				Provider: "openai",
				Protocol: imagegen.ProtocolOpenAIImages,
				ModelID:  "gpt-image-1",
				Images: []imagegen.RawGeneratedImage{
					{Index: 0, Data: pngData, DeclaredMIME: "image/png"},
					{Index: 1, Data: pngData, DeclaredMIME: "image/png"},
				},
			}, nil
		},
		editFn: func(_ context.Context, _ *imagegen.EditRequest, _, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return &imagegen.ProviderResponse{
				Provider: "openai",
				Protocol: imagegen.ProtocolOpenAIImages,
				ModelID:  "gpt-image-1",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: pngData, DeclaredMIME: "image/png"}},
			}, nil
		},
	}

	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "cloud-img",
			Endpoint:     "https://api.openai.com",
			Protocol:     imagegen.ProtocolOpenAIImages,
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: true,
			Adapter:      port,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := imagegen.Default()
	cfg.Enabled = true
	svc, err := imagegen.NewService(&imagegen.ServiceDeps{
		Config:      cfg,
		Router:      router,
		Store:       rig.store,
		Artifacts:   rig.artifacts,
		Vision:      rig.visionSvc,
		Ledger:      rig.ledger,
		Signer:      rig.identity,
		Sessions:    stubSessionOwner{owners: map[string]string{"sess-1": "owner-1", "sess-2": "owner-2"}},
		Broadcaster: broadcaster,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-2",
		Prompt:         "a tree",
		Count:          1,
	}); !fault.HasCode(err, imagegen.ErrorCodePermissionDenied) {
		t.Fatalf("cross-owner session Generate err = %v, want %s", err, imagegen.ErrorCodePermissionDenied)
	}

	if _, err := svc.Edit(ctx, &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-2",
		Prompt:         "a tree",
		SourceImage:    imagegen.ImageInput{ArtifactID: "art-1"},
		Count:          1,
	}); !fault.HasCode(err, imagegen.ErrorCodePermissionDenied) {
		t.Fatalf("cross-owner session Edit err = %v, want %s", err, imagegen.ErrorCodePermissionDenied)
	}

	if _, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "a tree",
		Count:          1,
	}); !fault.HasCode(err, imagegen.ErrorCodeOutputInvalid) {
		t.Fatalf("over-returned images err = %v, want %s", err, imagegen.ErrorCodeOutputInvalid)
	}
	if broadcaster.count != 0 {
		t.Fatalf("broadcaster called %d times on rejected over-return, want 0", broadcaster.count)
	}
}
