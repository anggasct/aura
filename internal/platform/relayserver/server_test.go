package relayserver_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
	"github.com/coder/websocket"
)

func startTestRelay(t *testing.T, cfg *relayserver.Config) (srv *relayserver.Server, ts *httptest.Server, wsBase string) {
	t.Helper()
	ts = httptest.NewUnstartedServer(nil)
	if cfg.PublicHost == "" && len(cfg.PublicHosts) == 0 {
		cfg.PublicHost = ts.Listener.Addr().String()
	} else {
		cfg.PublicHosts = append(cfg.PublicHosts, ts.Listener.Addr().String())
	}
	var err error
	srv, err = relayserver.New(cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts.Config.Handler = srv.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	wsBase = "ws" + strings.TrimPrefix(ts.URL, "http")
	return srv, ts, wsBase
}

func dialDaemon(
	ctx context.Context,
	t *testing.T,
	wsBase string,
	pub ed25519.PublicKey,
	priv ed25519.PrivateKey,
	signHostOverride string,
	routeOverride string,
) (*websocket.Conn, relayproto.RegisteredMessage, error) {
	t.Helper()
	conn, resp, err := websocket.Dial(ctx, wsBase+"/v1/relay/daemon", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, relayproto.RegisteredMessage{}, err
	}
	_, rawChallenge, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	var ch relayproto.ChallengeMessage
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	nonceRaw, err := relayproto.DecodeHexNonce32(ch.Nonce)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	routeID, err := relayproto.DeriveRouteID(pub)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	if routeOverride != "" {
		routeID = routeOverride
	}
	hostToSign := ch.RelayHost
	if signHostOverride != "" {
		hostToSign = signHostOverride
	}
	msg, err := relayproto.BuildRegisterMessage(routeID, hostToSign, nonceRaw)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	sig := ed25519.Sign(priv, msg)
	powNonce, err := relayproto.SolvePoW(ctx, nonceRaw, ch.PoWBits)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	regRaw, err := json.Marshal(relayproto.RegisterMessage{
		Type:             relayproto.MsgTypeRegister,
		RouteID:          routeID,
		Ed25519PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		SignatureB64:     base64.StdEncoding.EncodeToString(sig),
		PoWNonce:         powNonce,
	})
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, regRaw); err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	_, ackRaw, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	var ack relayproto.RegisteredMessage
	if err := json.Unmarshal(ackRaw, &ack); err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.RegisteredMessage{}, err
	}
	return conn, ack, nil
}

func dialClient(ctx context.Context, t *testing.T, wsBase, routeID string) (*websocket.Conn, relayproto.ClientReadyMessage, error) {
	t.Helper()
	conn, resp, err := websocket.Dial(ctx, wsBase+"/v1/relay/client", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, relayproto.ClientReadyMessage{}, err
	}
	connRaw, err := json.Marshal(relayproto.ClientConnectMessage{
		Type:    relayproto.MsgTypeConnect,
		RouteID: routeID,
	})
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.ClientReadyMessage{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, connRaw); err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.ClientReadyMessage{}, err
	}
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			_ = conn.CloseNow()
			return nil, relayproto.ClientReadyMessage{}, err
		}
		var env relayproto.ControlEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			_ = conn.CloseNow()
			return nil, relayproto.ClientReadyMessage{}, err
		}
		switch env.Type {
		case relayproto.MsgTypePoWChallenge:
			var ch relayproto.PoWChallengeMessage
			if err := json.Unmarshal(raw, &ch); err != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, err
			}
			nonceRaw, err := relayproto.DecodeHexNonce32(ch.Nonce)
			if err != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, err
			}
			powHex, err := relayproto.SolvePoW(ctx, nonceRaw, ch.PoWBits)
			if err != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, err
			}
			solveRaw, mErr := json.Marshal(relayproto.PoWSolveMessage{
				Type:     relayproto.MsgTypePoWSolve,
				PoWNonce: powHex,
			})
			if mErr != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, mErr
			}
			if err := conn.Write(ctx, websocket.MessageText, solveRaw); err != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, err
			}
		case relayproto.MsgTypeReady:
			var ready relayproto.ClientReadyMessage
			if err := json.Unmarshal(raw, &ready); err != nil {
				_ = conn.CloseNow()
				return nil, relayproto.ClientReadyMessage{}, err
			}
			return conn, ready, nil
		default:
			_ = conn.CloseNow()
			return nil, relayproto.ClientReadyMessage{}, io.ErrUnexpectedEOF
		}
	}
}

func TestRelaySubprotocolAndQueryParamRejection(t *testing.T) {
	t.Parallel()

	defCfg := relayserver.DefaultConfig()
	srv, ts, wsBase := startTestRelay(t, &defCfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	for _, path := range []string{"/v1/relay/daemon", "/v1/relay/client"} {
		_, resp, err := websocket.Dial(ctx, wsBase+path, nil)
		if err == nil {
			t.Fatalf("expected missing subprotocol on %s to fail", path)
		}
		if resp == nil || resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 on %s without subprotocol, got resp=%v err=%v", path, resp, err)
		}
		_ = resp.Body.Close()
	}

	_, resp, err := websocket.Dial(ctx, wsBase+"/v1/relay/client?route=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for ?route= query param, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/healthz", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	healthResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", healthResp.StatusCode)
	}

	if srv.Metrics().RejectionCount(relayserver.RejectMissingSubprotocol) < 2 {
		t.Fatalf("expected missing_subprotocol rejections >= 2, got %d", srv.Metrics().RejectionCount(relayserver.RejectMissingSubprotocol))
	}
}

func TestRelayDaemonAuthAntiHijackAndAtomicSwap(t *testing.T) {
	t.Parallel()

	defCfg := relayserver.DefaultConfig()
	srv, _, wsBase := startTestRelay(t, &defCfg)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	routeID, _ := relayproto.DeriveRouteID(pub)

	if _, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "evil.example.com", ""); err == nil {
		t.Fatal("expected mismatched relay_host signature to fail")
	} else if websocket.CloseStatus(err) != websocket.StatusCode(relayproto.CloseCodeAuthFailed) {
		t.Fatalf("expected close 4401 on wrong relay_host, got %v", err)
	}

	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherRoute, _ := relayproto.DeriveRouteID(otherPub)
	if _, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "", otherRoute); err == nil {
		t.Fatal("expected mismatched route_id to fail")
	} else if websocket.CloseStatus(err) != websocket.StatusCode(relayproto.CloseCodeAuthFailed) {
		t.Fatalf("expected close 4401 on mismatched route_id, got %v", err)
	}

	daemon1, ack1, err := dialDaemon(ctx, t, wsBase, pub, priv, "", "")
	if err != nil {
		t.Fatalf("dialDaemon 1: %v", err)
	}
	defer func() { _ = daemon1.CloseNow() }()
	if ack1.RouteID != routeID {
		t.Fatalf("ack route = %q, want %q", ack1.RouteID, routeID)
	}

	if _, _, err := dialDaemon(ctx, t, wsBase, otherPub, otherPriv, "", routeID); err == nil {
		t.Fatal("expected attacker hijack of online route_id to fail")
	}

	client1, _, err := dialClient(ctx, t, wsBase, routeID)
	if err != nil {
		t.Fatalf("dialClient 1: %v", err)
	}
	defer func() { _ = client1.CloseNow() }()

	_, openRaw, err := daemon1.Read(ctx)
	if err != nil {
		t.Fatalf("daemon1 read session_open: %v", err)
	}
	var openMsg relayproto.SessionOpenMessage
	if err := json.Unmarshal(openRaw, &openMsg); err != nil || openMsg.Type != relayproto.MsgTypeSessionOpen {
		t.Fatalf("expected session_open on daemon1, got %s", openRaw)
	}

	daemon2, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "", "")
	if err != nil {
		t.Fatalf("dialDaemon 2 (atomic swap): %v", err)
	}
	defer func() { _ = daemon2.CloseNow() }()

	if _, _, err := client1.Read(ctx); err == nil {
		t.Fatal("expected old client1 bound to stale daemon1 to close on atomic swap")
	}
	_ = daemon1.CloseNow()

	client2, ready2, err := dialClient(ctx, t, wsBase, routeID)
	if err != nil {
		t.Fatalf("dialClient 2 on replacement daemon2: %v", err)
	}
	defer func() { _ = client2.CloseNow() }()

	_, open2Raw, err := daemon2.Read(ctx)
	if err != nil {
		t.Fatalf("daemon2 read session_open: %v", err)
	}
	var open2 relayproto.SessionOpenMessage
	if err := json.Unmarshal(open2Raw, &open2); err != nil || open2.SessionID != ready2.SessionID {
		t.Fatalf("daemon2 session_open mismatch: %+v vs %+v", open2, ready2)
	}

	if srv.Metrics().DaemonsOnline() != 1 {
		t.Fatalf("daemons online = %d, want 1", srv.Metrics().DaemonsOnline())
	}
}

func TestRelayOffline4404PoWQuotasBandwidthAndQueueOverflow(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	t.Run("offline_and_pow", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHost = "relay.pow.local"
		cfg.PoWForcedBits = 10
		srv, _, wsBase := startTestRelay(t, &cfg)

		offlinePub, _, _ := ed25519.GenerateKey(rand.Reader)
		offlineRoute, _ := relayproto.DeriveRouteID(offlinePub)
		_, _, err := dialClient(ctx, t, wsBase, offlineRoute)
		if websocket.CloseStatus(err) != websocket.StatusCode(relayproto.CloseCodeDaemonOffline) {
			t.Fatalf("expected close 4404 for offline daemon, got %v", err)
		}

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		routeID, _ := relayproto.DeriveRouteID(pub)
		dConn, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "", "")
		if err != nil {
			t.Fatalf("dialDaemon with PoW: %v", err)
		}
		defer func() { _ = dConn.CloseNow() }()

		cConn, _, err := dialClient(ctx, t, wsBase, routeID)
		if err != nil {
			t.Fatalf("dialClient with PoW: %v", err)
		}
		defer func() { _ = cConn.CloseNow() }()

		if srv.Metrics().PoWChallenges() < 2 {
			t.Fatalf("expected pow_challenges >= 2, got %d", srv.Metrics().PoWChallenges())
		}
	})

	t.Run("ip_and_session_caps_and_queue_overflow", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHost = "relay.caps.local"
		cfg.MaxDaemonsPerIP = 2
		cfg.MaxSessionsPerDaemon = 2
		cfg.SessionQueueFrames = 4
		cfg.MaxFrameBytes = 256 * 1024
		cfg.RateBytesPerSec = 100 << 20
		cfg.BurstBytes = 100 << 20
		srv, _, wsBase := startTestRelay(t, &cfg)

		var daemons []*websocket.Conn
		t.Cleanup(func() {
			for _, d := range daemons {
				_ = d.CloseNow()
			}
		})
		var route0 string
		for i := range 2 {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			if i == 0 {
				route0, _ = relayproto.DeriveRouteID(pub)
			}
			conn, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "", "")
			if err != nil {
				t.Fatalf("dialDaemon %d: %v", i, err)
			}
			daemons = append(daemons, conn)
		}
		pub3, priv3, _ := ed25519.GenerateKey(rand.Reader)
		if _, _, err := dialDaemon(ctx, t, wsBase, pub3, priv3, "", ""); websocket.CloseStatus(err) != websocket.StatusCode(relayproto.CloseCodeRateLimited) {
			t.Fatalf("expected close 4429 on max_daemons_per_ip, got %v", err)
		}

		c1, r1, err := dialClient(ctx, t, wsBase, route0)
		if err != nil {
			t.Fatalf("dialClient 1: %v", err)
		}
		defer func() { _ = c1.CloseNow() }()
		c2, _, err := dialClient(ctx, t, wsBase, route0)
		if err != nil {
			t.Fatalf("dialClient 2: %v", err)
		}
		defer func() { _ = c2.CloseNow() }()
		if _, _, err := dialClient(ctx, t, wsBase, route0); websocket.CloseStatus(err) != websocket.StatusCode(relayproto.CloseCodeRateLimited) {
			t.Fatalf("expected close 4429 on max_sessions_per_daemon, got %v", err)
		}

		sid1, _ := relayproto.DecodeSessionID(r1.SessionID)
		frame := relayproto.EncodeDaemonFrame(sid1, 0, bytes.Repeat([]byte{'x'}, 200*1024))
		for range 120 {
			if srv.Metrics().RejectionCount(relayserver.RejectQueueOverflow) > 0 {
				break
			}
			if wErr := daemons[0].Write(ctx, websocket.MessageBinary, frame); wErr != nil {
				break
			}
		}

		var gotClose bool
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if srv.Metrics().RejectionCount(relayserver.RejectQueueOverflow) > 0 {
				gotClose = true
				break
			}
			readCtx, readCancel := context.WithTimeout(ctx, 100*time.Millisecond)
			_, raw, rErr := daemons[0].Read(readCtx)
			readCancel()
			if rErr == nil && strings.Contains(string(raw), "queue_overflow") {
				gotClose = true
				break
			}
		}
		if !gotClose {
			t.Fatal("expected send-queue overflow to close session instead of dropping Noise frames")
		}
	})

	t.Run("bandwidth_limit_and_metrics_exposition", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHost = "relay.bw.local"
		cfg.RateBytesPerSec = 512
		cfg.BurstBytes = 1024
		cfg.MaxFrameBytes = 4096
		srv, _, wsBase := startTestRelay(t, &cfg)

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		routeID, _ := relayproto.DeriveRouteID(pub)
		dConn, _, err := dialDaemon(ctx, t, wsBase, pub, priv, "", "")
		if err != nil {
			t.Fatalf("dialDaemon: %v", err)
		}
		defer func() { _ = dConn.CloseNow() }()

		cConn, _, err := dialClient(ctx, t, wsBase, routeID)
		if err != nil {
			t.Fatalf("dialClient: %v", err)
		}
		defer func() { _ = cConn.CloseNow() }()

		writeErr := cConn.Write(ctx, websocket.MessageBinary, bytes.Repeat([]byte{'b'}, 2048))
		var closeErr error
		if writeErr != nil {
			closeErr = writeErr
		} else {
			_, _, closeErr = cConn.Read(ctx)
		}
		if websocket.CloseStatus(closeErr) != websocket.StatusCode(relayproto.CloseCodeRateLimited) {
			t.Fatalf("expected close 4429 on bandwidth exceed, got %v", closeErr)
		}

		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/metrics", http.NoBody)
		srv.MetricsHandler().ServeHTTP(rec, req)
		body := rec.Body.String()
		for _, metric := range []string{
			"aura_relay_daemons_online",
			"aura_relay_sessions_active",
			"aura_relay_bytes_forwarded_total",
			"aura_relay_rejections_total",
			"aura_relay_pow_challenges_total",
		} {
			if !strings.Contains(body, metric) {
				t.Errorf("metrics output missing %q", metric)
			}
		}
	})
}
