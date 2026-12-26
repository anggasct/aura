package halt_test

import (
	"context"
	"database/sql"
	"errors"
	"iter"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func openHaltTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	history, err := sqlite.History(halt.Schema())
	if err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Compose: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, history); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type toggleGate struct {
	halted atomic.Bool
	err    error
}

func (g *toggleGate) IsHalted(_ context.Context, _ string) (bool, error) {
	if g.err != nil {
		return true, g.err
	}
	return g.halted.Load(), nil
}

type fakeLLM struct {
	calls atomic.Int32
}

func (f *fakeLLM) Name() string { return "fake-llm" }

func (f *fakeLLM) GenerateContent(_ context.Context, _ *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		f.calls.Add(1)
		yield(&aurallm.LLMResponse{}, nil)
	}
}

type fakeEmbedder struct {
	calls atomic.Int32
}

func (f *fakeEmbedder) Embed(_ context.Context, _ embedding.Role, texts []string) ([][]float32, error) {
	f.calls.Add(1)
	out := make([][]float32, len(texts))
	return out, nil
}

func (f *fakeEmbedder) ModelID() string { return "fake-embed" }

func (f *fakeEmbedder) Dimensions() int { return 4 }

type fakeSTT struct {
	calls atomic.Int32
}

func (f *fakeSTT) Transcribe(_ context.Context, _ *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	f.calls.Add(1)
	return &speech.Transcript{Text: "hello"}, nil
}

type fakeTTS struct {
	calls atomic.Int32
}

func (f *fakeTTS) Synthesize(_ context.Context, _ string, _ *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	f.calls.Add(1)
	return &speech.SynthesisStream{}, nil
}

type fakeRealtime struct {
	calls atomic.Int32
}

func (f *fakeRealtime) OpenStream(_ context.Context, _ *speech.StreamOptions) (speech.SpeechStream, error) {
	f.calls.Add(1)
	return nil, errors.New("fake stream")
}

type recordingCanceller struct {
	store          *halt.Store
	sawPersisted   bool
	cancelReturned halt.StopResult
}

func (c *recordingCanceller) CancelAll(ctx context.Context, ownerID, _ string) halt.StopResult {
	halted, err := c.store.IsHalted(ctx, ownerID)
	c.sawPersisted = err == nil && halted
	return c.cancelReturned
}

type fakeConstitutionBridge struct {
	halted      bool
	haltCalls   int
	resumeCalls int
	resumeErr   error
	stillHalted bool
}

func (b *fakeConstitutionBridge) IsHalted(_ context.Context, _ string) (bool, error) {
	return b.halted, nil
}

func (b *fakeConstitutionBridge) Halt(_ context.Context, _, _ string) error {
	b.haltCalls++
	b.halted = true
	return nil
}

func (b *fakeConstitutionBridge) Resume(_ context.Context, _ string) (bool, error) {
	b.resumeCalls++
	if b.resumeErr != nil {
		return true, b.resumeErr
	}
	if b.stillHalted {
		return true, nil
	}
	b.halted = false
	return false, nil
}

func TestCompositeGateAllFourCombinations(t *testing.T) {
	ctx := t.Context()
	db := openHaltTestDB(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	store := halt.NewStore(db, func() time.Time { return now })
	sec := &toggleGate{}
	gate := halt.NewCompositeGate(store, sec)

	cases := []struct {
		name      string
		owner     bool
		secondary bool
		want      bool
	}{
		{"neither_halted", false, false, false},
		{"owner_only", true, false, true},
		{"constitution_only", false, true, true},
		{"both_halted", true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.owner {
				if _, err := store.SetHalted(ctx, principal.OwnerID, "web", "test"); err != nil {
					t.Fatalf("SetHalted: %v", err)
				}
			} else {
				if _, err := store.SetResumed(ctx, principal.OwnerID); err != nil {
					t.Fatalf("SetResumed: %v", err)
				}
			}
			sec.halted.Store(tc.secondary)
			got, err := gate.IsHalted(ctx, principal.OwnerID)
			if err != nil {
				t.Fatalf("IsHalted: %v", err)
			}
			if got != tc.want {
				t.Fatalf("IsHalted() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStopPersistsBeforeCancellingAndSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	db := openHaltTestDB(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	store := halt.NewStore(db, func() time.Time { return now })
	canceller := &recordingCanceller{
		store: store,
		cancelReturned: halt.StopResult{
			Ended: []halt.StopItem{{Kind: "turn", Label: "Active chat turns", Count: 2}},
		},
	}
	svc, err := halt.NewService(&halt.ServiceOptions{
		Store:     store,
		Canceller: canceller,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.Stop(ctx, principal.OwnerID, "dev-phone", "owner_stop")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !canceller.sawPersisted {
		t.Fatal("owner_halt must be persisted to SQLite BEFORE cancellation fan-out starts")
	}
	if len(res.Ended) != 1 || res.Ended[0].Count != 2 {
		t.Fatalf("Stop result ended = %+v, want 1 item with count 2", res.Ended)
	}

	restartedStore := halt.NewStore(db, func() time.Time { return now.Add(time.Minute) })
	restartedSvc, err := halt.NewService(&halt.ServiceOptions{Store: restartedStore})
	if err != nil {
		t.Fatalf("restarted NewService: %v", err)
	}
	halted, err := restartedSvc.IsHalted(ctx, principal.OwnerID)
	if err != nil || !halted {
		t.Fatalf("restarted IsHalted = (%v, %v), want (true, nil)", halted, err)
	}
	st, err := restartedSvc.Status(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("restarted Status: %v", err)
	}
	if !st.Halted || !st.OwnerHalted || len(st.Ended) != 1 {
		t.Fatalf("restarted Status = %+v, want halted with persisted ended items", st)
	}
}

func TestGatewayWrappersKeepFakeCountersAtZeroWhileHalted(t *testing.T) {
	ctx := t.Context()
	gate := &toggleGate{}
	gate.halted.Store(true)

	llmClient := &fakeLLM{}
	wrappedLLM := halt.WrapLLM(llmClient, gate, principal.OwnerID)
	var llmErr error
	for _, err := range wrappedLLM.GenerateContent(ctx, &aurallm.LLMRequest{}, false) {
		llmErr = err
	}
	if !fault.HasCode(llmErr, halt.ErrorCodeAuraStopped) {
		t.Fatalf("wrapped LLM err = %v, want %q", llmErr, halt.ErrorCodeAuraStopped)
	}
	if llmClient.calls.Load() != 0 {
		t.Fatalf("fake LLM calls = %d while halted, want 0", llmClient.calls.Load())
	}

	embClient := &fakeEmbedder{}
	wrappedEmb := halt.WrapEmbedder(embClient, gate, principal.OwnerID)
	if _, err := wrappedEmb.Embed(ctx, embedding.RoleQuery, []string{"secret"}); !fault.HasCode(err, halt.ErrorCodeAuraStopped) {
		t.Fatalf("wrapped Embedder err = %v, want %q", err, halt.ErrorCodeAuraStopped)
	}
	if embClient.calls.Load() != 0 {
		t.Fatalf("fake Embedder calls = %d while halted, want 0", embClient.calls.Load())
	}

	sttClient := &fakeSTT{}
	wrappedSTT := halt.WrapSpeechToText(sttClient, gate, principal.OwnerID)
	if _, err := wrappedSTT.Transcribe(ctx, &speech.AudioSource{}, nil); !fault.HasCode(err, halt.ErrorCodeAuraStopped) {
		t.Fatalf("wrapped STT err = %v, want %q", err, halt.ErrorCodeAuraStopped)
	}
	if sttClient.calls.Load() != 0 {
		t.Fatalf("fake STT calls = %d while halted, want 0", sttClient.calls.Load())
	}

	ttsClient := &fakeTTS{}
	wrappedTTS := halt.WrapTextToSpeech(ttsClient, gate, principal.OwnerID)
	if _, err := wrappedTTS.Synthesize(ctx, "hello", nil); !fault.HasCode(err, halt.ErrorCodeAuraStopped) {
		t.Fatalf("wrapped TTS err = %v, want %q", err, halt.ErrorCodeAuraStopped)
	}
	if ttsClient.calls.Load() != 0 {
		t.Fatalf("fake TTS calls = %d while halted, want 0", ttsClient.calls.Load())
	}

	rtClient := &fakeRealtime{}
	wrappedRT := halt.WrapRealtimeSpeech(rtClient, gate, principal.OwnerID)
	if _, err := wrappedRT.OpenStream(ctx, &speech.StreamOptions{}); !fault.HasCode(err, halt.ErrorCodeAuraStopped) {
		t.Fatalf("wrapped Realtime err = %v, want %q", err, halt.ErrorCodeAuraStopped)
	}
	if rtClient.calls.Load() != 0 {
		t.Fatalf("fake Realtime calls = %d while halted, want 0", rtClient.calls.Load())
	}

	gate.halted.Store(false)
	for _, err := range wrappedLLM.GenerateContent(ctx, &aurallm.LLMRequest{}, false) {
		if err != nil {
			t.Fatalf("unhalted LLM err = %v", err)
		}
	}
	if llmClient.calls.Load() != 1 {
		t.Fatalf("unhalted LLM calls = %d, want 1", llmClient.calls.Load())
	}
}

func TestConstitutionBridgeSyncsStopAndResumeAndReportsResidualHalt(t *testing.T) {
	ctx := t.Context()
	db := openHaltTestDB(t)
	store := halt.NewStore(db, time.Now)
	bridge := &fakeConstitutionBridge{}
	svc, err := halt.NewService(&halt.ServiceOptions{
		Store:        store,
		Constitution: bridge,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.Stop(ctx, principal.OwnerID, "web", "panic"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if bridge.haltCalls != 1 || !bridge.halted {
		t.Fatalf("expected constitution bridge Halt to be called once, got calls=%d halted=%v", bridge.haltCalls, bridge.halted)
	}

	res, err := svc.Resume(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if res.ConstitutionStillHalted {
		t.Fatal("expected ConstitutionStillHalted=false when constitution resumed cleanly")
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); err != nil || halted {
		t.Fatalf("IsHalted after clean resume = (%v, %v), want (false, nil)", halted, err)
	}

	if _, err := svc.Stop(ctx, principal.OwnerID, "web", "panic-2"); err != nil {
		t.Fatalf("Stop 2: %v", err)
	}
	bridge.resumeErr = errors.New("host key required")
	res2, err := svc.Resume(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Resume 2: %v", err)
	}
	if !res2.ConstitutionStillHalted {
		t.Fatal("expected ConstitutionStillHalted=true when constitution requires separate host ceremony")
	}
	if halted, err := svc.IsHalted(ctx, principal.OwnerID); err != nil || !halted {
		t.Fatalf("IsHalted when constitution still halted = (%v, %v), want (true, nil)", halted, err)
	}
}
