package imagegen_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/platform/fault"
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/vision"
)

type stubImageService struct {
	lastGen  *platformimagegen.GenerateRequest
	lastEdit *platformimagegen.EditRequest
	record   platformimagegen.ProvenanceRecord
}

func (s *stubImageService) Generate(_ context.Context, req *platformimagegen.GenerateRequest) ([]platformimagegen.GeneratedResult, error) {
	s.lastGen = req
	return []platformimagegen.GeneratedResult{{
		Record: s.record,
		Part: vision.ImagePart{
			Kind:             vision.PartKindImageRef,
			ArtifactID:       s.record.ArtifactID,
			SourceDigest:     s.record.OutputSHA256,
			DerivedDigest:    s.record.OutputSHA256,
			MIME:             s.record.MIME,
			Width:            s.record.Width,
			Height:           s.record.Height,
			EncodedBytes:     s.record.EncodedBytes,
			TransformVersion: vision.CurrentTransformVersion,
			Transform:        vision.TransformGeometry{Width: s.record.Width, Height: s.record.Height, Kernel: "lanczos3"},
			Provenance:       vision.Provenance{Source: "imagegen:gemini", ExternalID: s.record.ID, SessionID: req.SessionID, TurnID: "t1", IngestedAt: s.record.CreatedAt.Format(time.RFC3339Nano)},
			Trust:            vision.TrustGeneratedAI,
		},
	}}, nil
}

func (s *stubImageService) Edit(_ context.Context, req *platformimagegen.EditRequest) ([]platformimagegen.GeneratedResult, error) {
	s.lastEdit = req
	rec := s.record
	rec.Operation = platformimagegen.OpEdit
	rec.ParentArtifactID = req.SourceImage.ArtifactID
	return []platformimagegen.GeneratedResult{{Record: rec}}, nil
}

func (s *stubImageService) Get(_ context.Context, _, _ string) (*platformimagegen.ProvenanceRecord, error) {
	rec := s.record
	return &rec, nil
}

func (s *stubImageService) GetDetail(_ context.Context, _, _ string) (*platformimagegen.ImageDetail, error) {
	return &platformimagegen.ImageDetail{
		Record:            s.record,
		SignatureVerified: true,
	}, nil
}

func (s *stubImageService) List(_ context.Context, _ *platformimagegen.ListFilter) ([]platformimagegen.ProvenanceRecord, string, error) {
	return []platformimagegen.ProvenanceRecord{s.record}, "", nil
}

func (s *stubImageService) Delete(_ context.Context, _, _ string) error { return nil }

func (s *stubImageService) DeleteImage(_ context.Context, _, _ string) (platformimagegen.DeleteResult, error) {
	return platformimagegen.DeleteResult{}, nil
}

func (s *stubImageService) GetByArtifactID(_ context.Context, _, _ string) (*platformimagegen.ProvenanceRecord, error) {
	rec := s.record
	return &rec, nil
}

func (s *stubImageService) Estimate(_ context.Context, _ *platformimagegen.EstimateRequest) (platformimagegen.EstimateResult, error) {
	return platformimagegen.EstimateResult{}, nil
}

func (s *stubImageService) GetThumbnail(_ context.Context, _, _ string) (data []byte, etag string, err error) {
	return nil, "", nil
}

func (s *stubImageService) OpenFile(_ context.Context, _, _ string) (data []byte, rec *platformimagegen.ProvenanceRecord, err error) {
	out := s.record
	return nil, &out, nil
}

func (s *stubImageService) CancelJob(_ context.Context, _, _ string) (bool, error) { return false, nil }

func TestImageGenCatalogValidationAndExternalSinkBoundary(t *testing.T) {
	t.Parallel()
	cat := imagegenmod.Catalog()
	if err := operation.ValidateCatalogs([]operation.Catalog{cat}); err != nil {
		t.Fatalf("ValidateCatalogs(imagegen.Catalog()): %v", err)
	}
	byID := make(map[string]operation.Descriptor, len(cat.Descriptors))
	for _, d := range cat.Descriptors {
		byID[d.ID] = d
	}
	for _, id := range []string{"images.generate", "images.edit", "images.list", "images.show"} {
		desc, ok := byID[id]
		if !ok {
			t.Fatalf("missing descriptor %q", id)
		}
		if desc.Sink {
			t.Fatalf("operation %q must have Sink=false (external posting uses outbound channel Sink=true ops)", id)
		}
		for _, p := range desc.Params {
			if p.Name == "channel" || p.Name == "destination" || p.Name == "recipient" {
				t.Fatalf("operation %q must not accept external delivery param %q", id, p.Name)
			}
		}
	}
}

func TestImageGenOperationsOwnerEnforcementAndMetadataOnlyOutput(t *testing.T) {
	t.Parallel()
	svc := &stubImageService{
		record: platformimagegen.ProvenanceRecord{
			ID:                "img-1",
			ArtifactID:        "art-img-1",
			OwnerID:           principal.OwnerID,
			SessionID:         "sess-1",
			Operation:         platformimagegen.OpGenerate,
			Provider:          "gemini",
			Protocol:          platformimagegen.ProtocolGeminiImagen,
			ModelDefinitionID: "gemini_imagen_default",
			OutputSHA256:      "sha256:" + strings.Repeat("a", 64),
			PromptSHA256:      "sha256:" + strings.Repeat("b", 64),
			MIME:              "image/png",
			Width:             1024,
			Height:            1024,
			EncodedBytes:      2048,
			C2PAStatus:        platformimagegen.C2PAStatusAuraSignedOnly,
			CreatedAt:         time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC),
		},
	}
	mod, err := imagegenmod.New(&imagegenmod.ModuleDeps{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	bindings := make(map[string]operation.Handler)
	for _, b := range mod.Bindings() {
		bindings[b.ID] = b.Handle
	}

	_, err = bindings["images.generate"](t.Context(), &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceAgent,
			PrincipalID: "guest-1",
			Class:       principal.ClassPublic,
			SessionID:   "sess-1",
		},
		Input: json.RawMessage(`{"prompt":"sunset"}`),
	})
	if !fault.HasCode(err, platformimagegen.ErrorCodePermissionDenied) {
		t.Fatalf("non-owner generate err = %v, want %s", err, platformimagegen.ErrorCodePermissionDenied)
	}

	res, err := bindings["images.generate"](t.Context(), &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceAgent,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   "sess-1",
			TurnID:      "turn-1",
		},
		Input: json.RawMessage(`{"prompt":"mountain diagram","size":"1024x1024","count":1}`),
	})
	if err != nil {
		t.Fatalf("owner generate: %v", err)
	}
	if strings.Contains(string(res.Data), "iVBOR") || !strings.Contains(string(res.Data), `"image_ref.v1"`) {
		t.Fatalf("unexpected generate result payload: %s", string(res.Data))
	}
}
