package imagegen_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/usage"
)

func makeLargePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8((x * 7) % 255), G: uint8((y * 5) % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 200, G: 120, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func setupSavedViewsImageService(t *testing.T, port imagegen.ImageGenerationPort) (*imagegen.DefaultService, *sql.DB, *usage.Ledger, *appdevice.ServerIdentity, string) {
	t.Helper()
	rig := newTestRig(t)
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{{
			DefinitionID: "cloud-img",
			Endpoint:     "https://api.openai.com",
			Protocol:     port.Protocol(),
			EgressZone:   model.EgressZoneCloud,
			SupportsEdit: port.SupportsEdit(),
			Adapter:      port,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rootProvider, ok := rig.artifacts.(storage.ArtifactRootProvider)
	if !ok {
		t.Fatalf("artifacts does not implement ArtifactRootProvider")
	}
	root := rootProvider.RootDir()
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
		Sessions:    stubSessionOwner{owners: map[string]string{"sess-1": "owner-1"}},
		StorageRoot: root,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, rig.db, rig.ledger, rig.identity, root
}

func TestImageGenIPTCXMPAndC2PAOrdering(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rawPNG := makeLargePNG(t, 640, 480)
	rawJPEG := makeJPEG(t, 320, 240)
	callIdx := 0
	port := &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			callIdx++
			if callIdx == 1 {
				return &imagegen.ProviderResponse{
					Provider: "openai",
					Protocol: imagegen.ProtocolOpenAIImages,
					ModelID:  "cloud-img",
					Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: rawPNG, DeclaredMIME: "image/png"}},
				}, nil
			}
			return &imagegen.ProviderResponse{
				Provider: "openai",
				Protocol: imagegen.ProtocolOpenAIImages,
				ModelID:  "cloud-img",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: rawJPEG, DeclaredMIME: "image/jpeg"}},
			}, nil
		},
	}

	svc, _, _, identity, _ := setupSavedViewsImageService(t, port)

	for _, tc := range []struct {
		prompt string
		mime   string
	}{
		{prompt: "golden sun over ocean", mime: "image/png"},
		{prompt: "mountain cabin in snow", mime: "image/jpeg"},
	} {
		results, err := svc.Generate(ctx, &imagegen.GenerateRequest{
			OwnerID:        "owner-1",
			PrincipalClass: string(principal.ClassOwner),
			SessionID:      "sess-1",
			Prompt:         tc.prompt,
			Count:          1,
		})
		if err != nil {
			t.Fatalf("Generate(%s): %v", tc.mime, err)
		}
		rec := results[0].Record
		if rec.C2PAStatus != imagegen.C2PAStatusAuraSignedOnly {
			t.Fatalf("C2PAStatus = %q, want aura_signed_only", rec.C2PAStatus)
		}
		storedBytes, _, err := svc.OpenFile(ctx, "owner-1", rec.ID)
		if err != nil {
			t.Fatalf("OpenFile: %v", err)
		}
		sum := sha256.Sum256(storedBytes)
		wantDigest := "sha256:" + hex.EncodeToString(sum[:])
		if rec.OutputSHA256 != wantDigest {
			t.Fatalf("output_sha256 = %q, want %q", rec.OutputSHA256, wantDigest)
		}
		if !imagegen.HasAITrainedMediaAssertion(storedBytes) {
			t.Fatalf("stored %s missing IPTC trainedAlgorithmicMedia XMP assertion", tc.mime)
		}
		sig, err := base64.StdEncoding.DecodeString(rec.ProvenanceSigEd25519)
		if err != nil {
			t.Fatalf("decode sig: %v", err)
		}
		if !ed25519.Verify(identity.PublicKey(), imagegen.CanonicalProvenancePayload(&rec), sig) {
			t.Fatalf("Ed25519 provenance signature verification failed for %s", tc.mime)
		}
	}

	listed, _, err := svc.List(ctx, &imagegen.ListFilter{OwnerID: "owner-1", Query: "golden"})
	if err != nil {
		t.Fatalf("FTS5 List(q=golden): %v", err)
	}
	if len(listed) != 1 || !strings.Contains(listed[0].PromptText, "golden") {
		t.Fatalf("FTS5 query 'golden' returned %d rows: %+v", len(listed), listed)
	}

	thumb, thumbETag, err := svc.GetThumbnail(ctx, "owner-1", listed[0].ID)
	if err != nil {
		t.Fatalf("GetThumbnail: %v", err)
	}
	if thumbETag == "" {
		t.Fatalf("expected thumbnail ETag")
	}
	decodedThumb, err := jpeg.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("decode 384px JPEG thumbnail: %v", err)
	}
	if decodedThumb.Bounds().Dx() > imagegen.ThumbnailMaxEdge || decodedThumb.Bounds().Dy() > imagegen.ThumbnailMaxEdge {
		t.Fatalf("thumbnail bounds %v exceed %dpx", decodedThumb.Bounds(), imagegen.ThumbnailMaxEdge)
	}
}

func TestImageGenDeleteTombstoneAndImmediatePurge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rawPNG := makeLargePNG(t, 400, 300)
	port := &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return &imagegen.ProviderResponse{
				Provider: "openai",
				Protocol: imagegen.ProtocolOpenAIImages,
				ModelID:  "cloud-img",
				Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: rawPNG, DeclaredMIME: "image/png"}},
			}, nil
		},
	}

	svc, db, _, _, storageRoot := setupSavedViewsImageService(t, port)
	results, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "ephemeral sunset",
		Count:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := results[0].Record
	digestHex := strings.TrimPrefix(rec.OutputSHA256, "sha256:")
	thumbPath := filepath.Join(storageRoot, "thumbnails", digestHex[:2], digestHex+"_384.jpg")
	if _, err := os.Stat(thumbPath); err != nil {
		t.Fatalf("expected thumbnail written on disk at %s: %v", thumbPath, err)
	}

	var blobRelPath string
	if err := db.QueryRowContext(ctx, `SELECT b.relative_path FROM blob b JOIN artifact_ref a ON a.blob_digest = b.digest WHERE a.id = ?`, rec.ArtifactID).Scan(&blobRelPath); err != nil {
		t.Fatalf("lookup blob relative_path: %v", err)
	}
	blobAbsPath := filepath.Join(storageRoot, blobRelPath)

	delRes, err := svc.DeleteImage(ctx, "owner-1", rec.ID)
	if err != nil {
		t.Fatalf("DeleteImage: %v", err)
	}
	if !delRes.BlobPurged {
		t.Fatalf("expected unreferenced blob_purged=true")
	}

	var deletedAt string
	var artID sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT deleted_at, artifact_id FROM generated_image WHERE id = ?`, rec.ID).Scan(&deletedAt, &artID); err != nil {
		t.Fatalf("query deleted tombstone: %v", err)
	}
	if deletedAt == "" || artID.Valid {
		t.Fatalf("expected deleted_at tombstone with NULL artifact_id, got deleted_at=%q artifact_id=%+v", deletedAt, artID)
	}
	if _, err := os.Stat(thumbPath); !os.IsNotExist(err) {
		t.Fatalf("expected thumbnail immediately removed on purge, stat err=%v", err)
	}
	if _, err := os.Stat(blobAbsPath); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced blob file immediately removed on purge, stat err=%v", err)
	}
}

func TestImageGenRefusalAndCancelBudgetRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	started := make(chan struct{})
	port := &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(callCtx context.Context, req *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			if req.Prompt == "refuse me" {
				return nil, fault.New(imagegen.ErrorCodeContentRefused, "provider refused prompt")
			}
			close(started)
			<-callCtx.Done()
			return nil, callCtx.Err()
		},
	}

	svc, _, ledger, _, _ := setupSavedViewsImageService(t, port)

	if _, err := svc.Generate(ctx, &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "refuse me",
		Count:          1,
	}); !fault.HasCode(err, imagegen.ErrorCodeContentRefused) {
		t.Fatalf("refusal err = %v, want imagegen_content_refused", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, gErr := svc.Generate(ctx, &imagegen.GenerateRequest{
			JobID:          "job_cancel_1",
			OwnerID:        "owner-1",
			PrincipalClass: string(principal.ClassOwner),
			SessionID:      "sess-1",
			Prompt:         "slow painting",
			Count:          1,
		})
		errCh <- gErr
	}()

	<-started
	cancelled, err := svc.CancelJob(ctx, "owner-1", "job_cancel_1")
	if err != nil || !cancelled {
		t.Fatalf("CancelJob = (%t, %v), want (true, nil)", cancelled, err)
	}
	if gErr := <-errCh; gErr == nil {
		t.Fatalf("expected cancelled generate to return error")
	}

	status, err := ledger.Status(ctx)
	if err != nil {
		t.Fatalf("ledger.Status: %v", err)
	}
	if status.MonthUsedMicros() != 0 || status.DayUsedMicros() != 0 {
		t.Fatalf("refused + cancelled jobs must add $0 to spend, got daily=%d monthly=%d", status.DayUsedMicros(), status.MonthUsedMicros())
	}
}
