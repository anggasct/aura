package telephony_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "telephony.db")
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations, err := sqlite.History(usage.Schema(), telephony.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

type testLiveSession struct {
	mu          sync.Mutex
	events      chan multimodal.LiveEvent
	audioIn     []multimodal.PCM16Frame
	toolResults []multimodal.ToolResponse
	closed      atomic.Bool
	closedAt    time.Time
	closeOnce   sync.Once
}

func newTestLiveSession() *testLiveSession {
	return &testLiveSession{
		events: make(chan multimodal.LiveEvent, 32),
	}
}

func (s *testLiveSession) SendAudio(_ context.Context, frame multimodal.PCM16Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audioIn = append(s.audioIn, frame)
	return nil
}

func (s *testLiveSession) SendVideoFrame(_ context.Context, _ multimodal.BoundedJPEGFrame) error {
	return nil
}

func (s *testLiveSession) SendToolResult(_ context.Context, resp *multimodal.ToolResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if resp != nil {
		s.toolResults = append(s.toolResults, *resp)
	}
	return nil
}

func (s *testLiveSession) Interrupt(_ context.Context) (uint64, error) {
	return 1, nil
}

func (s *testLiveSession) Events() <-chan multimodal.LiveEvent {
	return s.events
}

func (s *testLiveSession) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.mu.Lock()
		s.closedAt = time.Now()
		s.mu.Unlock()
		close(s.events)
	})
	return nil
}

type testRealtimePort struct {
	mu              sync.Mutex
	openCount       int
	lastCfg         *multimodal.SessionConfig
	lastRestriction *turn.ToolRestriction
	session         *testLiveSession
	openedCh        chan struct{}
}

func newTestRealtimePort() *testRealtimePort {
	return &testRealtimePort{
		session:  newTestLiveSession(),
		openedCh: make(chan struct{}, 4),
	}
}

func (p *testRealtimePort) Name() string { return "test-realtime" }

func (p *testRealtimePort) OpenSession(ctx context.Context, cfg *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	p.mu.Lock()
	p.openCount++
	if cfg != nil {
		cp := *cfg
		p.lastCfg = &cp
	}
	p.lastRestriction = turn.ToolRestrictionFrom(ctx)
	sess := p.session
	p.mu.Unlock()
	select {
	case p.openedCh <- struct{}{}:
	default:
	}
	return sess, nil
}

type testOwnerSink struct {
	mu         sync.Mutex
	frames     []turn.HubFrame
	audioCount int
	audioCh    chan []byte
}

func newTestOwnerSink() *testOwnerSink {
	return &testOwnerSink{
		audioCh: make(chan []byte, 32),
	}
}

func (s *testOwnerSink) SendJSON(_ context.Context, frame *turn.HubFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if frame != nil {
		s.frames = append(s.frames, *frame)
	}
	return nil
}

func (s *testOwnerSink) SendAudio(_ context.Context, pcm16 []byte, _ uint32, _ bool) error {
	s.mu.Lock()
	s.audioCount++
	s.mu.Unlock()
	cp := make([]byte, len(pcm16))
	copy(cp, pcm16)
	select {
	case s.audioCh <- cp:
	default:
	}
	return nil
}

type testTaintRecorder struct {
	mu    sync.Mutex
	marks map[string][]turn.TaintMark
}

func newTestTaintRecorder() *testTaintRecorder {
	return &testTaintRecorder{marks: make(map[string][]turn.TaintMark)}
}

func (r *testTaintRecorder) RecordTaint(_ context.Context, sessionID string, mark turn.TaintMark) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.marks[sessionID] = append(r.marks[sessionID], mark)
	return nil
}

type testAuditLogger struct {
	mu     sync.Mutex
	events []string
}

func (l *testAuditLogger) RecordTelephonyAudit(_ context.Context, _, _, action string, _ map[string]any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, action)
	return nil
}

type testConstitutionGate struct {
	halted bool
}

func (g *testConstitutionGate) IsHalted(_ context.Context, _ string) (bool, error) {
	return g.halted, nil
}

type testEffectExecutor struct {
	mu        sync.Mutex
	calls     int
	failAfter bool
}

type testSynthesizer struct{}

func (testSynthesizer) SynthesizePCM16K(_ context.Context, _ string) ([]byte, error) {
	return make([]byte, 1280), nil
}

func (e *testEffectExecutor) ExecuteExternal(ctx context.Context, _, _ string, _ json.RawMessage, fn func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	e.mu.Lock()
	e.calls++
	failAfter := e.failAfter
	e.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	if failAfter {
		return nil, context.DeadlineExceeded
	}
	return out, nil
}
