package compaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	aurallm "github.com/anggasct/aura/internal/platform/llm"
)

type recordingSpiller struct {
	calls int
	blobs map[string][]byte
}

func (r *recordingSpiller) SpillToolOutput(_ context.Context, _, toolName, callID string, payload []byte, _ bool) (artifactID, digest string, err error) {
	r.calls++
	id := fmt.Sprintf("art_%s_%d", toolName, r.calls)
	if r.blobs == nil {
		r.blobs = make(map[string][]byte)
	}
	r.blobs[id] = append([]byte(nil), payload...)
	sum := sha256.Sum256(payload)
	return id, hex.EncodeToString(sum[:]), nil
}

func makeToolStepContent(callID, toolName, payload string) *aurallm.Content {
	return &aurallm.Content{
		Role: aurallm.RoleUser,
		Parts: []*aurallm.Part{
			{
				FunctionResponse: &aurallm.FunctionResponse{
					ID:   callID,
					Name: toolName,
					Response: map[string]any{
						"stdout": payload,
					},
				},
			},
		},
	}
}

func TestMicroCompactorStridePrefixStability(t *testing.T) {
	cfg := Default().MicroCompact
	cfg.KeepRecentToolSteps = 4
	cfg.BatchStride = 4
	cfg.MinMaskBytes = 512
	cfg.HeadPreviewBytes = 128

	mc, err := NewMicroCompactor(cfg, ConservativeEstimator{})
	if err != nil {
		t.Fatalf("NewMicroCompactor: %v", err)
	}

	spiller := &recordingSpiller{}
	state := &MicroCompactState{}
	contents := []*aurallm.Content{
		aurallm.NewContentFromText("user prompt", aurallm.RoleUser),
	}

	var prevEncodedPrefix []byte
	for step := 1; step <= 12; step++ {
		contents = append(contents,
			aurallm.NewContentFromText(fmt.Sprintf("call-%d", step), aurallm.RoleModel),
			makeToolStepContent(fmt.Sprintf("call-%d", step), "exec", strings.Repeat("x", 1500)),
		)
		res, err := mc.Apply(t.Context(), &MicroCompactInput{
			SessionID:           "sess-1",
			TurnStartContentIdx: 0,
			EffectiveBudget:     200000,
			Contents:            contents,
			State:               state,
			Spiller:             spiller,
		})
		if err != nil {
			t.Fatalf("step %d Apply: %v", step, err)
		}

		wantAdvance := step == 8 || step == 12
		if res.Advanced != wantAdvance {
			t.Fatalf("step %d Advanced = %v, want %v (watermark=%d)", step, res.Advanced, wantAdvance, res.NewWatermark)
		}
		if wantAdvance && res.Trigger != MicroCompactTriggerStride {
			t.Fatalf("step %d Trigger = %q, want %q", step, res.Trigger, MicroCompactTriggerStride)
		}

		prefixLen := len(res.Contents) - 2
		encodedPrefix, err := json.Marshal(res.Contents[:prefixLen])
		if err != nil {
			t.Fatalf("marshal prefix: %v", err)
		}
		if !res.Advanced && len(prevEncodedPrefix) > 0 {
			if !bytes.Equal(encodedPrefix[:len(prevEncodedPrefix)], prevEncodedPrefix) {
				t.Fatalf("step %d mutated prompt prefix between stride boundaries", step)
			}
		}
		fullEncoded, err := json.Marshal(res.Contents)
		if err != nil {
			t.Fatalf("marshal full: %v", err)
		}
		prevEncodedPrefix = fullEncoded
		state = res.State
	}

	if state.MaskedThroughStep != 8 {
		t.Fatalf("final MaskedThroughStep = %d, want 8", state.MaskedThroughStep)
	}
	if spiller.calls != 8 {
		t.Fatalf("spiller calls = %d, want 8 (once per masked step)", spiller.calls)
	}
}

func TestMicroCompactorPressureTriggerReusesArtifactAndSkipsExemptTools(t *testing.T) {
	cfg := Default().MicroCompact
	cfg.KeepRecentToolSteps = 2
	cfg.BatchStride = 8
	cfg.TriggerRatio = 0.50
	cfg.MinMaskBytes = 512
	cfg.HeadPreviewBytes = 128

	mc, err := NewMicroCompactor(cfg, ConservativeEstimator{})
	if err != nil {
		t.Fatalf("NewMicroCompactor: %v", err)
	}

	spiller := &recordingSpiller{}
	preSpilled := &aurallm.Content{
		Role: aurallm.RoleUser,
		Parts: []*aurallm.Part{
			{
				FunctionResponse: &aurallm.FunctionResponse{
					ID:   "call-prespilled",
					Name: "exec",
					Response: map[string]any{
						"artifact_id":  "art-existing-1",
						"digest":       "0123456789abcdef0123456789abcdef",
						"head_preview": strings.Repeat("h", 1024),
					},
				},
			},
		},
	}
	exemptPlan := makeToolStepContent("call-plan", "plan_submit", strings.Repeat("p", 2048))
	inlineBig := makeToolStepContent("call-inline", "read_file", strings.Repeat("f", 2048))
	recent1 := makeToolStepContent("call-r1", "exec", strings.Repeat("r", 1024))
	recent2 := makeToolStepContent("call-r2", "exec", strings.Repeat("r", 1024))

	contents := []*aurallm.Content{preSpilled, exemptPlan, inlineBig, recent1, recent2}
	res, err := mc.Apply(t.Context(), &MicroCompactInput{
		SessionID:           "sess-1",
		TurnStartContentIdx: 0,
		EffectiveBudget:     2000,
		Contents:            contents,
		State:               &MicroCompactState{},
		Spiller:             spiller,
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Advanced || res.Trigger != MicroCompactTriggerPressure {
		t.Fatalf("got (advanced=%v, trigger=%q), want (true, pressure)", res.Advanced, res.Trigger)
	}
	if res.NewWatermark != 3 {
		t.Fatalf("NewWatermark = %d, want 3", res.NewWatermark)
	}

	if res.Contents[0].Parts[0].FunctionResponse.Response["artifact_id"] != "art-existing-1" {
		t.Fatalf("expected pre-spilled artifact_id reuse, got %+v", res.Contents[0].Parts[0].FunctionResponse.Response)
	}
	if _, masked := res.Contents[1].Parts[0].FunctionResponse.Response["micro_compacted"]; masked {
		t.Fatalf("exempt plan_submit response must not be masked")
	}
	if res.Contents[2].Parts[0].FunctionResponse.Response["micro_compacted"] != true {
		t.Fatalf("expected inlineBig to be masked")
	}
	if spiller.calls != 1 {
		t.Fatalf("spiller calls = %d, want 1 (pre-spilled reused, exempt skipped)", spiller.calls)
	}
	if _, masked := res.Contents[3].Parts[0].FunctionResponse.Response["micro_compacted"]; masked {
		t.Fatalf("recent step must stay unmasked")
	}
	if _, origMasked := inlineBig.Parts[0].FunctionResponse.Response["micro_compacted"]; origMasked {
		t.Fatalf("original input content was mutated in place")
	}
}

func TestMicroCompactConfigValidation(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{name: "defaults valid", mutate: func(*Config) {}, wantErr: false},
		{name: "trigger ratio above high water", mutate: func(c *Config) { c.MicroCompact.TriggerRatio = 0.95 }, wantErr: true},
		{name: "keep recent out of range", mutate: func(c *Config) { c.MicroCompact.KeepRecentToolSteps = 0 }, wantErr: true},
		{name: "batch stride out of range", mutate: func(c *Config) { c.MicroCompact.BatchStride = 17 }, wantErr: true},
		{name: "min mask bytes too small", mutate: func(c *Config) { c.MicroCompact.MinMaskBytes = 256 }, wantErr: true},
		{name: "head preview >= min mask", mutate: func(c *Config) {
			c.MicroCompact.MinMaskBytes = 512
			c.MicroCompact.HeadPreviewBytes = 512
		}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewMicroCompactorAcceptsTriggerRatioAboveDefaultHighWater(t *testing.T) {
	cfg := Default().MicroCompact
	cfg.TriggerRatio = 0.92
	if _, err := NewMicroCompactor(cfg, ConservativeEstimator{}); err != nil {
		t.Fatalf("NewMicroCompactor(TriggerRatio=0.92) = %v, want nil", err)
	}
}
