package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolcall"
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

func TestBrokerDurableJournalValidatesAndReplaysImageRefs(t *testing.T) {
	t.Parallel()
	validRef := validTestImageRef(t, "art-durable-1")

	newDurableBroker := func(t *testing.T, adapter Adapter) *Broker {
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

	req := func(id string) *ToolRequest {
		return &ToolRequest{
			RequestID:       id,
			TurnID:          "turn-durable-1",
			SessionID:       "sess-durable-1",
			ToolName:        "inspect_image",
			ToolVersion:     tools.Version,
			Arguments:       json.RawMessage(`{"path":"shot.png"}`),
			Capabilities:    []string{"workspace-read"},
			Trust:           approval.TrustOwnerInput,
			VisionSupported: true,
		}
	}

	t.Run("valid image ref is persisted and replayed without re-running adapter", func(t *testing.T) {
		hosted := startHostedRuntime(t)
		var calls atomic.Int32
		b := newDurableBroker(t, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			calls.Add(1)
			return ToolResult{
				Class:     ResultOK,
				Output:    json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{validRef},
			}, nil
		})
		var first, replayed ToolResult
		hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
			scope := durable.NewTurnScope(inv)
			slot := toolcall.NewBatch(1, 1).Slot(0)
			callCtx := toolcall.With(durable.WithTurnScope(ctx, scope), slot)
			var err error
			first, err = b.Execute(callCtx, req("req-valid-1"))
			if err != nil {
				return err
			}
			replayed, err = b.Execute(callCtx, req("req-valid-1"))
			return err
		})
		if calls.Load() != 1 {
			t.Fatalf("adapter calls = %d, want 1 (replayed from durable journal)", calls.Load())
		}
		if len(first.ImageRefs) != 1 || len(replayed.ImageRefs) != 1 || string(first.ImageRefs[0]) != string(replayed.ImageRefs[0]) {
			t.Fatalf("replayed ImageRefs mismatch: first=%v replayed=%v", first.ImageRefs, replayed.ImageRefs)
		}
	})

	t.Run("forged image ref is rejected before durable journal persistence", func(t *testing.T) {
		hosted := startHostedRuntime(t)
		b := newDurableBroker(t, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{
				Class:     ResultOK,
				Output:    json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{json.RawMessage(`{"kind":"forged_envelope"}`)},
			}, nil
		})
		var execErr error
		key := hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
			scope := durable.NewTurnScope(inv)
			slot := toolcall.NewBatch(1, 1).Slot(0)
			callCtx := toolcall.With(durable.WithTurnScope(ctx, scope), slot)
			_, execErr = b.Execute(callCtx, req("req-forged-1"))
			return nil
		})
		if !fault.HasCode(execErr, ResultExecutionFailed) {
			t.Fatalf("err = %v, want execution_failed", execErr)
		}
		for _, row := range hosted.actionRows(t, key) {
			if strings.Contains(string(row.result), "forged_envelope") {
				t.Fatalf("durable_actions persisted forged image ref: %s", string(row.result))
			}
		}
	})

	t.Run("more than 4 image refs rejected before durable journal persistence", func(t *testing.T) {
		hosted := startHostedRuntime(t)
		b := newDurableBroker(t, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{
				Class:  ResultOK,
				Output: json.RawMessage(`{"attached":true}`),
				ImageRefs: []json.RawMessage{
					validTestImageRef(t, "art-d1"),
					validTestImageRef(t, "art-d2"),
					validTestImageRef(t, "art-d3"),
					validTestImageRef(t, "art-d4"),
					validTestImageRef(t, "art-d5"),
				},
			}, nil
		})
		var execErr error
		key := hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
			scope := durable.NewTurnScope(inv)
			slot := toolcall.NewBatch(1, 1).Slot(0)
			callCtx := toolcall.With(durable.WithTurnScope(ctx, scope), slot)
			_, execErr = b.Execute(callCtx, req("req-over-limit-1"))
			return nil
		})
		if !fault.HasCode(execErr, ResultExecutionFailed) {
			t.Fatalf("err = %v, want execution_failed", execErr)
		}
		for _, row := range hosted.actionRows(t, key) {
			if strings.Contains(string(row.result), "art-d5") {
				t.Fatalf("durable_actions persisted over-cap image refs: %s", string(row.result))
			}
		}
	})
}
