package appchannel_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestRelayCrossLangHarness(t *testing.T) {
	if os.Getenv("AURA_RELAY_INTEROP_HARNESS") != "1" {
		t.Skip("set AURA_RELAY_INTEROP_HARNESS=1 to launch cross-language relay harness")
	}

	h := startRelayTestHarness(t, "", nil)
	waitRelayState(t, h.handler.RelayManager(), "connected", 5*time.Second)

	deviceID, token := pairDeviceDirect(t.Context(), t, h.store, h.resolver, "CrossLangMobile")
	routeID, err := h.identity.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID: %v", err)
	}
	xPriv, err := h.identity.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519: %v", err)
	}

	info := map[string]string{
		"relay_url":   h.relayWSURL,
		"route_id":    routeID,
		"rpk_b64url":  base64.RawURLEncoding.EncodeToString(xPriv.PublicKey().Bytes()),
		"fingerprint": h.identity.Fingerprint(),
		"device_id":   deviceID,
		"credential":  token,
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal harness info: %v", err)
	}
	_, _ = fmt.Fprintf(os.Stdout, "INTEROP_READY:%s\n", raw)
	_ = os.Stdout.Sync()

	stopFile := os.Getenv("AURA_RELAY_INTEROP_STOP_FILE")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if stopFile != "" {
			if _, statErr := os.Stat(stopFile); statErr == nil {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func reserveLoopbackPortAddr(t *testing.T) (hostPort, port string) {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split reserved addr: %v", err)
	}
	return addr, p
}

func waitRelayHTTPReady(ctx context.Context, t *testing.T, baseURL string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/readyz", http.NoBody)
		if err == nil {
			resp, doErr := http.DefaultClient.Do(req)
			if doErr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("relay %s did not become ready", baseURL)
}

func TestRelayBinaryPairingInteropHarness(t *testing.T) {
	if os.Getenv("AURA_RELAY_INTEROP_HARNESS") != "1" {
		t.Skip("set AURA_RELAY_INTEROP_HARNESS=1 to launch relay binary pairing harness")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	prevOfficialHost := appchannel.OfficialServicesHost
	prevDefaultRelay := appchannel.DefaultPublicRelayURL
	appchannel.OfficialServicesHost = "aura-relay.kirana.dev"
	appchannel.DefaultPublicRelayURL = "wss://aura-relay.kirana.dev"
	t.Cleanup(func() {
		appchannel.OfficialServicesHost = prevOfficialHost
		appchannel.DefaultPublicRelayURL = prevDefaultRelay
	})

	relayAddr, relayPort := reserveLoopbackPortAddr(t)
	relayBin := filepath.Join(t.TempDir(), "aura-relay")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", relayBin, "../../../cmd/aura-relay")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build aura-relay: %v\n%s", err, string(out))
	}

	relayCmd := exec.CommandContext(
		ctx,
		relayBin,
		"--listen", relayAddr,
		"--public-host", relayAddr,
		"--public-host", "localhost:"+relayPort,
		"--metrics-listen", "",
		"--rate-bytes-per-sec", "52428800",
		"--burst-bytes", "52428800",
		"--app-url", "https://github.com/anggasct/aura/releases/latest",
	)
	if err := relayCmd.Start(); err != nil {
		t.Fatalf("start aura-relay: %v", err)
	}
	t.Cleanup(func() {
		if relayCmd.Process != nil {
			_ = relayCmd.Process.Kill()
			_ = relayCmd.Wait()
		}
	})

	waitRelayHTTPReady(ctx, t, "http://"+relayAddr)
	relayWSURL := "ws://" + relayAddr
	movedRelayWSURL := "ws://localhost:" + relayPort

	storageDir := t.TempDir()
	dbPath := filepath.Join(storageDir, "app.db")
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())

	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(storageDir)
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
	artifacts := storage.NewArtifactStore(db, filepath.Join(storageDir, "artifacts"), storage.DefaultArtifactQuotaBytes)

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.MaxWSPerDevice = 4
	cfg.KeepaliveInterval = configkit.Duration(5 * time.Second)
	cfg.Relay = appchannel.DefaultRelayConfig()
	cfg.Relay.Enabled = true
	cfg.Relay.URL = relayWSURL
	cfg.Relay.ReconnectMinBackoff = configkit.Duration(500 * time.Millisecond)
	cfg.Relay.ReconnectMaxBackoff = configkit.Duration(5 * time.Second)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: storageDir,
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
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handlerRef = handler
	directHTTP := httptest.NewServer(handler)
	t.Cleanup(directHTTP.Close)

	relayCtx, relayStop := context.WithCancel(context.WithoutCancel(ctx))
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		_ = handler.RelayManager().Run(relayCtx)
	}()
	t.Cleanup(func() {
		relayStop()
		<-doneCh
	})

	waitRelayState(t, handler.RelayManager(), appchannel.RelayStateConnected, 10*time.Second)

	_, ownerToken := pairDeviceDirect(ctx, t, store, resolver, "Desktop Owner")
	pairReq, err := http.NewRequestWithContext(ctx, http.MethodPost, directHTTP.URL+"/v1/app/pair/code", bytes.NewReader([]byte(`{"for":"phone"}`)))
	if err != nil {
		t.Fatalf("new pair/code req: %v", err)
	}
	pairReq.Header.Set("Authorization", "Bearer "+ownerToken)
	pairReq.Header.Set("Content-Type", "application/json")
	pairResp, err := http.DefaultClient.Do(pairReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/code: %v", err)
	}
	var codeOut struct {
		Code          string `json:"code"`
		Link          string `json:"link"`
		URI           string `json:"uri"`
		RelayRouteID  string `json:"relay_route_id"`
		TransportMode string `json:"transport_mode"`
	}
	if err := json.NewDecoder(pairResp.Body).Decode(&codeOut); err != nil {
		_ = pairResp.Body.Close()
		t.Fatalf("decode pair/code: %v", err)
	}
	_ = pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusCreated {
		t.Fatalf("pair/code status = %d", pairResp.StatusCode)
	}

	xPriv, err := identity.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519: %v", err)
	}
	rpkB64URL := base64.RawURLEncoding.EncodeToString(xPriv.PublicKey().Bytes())
	termCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode terminal: %v", err)
	}
	termLinks := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:                 termCode,
		Fingerprint:          identity.Fingerprint(),
		Role:                 appdevice.RoleCompanion,
		PublicBaseURL:        directHTTP.URL,
		RelayEnabled:         true,
		RelayURL:             relayWSURL,
		RelayRouteID:         codeOut.RelayRouteID,
		RelayStaticX25519B64: rpkB64URL,
		OfficialServicesHost: "",
		ComputerName:         "home-server",
	})

	controlMux := http.NewServeMux()
	controlMux.HandleFunc("/approve", func(w http.ResponseWriter, r *http.Request) {
		requestID := r.URL.Query().Get("request_id")
		wantMatch := r.URL.Query().Get("match_number")
		cards, lErr := resolver.Store().ListOpenCards(r.Context(), "", 20)
		if lErr != nil {
			http.Error(w, lErr.Error(), http.StatusInternalServerError)
			return
		}
		var target *durable.ApprovalCard
		for i := range cards {
			if cards[i].TurnID == requestID {
				target = &cards[i]
				break
			}
		}
		if target == nil {
			http.Error(w, "pairing approval card not found", http.StatusNotFound)
			return
		}
		var pairingMeta struct {
			MatchNumber string   `json:"match_number"`
			DeviceName  string   `json:"device_name"`
			Abilities   []string `json:"abilities"`
		}
		if target.PairingPayloadJSON != "" {
			_ = json.Unmarshal([]byte(target.PairingPayloadJSON), &pairingMeta)
		}
		if wantMatch != "" && pairingMeta.MatchNumber != wantMatch {
			http.Error(w, fmt.Sprintf("match_number mismatch: server=%q client=%q", pairingMeta.MatchNumber, wantMatch), http.StatusConflict)
			return
		}
		if len(pairingMeta.Abilities) == 0 {
			http.Error(w, "missing abilities on approval card", http.StatusBadRequest)
			return
		}
		if _, rErr := resolver.Resolve(r.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:         target.TokenID,
			Action:          durable.ApprovalActionApprove,
			Channel:         durable.ApprovalChannelDiscord,
			Actor:           principal.OwnerID,
			ArgumentsDigest: target.ArgumentsDigest,
			CheckDigest:     true,
		}); rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	controlMux.HandleFunc("/move-relay", func(w http.ResponseWriter, _ *http.Request) {
		movedCfg := handler.RelayManager().CurrentConfig()
		movedCfg.Enabled = true
		movedCfg.URL = movedRelayWSURL
		if aErr := handler.RelayManager().ApplyConfig(movedCfg); aErr != nil {
			http.Error(w, aErr.Error(), http.StatusInternalServerError)
			return
		}
		waitRelayState(t, handler.RelayManager(), appchannel.RelayStateConnected, 10*time.Second)
		w.WriteHeader(http.StatusOK)
	})
	controlMux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		devID := r.URL.Query().Get("device_id")
		if _, rErr := store.RevokeDevice(r.Context(), devID); rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	controlSrv := httptest.NewServer(controlMux)
	t.Cleanup(controlSrv.Close)

	info := map[string]string{
		"link":            codeOut.Link,
		"terminal_link":   termLinks.Link,
		"relay_url":       relayWSURL,
		"moved_relay_url": movedRelayWSURL,
		"route_id":        codeOut.RelayRouteID,
		"rpk_b64url":      rpkB64URL,
		"fingerprint":     identity.Fingerprint(),
		"control_url":     controlSrv.URL,
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal harness info: %v", err)
	}
	_, _ = fmt.Fprintf(os.Stdout, "INTEROP_READY:%s\n", raw)
	_ = os.Stdout.Sync()

	stopFile := os.Getenv("AURA_RELAY_INTEROP_STOP_FILE")
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if stopFile != "" {
			if _, statErr := os.Stat(stopFile); statErr == nil {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
