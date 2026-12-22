package discord

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const defaultGatewayURL = "wss://gateway.discord.gg/?v=10&encoding=json"

type rawWSConn struct {
	netConn   net.Conn
	mu        sync.Mutex
	frames    chan map[string]any
	closeCode chan uint16
	done      chan struct{}
}

func (c *rawWSConn) sendJSON(t *testing.T, v any) {
	t.Helper()
	payload, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var hdr []byte
	hdr = append(hdr, 0x81)
	switch {
	case len(payload) < 126:
		hdr = append(hdr, byte(len(payload)))
	case len(payload) < 65536:
		hdr = append(hdr, 126, byte(len(payload)>>8), byte(len(payload)))
	default:
		t.Fatalf("payload too large: %d", len(payload))
	}
	if _, err := c.netConn.Write(append(hdr, payload...)); err != nil {
		t.Fatalf("write raw ws frame: %v", err)
	}
}

func (c *rawWSConn) nextNonHeartbeat(t *testing.T, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatal("timed out waiting for raw ws client frame")
		}
		select {
		case frame := <-c.frames:
			if op, _ := frame["op"].(float64); op == float64(opHeartbeat) {
				continue
			}
			return frame
		case <-time.After(remaining):
			t.Fatal("timed out waiting for raw ws client frame")
			return nil
		}
	}
}

type rawWSServer struct {
	t       *testing.T
	ln      net.Listener
	self    *httptest.Server
	conns   chan *rawWSConn
	autoAck atomic.Bool
}

func newRawWSServer(t *testing.T, autoAck bool) *rawWSServer {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	self := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"999","bot":true}`))
	}))
	s := &rawWSServer{
		t:     t,
		ln:    ln,
		self:  self,
		conns: make(chan *rawWSConn, 8),
	}
	s.autoAck.Store(autoAck)
	go s.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		self.Close()
	})
	return s
}

func (s *rawWSServer) serve() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(nc)
	}
}

func (s *rawWSServer) handleConn(nc net.Conn) {
	defer func() { _ = nc.Close() }()
	br := bufio.NewReader(nc)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	key := req.Header.Get("Sec-WebSocket-Key")
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	accept := base64.StdEncoding.EncodeToString(h[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := io.WriteString(nc, resp); err != nil {
		return
	}

	rc := &rawWSConn{
		netConn:   nc,
		frames:    make(chan map[string]any, 32),
		closeCode: make(chan uint16, 4),
		done:      make(chan struct{}),
	}
	defer close(rc.done)
	s.conns <- rc

	for {
		opcode, payload, err := readClientWSFrame(br)
		if err != nil {
			return
		}
		if opcode == 0x8 {
			var code uint16
			if len(payload) >= 2 {
				code = binary.BigEndian.Uint16(payload[:2])
			}
			rc.closeCode <- code
			return
		}
		if opcode != 0x1 && opcode != 0x2 {
			continue
		}
		var frame map[string]any
		if json.Unmarshal(payload, &frame) != nil {
			continue
		}
		rc.frames <- frame
		if s.autoAck.Load() {
			if op, _ := frame["op"].(float64); op == float64(opHeartbeat) {
				rc.mu.Lock()
				ack := []byte(`{"op":11}`)
				_, _ = nc.Write(append([]byte{0x81, byte(len(ack))}, ack...))
				rc.mu.Unlock()
			}
		}
	}
}

func readClientWSFrame(r io.Reader) (opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode = hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

func (s *rawWSServer) dialConn(ctx context.Context, _ string) (*gatewayConn, error) {
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", s.ln.Addr().String())
	if err != nil {
		return nil, err
	}
	cfg, err := websocket.NewConfig("ws://"+s.ln.Addr().String()+"/", "http://localhost/")
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	ws, err := upgradeGatewayWebSocket(ctx, cfg, raw)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return &gatewayConn{ws: ws, raw: raw}, nil
}

func TestGatewayConn_CloseResumableSendsNoNormalCloseFrame(t *testing.T) {
	cases := []struct {
		name    string
		trigger func(t *testing.T, srv *rawWSServer, conn *rawWSConn, cancel context.CancelFunc)
		waitEnd func(t *testing.T, srv *rawWSServer, conn *rawWSConn, done chan error)
	}{
		{
			name: "graceful shutdown",
			trigger: func(t *testing.T, _ *rawWSServer, _ *rawWSConn, cancel context.CancelFunc) {
				cancel()
			},
			waitEnd: func(t *testing.T, _ *rawWSServer, conn *rawWSConn, done chan error) {
				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("Start(): %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("Start() did not return after cancel")
				}
				select {
				case <-conn.done:
				case <-time.After(5 * time.Second):
					t.Fatal("server did not observe disconnect")
				}
			},
		},
		{
			name: "op7 reconnect",
			trigger: func(t *testing.T, _ *rawWSServer, conn *rawWSConn, _ context.CancelFunc) {
				conn.sendJSON(t, map[string]any{"op": opReconnect, "d": nil})
			},
			waitEnd: func(t *testing.T, srv *rawWSServer, conn *rawWSConn, _ chan error) {
				select {
				case <-conn.done:
				case <-time.After(5 * time.Second):
					t.Fatal("first connection did not close after op7")
				}
				select {
				case second := <-srv.conns:
					second.sendJSON(t, map[string]any{"op": opHello, "d": helloData(30)})
					frame := second.nextNonHeartbeat(t, 5*time.Second)
					if frameOp(t, frame) != opResume {
						t.Fatalf("reconnect frame op = %v, want resume", frame["op"])
					}
				case <-time.After(5 * time.Second):
					t.Fatal("did not reconnect after op7")
				}
			},
		},
		{
			name: "missed heartbeat",
			trigger: func(t *testing.T, srv *rawWSServer, _ *rawWSConn, _ context.CancelFunc) {
				srv.autoAck.Store(false)
			},
			waitEnd: func(t *testing.T, srv *rawWSServer, conn *rawWSConn, _ chan error) {
				select {
				case <-conn.done:
				case <-time.After(5 * time.Second):
					t.Fatal("zombie connection did not close")
				}
				select {
				case second := <-srv.conns:
					second.sendJSON(t, map[string]any{"op": opHello, "d": helloData(30)})
					frame := second.nextNonHeartbeat(t, 5*time.Second)
					if frameOp(t, frame) != opResume {
						t.Fatalf("zombie reconnect op = %v, want resume", frame["op"])
					}
				case <-time.After(5 * time.Second):
					t.Fatal("did not reconnect after missed heartbeat")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
			srv := newRawWSServer(t, true)
			sink := newMemorySink()
			resumes := &memoryResumeStore{}
			cfg := testAdapterConfig()
			adapter, err := newRoutedTestAdapter(t, &cfg, resumes, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("New(): %v", err)
			}
			adapter.retryBase = 5 * time.Millisecond
			adapter.retryCap = 20 * time.Millisecond
			adapter.restBase = srv.self.URL
			adapter.dialConn = srv.dialConn

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- adapter.Start(ctx, sink) }()

			conn := <-srv.conns
			conn.sendJSON(t, map[string]any{"op": opHello, "d": helloData(30)})
			_ = conn.nextNonHeartbeat(t, 5*time.Second)
			conn.sendJSON(t, map[string]any{"op": opDispatch, "d": readyData("sess-wire", "999"), "s": 0, "t": eventReady})
			conn.sendJSON(t, map[string]any{"op": opDispatch, "d": messageData("5001", "333", "222", "111", "hi", []string{"999"}), "s": 1, "t": eventMessageCreate})
			waitFor(t, 5*time.Second, func() bool {
				calls, _ := sink.stats("message:5001")
				return calls == 1
			}, "admitted message")

			tc.trigger(t, srv, conn, cancel)
			tc.waitEnd(t, srv, conn, done)

			select {
			case code := <-conn.closeCode:
				t.Fatalf("client sent RFC 6455 Close frame with code %d, want raw drop without close frame", code)
			default:
			}
			cancel()
		})
	}
}

func newDialCapturingAdapter(t *testing.T, gateway *fakeGateway, resumes ResumeStore, logger *slog.Logger, onDial func(url string) error) (*Adapter, *[]string, *sync.Mutex) {
	t.Helper()
	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	cfg := testAdapterConfig()
	adapter, err := newRoutedTestAdapter(t, &cfg, resumes, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, logger)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	adapter.retryBase = 5 * time.Millisecond
	adapter.retryCap = 20 * time.Millisecond
	adapter.invalidDelay = 5 * time.Millisecond
	adapter.rateCap = 50 * time.Millisecond
	adapter.restBase = gateway.self.URL

	var mu sync.Mutex
	var dialed []string
	adapter.dial = func(ctx context.Context, url string) (*websocket.Conn, error) {
		mu.Lock()
		dialed = append(dialed, url)
		mu.Unlock()
		if onDial != nil {
			if err := onDial(url); err != nil {
				return nil, err
			}
		}
		type dialResult struct {
			ws  *websocket.Conn
			err error
		}
		result := make(chan dialResult, 1)
		go func() {
			ws, err := websocket.Dial(gateway.url, "", "http://localhost/")
			result <- dialResult{ws, err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case outcome := <-result:
			return outcome.ws, outcome.err
		}
	}
	return adapter, &dialed, &mu
}

func TestAdapter_RestartResumesUsingPersistedResumeGatewayURL(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	firstAdapter, firstDialed, firstMu := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx1, cancel1 := context.WithCancel(t.Context())
	done1 := make(chan error, 1)
	go func() { done1 <- firstAdapter.Start(ctx1, sink) }()

	const wantResumeURL = "wss://gateway-us-east1-d.discord.gg/?v=10&encoding=json"

	ws1 := gateway.nextConn(5 * time.Second)
	gateway.send(ws1, opHello, helloData(5000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("expected initial identify")
	}
	ready := readyData("session-regional", "999")
	ready["resume_gateway_url"] = "wss://gateway-us-east1-d.discord.gg"
	gateway.send(ws1, opDispatch, ready, seqPtr(0), eventReady)
	gateway.send(ws1, opDispatch, messageData("6001", "333", "222", "111", "first", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:6001")
		if calls != 1 {
			return false
		}
		cursor, found, loadErr := resumes.Load(t.Context())
		return loadErr == nil && found && cursor.ResumeGatewayURL == wantResumeURL && cursor.Sequence == 1
	}, "first message and persisted cursor")

	cancel1()
	<-done1

	firstMu.Lock()
	if len(*firstDialed) == 0 || (*firstDialed)[0] != defaultGatewayURL {
		t.Fatalf("first dial = %v, want %q", *firstDialed, defaultGatewayURL)
	}
	firstMu.Unlock()

	cursor, found, err := resumes.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("Load() after first run: err=%v found=%v", err, found)
	}
	if cursor.ResumeGatewayURL != wantResumeURL || cursor.Sequence != 1 {
		t.Fatalf("cursor = %+v, want url %q seq 1", cursor, wantResumeURL)
	}

	secondAdapter, secondDialed, secondMu := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	done2 := make(chan error, 1)
	go func() { done2 <- secondAdapter.Start(ctx2, sink) }()

	ws2 := gateway.nextConn(5 * time.Second)
	gateway.send(ws2, opHello, helloData(5000), nil, "")
	resumeFrame := gateway.nextFrame(5 * time.Second)
	if frameOp(t, resumeFrame) != opResume {
		t.Fatalf("restart frame op = %v, want resume", resumeFrame["op"])
	}
	gateway.send(ws2, opDispatch, map[string]any{}, seqPtr(2), eventResumed)
	gateway.send(ws2, opDispatch, messageData("6002", "333", "222", "111", "second", []string{"999"}), seqPtr(3), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:6002")
		if calls != 1 {
			return false
		}
		cursor, found, loadErr := resumes.Load(t.Context())
		return loadErr == nil && found && cursor.ResumeGatewayURL == wantResumeURL && cursor.Sequence == 3
	}, "second message and persisted cursor")
	cancel2()
	<-done2

	secondMu.Lock()
	if len(*secondDialed) == 0 || (*secondDialed)[0] != wantResumeURL {
		t.Fatalf("restart dialed = %v, want %q", *secondDialed, wantResumeURL)
	}
	secondMu.Unlock()

	cursor2, found2, err := resumes.Load(t.Context())
	if err != nil || !found2 {
		t.Fatalf("Load() after resume: err=%v found=%v", err, found2)
	}
	if cursor2.ResumeGatewayURL != wantResumeURL || cursor2.Sequence != 3 {
		t.Fatalf("post-resume cursor = %+v, want preserved url %q and seq 3", cursor2, wantResumeURL)
	}
}

func TestAdapter_CorruptPersistedResumeURLFallsBackToFreshIdentify(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO channel_resume (source, instance, gateway_session_id, last_sequence, config_digest, updated_at, resume_gateway_url) VALUES ('discord', 'owner', 'tampered-sess', 9, '', ?, 'wss://evil.example.com')`,
		now); err != nil {
		t.Fatalf("insert tampered cursor: %v", err)
	}

	adapter, dialed, mu := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	ws := gateway.nextConn(5 * time.Second)
	gateway.send(ws, opHello, helloData(5000), nil, "")
	frame := gateway.nextFrame(5 * time.Second)
	if frameOp(t, frame) != opIdentify {
		t.Fatalf("tampered cursor frame op = %v, want identify", frame["op"])
	}

	badReady := readyData("clean-sess", "999")
	badReady["resume_gateway_url"] = "wss://evil.example.com/steal"
	gateway.send(ws, opDispatch, badReady, seqPtr(0), eventReady)
	gateway.send(ws, opDispatch, messageData("6101", "333", "222", "111", "ok", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:6101")
		return calls == 1
	}, "message after bad ready url")

	cancel()
	<-done

	mu.Lock()
	for _, u := range *dialed {
		if strings.Contains(u, "evil.example.com") {
			t.Errorf("adapter dialed untrusted url %q", u)
		}
	}
	if len(*dialed) == 0 || (*dialed)[0] != defaultGatewayURL {
		t.Errorf("dialed = %v, want default %q", *dialed, defaultGatewayURL)
	}
	mu.Unlock()

	cursor, found, err := resumes.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("Load(): err=%v found=%v", err, found)
	}
	if cursor.ResumeGatewayURL != "" {
		t.Errorf("invalid READY url persisted as %q, want empty", cursor.ResumeGatewayURL)
	}
}

type blockingSink struct {
	mu      sync.Mutex
	entered chan string
	release chan struct{}
	calls   int
}

func (s *blockingSink) Accept(ctx context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	select {
	case s.entered <- env.ExternalID:
	default:
	}
	<-s.release
	return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID}, nil
}

func TestAdapter_InvalidSessionClearsResumeURLAndDoesNotResurrectCursor(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := &blockingSink{
		entered: make(chan string, 4),
		release: make(chan struct{}),
	}
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	adapter, dialed, mu := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	ws1 := gateway.nextConn(5 * time.Second)
	gateway.send(ws1, opHello, helloData(5000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("expected initial identify")
	}
	ready := readyData("sess-invalidated", "999")
	ready["resume_gateway_url"] = "wss://gateway-us-east1-d.discord.gg"
	gateway.send(ws1, opDispatch, ready, seqPtr(0), eventReady)
	gateway.send(ws1, opDispatch, messageData("6201", "333", "222", "111", "inflight", []string{"999"}), seqPtr(1), eventMessageCreate)

	select {
	case <-sink.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight message to enter sink")
	}

	gateway.send(ws1, opInvalidSession, false, nil, "")
	time.Sleep(25 * time.Millisecond)
	close(sink.release)

	ws2 := gateway.nextConn(5 * time.Second)
	gateway.send(ws2, opHello, helloData(5000), nil, "")
	frame := gateway.nextFrame(5 * time.Second)
	if frameOp(t, frame) != opIdentify {
		t.Fatalf("post-invalid-session op = %v, want identify", frame["op"])
	}

	_, found, err := resumes.Load(t.Context())
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if found {
		t.Error("invalidated cursor was resurrected by in-flight message")
	}

	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(*dialed) < 2 {
		t.Fatalf("expected at least 2 dials, got %v", *dialed)
	}
	if (*dialed)[1] != defaultGatewayURL {
		t.Errorf("second dial after op9 = %q, want default %q", (*dialed)[1], defaultGatewayURL)
	}
}

func TestAdapter_UnreachableResumeHostFallsBackToDefaultGateway(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	const deadPodURL = "wss://gateway-us-east1-d.discord.gg/?v=10&encoding=json"
	if err := resumes.Save(t.Context(), &ResumeCursor{
		SessionID:        "sess-dead-pod",
		Sequence:         12,
		ResumeGatewayURL: deadPodURL,
		ConfigDigest:     "",
		UpdatedAt:        time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	adapter, dialed, mu := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), func(u string) error {
		if u == deadPodURL {
			return errors.New("regional pod unreachable")
		}
		return nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	ws := gateway.nextConn(5 * time.Second)
	gateway.send(ws, opHello, helloData(5000), nil, "")
	frame := gateway.nextFrame(5 * time.Second)
	if frameOp(t, frame) != opResume {
		t.Fatalf("fallback dial op = %v, want resume", frame["op"])
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(*dialed) < 3 {
		t.Fatalf("dialed = %v, want 2 resume-host failures then fallback", *dialed)
	}
	if (*dialed)[0] != deadPodURL || (*dialed)[1] != deadPodURL || (*dialed)[2] != defaultGatewayURL {
		t.Errorf("dial sequence = %v, want [%q, %q, %q]", *dialed, deadPodURL, deadPodURL, defaultGatewayURL)
	}
}

func TestAdapter_ShutdownFlushesLatestSequenceAfterDrain(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	adapter, _, _ := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	ws := gateway.nextConn(5 * time.Second)
	gateway.send(ws, opHello, helloData(5000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("expected initial identify")
	}
	gateway.send(ws, opDispatch, readyData("sess-flush", "999"), seqPtr(0), eventReady)
	gateway.send(ws, opDispatch, messageData("6301", "333", "222", "111", "admitted", []string{"999"}), seqPtr(1), eventMessageCreate)
	gateway.send(ws, opDispatch, messageData("6302", "333", "222", "888", "dropped non-allowlisted", []string{"999"}), seqPtr(2), eventMessageCreate)
	gateway.send(ws, opDispatch, map[string]any{"id": "222"}, seqPtr(3), "GUILD_CREATE")
	gateway.send(ws, opDispatch, map[string]any{"id": "int-1"}, seqPtr(4), eventInteractionCreate)
	gateway.send(ws, opDispatch, map[string]any{}, seqPtr(5), eventResumed)

	waitFor(t, 5*time.Second, func() bool {
		return adapter.sequence.Load() >= 5
	}, "sequence 5 observed")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start(): %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start() did not return after cancel")
	}

	cursor, found, err := resumes.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("Load() after shutdown: err=%v found=%v", err, found)
	}
	if cursor.Sequence != 5 {
		t.Errorf("persisted sequence = %d, want 5", cursor.Sequence)
	}
}

type selectiveFailSink struct {
	mu    sync.Mutex
	calls map[string]int
}

func (s *selectiveFailSink) Accept(ctx context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	s.mu.Lock()
	s.calls[env.ExternalID]++
	s.mu.Unlock()
	if env.ExternalID == "message:6402" {
		return runtimeingress.TurnRef{}, errors.New("admission failure")
	}
	return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID}, nil
}

func TestAdapter_IntakeFailureNeverAdvancesSafeSeq(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := &selectiveFailSink{calls: map[string]int{}}
	db := sqlitetest.OpenMigrated(t, Schema())
	resumes, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}

	adapter, _, _ := newDialCapturingAdapter(t, gateway, resumes, slog.New(slog.DiscardHandler), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	ws := gateway.nextConn(5 * time.Second)
	gateway.send(ws, opHello, helloData(5000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("expected initial identify")
	}
	gateway.send(ws, opDispatch, readyData("sess-fail-seq", "999"), seqPtr(0), eventReady)
	gateway.send(ws, opDispatch, messageData("6401", "333", "222", "111", "ok", []string{"999"}), seqPtr(1), eventMessageCreate)
	gateway.send(ws, opDispatch, messageData("6402", "333", "222", "111", "boom", []string{"999"}), seqPtr(2), eventMessageCreate)
	gateway.send(ws, opDispatch, map[string]any{"id": "222"}, seqPtr(3), "GUILD_CREATE")

	waitFor(t, 5*time.Second, func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return sink.calls["message:6402"] >= 1
	}, "failing message attempted")

	_ = gateway.nextConn(5 * time.Second)
	cancel()
	<-done

	cursor, found, err := resumes.Load(t.Context())
	if err != nil || !found {
		t.Fatalf("Load(): err=%v found=%v", err, found)
	}
	if cursor.Sequence != 1 {
		t.Errorf("persisted sequence = %d after admit error on seq 2, want 1", cursor.Sequence)
	}
}

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type recordHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (h *recordHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

func (h *recordHandler) Handle(_ context.Context, r slog.Record) error {
	rec := capturedRecord{
		level: r.Level,
		msg:   r.Message,
		attrs: make(map[string]any),
	}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	return nil
}

func (h *recordHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *recordHandler) WithGroup(_ string) slog.Handler      { return h }

func TestAdapter_ResumeObservabilityAndNoSecretLeak(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	resumes := &memoryResumeStore{}
	handler := &recordHandler{}
	logger := slog.New(handler)

	adapter, _, _ := newDialCapturingAdapter(t, gateway, resumes, logger, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()

	const secretSessionID = "sess-secret-probe-7a6b5c"
	ws1 := gateway.nextConn(5 * time.Second)
	gateway.send(ws1, opHello, helloData(5000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("expected initial identify")
	}
	ready := readyData(secretSessionID, "999")
	ready["resume_gateway_url"] = "wss://gateway-us-east1-d.discord.gg"
	gateway.send(ws1, opDispatch, ready, seqPtr(0), eventReady)
	gateway.send(ws1, opDispatch, messageData("6501", "333", "222", "111", "hi", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:6501")
		return calls == 1
	}, "first message")

	gateway.send(ws1, opReconnect, nil, nil, "")
	ws2 := gateway.nextConn(5 * time.Second)
	gateway.send(ws2, opHello, helloData(5000), nil, "")
	_ = gateway.nextFrame(5 * time.Second)
	gateway.send(ws2, opDispatch, map[string]any{}, seqPtr(2), eventResumed)
	gateway.send(ws2, opInvalidSession, false, nil, "")

	ws3 := gateway.nextConn(5 * time.Second)
	gateway.send(ws3, opHello, helloData(5000), nil, "")
	_ = gateway.nextFrame(5 * time.Second)
	cancel()
	<-done

	handler.mu.Lock()
	defer handler.mu.Unlock()

	var sawDial, sawResumed, sawInvalid bool
	for _, rec := range handler.records {
		if strings.Contains(rec.msg, testToken) || strings.Contains(rec.msg, secretSessionID) {
			t.Errorf("secret leaked in log message %q", rec.msg)
		}
		for k, v := range rec.attrs {
			rendered := slog.AnyValue(v).String()
			if strings.Contains(rendered, testToken) || strings.Contains(rendered, secretSessionID) {
				t.Errorf("secret leaked in attr %s=%q of %q", k, rendered, rec.msg)
			}
		}
		switch rec.msg {
		case "gateway dialing":
			if rec.level == slog.LevelDebug {
				sawDial = true
			}
		case "gateway session resumed":
			if rec.level == slog.LevelInfo {
				sawResumed = true
			}
		case "gateway invalid session":
			if rec.level == slog.LevelWarn {
				_, hasResumable := rec.attrs["resumable"]
				_, hasWasResume := rec.attrs["was_resume"]
				_, hasHost := rec.attrs["host"]
				_, hasAccount := rec.attrs["account"]
				if hasResumable && hasWasResume && hasHost && hasAccount {
					sawInvalid = true
				}
			}
		}
	}
	if !sawDial {
		t.Error("missing debug log 'gateway dialing'")
	}
	if !sawResumed {
		t.Error("missing info log 'gateway session resumed'")
	}
	if !sawInvalid {
		t.Error("missing warn log 'gateway invalid session' with resumable/was_resume/host/account attrs")
	}
}

func TestAdapter_DialGatewayRejectsUntrustedURL(t *testing.T) {
	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	cfg := testAdapterConfig()
	adapter, err := newRoutedTestAdapter(t, &cfg, &memoryResumeStore{}, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	for _, raw := range []string{"ws://127.0.0.1:8080/", "wss://evil.example.com/", "wss://gateway.discord.gg:8443/"} {
		if _, err := adapter.dialGateway(t.Context(), raw); err == nil {
			t.Errorf("dialGateway(%q) succeeded, want error", raw)
		}
	}
}
