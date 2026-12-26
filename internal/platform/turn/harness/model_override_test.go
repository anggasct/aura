package harness

import (
	"context"
	"errors"
	"iter"
	"sync/atomic"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type countedPinnedLLM struct {
	name  string
	calls atomic.Int32
	caps  auramodel.Capabilities
}

func (c *countedPinnedLLM) Name() string { return c.name }

func (c *countedPinnedLLM) Capabilities() (auramodel.Capabilities, bool) { return c.caps, true }

func (c *countedPinnedLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		c.calls.Add(1)
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText("ok from "+c.name, llm.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

type failingPinnedLLM struct {
	name  string
	calls atomic.Int32
	caps  auramodel.Capabilities
	err   error
}

func (f *failingPinnedLLM) Name() string { return f.name }

func (f *failingPinnedLLM) Capabilities() (auramodel.Capabilities, bool) { return f.caps, true }

func (f *failingPinnedLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		f.calls.Add(1)
		yield(nil, f.err)
	}
}

func TestPinnedModelOverrideHasZeroSilentFallbackAndEnforcesLocalOnlyEgress(t *testing.T) {
	defaultLLM := &countedPinnedLLM{
		name: "default-cloud",
		caps: auramodel.Capabilities{EgressZone: auramodel.EgressZoneCloud},
	}
	cloudPicked := &countedPinnedLLM{
		name: "cloud-pro",
		caps: auramodel.Capabilities{EgressZone: auramodel.EgressZoneCloud},
	}
	localPicked := &countedPinnedLLM{
		name: "local-qwen",
		caps: auramodel.Capabilities{EgressZone: auramodel.EgressZoneLocal},
	}
	runtimeFailing := &failingPinnedLLM{
		name: "provider-outage",
		caps: auramodel.Capabilities{EgressZone: auramodel.EgressZoneCloud},
		err:  errors.New("503 upstream provider down"),
	}
	models := auramodel.Set{
		"default-cloud":   defaultLLM,
		"cloud-pro":       cloudPicked,
		"local-qwen":      localPicked,
		"provider-outage": runtimeFailing,
	}

	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	mustCreateSession(t, db, "session-1")

	exec, err := NewExecutor("aura", "default-cloud", models, sessions, &fakeBroker{}, nil, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	runTurn := func(ctx context.Context, ex *Executor, req *turn.TurnRequest) error {
		var lastErr error
		for _, evErr := range ex.Execute(ctx, req) {
			if evErr != nil {
				lastErr = evErr
			}
		}
		return lastErr
	}

	reqMissing := classTurn(principal.ClassOwner)
	reqMissing.Origin = turn.OriginApp
	reqMissing.ModelOverride = "down-provider"
	reqMissing.Parts = []runtimeingress.InputPart{{Text: "hello"}}
	if err := runTurn(t.Context(), exec, reqMissing); !fault.HasCode(err, turn.ErrorCodeModelUnavailable) {
		t.Fatalf("interactive unavailable pinned model err = %v, want %q", err, turn.ErrorCodeModelUnavailable)
	}
	if defaultLLM.calls.Load() != 0 {
		t.Fatalf("default model called %d times on unavailable pinned model; silent fallback forbidden", defaultLLM.calls.Load())
	}

	reqUnattended := classTurn(principal.ClassOwner)
	reqUnattended.TurnID = "turn-unattended-down"
	reqUnattended.Origin = turn.OriginSchedule
	reqUnattended.ModelOverride = "down-provider"
	reqUnattended.Parts = []runtimeingress.InputPart{{Text: "nightly job"}}
	if err := runTurn(t.Context(), exec, reqUnattended); !fault.HasCode(err, turn.ErrorCodeModelDown) {
		t.Fatalf("unattended unavailable pinned model err = %v, want %q", err, turn.ErrorCodeModelDown)
	}
	if defaultLLM.calls.Load() != 0 {
		t.Fatalf("default model called %d times on unattended down pinned model; silent fallback forbidden", defaultLLM.calls.Load())
	}

	localCtx := privacy.WithPrivacyMode(t.Context(), string(privacy.ModeLocalOnly))
	reqCloudInLocal := classTurn(principal.ClassOwner)
	reqCloudInLocal.TurnID = "turn-local-blocks-cloud"
	reqCloudInLocal.Origin = turn.OriginApp
	reqCloudInLocal.ModelOverride = "cloud-pro"
	reqCloudInLocal.Parts = []runtimeingress.InputPart{{Text: "private data"}}
	if err := runTurn(localCtx, exec, reqCloudInLocal); !fault.HasCode(err, turn.ErrorCodeModelUnavailable) {
		t.Fatalf("local-only turn with cloud pinned model err = %v, want %q", err, turn.ErrorCodeModelUnavailable)
	}
	if cloudPicked.calls.Load() != 0 || defaultLLM.calls.Load() != 0 {
		t.Fatalf("cloud=%d default=%d calls in local-only mode, want 0/0", cloudPicked.calls.Load(), defaultLLM.calls.Load())
	}

	localDef := teamDefinition()
	localDef.PrivacyMode = string(privacy.ModeLocalOnly)
	execLocalPersona, err := NewExecutor(
		"aura", "default-cloud", models, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(&stubResolver{definition: localDef}, nil),
	)
	if err != nil {
		t.Fatalf("NewExecutor local persona: %v", err)
	}
	reqLocalOK := classTurn(principal.ClassOwner)
	reqLocalOK.TurnID = "turn-local-ok"
	reqLocalOK.Origin = turn.OriginApp
	reqLocalOK.ModelOverride = "local-qwen"
	reqLocalOK.Parts = []runtimeingress.InputPart{{Text: "hello local"}}
	if err := runTurn(t.Context(), execLocalPersona, reqLocalOK); err != nil {
		t.Fatalf("local-only turn with local pinned model err = %v, want nil", err)
	}
	if localPicked.calls.Load() != 1 || defaultLLM.calls.Load() != 0 {
		t.Fatalf("local=%d default=%d calls, want 1/0", localPicked.calls.Load(), defaultLLM.calls.Load())
	}

	reqLocalPersonaCloud := classTurn(principal.ClassOwner)
	reqLocalPersonaCloud.TurnID = "turn-local-persona-cloud"
	reqLocalPersonaCloud.Origin = turn.OriginApp
	reqLocalPersonaCloud.ModelOverride = "cloud-pro"
	reqLocalPersonaCloud.Parts = []runtimeingress.InputPart{{Text: "private data"}}
	if err := runTurn(t.Context(), execLocalPersona, reqLocalPersonaCloud); !fault.HasCode(err, turn.ErrorCodeModelUnavailable) {
		t.Fatalf("local-only persona with cloud pinned model err = %v, want %q", err, turn.ErrorCodeModelUnavailable)
	}
	if cloudPicked.calls.Load() != 0 {
		t.Fatalf("cloud model called %d times under local-only persona, want 0", cloudPicked.calls.Load())
	}

	reqRuntimeFailInteractive := classTurn(principal.ClassOwner)
	reqRuntimeFailInteractive.TurnID = "turn-runtime-fail-interactive"
	reqRuntimeFailInteractive.Origin = turn.OriginApp
	reqRuntimeFailInteractive.ModelOverride = "provider-outage"
	reqRuntimeFailInteractive.Parts = []runtimeingress.InputPart{{Text: "hello outage"}}
	if err := runTurn(t.Context(), exec, reqRuntimeFailInteractive); !fault.HasCode(err, turn.ErrorCodeModelUnavailable) {
		t.Fatalf("runtime provider failure on interactive pinned model err = %v, want %q", err, turn.ErrorCodeModelUnavailable)
	}

	reqRuntimeFailUnattended := classTurn(principal.ClassOwner)
	reqRuntimeFailUnattended.TurnID = "turn-runtime-fail-unattended"
	reqRuntimeFailUnattended.Origin = turn.OriginSchedule
	reqRuntimeFailUnattended.ModelOverride = "provider-outage"
	reqRuntimeFailUnattended.Parts = []runtimeingress.InputPart{{Text: "nightly outage"}}
	if err := runTurn(t.Context(), exec, reqRuntimeFailUnattended); !fault.HasCode(err, turn.ErrorCodeModelDown) {
		t.Fatalf("runtime provider failure on unattended pinned model err = %v, want %q", err, turn.ErrorCodeModelDown)
	}
	if defaultLLM.calls.Load() != 0 {
		t.Fatalf("default model called %d times on runtime pinned-model outage; silent fallback forbidden", defaultLLM.calls.Load())
	}
	_ = auraagent.DefaultID
}
