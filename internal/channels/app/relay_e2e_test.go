package appchannel_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
	"github.com/coder/websocket"
)

type testRelayClient struct {
	ws        *websocket.Conn
	transport *relayproto.TransportSession
	mux       *relayproto.MuxSession
	sessionID string
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

type wsNoiseClientTransport struct {
	ws        *websocket.Conn
	transport *relayproto.TransportSession
	closeOnce sync.Once
}

func (t *wsNoiseClientTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	mt, raw, err := t.ws.Read(ctx)
	if err != nil {
		return nil, err
	}
	if mt != websocket.MessageBinary {
		return nil, errors.New("unexpected non-binary relay frame")
	}
	return t.transport.Recv.Decrypt(raw)
}

func (t *wsNoiseClientTransport) WriteFrame(ctx context.Context, frame []byte) error {
	ct, err := t.transport.Send.Encrypt(frame)
	if err != nil {
		return err
	}
	return t.ws.Write(ctx, websocket.MessageBinary, ct)
}

func (t *wsNoiseClientTransport) Close() error {
	t.closeOnce.Do(func() {
		t.transport.Zero()
		_ = t.ws.CloseNow()
	})
	return nil
}

func dialE2EERelayClient(ctx context.Context, t *testing.T, relayWSURL, routeID string, rpkRaw []byte) *testRelayClient {
	t.Helper()
	ws, resp, err := websocket.Dial(ctx, relayWSURL+"/v1/relay/client", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial relay client: %v", err)
	}
	ws.SetReadLimit(relayproto.DefaultMaxFrameBytes + relayproto.DaemonFrameHeaderSize)

	connectRaw, err := json.Marshal(relayproto.ClientConnectMessage{
		Type:    relayproto.MsgTypeConnect,
		RouteID: routeID,
	})
	if err != nil {
		t.Fatalf("marshal connect: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, connectRaw); err != nil {
		t.Fatalf("write connect: %v", err)
	}

	var ready relayproto.ClientReadyMessage
	for {
		_, raw, rErr := ws.Read(ctx)
		if rErr != nil {
			_ = ws.CloseNow()
			t.Fatalf("read client ready: %v", rErr)
		}
		var env relayproto.ControlEnvelope
		if uErr := json.Unmarshal(raw, &env); uErr != nil {
			_ = ws.CloseNow()
			t.Fatalf("unmarshal envelope: %v", uErr)
		}
		if env.Type == relayproto.MsgTypePoWChallenge {
			var ch relayproto.PoWChallengeMessage
			if uErr := json.Unmarshal(raw, &ch); uErr != nil {
				t.Fatalf("unmarshal pow: %v", uErr)
			}
			nonceRaw, dErr := relayproto.DecodeHexNonce32(ch.Nonce)
			if dErr != nil {
				t.Fatalf("decode pow nonce: %v", dErr)
			}
			powHex, sErr := relayproto.SolvePoW(ctx, nonceRaw, ch.PoWBits)
			if sErr != nil {
				t.Fatalf("solve pow: %v", sErr)
			}
			solveRaw, mErr := json.Marshal(relayproto.PoWSolveMessage{
				Type:     relayproto.MsgTypePoWSolve,
				PoWNonce: powHex,
			})
			if mErr != nil {
				t.Fatalf("marshal pow solve: %v", mErr)
			}
			if wErr := ws.Write(ctx, websocket.MessageText, solveRaw); wErr != nil {
				t.Fatalf("write pow solve: %v", wErr)
			}
			continue
		}
		if env.Type != relayproto.MsgTypeReady {
			_ = ws.CloseNow()
			t.Fatalf("unexpected control message %q", env.Type)
		}
		if uErr := json.Unmarshal(raw, &ready); uErr != nil {
			_ = ws.CloseNow()
			t.Fatalf("unmarshal ready: %v", uErr)
		}
		break
	}

	initHS, err := relayproto.NewNoiseNKInitiator(routeID, rpkRaw)
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("NewNoiseNKInitiator: %v", err)
	}
	msg1, err := initHS.WriteMsg1()
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("WriteMsg1: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, msg1); err != nil {
		_ = ws.CloseNow()
		t.Fatalf("write msg1: %v", err)
	}
	mt, msg2, err := ws.Read(ctx)
	if err != nil || mt != websocket.MessageBinary {
		_ = ws.CloseNow()
		t.Fatalf("read msg2: mt=%v err=%v", mt, err)
	}
	trSess, err := initHS.ReadMsg2(msg2)
	if err != nil {
		_ = ws.CloseNow()
		t.Fatalf("ReadMsg2: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	mux, err := relayproto.NewMuxSession(&wsNoiseClientTransport{ws: ws, transport: trSess}, relayproto.MuxSessionCallbacks{})
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		t.Fatalf("NewMuxSession: %v", err)
	}
	client := &testRelayClient{
		ws:        ws,
		transport: trSess,
		mux:       mux,
		sessionID: ready.SessionID,
		cancel:    cancel,
	}
	client.wg.Add(1)
	go func() {
		defer client.wg.Done()
		_ = mux.Run(runCtx)
	}()
	return client
}

func (c *testRelayClient) close() {
	c.cancel()
	_ = c.mux.Close()
	c.wg.Wait()
}

func (c *testRelayClient) doHTTP(ctx context.Context, method, path string, headers map[string][]string, body []byte) (status int, respHeaders http.Header, respBody []byte, err error) {
	st, err := c.mux.OpenHTTP(ctx, relayproto.OpenHTTPPayload{
		Method:  method,
		Path:    path,
		Headers: headers,
	})
	if err != nil {
		return 0, nil, nil, err
	}
	defer st.Finish()

	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- st.WriteData(ctx, body, true)
	}()

	head, err := st.ReadHTTPRespHead(ctx)
	if err != nil {
		<-writeErrCh
		return 0, nil, nil, err
	}
	var out bytes.Buffer
	for {
		chunk, eof, rErr := st.ReadData(ctx)
		if len(chunk) > 0 {
			_, _ = out.Write(chunk)
		}
		if eof || errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			<-writeErrCh
			return 0, nil, nil, rErr
		}
	}
	if wErr := <-writeErrCh; wErr != nil {
		return 0, nil, nil, wErr
	}
	h := make(http.Header, len(head.Headers))
	for k, vals := range head.Headers {
		for _, v := range vals {
			h.Add(k, v)
		}
	}
	return head.Status, h, out.Bytes(), nil
}

type relayTestHarness struct {
	storageDir string
	dbPath     string
	relaySrv   *relayserver.Server
	relayHTTP  *httptest.Server
	relayWSURL string
	handler    *appchannel.Handler
	identity   *appdevice.ServerIdentity
	store      *appdevice.Store
	resolver   *durablesqlite.ApprovalResolver
	hub        *turn.SessionHub
	directHTTP *httptest.Server
	relayStop  context.CancelFunc
	relayWG    sync.WaitGroup
}

func startRelayTestHarness(t *testing.T, publicBaseURL string, relayCfgOverride func(*relayserver.Config)) *relayTestHarness {
	t.Helper()
	storageDir := t.TempDir()
	dbPath := filepath.Join(storageDir, "app.db")
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())

	rCfg := relayserver.DefaultConfig()
	rCfg.RateBytesPerSec = 50 << 20
	rCfg.BurstBytes = 50 << 20
	rCfg.PublicHost = "127.0.0.1"
	if relayCfgOverride != nil {
		relayCfgOverride(&rCfg)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	ts.Start()
	t.Cleanup(ts.Close)

	rCfg.PublicHost = strings.TrimPrefix(ts.URL, "http://")
	rSrv, err := relayserver.New(&rCfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts.Config.Handler = rSrv.Handler()
	relayWSURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	h := &relayTestHarness{
		storageDir: storageDir,
		dbPath:     dbPath,
		relaySrv:   rSrv,
		relayHTTP:  ts,
		relayWSURL: relayWSURL,
	}
	h.startDaemon(t, publicBaseURL, true)
	return h
}

func (h *relayTestHarness) startDaemon(t *testing.T, publicBaseURL string, relayEnabled bool) {
	t.Helper()
	ctx := t.Context()
	db, err := dbsqlite.Open(ctx, h.dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(h.storageDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	var handlerRef *appchannel.Handler
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Identity:           identity,
		ApprovalCards:      approvalStore,
		CountOwnerPasskeys: func(context.Context, string) (int, error) { return 1, nil },
		OnDeviceRevoked: func(deviceID string) {
			if handlerRef != nil {
				handlerRef.CloseDeviceConnections(deviceID)
			}
		},
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	turns := &recordingTurns{}
	rtSpeech := &stubRealtimeSpeech{}
	artifacts := storage.NewArtifactStore(db, filepath.Join(h.storageDir, "artifacts"), storage.DefaultArtifactQuotaBytes)

	cfg := appchannel.Default()
	cfg.Enabled = true
	if publicBaseURL != "LOOPBACK_DIRECT" {
		cfg.PublicBaseURL = publicBaseURL
	}
	cfg.MaxWSPerDevice = 4
	cfg.KeepaliveInterval = configkit.Duration(5 * time.Second)
	cfg.Relay = appchannel.DefaultRelayConfig()
	cfg.Relay.Enabled = relayEnabled
	cfg.Relay.URL = h.relayWSURL
	cfg.Relay.ReconnectMinBackoff = configkit.Duration(500 * time.Millisecond)
	cfg.Relay.ReconnectMaxBackoff = configkit.Duration(5 * time.Second)

	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: h.storageDir,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            store,
		Projects:         projectStore,
		Sessions:         &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            turns,
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Attachments: &appchannel.AttachmentDeps{
			Store:     store,
			Artifacts: artifacts,
			MaxBytes:  cfg.MaxUploadBytes,
		},
		RealtimeSpeech: rtSpeech,
		NodeHandler: func(_ context.Context, _ *appdevice.Device, _ *turn.HubFrame) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handlerRef = handler
	directHTTP := httptest.NewServer(handler)
	t.Cleanup(directHTTP.Close)

	if publicBaseURL == "LOOPBACK_DIRECT" {
		cfg.PublicBaseURL = directHTTP.URL
		if err := cfg.Validate(); err != nil {
			t.Fatalf("cfg.Validate loopback: %v", err)
		}
	}

	relayCtx, relayStop := context.WithCancel(context.WithoutCancel(ctx))
	h.handler = handler
	h.identity = identity
	h.store = store
	h.resolver = resolver
	h.hub = hub
	h.directHTTP = directHTTP
	h.relayStop = relayStop

	h.relayWG.Add(1)
	go func() {
		defer h.relayWG.Done()
		_ = handler.RelayManager().Run(relayCtx)
	}()
	t.Cleanup(func() {
		relayStop()
		h.relayWG.Wait()
	})
}

func (h *relayTestHarness) stopDaemon() {
	if h.relayStop != nil {
		h.relayStop()
		h.relayWG.Wait()
	}
	if h.directHTTP != nil {
		h.directHTTP.Close()
	}
}

func waitRelayState(t *testing.T, mgr *appchannel.RelayManager, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if mgr.Status().State == want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("relay state = %q, want %q (last_error=%q)", mgr.Status().State, want, mgr.Status().LastError)
}

func pairDeviceDirect(ctx context.Context, t *testing.T, store *appdevice.Store, resolver *durablesqlite.ApprovalResolver, name string) (deviceID, token string) {
	t.Helper()
	setupCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "test-owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	res, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:    setupCode,
		DeviceName:   name,
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{
			appdevice.CapabilityChat,
			appdevice.CapabilityApprovals,
			appdevice.CapabilityVoice,
			appdevice.CapabilityNodes,
			appdevice.CapabilityConfigAdmin,
		},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         res.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: res.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing: %v", err)
	}
	claimed, err := store.ClaimPairingStatus(ctx, res.Request.ID, res.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	return claimed.DeviceID, claimed.Credential
}

func TestRelayEndToEndPairingGzip5MiBWSAndRateLimits(t *testing.T) {
	t.Parallel()

	for _, variant := range []struct {
		name          string
		publicBaseURL string
	}{
		{name: "empty_public_base_url", publicBaseURL: ""},
		{name: "loopback_public_base_url", publicBaseURL: "LOOPBACK_DIRECT"},
	} {
		t.Run(variant.name, func(t *testing.T) {
			h := startRelayTestHarness(t, variant.publicBaseURL, nil)
			waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			ownerDevID, ownerToken := pairDeviceDirect(ctx, t, h.store, h.resolver, "Desktop Owner")
			_ = ownerDevID

			pairReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.directHTTP.URL+"/v1/app/pair/code", http.NoBody)
			if err != nil {
				t.Fatalf("new pair req: %v", err)
			}
			pairReq.Header.Set("Authorization", "Bearer "+ownerToken)
			pairResp, err := http.DefaultClient.Do(pairReq)
			if err != nil {
				t.Fatalf("POST /v1/app/pair/code: %v", err)
			}
			var pairBody struct {
				Code          string `json:"code"`
				Link          string `json:"link"`
				URI           string `json:"uri"`
				PhoneReady    bool   `json:"phone_ready"`
				RelayURL      string `json:"relay_url"`
				RelayRouteID  string `json:"relay_route_id"`
				TransportMode string `json:"transport_mode"`
			}
			if err := json.NewDecoder(pairResp.Body).Decode(&pairBody); err != nil {
				_ = pairResp.Body.Close()
				t.Fatalf("decode pair code: %v", err)
			}
			_ = pairResp.Body.Close()

			if pairResp.StatusCode != http.StatusCreated {
				t.Fatalf("pair/code status = %d, want 201", pairResp.StatusCode)
			}
			if pairBody.TransportMode != "relay" || !pairBody.PhoneReady {
				t.Fatalf("transport_mode = %q phone_ready=%v, want relay/true", pairBody.TransportMode, pairBody.PhoneReady)
			}
			if strings.Contains(pairBody.URI, ".relay.aura.internal") {
				t.Fatalf("direct pair uri must never carry relay internal host: %q", pairBody.URI)
			}
			parsedLink, err := url.Parse(pairBody.Link)
			if err != nil {
				t.Fatalf("parse pair link: %v", err)
			}
			q := parsedLink.Query()
			if parsedLink.Fragment != "" {
				q, err = url.ParseQuery(parsedLink.Fragment)
				if err != nil {
					t.Fatalf("parse pair link fragment: %v", err)
				}
			}
			if q.Get("v") != "1" {
				t.Fatalf("pair link missing v=1: %q", pairBody.Link)
			}
			routeID := q.Get("route")
			wantSynthetic := "https://" + routeID + ".relay.aura.internal"
			if q.Get("url") != wantSynthetic {
				t.Fatalf("pair link url = %q, want %q", q.Get("url"), wantSynthetic)
			}
			rpkRaw, err := base64.RawURLEncoding.DecodeString(q.Get("rpk"))
			if err != nil || len(rpkRaw) != 32 {
				t.Fatalf("invalid rpk param: err=%v len=%d", err, len(rpkRaw))
			}

			if variant.publicBaseURL == "LOOPBACK_DIRECT" {
				idReq, err := http.NewRequestWithContext(ctx, http.MethodGet, h.directHTTP.URL+"/v1/app/identity?nonce=0123456789abcdef", http.NoBody)
				if err != nil {
					t.Fatalf("direct identity req: %v", err)
				}
				idResp, err := http.DefaultClient.Do(idReq)
				if err != nil {
					t.Fatalf("direct identity: %v", err)
				}
				var directProof appdevice.IdentityProof
				_ = json.NewDecoder(idResp.Body).Decode(&directProof)
				_ = idResp.Body.Close()
				if directProof.PublicBaseURL != h.directHTTP.URL {
					t.Fatalf("direct loopback identity signed %q, want %q", directProof.PublicBaseURL, h.directHTTP.URL)
				}
			}

			client1 := dialE2EERelayClient(ctx, t, h.relayWSURL, routeID, rpkRaw)
			defer client1.close()
			client2 := dialE2EERelayClient(ctx, t, h.relayWSURL, routeID, rpkRaw)
			defer client2.close()

			nonceHex := "fedcba9876543210fedcba9876543210"
			status, _, idBytes, err := client1.doHTTP(ctx, http.MethodGet, "/v1/app/identity?nonce="+nonceHex, nil, nil)
			if err != nil || status != http.StatusOK {
				t.Fatalf("relay identity: status=%d err=%v body=%s", status, err, idBytes)
			}
			var proof appdevice.IdentityProof
			if err := json.Unmarshal(idBytes, &proof); err != nil {
				t.Fatalf("unmarshal identity: %v", err)
			}
			if proof.PublicBaseURL != wantSynthetic {
				t.Fatalf("relay identity public_base_url = %q, want %q", proof.PublicBaseURL, wantSynthetic)
			}
			if err := appdevice.VerifyIdentityChallenge(h.identity.PublicKey(), nonceHex, wantSynthetic, proof.Signature); err != nil {
				t.Fatalf("VerifyIdentityChallenge: %v", err)
			}
			if err := appdevice.VerifyRelayX25519Binding(h.identity.PublicKey(), proof.RelayRouteID, proof.RelayStaticX25519B64, proof.RelayBindingSignatureB64); err != nil {
				t.Fatalf("VerifyRelayX25519Binding: %v", err)
			}
			if base64.StdEncoding.EncodeToString(rpkRaw) != proof.RelayStaticX25519B64 {
				t.Fatal("QR rpk does not match signed relay_static_x25519_b64")
			}

			mobPub, _, _ := ed25519.GenerateKey(rand.Reader)
			redeemPayload, _ := json.Marshal(map[string]any{
				"setup_code":             pairBody.Code,
				"device_name":            "Relay Mobile",
				"platform":               appdevice.PlatformAndroid,
				"public_key_alg":         appdevice.KeyAlgEd25519,
				"public_key_b64":         base64.StdEncoding.EncodeToString(mobPub),
				"requested_capabilities": []string{appdevice.CapabilityChat, appdevice.CapabilityVoice, appdevice.CapabilityNodes, appdevice.CapabilityConfigAdmin},
				"match":                  1,
			})
			status, _, redeemBytes, err := client1.doHTTP(ctx, http.MethodPost, "/v1/app/pair/redeem", map[string][]string{"Content-Type": {"application/json"}}, redeemPayload)
			if err != nil || status != http.StatusAccepted {
				t.Fatalf("relay pair/redeem: status=%d err=%v body=%s", status, err, redeemBytes)
			}
			var redeemOut struct {
				RequestID string `json:"request_id"`
				PollToken string `json:"poll_token"`
			}
			if err := json.Unmarshal(redeemBytes, &redeemOut); err != nil {
				t.Fatalf("unmarshal redeem: %v", err)
			}
			cards, err := h.resolver.Store().ListOpenCards(ctx, "", 10)
			if err != nil {
				t.Fatalf("ListOpenCards: %v", err)
			}
			var pairCard *durable.ApprovalCard
			for i := range cards {
				if cards[i].TurnID == redeemOut.RequestID {
					pairCard = &cards[i]
					break
				}
			}
			if pairCard == nil {
				t.Fatalf("pairing approval card not found for %s", redeemOut.RequestID)
			}
			if _, err := h.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
				TokenID:         pairCard.TokenID,
				Action:          durable.ApprovalActionApprove,
				Channel:         durable.ApprovalChannelDiscord,
				Actor:           principal.OwnerID,
				ArgumentsDigest: pairCard.ArgumentsDigest,
				CheckDigest:     true,
			}); err != nil {
				t.Fatalf("approve mobile pairing: %v", err)
			}
			status, _, claimBytes, err := client1.doHTTP(ctx, http.MethodGet, "/v1/app/pair/status/"+redeemOut.RequestID, map[string][]string{"Authorization": {"Bearer " + redeemOut.PollToken}}, nil)
			if err != nil || status != http.StatusOK {
				t.Fatalf("relay pair/status: status=%d err=%v body=%s", status, err, claimBytes)
			}
			var claimOut appdevice.PairingStatusResult
			if err := json.Unmarshal(claimBytes, &claimOut); err != nil {
				t.Fatalf("unmarshal claim: %v", err)
			}
			mobileToken := claimOut.Credential

			authHeaders := map[string][]string{
				"Authorization":   {"Bearer " + mobileToken},
				"Accept-Encoding": {"gzip"},
			}
			status, respHdrs, gzBody, err := client1.doHTTP(ctx, http.MethodGet, "/v1/app/personas", authHeaders, nil)
			if err != nil || status != http.StatusOK {
				t.Fatalf("relay GET /v1/app/personas: status=%d err=%v", status, err)
			}
			if respHdrs.Get("Content-Encoding") != "gzip" {
				t.Fatalf("expected Content-Encoding: gzip, got %q", respHdrs.Get("Content-Encoding"))
			}
			gzr, err := gzip.NewReader(bytes.NewReader(gzBody))
			if err != nil {
				t.Fatalf("gzip reader: %v", err)
			}
			plainPersonas, err := io.ReadAll(gzr)
			_ = gzr.Close()
			if err != nil || !strings.Contains(string(plainPersonas), "default_agent_id") {
				t.Fatalf("decompressed personas invalid: err=%v body=%s", err, plainPersonas)
			}

			status, _, sessCreateBytes, err := client1.doHTTP(ctx, http.MethodPost, "/v1/app/sessions", map[string][]string{
				"Authorization": {"Bearer " + mobileToken},
				"Content-Type":  {"application/json"},
			}, []byte(`{"agent_id":"main","title":"Relay Session"}`))
			if err != nil || status != http.StatusCreated {
				t.Fatalf("relay POST /v1/app/sessions: status=%d err=%v body=%s", status, err, sessCreateBytes)
			}
			var createdSess struct {
				Session struct {
					ID string `json:"id"`
				} `json:"session"`
			}
			if err := json.Unmarshal(sessCreateBytes, &createdSess); err != nil {
				t.Fatalf("unmarshal created session: %v", err)
			}

			fiveMiB := make([]byte, 5<<20)
			if _, err := rand.Read(fiveMiB); err != nil {
				t.Fatalf("rand 5MiB: %v", err)
			}
			pingErrCh := make(chan error, 1)
			go func() {
				pingErrCh <- client1.mux.Ping(ctx)
			}()
			status, _, uploadBytes, err := client1.doHTTP(ctx, http.MethodPost, "/v1/app/attachments", map[string][]string{
				"Authorization":     {"Bearer " + mobileToken},
				"Content-Type":      {"application/octet-stream"},
				"X-Aura-Session":    {createdSess.Session.ID},
				"X-Aura-Upload-Key": {"upload-5mib-" + variant.name},
				"X-Aura-Filename":   {"large.bin"},
			}, fiveMiB)
			if err != nil || status != http.StatusCreated {
				t.Fatalf("relay 5MiB upload: status=%d err=%v body=%s", status, err, uploadBytes)
			}
			if err := <-pingErrCh; err != nil {
				t.Fatalf("mux Ping during 5MiB upload: %v", err)
			}
			var upRec appdevice.AttachmentUpload
			if err := json.Unmarshal(uploadBytes, &upRec); err != nil {
				t.Fatalf("unmarshal upload: %v", err)
			}

			status, _, dlBytes, err := client1.doHTTP(ctx, http.MethodGet, "/v1/app/attachments/"+upRec.PrimaryArtifactID, map[string][]string{
				"Authorization": {"Bearer " + mobileToken},
			}, nil)
			if err != nil || status != http.StatusOK {
				t.Fatalf("relay 5MiB download: status=%d err=%v", status, err)
			}
			if !bytes.Equal(dlBytes, fiveMiB) {
				t.Fatalf("downloaded 5MiB mismatch: got %d bytes, want %d", len(dlBytes), len(fiveMiB))
			}

			ws1, err := client1.mux.OpenWS(ctx, relayproto.OpenWSPayload{
				Path:    "/v1/app/realtime",
				Headers: map[string][]string{"Authorization": {"Bearer " + mobileToken}},
			})
			if err != nil {
				t.Fatalf("client1 OpenWS: %v", err)
			}
			defer ws1.Finish()

			ws2, err := client2.mux.OpenWS(ctx, relayproto.OpenWSPayload{
				Path:    "/v1/app/realtime",
				Headers: map[string][]string{"Authorization": {"Bearer " + ownerToken}},
			})
			if err != nil {
				t.Fatalf("client2 OpenWS: %v", err)
			}
			defer ws2.Finish()

			pingFrame, _ := json.Marshal(turn.HubFrame{Stream: turn.HubStreamSystem, Type: "ping", Payload: json.RawMessage(`{"n":1}`)})
			if err := ws1.WriteWSMessage(ctx, false, pingFrame); err != nil {
				t.Fatalf("ws1 write ping: %v", err)
			}
			waitForWSPong := func(st *relayproto.MuxStream, label string) {
				t.Helper()
				for range 5 {
					msg, rErr := st.ReadWSMessage(ctx)
					if rErr != nil {
						t.Fatalf("%s read ws: %v", label, rErr)
					}
					if !msg.Binary && strings.Contains(string(msg.Data), `"pong"`) {
						return
					}
				}
				t.Fatalf("%s did not receive pong frame", label)
			}
			waitForWSPong(ws1, "ws1")

			audioFrame := appchannel.EncodeBinaryAudioFrame(appchannel.AudioTagIn, 0, 1, appchannel.AudioCodecPCM16_16KMono, bytes.Repeat([]byte{0x01}, 320))
			if err := ws1.WriteWSMessage(ctx, true, audioFrame); err != nil {
				t.Fatalf("ws1 write binary audio: %v", err)
			}

			largeNodePayload, _ := json.Marshal(map[string]string{"blob": strings.Repeat("a", 180*1024)})
			largeNodeFrame, _ := json.Marshal(turn.HubFrame{
				Stream:  turn.HubStreamNode,
				Type:    "node.result",
				Payload: largeNodePayload,
			})
			if err := ws2.WriteWSMessage(ctx, false, largeNodeFrame); err != nil {
				t.Fatalf("ws2 write >64KiB fragmented WS_TEXT: %v", err)
			}
			if err := ws2.WriteWSMessage(ctx, false, pingFrame); err != nil {
				t.Fatalf("ws2 write ping after large frame: %v", err)
			}
			waitForWSPong(ws2, "ws2")

			if err := client1.mux.Ping(ctx); err != nil {
				t.Fatalf("keepalive mux Ping: %v", err)
			}

			unauthClient := dialE2EERelayClient(ctx, t, h.relayWSURL, routeID, rpkRaw)
			defer unauthClient.close()

			got429 := false
			for i := range 15 {
				n := hex.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 16))
				hdrs := map[string][]string{"Authorization": {"Bearer invalid-spoofed-token"}}
				st, _, _, rErr := unauthClient.doHTTP(ctx, http.MethodGet, "/v1/app/identity?nonce="+n, hdrs, nil)
				if rErr == nil && st == http.StatusTooManyRequests {
					got429 = true
					break
				}
			}
			if !got429 {
				t.Fatal("expected aggregate unauthenticated relay budget (burst 10) to return 429 even with spoofed Authorization header")
			}
		})
	}
}

func TestRelayConfigDefaultPublicRelayDisabledRemainsValid(t *testing.T) {
	prevURL := appchannel.DefaultPublicRelayURL
	prevHost := appchannel.OfficialServicesHost
	appchannel.DefaultPublicRelayURL = "wss://relay.aura.example"
	appchannel.OfficialServicesHost = "relay.aura.example"
	t.Cleanup(func() {
		appchannel.DefaultPublicRelayURL = prevURL
		appchannel.OfficialServicesHost = prevHost
	})

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "http://127.0.0.1:8285"
	cfg.Relay.Enabled = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config with relay disabled must stay valid when default relay URL is set: %v", err)
	}

	cfg.Relay.Enabled = true
	cfg.Relay.URL = "wss://custom.relay.example:8443"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected custom relay URL to pass validation, got %v", err)
	}
}
