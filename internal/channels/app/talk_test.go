package appchannel_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type stubTalkService struct {
	mu          sync.Mutex
	conns       []*stubTalkConn
	closedCount int
}

type stubTalkConn struct {
	parent    *stubTalkService
	sink      appchannel.TalkSink
	mu        sync.Mutex
	active    bool
	jsonCalls []string
	audioSeqs []uint32
	closed    bool
}

func (s *stubTalkService) OpenConnection(_ *appdevice.Device, sink appchannel.TalkSink) appchannel.TalkConnection {
	c := &stubTalkConn{parent: s, sink: sink}
	s.mu.Lock()
	s.conns = append(s.conns, c)
	s.mu.Unlock()
	return c
}

func (c *stubTalkConn) HasActiveTalk() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

func (c *stubTalkConn) HandleJSON(ctx context.Context, frame *turn.HubFrame) error {
	c.mu.Lock()
	c.jsonCalls = append(c.jsonCalls, frame.Type)
	switch frame.Type {
	case "talk.start":
		c.active = true
	case "talk.end":
		c.active = false
	}
	c.mu.Unlock()
	if frame.Type == "talk.start" {
		return c.sink.SendJSON(ctx, &turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    "talk.started",
			Payload: json.RawMessage(`{"talk_id":"talk_stub","session_id":"app/main/s1","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}`),
		})
	}
	return nil
}

func (c *stubTalkConn) HandleAudio(ctx context.Context, pcm16 []byte, seq uint32, gap, _ bool) error {
	c.mu.Lock()
	c.audioSeqs = append(c.audioSeqs, seq)
	c.mu.Unlock()
	return c.sink.SendAudio(ctx, appchannel.TalkAudioChunk{
		PCM16: pcm16,
		Seq:   seq + 100,
		Gap:   gap,
	})
}

func (c *stubTalkConn) HandleVideo(_ context.Context, _ []byte, _, _ uint16, _ uint32, _, _ bool) error {
	return nil
}

func (c *stubTalkConn) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.active = false
	c.mu.Unlock()

	c.parent.mu.Lock()
	c.parent.closedCount++
	c.parent.mu.Unlock()
}

func newTalkTestRig(t *testing.T, svc appchannel.TalkService) *testRig {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "app.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	cfg.MaxWSPerDevice = 2

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            store,
		Sessions:         &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            &recordingTurns{},
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Talk:             svc,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &testRig{
		db:       db,
		identity: identity,
		store:    store,
		resolver: resolver,
		hub:      hub,
		handler:  handler,
		server:   server,
	}
}

func TestAppChannelTalkWSRoutingCapabilityAndDisconnectCleanup(t *testing.T) {
	t.Parallel()

	talkSvc := &stubTalkService{}
	rig := newTalkTestRig(t, talkSvc)

	_, voiceCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityVoice})
	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + voiceCred}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}

	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read initial resumed frame: %v", err)
	}

	startRaw, err := json.Marshal(turn.HubFrame{
		Stream:  turn.HubStreamAudio,
		Type:    "talk.start",
		Payload: json.RawMessage(`{"session_id":"app/main/s1","mode":"auto"}`),
	})
	if err != nil {
		t.Fatalf("marshal talk.start: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, startRaw); err != nil {
		t.Fatalf("write talk.start: %v", err)
	}

	mt, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read talk.started: %v", err)
	}
	if mt != websocket.MessageText {
		t.Fatalf("expected text frame, got %v", mt)
	}
	var startedFrame turn.HubFrame
	if err := json.Unmarshal(data, &startedFrame); err != nil {
		t.Fatalf("unmarshal started frame: %v", err)
	}
	if startedFrame.Stream != turn.HubStreamAudio || startedFrame.Type != "talk.started" {
		t.Fatalf("unexpected frame: %+v", startedFrame)
	}

	inPCM := appchannel.EncodeBinaryAudioFrame(appchannel.AudioTagIn, 0, 7, appchannel.AudioCodecPCM16_16KMono, []byte{1, 2, 3, 4})
	if err := conn.Write(ctx, websocket.MessageBinary, inPCM); err != nil {
		t.Fatalf("write binary audio: %v", err)
	}
	mt, outData, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read binary audio: %v", err)
	}
	if mt != websocket.MessageBinary || len(outData) != 12 || outData[0] != appchannel.AudioTagOut || binary.BigEndian.Uint32(outData[2:6]) != 107 {
		t.Fatalf("unexpected outbound audio frame: mt=%v data=%x", mt, outData)
	}

	_ = conn.Close(websocket.StatusNormalClosure, "bye")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		talkSvc.mu.Lock()
		closed := talkSvc.closedCount
		talkSvc.mu.Unlock()
		if closed == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	talkSvc.mu.Lock()
	closed := talkSvc.closedCount
	talkSvc.mu.Unlock()
	if closed != 1 {
		t.Fatalf("expected talk connection Close() on WS disconnect, got closedCount=%d", closed)
	}

	_, noVoiceCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	conn2, resp2, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + noVoiceCred}},
	})
	if resp2 != nil && resp2.Body != nil {
		_ = resp2.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial no-voice: %v", err)
	}
	defer func() { _ = conn2.Close(websocket.StatusNormalClosure, "done") }()
	if _, _, err := conn2.Read(ctx); err != nil {
		t.Fatalf("read resumed no-voice: %v", err)
	}
	if err := conn2.Write(ctx, websocket.MessageText, startRaw); err != nil {
		t.Fatalf("write talk.start no-voice: %v", err)
	}
	_, errData, err := conn2.Read(ctx)
	if err != nil {
		t.Fatalf("read capability_denied: %v", err)
	}
	if !strings.Contains(string(errData), "capability_denied") {
		t.Fatalf("expected capability_denied error, got %s", errData)
	}
}

func TestWSInboundAudioFallsThroughAfterTalkSelfTerminates(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	talkSvc := &stubTalkService{}
	rig := newTalkTestRig(t, talkSvc)

	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityVoice})
	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + cred}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read initial resumed frame: %v", err)
	}

	startRaw, err := json.Marshal(turn.HubFrame{
		Stream:  turn.HubStreamAudio,
		Type:    "talk.start",
		Payload: json.RawMessage(`{"session_id":"app/main/s2","mode":"auto"}`),
	})
	if err != nil {
		t.Fatalf("marshal talk.start: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, startRaw); err != nil {
		t.Fatalf("write talk.start: %v", err)
	}
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("read talk.started: %v", err)
	}

	talkSvc.mu.Lock()
	if len(talkSvc.conns) != 1 {
		talkSvc.mu.Unlock()
		t.Fatalf("expected 1 talk connection, got %d", len(talkSvc.conns))
	}
	activeConn := talkSvc.conns[0]
	talkSvc.mu.Unlock()

	activeConn.mu.Lock()
	activeConn.active = false
	activeConn.mu.Unlock()

	inPCM := appchannel.EncodeBinaryAudioFrame(appchannel.AudioTagIn, 0, 11, appchannel.AudioCodecPCM16_16KMono, []byte{5, 6, 7, 8})
	if err := conn.Write(ctx, websocket.MessageBinary, inPCM); err != nil {
		t.Fatalf("write binary audio: %v", err)
	}
	mt, errData, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read error frame after self-termination: %v", err)
	}
	if mt != websocket.MessageText {
		t.Fatalf("expected text error frame after talk self-termination, got %v", mt)
	}
	if !strings.Contains(string(errData), string(appchannel.ErrorCodeUnavailable)) {
		t.Fatalf("expected unavailable error frame instead of swallowed audio, got %s", errData)
	}
}
