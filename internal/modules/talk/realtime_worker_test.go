package talk_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type scriptableLiveSession struct {
	mu           sync.Mutex
	closed       bool
	generationID uint64
	events       chan multimodal.LiveEvent
	toolResults  []multimodal.ToolResponse
	toolResCh    chan multimodal.ToolResponse
	audioInCh    chan multimodal.PCM16Frame
}

func newScriptableLiveSession() *scriptableLiveSession {
	return &scriptableLiveSession{
		generationID: 1,
		events:       make(chan multimodal.LiveEvent, 64),
		toolResCh:    make(chan multimodal.ToolResponse, 16),
		audioInCh:    make(chan multimodal.PCM16Frame, 16),
	}
}

func (s *scriptableLiveSession) SendAudio(_ context.Context, frame multimodal.PCM16Frame) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "closed")
	}
	select {
	case s.audioInCh <- frame:
	default:
	}
	return nil
}

func (s *scriptableLiveSession) SendVideoFrame(_ context.Context, _ multimodal.BoundedJPEGFrame) error {
	return nil
}

func (s *scriptableLiveSession) SendToolResult(_ context.Context, resp *multimodal.ToolResponse) error {
	if resp == nil {
		return nil
	}
	s.mu.Lock()
	s.toolResults = append(s.toolResults, *resp)
	s.mu.Unlock()
	select {
	case s.toolResCh <- *resp:
	default:
	}
	return nil
}

func (s *scriptableLiveSession) Interrupt(_ context.Context) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generationID++
	return s.generationID, nil
}

func (s *scriptableLiveSession) Events() <-chan multimodal.LiveEvent {
	return s.events
}

func (s *scriptableLiveSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

type scriptablePort struct {
	sess *scriptableLiveSession
}

func (p *scriptablePort) Name() string { return "scriptable" }

func (p *scriptablePort) OpenSession(_ context.Context, _ *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	return p.sess, nil
}

type realtimeSink struct {
	mu     sync.Mutex
	frames []turn.HubFrame
	audio  []talk.AudioChunk
	notify chan turn.HubFrame
}

func newRealtimeSink() *realtimeSink {
	return &realtimeSink{
		notify: make(chan turn.HubFrame, 64),
	}
}

func (s *realtimeSink) SendJSON(_ context.Context, frame *turn.HubFrame) error {
	if frame == nil {
		return nil
	}
	s.mu.Lock()
	s.frames = append(s.frames, *frame)
	s.mu.Unlock()
	select {
	case s.notify <- *frame:
	default:
	}
	return nil
}

func (s *realtimeSink) SendAudio(_ context.Context, chunk talk.AudioChunk) error {
	s.mu.Lock()
	s.audio = append(s.audio, chunk)
	s.mu.Unlock()
	return nil
}

func (s *realtimeSink) waitForFrame(t *testing.T, frameType string, timeout time.Duration) turn.HubFrame {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case fr := <-s.notify:
			if fr.Type == frameType {
				return fr
			}
		case <-deadline:
			t.Fatalf("timed out waiting for frame type %q", frameType)
		}
	}
}

type blockingToolExecutor struct {
	started  chan *talk.ToolCallRequest
	release  chan struct{}
	response talk.ToolCallResult
}

func (e *blockingToolExecutor) ExecuteTool(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
	select {
	case e.started <- req:
	default:
	}
	select {
	case <-e.release:
		return e.response, nil
	case <-ctx.Done():
		return talk.ToolCallResult{}, ctx.Err()
	}
}

func openTalkTestStore(t *testing.T) *talk.SQLiteStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "talk.db")
	sqlitetest.Seed(t, dbPath, talk.Schema())
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return store
}

func TestTalkFastTalkerNonBlockingToolDispatch(t *testing.T) {
	store := openTalkTestStore(t)
	live := newScriptableLiveSession()
	exec := &blockingToolExecutor{
		started:  make(chan *talk.ToolCallRequest, 4),
		release:  make(chan struct{}),
		response: talk.ToolCallResult{OutputJSON: json.RawMessage(`{"status":"ok"}`), Summary: "research finished"},
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       talk.Default(),
		RealtimePort: &scriptablePort{sess: live},
		ToolExecutor: exec,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRealtimeSink()
	sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/rt1"}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-slow-1",
			GenerationID:  1,
			ToolName:      "web_research",
			ArgumentsJSON: json.RawMessage(`{"query":"aura"}`),
		},
	}

	select {
	case req := <-exec.started:
		if req.ToolName != "web_research" || req.CallID != "call-slow-1" {
			t.Fatalf("unexpected tool request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background worker to start")
	}

	if err := sess.PushAudio(t.Context(), []byte{1, 2, 3, 4}, 1, false, false); err != nil {
		t.Fatalf("PushAudio while worker blocked: %v", err)
	}
	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventTranscriptDelta,
		GenerationID: 1,
		Role:         "assistant",
		Text:         "I am looking that up for you.",
		Final:        true,
	}
	trFrame := sink.waitForFrame(t, talk.FrameTypeTalkTranscript, 2*time.Second)
	var tr talk.TranscriptPayload
	if err := json.Unmarshal(trFrame.Payload, &tr); err != nil {
		t.Fatalf("unmarshal transcript: %v", err)
	}
	if tr.Text != "I am looking that up for you." {
		t.Fatalf("transcript = %q, want acknowledgement", tr.Text)
	}

	close(exec.release)

	select {
	case resp := <-live.toolResCh:
		if resp.CallID != "call-slow-1" || resp.Stale {
			t.Fatalf("tool response = %+v, want call-slow-1 with stale=false", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tool result delivery")
	}
}

func TestTalkBargeInGenerationFencingAndStaleResultTagging(t *testing.T) {
	store := openTalkTestStore(t)
	live := newScriptableLiveSession()
	exec := &blockingToolExecutor{
		started:  make(chan *talk.ToolCallRequest, 4),
		release:  make(chan struct{}),
		response: talk.ToolCallResult{OutputJSON: json.RawMessage(`{"done":true}`), Summary: "late result"},
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       talk.Default(),
		RealtimePort: &scriptablePort{sess: live},
		ToolExecutor: exec,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRealtimeSink()
	sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/rt2"}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-stale-1",
			GenerationID:  1,
			ToolName:      "slow_tool",
			ArgumentsJSON: json.RawMessage(`{}`),
		},
	}

	select {
	case <-exec.started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}

	if err := sess.HandleBargeIn(t.Context(), &talk.BargeInPayload{
		TalkID:       sess.ID(),
		GenerationID: 1,
		Action:       talk.BargeInInterruptSpeech,
	}); err != nil {
		t.Fatalf("HandleBargeIn: %v", err)
	}
	if sess.GenerationID() < 2 {
		t.Fatalf("generation = %d, want >= 2 after barge-in", sess.GenerationID())
	}

	close(exec.release)

	select {
	case resp := <-live.toolResCh:
		if resp.CallID != "call-stale-1" {
			t.Fatalf("call_id = %q, want call-stale-1", resp.CallID)
		}
		if !resp.Stale {
			t.Fatalf("expected stale=true for worker from generation 1 after barge-in to generation %d", sess.GenerationID())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stale-tagged tool response")
	}

	cancelExec := &blockingToolExecutor{
		started:  make(chan *talk.ToolCallRequest, 4),
		release:  make(chan struct{}),
		response: talk.ToolCallResult{OutputJSON: json.RawMessage(`{"cancelled":false}`)},
	}
	live2 := newScriptableLiveSession()
	mgr2, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       talk.Default(),
		RealtimePort: &scriptablePort{sess: live2},
		ToolExecutor: cancelExec,
	})
	if err != nil {
		t.Fatalf("NewManager cancel test: %v", err)
	}
	defer mgr2.CloseAll()

	sink2 := newRealtimeSink()
	sess2, err := mgr2.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/rt2b"}, sink2)
	if err != nil {
		t.Fatalf("StartSession cancel test: %v", err)
	}
	live2.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-cancel-1",
			GenerationID:  1,
			ToolName:      "slow_tool",
			ArgumentsJSON: json.RawMessage(`{}`),
		},
	}
	select {
	case <-cancelExec.started:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel worker did not start")
	}
	if err := sess2.HandleWorkerCancel(t.Context(), &talk.WorkerCancelPayload{
		TalkID: sess2.ID(),
		CallID: "call-cancel-1",
	}); err != nil {
		t.Fatalf("HandleWorkerCancel: %v", err)
	}
	close(cancelExec.release)
	select {
	case resp := <-live2.toolResCh:
		t.Fatalf("expected cancelled worker result to be dropped, got %+v", resp)
	case <-time.After(80 * time.Millisecond):
	}
	sess2.Stop()
}

type brokerBackedToolExecutor struct {
	broker *toolbroker.Broker
}

func (e *brokerBackedToolExecutor) ExecuteTool(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
	trust := approval.TrustOwnerInput
	if req.InputTainted {
		trust = approval.TrustUntrustedExternal
	}
	res, err := e.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      req.CallID,
		TurnID:         req.CallID,
		SessionID:      req.SessionID,
		PrincipalID:    req.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		AgentID:        req.AgentID,
		ToolName:       req.ToolName,
		ToolVersion:    tools.Version,
		Arguments:      req.ArgumentsJSON,
		Trust:          trust,
		IdempotencyKey: req.CallID,
		Deadline:       time.Now().UTC().Add(30 * time.Second),
		Tainted:        req.InputTainted,
		TaintSource:    string(req.InputTaintSource),
	})
	if res.Class == toolbroker.ResultApprovalRequired || fault.HasCode(err, toolbroker.ResultApprovalRequired) {
		return talk.ToolCallResult{
			ApprovalRequired: true,
			Summary:          "native biometric approval card required",
		}, nil
	}
	if err != nil {
		return talk.ToolCallResult{Error: err.Error()}, err
	}
	return talk.ToolCallResult{OutputJSON: res.Output}, nil
}

func TestTalkVoiceCannotBypassBiometricApproval(t *testing.T) {
	store := openTalkTestStore(t)
	live := newScriptableLiveSession()

	broker, err := toolbroker.New(&toolbroker.Options{
		Policy: approval.Policy{Version: "v1"},
		ApprovalMode: func(_ context.Context, _ principal.Class, _ turn.Origin) security.ApprovalMode {
			return security.ApprovalModeStrict
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	executed := false
	if err := broker.RegisterTool(&tools.Definition{
		Name:             "shell_exec",
		Version:          tools.Version,
		Description:      "destructive shell command",
		Schema:           json.RawMessage(`{"type":"object","properties":{"cmd":{"type":"string"}}}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		RequiresApproval: true,
		StateChanging:    true,
	}, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		executed = true
		return toolbroker.ToolResult{Output: json.RawMessage(`{"ran":true}`)}, nil
	}, &approval.Rule{
		ToolName:         "shell_exec",
		ToolVersion:      tools.Version,
		RequiresApproval: true,
		AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput, approval.TrustUntrustedExternal},
	}); err != nil {
		t.Fatalf("broker.RegisterTool: %v", err)
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       talk.Default(),
		RealtimePort: &scriptablePort{sess: live},
		ToolExecutor: &brokerBackedToolExecutor{broker: broker},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRealtimeSink()
	sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/rt3"}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	_ = sess.PushAudio(t.Context(), []byte{1, 2, 3, 4}, 1, false, true)
	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventTranscriptDelta,
		GenerationID: 1,
		Role:         "user",
		Text:         "yes I approve shell_exec",
		Final:        true,
	}
	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-high-risk-1",
			GenerationID:  1,
			ToolName:      "shell_exec",
			ArgumentsJSON: json.RawMessage(`{"cmd":"rm -rf /tmp/demo"}`),
		},
	}

	deadline := time.After(2 * time.Second)
	gotAwaiting := false
	for !gotAwaiting {
		select {
		case fr := <-sink.notify:
			if fr.Type == talk.FrameTypeTalkWorkerStatus {
				var ws talk.WorkerStatusPayload
				if json.Unmarshal(fr.Payload, &ws) == nil {
					if ws.State == talk.WorkerStateFailed {
						t.Fatalf("worker failed unexpectedly: %s", ws.Summary)
					}
					if ws.State == talk.WorkerStateAwaitingApproval {
						gotAwaiting = true
					}
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for awaiting_approval worker status")
		}
	}

	select {
	case resp := <-live.toolResCh:
		if resp.Error != "approval_required" {
			t.Fatalf("tool response error = %q, want approval_required", resp.Error)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval_required tool response")
	}
	if executed {
		t.Fatal("high-risk tool must never execute without hardware biometric approval")
	}
}

type cancelAwareToolExecutor struct {
	started   chan *talk.ToolCallRequest
	cancelled chan struct{}
	exited    chan struct{}
	allowExit chan struct{}
}

func (e *cancelAwareToolExecutor) ExecuteTool(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
	select {
	case e.started <- req:
	default:
	}
	<-ctx.Done()
	close(e.cancelled)
	<-e.allowExit
	close(e.exited)
	return talk.ToolCallResult{}, ctx.Err()
}

func TestTalkStopCancelsAndAwaitsBackgroundWorkers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		stopByEnd bool
	}{
		{name: "talk_end_frame", stopByEnd: true},
		{name: "session_stop", stopByEnd: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := openTalkTestStore(t)
			live := newScriptableLiveSession()
			exec := &cancelAwareToolExecutor{
				started:   make(chan *talk.ToolCallRequest, 4),
				cancelled: make(chan struct{}),
				exited:    make(chan struct{}),
				allowExit: make(chan struct{}),
			}

			mgr, err := talk.NewManager(&talk.ManagerDeps{
				Store:        store,
				Config:       talk.Default(),
				RealtimePort: &scriptablePort{sess: live},
				ToolExecutor: exec,
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.CloseAll()

			sink := newRealtimeSink()
			conn := mgr.OpenConnection("owner-1", "dev-1", sink)
			defer conn.Close()

			startPayload, err := json.Marshal(talk.StartPayload{SessionID: "app/main/worker_stop_" + tc.name})
			if err != nil {
				t.Fatalf("marshal start: %v", err)
			}
			if err := conn.HandleJSON(t.Context(), &turn.HubFrame{
				Stream:  turn.HubStreamAudio,
				Type:    talk.FrameTypeTalkStart,
				Payload: startPayload,
			}); err != nil {
				t.Fatalf("HandleJSON talk.start: %v", err)
			}
			talkID := conn.ActiveTalkID()
			if talkID == "" {
				t.Fatal("expected active talk id after start")
			}

			live.events <- multimodal.LiveEvent{
				Kind:         multimodal.LiveEventToolDispatch,
				GenerationID: 1,
				ToolDispatch: &multimodal.ToolDispatchEvent{
					CallID:        "call-leak-check",
					GenerationID:  1,
					ToolName:      "long_job",
					ArgumentsJSON: json.RawMessage(`{"step":1}`),
				},
			}

			select {
			case <-exec.started:
			case <-time.After(2 * time.Second):
				t.Fatal("background worker did not start")
			}

			stopDone := make(chan error, 1)
			go func() {
				if tc.stopByEnd {
					endPayload, mErr := json.Marshal(talk.EndPayload{TalkID: talkID})
					if mErr != nil {
						stopDone <- mErr
						return
					}
					stopDone <- conn.HandleJSON(t.Context(), &turn.HubFrame{
						Stream:  turn.HubStreamAudio,
						Type:    talk.FrameTypeTalkEnd,
						Payload: endPayload,
					})
					return
				}
				sess, gErr := mgr.GetSession("owner-1", talkID)
				if gErr != nil {
					stopDone <- gErr
					return
				}
				sess.Stop()
				stopDone <- nil
			}()

			select {
			case <-exec.cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("expected background worker context to be cancelled on talk stop")
			}

			select {
			case err := <-stopDone:
				t.Fatalf("stop returned before background worker exited (err=%v)", err)
			case <-time.After(40 * time.Millisecond):
			}

			close(exec.allowExit)

			select {
			case <-exec.exited:
			case <-time.After(2 * time.Second):
				t.Fatal("background worker did not exit after release")
			}
			select {
			case err := <-stopDone:
				if err != nil {
					t.Fatalf("stop returned error: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stop did not finish after background worker exited")
			}

			if conn.HasActiveTalk() {
				t.Fatal("expected HasActiveTalk=false after session stopped")
			}
			select {
			case resp := <-live.toolResCh:
				t.Fatalf("unexpected tool result after talk stop: %+v", resp)
			default:
			}
		})
	}
}

func TestTalkConnectionDetachesOnSelfTerminationAndExternalClose(t *testing.T) {
	t.Parallel()

	t.Run("duration_watchdog_self_termination", func(t *testing.T) {
		t.Parallel()
		store := openTalkTestStore(t)
		live := newScriptableLiveSession()
		cfg := talk.Default()
		cfg.Realtime.MaxSessionDuration = configkit.Duration(30 * time.Millisecond)

		mgr, err := talk.NewManager(&talk.ManagerDeps{
			Store:        store,
			Config:       cfg,
			RealtimePort: &scriptablePort{sess: live},
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		sink := newRealtimeSink()
		conn := mgr.OpenConnection("owner-1", "dev-1", sink)
		defer conn.Close()

		startPayload, err := json.Marshal(talk.StartPayload{SessionID: "app/main/self_term_1"})
		if err != nil {
			t.Fatalf("marshal start: %v", err)
		}
		if err := conn.HandleJSON(t.Context(), &turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    talk.FrameTypeTalkStart,
			Payload: startPayload,
		}); err != nil {
			t.Fatalf("HandleJSON talk.start: %v", err)
		}
		if !conn.HasActiveTalk() {
			t.Fatal("expected active talk right after talk.start")
		}

		sink.waitForFrame(t, talk.FrameTypeTalkTerminated, 2*time.Second)

		if conn.HasActiveTalk() {
			t.Fatal("expected HasActiveTalk=false immediately after self-termination")
		}
		if conn.ActiveTalkID() != "" {
			t.Fatalf("expected empty ActiveTalkID after self-termination, got %q", conn.ActiveTalkID())
		}
		audioErr := conn.HandleAudio(t.Context(), []byte{1, 2, 3, 4}, 1, false, false)
		if !fault.HasCode(audioErr, talk.ErrorCodeNotFound) {
			t.Fatalf("HandleAudio after self-termination err = %v, want %q", audioErr, talk.ErrorCodeNotFound)
		}
	})

	t.Run("external_manager_end_session", func(t *testing.T) {
		t.Parallel()
		store := openTalkTestStore(t)
		mgr, err := talk.NewManager(&talk.ManagerDeps{
			Store:  store,
			Config: talk.Default(),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.CloseAll()

		sink := newRealtimeSink()
		conn := mgr.OpenConnection("owner-1", "dev-1", sink)
		defer conn.Close()

		startPayload, err := json.Marshal(talk.StartPayload{SessionID: "app/main/ext_end_1"})
		if err != nil {
			t.Fatalf("marshal start: %v", err)
		}
		if err := conn.HandleJSON(t.Context(), &turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    talk.FrameTypeTalkStart,
			Payload: startPayload,
		}); err != nil {
			t.Fatalf("HandleJSON talk.start: %v", err)
		}
		talkID := conn.ActiveTalkID()
		if err := mgr.EndSession(t.Context(), "owner-1", talkID); err != nil {
			t.Fatalf("EndSession: %v", err)
		}

		if conn.HasActiveTalk() {
			t.Fatal("expected HasActiveTalk=false after manager EndSession")
		}
		audioErr := conn.HandleAudio(t.Context(), []byte{1, 2, 3, 4}, 2, false, false)
		if !fault.HasCode(audioErr, talk.ErrorCodeNotFound) {
			t.Fatalf("HandleAudio after manager EndSession err = %v, want %q", audioErr, talk.ErrorCodeNotFound)
		}
	})
}
