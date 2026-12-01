package toolbroker

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/vision"
)

func validTestImageRef(t *testing.T, id string) json.RawMessage {
	t.Helper()
	raw, err := vision.MarshalPart(&vision.ImagePart{
		Kind:             vision.PartKindImageRef,
		ArtifactID:       id,
		SourceDigest:     "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		DerivedDigest:    "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		MIME:             "image/png",
		Width:            16,
		Height:           16,
		EncodedBytes:     256,
		TransformVersion: "v1",
		Transform:        vision.TransformGeometry{Width: 16, Height: 16, Kernel: "lanczos3"},
		Provenance: vision.Provenance{
			Source:     "tool:inspect_image",
			ExternalID: "shot.png",
			SessionID:  "sess-1",
			TurnID:     "turn-1",
			IngestedAt: "2026-12-01T00:00:00Z",
		},
		Trust: vision.TrustUntrustedExternal,
	})
	if err != nil {
		t.Fatalf("MarshalPart: %v", err)
	}
	return json.RawMessage(raw)
}

func TestBrokerFinalizeValidatesImageRefsAndUntrustedFlag(t *testing.T) {
	t.Parallel()
	validRef := validTestImageRef(t, "art-1")

	newBrokerWithAdapter := func(t *testing.T, adapter Adapter) *Broker {
		t.Helper()
		b, err := New(&Options{HostCapabilities: []string{"workspace-read"}})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		def := tools.Definition{
			Name:                 "inspect_image",
			Version:              tools.Version,
			Schema:               []byte(`{"type":"object"}`),
			RequiredCapabilities: []string{"workspace-read"},
			UntrustedOutput:      true,
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				return raw, nil
			},
		}
		rule := DefaultRule(&def)
		if err := b.RegisterTool(&def, adapter, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}
		return b
	}

	baseReq := func() *ToolRequest {
		return &ToolRequest{
			RequestID:       "req-1",
			TurnID:          "turn-1",
			SessionID:       "sess-1",
			ToolName:        "inspect_image",
			ToolVersion:     tools.Version,
			Arguments:       json.RawMessage(`{"path":"shot.png"}`),
			Capabilities:    []string{"workspace-read"},
			Trust:           approval.TrustOwnerInput,
			VisionSupported: true,
		}
	}

	t.Run("valid image ref passes and forces untrusted", func(t *testing.T) {
		var sawVisionSupported bool
		b := newBrokerWithAdapter(t, func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			sawVisionSupported = req.VisionSupported
			return ToolResult{
				Class:     ResultOK,
				Output:    json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{validRef},
			}, nil
		})
		res, err := b.Execute(t.Context(), baseReq())
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !sawVisionSupported {
			t.Fatal("expected VisionSupported to reach adapter")
		}
		if !res.Untrusted {
			t.Fatal("expected Untrusted == true")
		}
		if len(res.ImageRefs) != 1 {
			t.Fatalf("ImageRefs len = %d, want 1", len(res.ImageRefs))
		}
	})

	t.Run("forged image ref fails closed", func(t *testing.T) {
		b := newBrokerWithAdapter(t, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{
				Class:     ResultOK,
				Output:    json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{json.RawMessage(`{"kind":"forged"}`)},
			}, nil
		})
		_, err := b.Execute(t.Context(), baseReq())
		if !fault.HasCode(err, ResultExecutionFailed) {
			t.Fatalf("err = %v, want execution_failed", err)
		}
	})

	t.Run("more than 4 image refs fails closed", func(t *testing.T) {
		b := newBrokerWithAdapter(t, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{
				Class:  ResultOK,
				Output: json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{
					validTestImageRef(t, "art-1"),
					validTestImageRef(t, "art-2"),
					validTestImageRef(t, "art-3"),
					validTestImageRef(t, "art-4"),
					validTestImageRef(t, "art-5"),
				},
			}, nil
		})
		_, err := b.Execute(t.Context(), baseReq())
		if !fault.HasCode(err, ResultExecutionFailed) {
			t.Fatalf("err = %v, want execution_failed", err)
		}
	})
}
