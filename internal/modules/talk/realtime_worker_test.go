package talk_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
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
}

func TestTalkVoiceCannotBypassBiometricApproval(t *testing.T) {
	store := openTalkTestStore(t)
	live := newScriptableLiveSession()
	exec := &blockingToolExecutor{
		started: make(chan *talk.ToolCallRequest, 4),
		release: make(chan struct{}),
		response: talk.ToolCallResult{
			ApprovalRequired: true,
			ApprovalTokenID:  "apr_biometric_1",
			Summary:          "native biometric approval card required",
		},
	}
	close(exec.release)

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
	sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{SessionID: "app/main/rt3"}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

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
				if json.Unmarshal(fr.Payload, &ws) == nil && ws.State == talk.WorkerStateAwaitingApproval {
					gotAwaiting = true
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
}
