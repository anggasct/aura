package talk_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type slowInterruptLiveSession struct {
	*scriptableLiveSession
	interruptDelay time.Duration
}

func (s *slowInterruptLiveSession) Interrupt(ctx context.Context) (uint64, error) {
	select {
	case <-time.After(s.interruptDelay):
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return s.scriptableLiveSession.Interrupt(ctx)
}

type slowInterruptPort struct {
	sess multimodal.LiveSession
}

func (p *slowInterruptPort) Name() string { return multimodal.AdapterGeminiLive }
func (p *slowInterruptPort) OpenSession(_ context.Context, _ *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	return p.sess, nil
}

func TestHandleBargeInCancelsWorkersAndHookUnder50msDespiteSlowNetworkInterrupt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "talk_bargein.db")
	sqlitetest.Seed(t, dbPath, talk.Schema(), turnstore.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := talk.Default()
	cfg.Realtime.Adapter = multimodal.AdapterGeminiLive
	if err := cfg.Validate(); err != nil {
		t.Fatalf("gemini_live without manual endpoint_url must validate cleanly: %v", err)
	}
	if talk.CanonicalOmniWSEndpoint(multimodal.AdapterGeminiLive) == "" ||
		talk.CanonicalOmniWSEndpoint(multimodal.AdapterOpenAIWS) == "" {
		t.Fatal("expected non-empty canonical WSS endpoints for gemini_live and openai_realtime")
	}

	baseLive := newScriptableLiveSession()
	slowLive := &slowInterruptLiveSession{
		scriptableLiveSession: baseLive,
		interruptDelay:        500 * time.Millisecond,
	}

	workerCancelled := make(chan time.Time, 1)
	workerStarted := make(chan struct{}, 1)
	hookFired := make(chan time.Time, 1)

	exec := &funcToolExecutor{
		fn: func(runCtx context.Context, _ *talk.ToolCallRequest) (talk.ToolCallResult, error) {
			select {
			case workerStarted <- struct{}{}:
			default:
			}
			<-runCtx.Done()
			workerCancelled <- time.Now()
			return talk.ToolCallResult{Error: "cancelled"}, runCtx.Err()
		},
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       cfg,
		RealtimePort: &slowInterruptPort{sess: slowLive},
		ToolExecutor: exec,
		OnBargeIn: func(_, _ string) {
			hookFired <- time.Now()
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sess, err := mgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{
		SessionID: "app/main/bargein-fast",
	}, newRealtimeSink())
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	baseLive.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-batch-1",
			GenerationID:  1,
			ToolName:      "aura_desktop_act_batch",
			ArgumentsJSON: json.RawMessage(`{"session_id":"dsess_1"}`),
		},
	}

	select {
	case <-workerStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tool worker start")
	}

	start := time.Now()
	bargeDone := make(chan error, 1)
	go func() {
		bargeDone <- sess.HandleBargeIn(ctx, &talk.BargeInPayload{
			GenerationID: 1,
			Action:       talk.BargeInCancelTurn,
		})
	}()

	var cancelledAt, hookAt time.Time
	select {
	case cancelledAt = <-workerCancelled:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("worker was not cancelled before slow network live.Interrupt")
	}
	select {
	case hookAt = <-hookFired:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("OnBargeIn hook did not fire before slow network live.Interrupt")
	}

	if d := cancelledAt.Sub(start); d > 50*time.Millisecond {
		t.Fatalf("worker cancellation took %v, want <= 50ms", d)
	}
	if d := hookAt.Sub(start); d > 50*time.Millisecond {
		t.Fatalf("OnBargeIn hook took %v, want <= 50ms", d)
	}

	if err := <-bargeDone; err != nil {
		t.Fatalf("HandleBargeIn: %v", err)
	}
}

func TestHandleBargeInInterruptSpeechCancelsDesktopWorkerOnlyAndClearsWorkRunning(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "talk_bargein_speech.db")
	sqlitetest.Seed(t, dbPath, talk.Schema(), turnstore.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := talk.Default()
	cfg.Realtime.Adapter = multimodal.AdapterGeminiLive

	baseLive := newScriptableLiveSession()
	slowLive := &slowInterruptLiveSession{
		scriptableLiveSession: baseLive,
		interruptDelay:        400 * time.Millisecond,
	}

	desktopStarted := make(chan struct{}, 1)
	desktopCancelled := make(chan time.Time, 1)
	nonDesktopStarted := make(chan struct{}, 1)
	nonDesktopRelease := make(chan struct{})
	nonDesktopCompleted := make(chan struct{}, 1)

	exec := &funcToolExecutor{
		fn: func(runCtx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
			if req.ToolName == "aura_desktop_act_batch" {
				desktopStarted <- struct{}{}
				<-runCtx.Done()
				desktopCancelled <- time.Now()
				return talk.ToolCallResult{Error: "cancelled"}, runCtx.Err()
			}
			nonDesktopStarted <- struct{}{}
			select {
			case <-nonDesktopRelease:
				nonDesktopCompleted <- struct{}{}
				return talk.ToolCallResult{OutputJSON: json.RawMessage(`"ok"`)}, nil
			case <-runCtx.Done():
				return talk.ToolCallResult{Error: "cancelled"}, runCtx.Err()
			}
		},
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       cfg,
		RealtimePort: &slowInterruptPort{sess: slowLive},
		ToolExecutor: exec,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sess, err := mgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{
		SessionID: "app/main/bargein-speech",
	}, newRealtimeSink())
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	baseLive.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-desk-1",
			GenerationID:  1,
			ToolName:      "aura_desktop_act_batch",
			ArgumentsJSON: json.RawMessage(`{"session_id":"dsess_1"}`),
		},
	}
	baseLive.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-search-1",
			GenerationID:  1,
			ToolName:      "memory_search",
			ArgumentsJSON: json.RawMessage(`{"q":"notes"}`),
		},
	}

	<-desktopStarted
	<-nonDesktopStarted

	start := time.Now()
	bargeDone := make(chan error, 1)
	go func() {
		bargeDone <- sess.HandleBargeIn(ctx, &talk.BargeInPayload{
			GenerationID: 1,
			Action:       talk.BargeInInterruptSpeech,
		})
	}()

	select {
	case cancelledAt := <-desktopCancelled:
		if d := cancelledAt.Sub(start); d > 50*time.Millisecond {
			t.Fatalf("desktop worker cancellation took %v, want <= 50ms", d)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("desktop worker was not cancelled on BargeInInterruptSpeech")
	}

	close(nonDesktopRelease)
	select {
	case <-nonDesktopCompleted:
	case <-time.After(2 * time.Second):
		t.Fatal("non-desktop worker should survive BargeInInterruptSpeech and complete")
	}
	if err := <-bargeDone; err != nil {
		t.Fatalf("HandleBargeIn: %v", err)
	}
}

type funcToolExecutor struct {
	fn func(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error)
}

func (f *funcToolExecutor) ExecuteTool(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
	return f.fn(ctx, req)
}
