package relayserver_test

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
	"github.com/coder/websocket"
)

func dialDaemonWithOptions(
	ctx context.Context,
	t *testing.T,
	wsBase string,
	host string,
	headers http.Header,
	pub ed25519.PublicKey,
	priv ed25519.PrivateKey,
) (*websocket.Conn, relayproto.ChallengeMessage, relayproto.RegisteredMessage, error) {
	t.Helper()
	opts := &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
		Host:         host,
		HTTPHeader:   headers,
	}
	conn, resp, err := websocket.Dial(ctx, wsBase+"/v1/relay/daemon", opts)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, relayproto.ChallengeMessage{}, relayproto.RegisteredMessage{}, err
	}
	_, rawChallenge, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.ChallengeMessage{}, relayproto.RegisteredMessage{}, err
	}
	var ch relayproto.ChallengeMessage
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		_ = conn.CloseNow()
		return nil, relayproto.ChallengeMessage{}, relayproto.RegisteredMessage{}, err
	}
	nonceRaw, err := relayproto.DecodeHexNonce32(ch.Nonce)
	if err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	routeID, err := relayproto.DeriveRouteID(pub)
	if err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	msg, err := relayproto.BuildRegisterMessage(routeID, ch.RelayHost, nonceRaw)
	if err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	sig := ed25519.Sign(priv, msg)
	powNonce, err := relayproto.SolvePoW(ctx, nonceRaw, ch.PoWBits)
	if err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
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
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, regRaw); err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	_, ackRaw, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	var ack relayproto.RegisteredMessage
	if err := json.Unmarshal(ackRaw, &ack); err != nil {
		_ = conn.CloseNow()
		return nil, ch, relayproto.RegisteredMessage{}, err
	}
	return conn, ch, ack, nil
}

func TestRelayTrustedProxyForgedHeaderAnd20Clients(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	t.Run("forged_header_from_untrusted_peer_is_ignored", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHosts = []string{"relay.trusted.test"}
		cfg.MaxDaemonsPerIP = 2
		cfg.ClientIPHeader = "CF-Connecting-IP"
		cfg.TrustedProxies = []string{"10.99.0.0/16"}
		srv, err := relayserver.New(&cfg)
		if err != nil {
			t.Fatalf("relayserver.New: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")

		var open []*websocket.Conn
		t.Cleanup(func() {
			for _, c := range open {
				_ = c.CloseNow()
			}
		})
		for i := range 2 {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			hdr := http.Header{"CF-Connecting-IP": {fmt.Sprintf("198.51.100.%d", i+1)}}
			conn, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.trusted.test", hdr, pub, priv)
			if dErr != nil {
				t.Fatalf("daemon %d failed: %v", i, dErr)
			}
			open = append(open, conn)
		}
		pub3, priv3, _ := ed25519.GenerateKey(rand.Reader)
		hdr3 := http.Header{"CF-Connecting-IP": {"198.51.100.99"}}
		if _, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.trusted.test", hdr3, pub3, priv3); websocket.CloseStatus(dErr) != websocket.StatusCode(relayproto.CloseCodeRateLimited) {
			t.Fatalf("expected 4429 when untrusted peer spoofs CF-Connecting-IP, got %v", dErr)
		}
	})

	t.Run("twenty_servers_behind_trusted_proxy_connect_with_distinct_client_ips", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHosts = []string{"relay.trusted.test"}
		cfg.MaxDaemonsPerIP = 2
		cfg.ClientIPHeader = "CF-Connecting-IP"
		cfg.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
		srv, err := relayserver.New(&cfg)
		if err != nil {
			t.Fatalf("relayserver.New: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")

		var open []*websocket.Conn
		t.Cleanup(func() {
			for _, c := range open {
				_ = c.CloseNow()
			}
		})
		for i := range 20 {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			hdr := http.Header{"CF-Connecting-IP": {fmt.Sprintf("203.0.113.%d", i+10)}}
			conn, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.trusted.test", hdr, pub, priv)
			if dErr != nil {
				t.Fatalf("daemon %d behind trusted proxy failed: %v", i, dErr)
			}
			open = append(open, conn)
		}
		if got := srv.Metrics().DaemonsOnline(); got != 20 {
			t.Fatalf("daemons online = %d, want 20", got)
		}
	})

	t.Run("ipv6_addresses_in_same_64_share_limit", func(t *testing.T) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHosts = []string{"relay.v6.test"}
		cfg.MaxDaemonsPerIP = 2
		cfg.ClientIPHeader = "CF-Connecting-IP"
		cfg.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
		srv, err := relayserver.New(&cfg)
		if err != nil {
			t.Fatalf("relayserver.New: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")

		var open []*websocket.Conn
		t.Cleanup(func() {
			for _, c := range open {
				_ = c.CloseNow()
			}
		})
		for _, addr := range []string{"2001:db8:1111:2222::1", "2001:db8:1111:2222:aaaa:bbbb:cccc:dddd"} {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			conn, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.v6.test", http.Header{"CF-Connecting-IP": {addr}}, pub, priv)
			if dErr != nil {
				t.Fatalf("v6 %s failed: %v", addr, dErr)
			}
			open = append(open, conn)
		}
		pub3, priv3, _ := ed25519.GenerateKey(rand.Reader)
		if _, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.v6.test", http.Header{"CF-Connecting-IP": {"2001:db8:1111:2222::9999"}}, pub3, priv3); websocket.CloseStatus(dErr) != websocket.StatusCode(relayproto.CloseCodeRateLimited) {
			t.Fatalf("expected 4429 for 3rd host in same IPv6 /64, got %v", dErr)
		}
		pubOther, privOther, _ := ed25519.GenerateKey(rand.Reader)
		otherConn, _, _, dErr := dialDaemonWithOptions(ctx, t, wsBase, "relay.v6.test", http.Header{"CF-Connecting-IP": {"2001:db8:1111:3333::1"}}, pubOther, privOther)
		if dErr != nil {
			t.Fatalf("different IPv6 /64 should succeed: %v", dErr)
		}
		open = append(open, otherConn)
	})
}

func TestRelayMultiplePublicHostsAllowlist(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"old.relay.example", "new.relay.example"}
	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")

	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	conn1, ch1, _, err := dialDaemonWithOptions(ctx, t, wsBase, "old.relay.example", nil, pub1, priv1)
	if err != nil {
		t.Fatalf("old host daemon failed: %v", err)
	}
	defer func() { _ = conn1.CloseNow() }()
	if ch1.RelayHost != "old.relay.example" {
		t.Fatalf("challenge relay_host = %q, want old.relay.example", ch1.RelayHost)
	}

	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	conn2, ch2, _, err := dialDaemonWithOptions(ctx, t, wsBase, "NEW.RELAY.EXAMPLE:443", nil, pub2, priv2)
	if err != nil {
		t.Fatalf("new host daemon failed: %v", err)
	}
	defer func() { _ = conn2.CloseNow() }()
	if ch2.RelayHost != "new.relay.example" {
		t.Fatalf("challenge relay_host = %q, want new.relay.example", ch2.RelayHost)
	}

	_, resp, err := websocket.Dial(ctx, wsBase+"/v1/relay/daemon", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
		Host:         "evil.example.com",
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown host on daemon, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	_, respC, errC := websocket.Dial(ctx, wsBase+"/v1/relay/client", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
		Host:         "evil.example.com",
	})
	if errC == nil || respC == nil || respC.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown host on client, got resp=%v err=%v", respC, errC)
	}
	_ = respC.Body.Close()

	if srv.Metrics().RejectionCount(relayserver.RejectUnknownHost) != 2 {
		t.Fatalf("unknown_host rejections = %d, want 2", srv.Metrics().RejectionCount(relayserver.RejectUnknownHost))
	}
}

func TestRelaySlowHTTPBodyCutOffWithoutKillingWebSocket(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	cfg := relayserver.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.MetricsListenAddr = ""
	cfg.PublicHosts = []string{"relay.timeout.test"}
	cfg.HTTPReadHeaderTimeout = 200 * time.Millisecond
	cfg.HTTPBodyReadTimeout = 150 * time.Millisecond
	cfg.HTTPIdleTimeout = 5 * time.Second

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	runCtx, stopSrv := context.WithCancel(ctx)
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- srv.Run(runCtx)
	}()
	t.Cleanup(func() {
		stopSrv()
		<-runErrCh
	})

	addr, err := srv.BoundAddr(ctx)
	if err != nil {
		t.Fatalf("BoundAddr: %v", err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	wsConn, _, _, err := dialDaemonWithOptions(ctx, t, "ws://"+addr, "relay.timeout.test", nil, pub, priv)
	if err != nil {
		t.Fatalf("dialDaemon: %v", err)
	}
	defer func() { _ = wsConn.CloseNow() }()

	rawConn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("dial raw tcp: %v", err)
	}
	defer func() { _ = rawConn.Close() }()

	start := time.Now()
	_, err = rawConn.Write([]byte("POST /p HTTP/1.1\r\nHost: relay.timeout.test\r\nContent-Length: 512\r\n\r\nabc"))
	if err != nil {
		t.Fatalf("write slow request: %v", err)
	}
	_ = rawConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(rawConn), nil)
	if err != nil {
		t.Fatalf("expected 408 response for slow body, got read error: %v", err)
	}
	_ = resp.Body.Close()
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("slow body status = %d, want 408", resp.StatusCode)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("slow body took too long to time out: %v", elapsed)
	}

	time.Sleep(250 * time.Millisecond)
	readCtx := wsConn.CloseRead(ctx)
	if err := wsConn.Ping(readCtx); err != nil {
		t.Fatalf("long-lived websocket should survive past HTTPBodyReadTimeout: %v", err)
	}
}

func TestRelayStaticPairPageAndAssetLinks(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	fp1Raw := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	fp1Want := "00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF"
	fp2Want := "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"
	appURL := "https://github.com/anggasct/aura/releases/latest/download/aura-mobile.apk"

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.static.test"}
	cfg.AppURL = appURL
	cfg.AppCertSHA256 = []string{fp1Raw, fp2Want}
	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}

	var capturedRawURI string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedRawURI = r.RequestURI
		srv.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/p#code=abcd1234-efgh5678&fp=sha256:deadbeef", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /p: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(bodyBytes)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /p status = %d, want 200", resp.StatusCode)
	}
	if capturedRawURI != "/p" {
		t.Fatalf("raw RequestURI = %q, want /p (fragment parameters must never be sent)", capturedRawURI)
	}
	if len(resp.Header.Values("Set-Cookie")) != 0 {
		t.Fatalf("GET /p must set zero cookies, got %v", resp.Header.Values("Set-Cookie"))
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, wantDirective := range []string{"default-src 'none'", "script-src 'none'", "connect-src 'none'", "img-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, wantDirective) {
			t.Errorf("CSP %q missing %q", csp, wantDirective)
		}
	}
	lowerBody := strings.ToLower(body)
	if strings.Contains(lowerBody, "<script") || strings.Contains(lowerBody, "<img") || strings.Contains(lowerBody, "<link ") || strings.Contains(lowerBody, "<iframe") {
		t.Fatalf("/p HTML must not contain script, img, external link, or iframe tags: %s", body)
	}
	for _, want := range []string{
		appURL,
		"then scan the code again",
		"Already installed?",
		"Open Aura and scan from there.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/p HTML missing %q", want)
		}
	}

	alReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/.well-known/assetlinks.json", http.NoBody)
	if err != nil {
		t.Fatalf("new assetlinks request: %v", err)
	}
	alResp, err := http.DefaultClient.Do(alReq)
	if err != nil {
		t.Fatalf("GET assetlinks.json: %v", err)
	}
	alBytes, _ := io.ReadAll(alResp.Body)
	_ = alResp.Body.Close()
	if alResp.StatusCode != http.StatusOK {
		t.Fatalf("assetlinks status = %d, want 200", alResp.StatusCode)
	}
	var statements []struct {
		Relation []string `json:"relation"`
		Target   struct {
			Namespace              string   `json:"namespace"`
			PackageName            string   `json:"package_name"`
			SHA256CertFingerprints []string `json:"sha256_cert_fingerprints"`
		} `json:"target"`
	}
	if err := json.Unmarshal(alBytes, &statements); err != nil {
		t.Fatalf("unmarshal assetlinks: %v", err)
	}
	if len(statements) != 1 || statements[0].Target.PackageName != "dev.aura.mobile" {
		t.Fatalf("unexpected assetlinks statements: %+v", statements)
	}
	gotFPs := statements[0].Target.SHA256CertFingerprints
	if len(gotFPs) != 2 || gotFPs[0] != fp1Want || gotFPs[1] != fp2Want {
		t.Fatalf("assetlinks fingerprints = %v, want [%s %s]", gotFPs, fp1Want, fp2Want)
	}
}
