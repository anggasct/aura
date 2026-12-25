package appchannel_test

import (
	"bytes"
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
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
	"github.com/coder/websocket"
)

type staticTestResolver struct {
	records map[string][]net.IP
}

func (r staticTestResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if ips, ok := r.records[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
		return ips, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRelayCheckAddressAllFourResultsNoPrivateDialAndNoRedirect(t *testing.T) {
	t.Parallel()

	var dialCount atomic.Int64
	var redirectTargetHits atomic.Int64
	var selfHandlerRef atomic.Pointer[appchannel.Handler]

	otherIdentity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("other identity: %v", err)
	}

	probeServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialCount.Add(1)
		switch r.Host {
		case "self.aura.test":
			if h := selfHandlerRef.Load(); h != nil {
				h.ServeHTTP(w, r)
				return
			}
		case "other.aura.test":
			nonce := r.URL.Query().Get("nonce")
			origin := r.URL.Query().Get("origin")
			proof, pErr := otherIdentity.SignIdentityChallenge(nonce, origin)
			if pErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(proof)
			return
		case "redirect.aura.test":
			http.Redirect(w, r, "https://self.aura.test"+r.URL.RequestURI(), http.StatusFound)
			return
		case "redirect-target.aura.test":
			redirectTargetHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		case "not-aura.aura.test":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html><body>hello</body></html>")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(probeServer.Close)

	probeAddr := strings.TrimPrefix(probeServer.URL, "https://")
	tlsClient := probeServer.Client()
	baseTr, ok := tlsClient.Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport from httptest TLS client")
	}
	trClone := baseTr.Clone()
	trClone.TLSClientConfig.ServerName = "example.com"
	trClone.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, probeAddr)
	}
	checkClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			reqCopy := req.Clone(req.Context())
			reqCopy.Host = req.URL.Host
			return trClone.RoundTrip(reqCopy)
		}),
	}

	resolver := staticTestResolver{
		records: map[string][]net.IP{
			"self.aura.test":     {net.ParseIP("203.0.113.10")},
			"other.aura.test":    {net.ParseIP("203.0.113.11")},
			"redirect.aura.test": {net.ParseIP("203.0.113.12")},
			"not-aura.aura.test": {net.ParseIP("203.0.113.13")},
			"lan.aura.test":      {net.ParseIP("192.168.1.25")},
			"cgnat.aura.test":    {net.ParseIP("100.64.2.9")},
			"loop.aura.test":     {net.ParseIP("127.0.0.1")},
		},
	}

	var nowMu atomic.Int64
	nowMu.Store(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC).UnixNano())
	clock := func() time.Time { return time.Unix(0, nowMu.Load()).UTC() }

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.EgressResolver = resolver
		opts.CheckAddressClient = checkClient
		opts.Clock = clock
	})
	selfHandlerRef.Store(rig.handler)

	_, adminToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	_, chatOnlyToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	callCheck := func(bearer, address string) (int, string, string) {
		t.Helper()
		rawBody, mErr := json.Marshal(map[string]string{"address": address})
		if mErr != nil {
			t.Fatalf("marshal check-address: %v", mErr)
		}
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/relay/check-address", bytes.NewReader(rawBody))
		if reqErr != nil {
			t.Fatalf("new req: %v", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("do check-address: %v", doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var okOut struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal(body, &okOut)
		var errOut struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &errOut)
		return resp.StatusCode, okOut.Result, errOut.Error.Code
	}

	if st, _, code := callCheck(chatOnlyToken, "https://self.aura.test"); st != http.StatusForbidden || code != string(appchannel.ErrorCodeCapabilityDenied) {
		t.Fatalf("non-admin check-address got status=%d code=%q, want 403 capability_denied", st, code)
	}

	if st, _, code := callCheck(adminToken, "http://self.aura.test"); st != http.StatusBadRequest || code != string(appchannel.ErrorCodeInvalidArgument) {
		t.Fatalf("http scheme check-address got status=%d code=%q, want 400 invalid_argument", st, code)
	}

	privateTargets := []string{
		"https://127.0.0.1:8443",
		"https://10.0.0.5",
		"https://192.168.1.5",
		"https://100.64.0.5",
		"https://[::1]:8443",
		"https://localhost./",
		"https://sub.localhost./",
		"https://lan.aura.test",
		"https://cgnat.aura.test",
		"https://loop.aura.test",
		"https://mybox.ts.net",
	}
	for _, target := range privateTargets {
		nowMu.Add(int64(2 * time.Minute))
		beforeDials := dialCount.Load()
		st, res, _ := callCheck(adminToken, target)
		if st != http.StatusOK || res != "private" {
			t.Fatalf("check-address(%s) = (%d, %q), want (200, private)", target, st, res)
		}
		if dialCount.Load() != beforeDials {
			t.Fatalf("check-address(%s) dialed a private address!", target)
		}
	}

	nowMu.Add(int64(2 * time.Minute))
	if st, res, _ := callCheck(adminToken, "https://self.aura.test"); st != http.StatusOK || res != "ok" {
		t.Fatalf("check-address(self) = (%d, %q), want (200, ok)", st, res)
	}

	nowMu.Add(int64(2 * time.Minute))
	if st, res, _ := callCheck(adminToken, "https://other.aura.test"); st != http.StatusOK || res != "other_server" {
		t.Fatalf("check-address(other) = (%d, %q), want (200, other_server)", st, res)
	}

	nowMu.Add(int64(2 * time.Minute))
	if st, res, _ := callCheck(adminToken, "https://not-aura.aura.test"); st != http.StatusOK || res != "no_answer" {
		t.Fatalf("check-address(not-aura) = (%d, %q), want (200, no_answer)", st, res)
	}

	nowMu.Add(int64(2 * time.Minute))
	if st, res, _ := callCheck(adminToken, "https://redirect.aura.test"); st != http.StatusOK || res != "no_answer" {
		t.Fatalf("check-address(redirect) = (%d, %q), want (200, no_answer)", st, res)
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("check-address followed redirect (%d hits)", redirectTargetHits.Load())
	}

	nowMu.Add(int64(2 * time.Minute))
	for i := range 5 {
		st, _, _ := callCheck(adminToken, "https://10.0.0.5")
		if st != http.StatusOK {
			t.Fatalf("rate limit check %d got %d, want 200", i+1, st)
		}
	}
	if st, _, code := callCheck(adminToken, "https://10.0.0.5"); st != http.StatusTooManyRequests || code != string(appchannel.ErrorCodeRateLimited) {
		t.Fatalf("6th check-address within 1m got status=%d code=%q, want 429 rate_limited", st, code)
	}
}

func TestIdentityOriginAllowlistAndHostRewritingProxy(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	ctx := t.Context()
	nonce := "0123456789abcdef0123456789abcdef"

	unknownReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce="+nonce+"&origin="+url.QueryEscape("https://evil.example.com"), http.NoBody)
	unknownResp, err := http.DefaultClient.Do(unknownReq)
	if err != nil {
		t.Fatalf("unknown origin req: %v", err)
	}
	var errEnv struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(unknownResp.Body).Decode(&errEnv)
	_ = unknownResp.Body.Close()
	if unknownResp.StatusCode != http.StatusBadRequest || errEnv.Error.Code != string(appchannel.ErrorCodeOriginUnknown) {
		t.Fatalf("unknown origin got status=%d code=%q, want 400 origin_unknown", unknownResp.StatusCode, errEnv.Error.Code)
	}

	routeID, err := rig.identity.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID: %v", err)
	}
	synthOrigin := appdevice.RelaySyntheticOrigin(routeID)
	synthReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce="+nonce+"&origin="+url.QueryEscape(synthOrigin), http.NoBody)
	synthResp, err := http.DefaultClient.Do(synthReq)
	if err != nil {
		t.Fatalf("direct synthetic origin req: %v", err)
	}
	_ = synthResp.Body.Close()
	if synthResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("direct request for relay synthetic origin must fail with 400 origin_unknown, got %d", synthResp.StatusCode)
	}

	if err := rig.handler.ApplyPhoneAddress("https://phone.example.com:443/"); err != nil {
		t.Fatalf("ApplyPhoneAddress: %v", err)
	}

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendURL, _ := url.Parse(rig.server.URL)
		outReq, _ := http.NewRequestWithContext(r.Context(), r.Method, rig.server.URL+r.URL.RequestURI(), r.Body)
		outReq.Host = backendURL.Host
		outReq.Header = r.Header.Clone()
		outReq.Header.Set("X-Forwarded-Proto", "https")
		resp, dErr := http.DefaultClient.Do(outReq)
		if dErr != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(proxy.Close)

	proxiedReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, proxy.URL+"/v1/app/identity?nonce="+nonce+"&origin="+url.QueryEscape("https://PHONE.EXAMPLE.COM:443/"), http.NoBody)
	proxiedResp, err := http.DefaultClient.Do(proxiedReq)
	if err != nil {
		t.Fatalf("proxied identity req: %v", err)
	}
	var proof appdevice.IdentityProof
	if err := json.NewDecoder(proxiedResp.Body).Decode(&proof); err != nil {
		_ = proxiedResp.Body.Close()
		t.Fatalf("decode proxied identity: %v", err)
	}
	_ = proxiedResp.Body.Close()
	if proxiedResp.StatusCode != http.StatusOK || proof.PublicBaseURL != "https://phone.example.com" {
		t.Fatalf("proxied identity = status %d proof=%+v, want 200 https://phone.example.com", proxiedResp.StatusCode, proof)
	}
	if err := appdevice.VerifyIdentityChallenge(rig.identity.PublicKey(), nonce, "https://phone.example.com", proof.Signature); err != nil {
		t.Fatalf("VerifyIdentityChallenge over host-rewriting proxy failed: %v", err)
	}
}

func TestPairCodePhoneUnreachableDeviceLimitAndDirectURI(t *testing.T) {
	prevHost := appchannel.OfficialServicesHost
	prevRelay := appchannel.DefaultPublicRelayURL
	appchannel.OfficialServicesHost = "aura-relay.kirana.dev"
	appchannel.DefaultPublicRelayURL = "wss://aura-relay.kirana.dev"
	t.Cleanup(func() {
		appchannel.OfficialServicesHost = prevHost
		appchannel.DefaultPublicRelayURL = prevRelay
	})

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		cfgCopy := *opts.Config
		cfgCopy.PublicBaseURL = "http://127.0.0.1:8285"
		opts.Config = &cfgCopy
	})
	ctx := t.Context()
	_, ownerToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	doPairCode := func(payload string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/code", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/app/pair/code: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	st, out := doPairCode(`{"for":"phone"}`)
	if st != http.StatusConflict {
		t.Fatalf("pair/code for=phone on loopback http without relay got %d, want 409; out=%+v", st, out)
	}
	if errMap, _ := out["error"].(map[string]any); errMap["code"] != string(appchannel.ErrorCodePhoneUnreachable) {
		t.Fatalf("expected phone_unreachable, got %+v", out)
	}

	st, out = doPairCode(`{}`)
	if st != http.StatusCreated {
		t.Fatalf("pair/code without for on loopback got %d, want 201; out=%+v", st, out)
	}
	if ready, _ := out["phone_ready"].(bool); ready {
		t.Fatalf("expected phone_ready=false on loopback http without relay, got %+v", out)
	}
	uriStr, _ := out["uri"].(string)
	if !strings.HasPrefix(uriStr, "aura://pair?") || strings.Contains(uriStr, ".relay.aura.internal") {
		t.Fatalf("unexpected direct uri: %q", uriStr)
	}

	relayCfg := appchannel.DefaultRelayConfig()
	relayCfg.Enabled = true
	relayCfg.URL = "wss://aura-relay.kirana.dev"
	if err := rig.handler.ApplyRelayConfig(relayCfg); err != nil {
		t.Fatalf("ApplyRelayConfig: %v", err)
	}

	st, out = doPairCode(`{"for":"phone"}`)
	if st != http.StatusCreated {
		t.Fatalf("pair/code for=phone with relay enabled got %d, want 201; out=%+v", st, out)
	}
	if ready, _ := out["phone_ready"].(bool); !ready {
		t.Fatalf("expected phone_ready=true with relay enabled, got %+v", out)
	}
	linkStr, _ := out["link"].(string)
	uriStr, _ = out["uri"].(string)
	if !strings.HasPrefix(linkStr, "https://aura-relay.kirana.dev/p#") || !strings.Contains(linkStr, "relay=wss") {
		t.Fatalf("unexpected phone link with relay enabled: %q", linkStr)
	}
	if strings.Contains(uriStr, ".relay.aura.internal") || !strings.HasPrefix(uriStr, "aura://pair?") {
		t.Fatalf("direct uri must never carry relay internal origin even when relay is on: %q", uriStr)
	}

	for i := range 15 {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		if _, _, err := rig.store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
			OwnerID:      principal.OwnerID,
			DeviceName:   fmt.Sprintf("Fill-%d", i),
			Platform:     appdevice.PlatformAndroid,
			PublicKeyAlg: appdevice.KeyAlgEd25519,
			PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		}); err != nil {
			t.Fatalf("seed device %d: %v", i, err)
		}
	}

	st, out = doPairCode(`{"for":"phone"}`)
	if st != http.StatusConflict {
		t.Fatalf("pair/code at 16 devices got %d, want 409; out=%+v", st, out)
	}
	if errMap, _ := out["error"].(map[string]any); errMap["code"] != string(appdevice.ErrorCodeDeviceLimit) {
		t.Fatalf("expected device_limit at 16 devices, got %+v", out)
	}
}

func TestRelayStatusModeAndApplyConfigKeepsPauseOnUnrelatedChange(t *testing.T) {
	prevHost := appchannel.OfficialServicesHost
	prevRelay := appchannel.DefaultPublicRelayURL
	appchannel.OfficialServicesHost = "aura-relay.kirana.dev"
	appchannel.DefaultPublicRelayURL = "wss://aura-relay.kirana.dev"
	t.Cleanup(func() {
		appchannel.OfficialServicesHost = prevHost
		appchannel.DefaultPublicRelayURL = prevRelay
	})

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		cfgCopy := *opts.Config
		cfgCopy.PublicBaseURL = "http://127.0.0.1:8285"
		opts.Config = &cfgCopy
	})
	ctx := t.Context()
	_, ownerToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	getStatus := func() appchannel.RelayStatus {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/relay/status", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /v1/app/relay/status: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var st appchannel.RelayStatus
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatalf("decode relay status: %v", err)
		}
		return st
	}

	st := getStatus()
	if st.Mode != appchannel.RelayModeOff || st.OfficialURL != "wss://aura-relay.kirana.dev" {
		t.Fatalf("initial relay status = %+v, want mode=off official_url=wss://aura-relay.kirana.dev", st)
	}

	officialCfg := appchannel.DefaultRelayConfig()
	officialCfg.Enabled = true
	officialCfg.URL = "wss://aura-relay.kirana.dev"
	if err := rig.handler.ApplyRelayConfig(officialCfg); err != nil {
		t.Fatalf("ApplyRelayConfig official: %v", err)
	}
	if got := getStatus(); got.Mode != appchannel.RelayModeOfficial {
		t.Fatalf("official relay status mode = %q, want official", got.Mode)
	}

	rig.handler.RelayManager().DisconnectAndPause()
	if got := getStatus(); got.State != appchannel.RelayStatePaused {
		t.Fatalf("after pause state = %q, want paused", got.State)
	}

	if err := rig.handler.ApplyRelayConfig(officialCfg); err != nil {
		t.Fatalf("ApplyRelayConfig unchanged: %v", err)
	}
	if got := getStatus(); got.State != appchannel.RelayStatePaused {
		t.Fatalf("unchanged relay config must leave pause in place, got state=%q", got.State)
	}

	customCfg := officialCfg
	customCfg.URL = "wss://custom.relay.example"
	if err := rig.handler.ApplyRelayConfig(customCfg); err != nil {
		t.Fatalf("ApplyRelayConfig custom: %v", err)
	}
	if got := getStatus(); got.Mode != appchannel.RelayModeCustom || got.State == appchannel.RelayStatePaused {
		t.Fatalf("changed relay config must resume and switch mode=custom, got %+v", got)
	}

	if err := rig.handler.ApplyPhoneAddress("https://phone.example.com"); err != nil {
		t.Fatalf("ApplyPhoneAddress: %v", err)
	}
	if got := getStatus(); got.Mode != appchannel.RelayModeAddress || !got.Enabled || got.RelayURL != "wss://custom.relay.example" {
		t.Fatalf("with address + fallback relay, status must show mode=address and relay info, got %+v", got)
	}
}

func TestDeviceRevokeClosesDirectAndRelayWSWithinOneSecondAndRefreshesVia(t *testing.T) {
	t.Parallel()

	h := startRelayTestHarness(t, "", nil)
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	routeID, err := h.identity.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID: %v", err)
	}
	xPriv, err := h.identity.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519: %v", err)
	}
	rpk := xPriv.PublicKey().Bytes()

	devID, devToken := pairDeviceDirect(ctx, t, h.store, h.resolver, "Revoke Phone")

	wsURL := "ws" + strings.TrimPrefix(h.directHTTP.URL, "http") + "/v1/app/realtime"
	directWS, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + devToken}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("direct WS dial: %v", err)
	}
	defer func() { _ = directWS.CloseNow() }()

	relayClient := dialE2EERelayClient(ctx, t, h.relayWSURL, routeID, rpk)
	defer relayClient.close()

	status, _, _, err := relayClient.doHTTP(ctx, http.MethodGet, "/v1/app/personas", map[string][]string{
		"Authorization": {"Bearer " + devToken},
	}, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("relay HTTP before revoke: status=%d err=%v", status, err)
	}

	devRec, found, err := h.store.GetDevice(ctx, devID)
	if err != nil || !found || devRec.Via != appdevice.PairingViaRelay {
		t.Fatalf("expected device via to refresh to relay, got %+v found=%v err=%v", devRec, found, err)
	}

	relayWSStream, err := relayClient.mux.OpenWS(ctx, relayproto.OpenWSPayload{
		Path: "/v1/app/realtime",
		Headers: map[string][]string{
			"Authorization": {"Bearer " + devToken},
		},
	})
	if err != nil {
		t.Fatalf("relay WS open: %v", err)
	}

	directClosed := make(chan error, 1)
	go func() {
		for {
			_, _, rErr := directWS.Read(ctx)
			if rErr != nil {
				directClosed <- rErr
				return
			}
		}
	}()
	relayWSClosed := make(chan error, 1)
	go func() {
		for {
			_, rErr := relayWSStream.ReadWSMessage(ctx)
			if rErr != nil {
				relayWSClosed <- rErr
				return
			}
		}
	}()

	start := time.Now()
	if _, err := h.store.RevokeDevice(ctx, devID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}

	select {
	case dErr := <-directClosed:
		if time.Since(start) > time.Second {
			t.Fatalf("direct WS closed too slowly: %v", time.Since(start))
		}
		if websocket.CloseStatus(dErr) != appchannel.WSCloseDeviceRevoked {
			t.Fatalf("direct WS close status = %v (err=%v), want %d", websocket.CloseStatus(dErr), dErr, appchannel.WSCloseDeviceRevoked)
		}
	case <-time.After(time.Second):
		t.Fatal("direct WS did not close within 1 second of revoke")
	}

	select {
	case <-relayWSClosed:
		if time.Since(start) > time.Second {
			t.Fatalf("relay WS closed too slowly: %v", time.Since(start))
		}
	case <-time.After(time.Second):
		t.Fatal("relay WS did not close within 1 second of revoke")
	}

	select {
	case <-relayClient.mux.Done():
	case <-time.After(time.Second):
		t.Fatal("relay mux session did not close within 1 second of revoke")
	}

	reqAfter, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.directHTTP.URL+"/v1/app/personas", http.NoBody)
	reqAfter.Header.Set("Authorization", "Bearer "+devToken)
	respAfter, err := http.DefaultClient.Do(reqAfter)
	if err != nil {
		t.Fatalf("HTTP after revoke: %v", err)
	}
	_ = respAfter.Body.Close()
	if respAfter.StatusCode != http.StatusUnauthorized {
		t.Fatalf("credential after revoke got status=%d, want 401", respAfter.StatusCode)
	}
}

func TestRelayProbeAndApplyWakesRunFromBackoffSleep(t *testing.T) {
	t.Parallel()

	var accepting atomic.Bool
	var dialAttempts atomic.Int64

	rCfg := relayserver.DefaultConfig()
	rCfg.RateBytesPerSec = 50 << 20
	rCfg.BurstBytes = 50 << 20
	rCfg.PublicHost = "127.0.0.1"

	var rSrv *relayserver.Server
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/daemon" {
			dialAttempts.Add(1)
			if !accepting.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		rSrv.Handler().ServeHTTP(w, r)
	}))
	ts.Start()
	t.Cleanup(ts.Close)

	rCfg.PublicHost = strings.TrimPrefix(ts.URL, "http://")
	var err error
	rSrv, err = relayserver.New(&rCfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	relayWSURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		cfgCopy := *opts.Config
		cfgCopy.Relay = appchannel.DefaultRelayConfig()
		cfgCopy.Relay.Enabled = true
		cfgCopy.Relay.URL = relayWSURL
		cfgCopy.Relay.ReconnectMinBackoff = configkit.Duration(30 * time.Second)
		cfgCopy.Relay.ReconnectMaxBackoff = configkit.Duration(30 * time.Second)
		opts.Config = &cfgCopy
	})

	runCtx, stopRun := context.WithCancel(context.WithoutCancel(t.Context()))
	var runWG sync.WaitGroup
	runWG.Add(1)
	go func() {
		defer runWG.Done()
		_ = rig.handler.RelayManager().Run(runCtx)
	}()
	t.Cleanup(func() {
		stopRun()
		runWG.Wait()
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := rig.handler.RelayManager().Status()
		if dialAttempts.Load() >= 1 && st.State == appchannel.RelayStateReconnecting && st.LastError != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := dialAttempts.Load(); got < 1 {
		t.Fatalf("expected at least 1 initial failed dial attempt, got %d", got)
	}
	if st := rig.handler.RelayManager().Status(); st.State != appchannel.RelayStateReconnecting || st.LastError == "" {
		t.Fatalf("expected reconnecting state with last error before backoff sleep, got %+v", st)
	}
	time.Sleep(50 * time.Millisecond)

	accepting.Store(true)
	probeCtx, cancelProbe := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelProbe()

	var commits atomic.Int32
	start := time.Now()
	if err := rig.handler.RelayManager().ProbeAndApply(probeCtx, relayWSURL, func(context.Context) error {
		commits.Add(1)
		return nil
	}); err != nil {
		t.Fatalf("ProbeAndApply during backoff sleep failed after %v: %v", time.Since(start), err)
	}
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("ProbeAndApply took %v, expected immediate wake out of 30s backoff sleep", elapsed)
	}
	if commits.Load() != 1 {
		t.Fatalf("commitFn calls = %d, want 1", commits.Load())
	}
	if st := rig.handler.RelayManager().Status(); st.State != appchannel.RelayStateConnected {
		t.Fatalf("relay state after ProbeAndApply = %q, want connected", st.State)
	}
	if got := dialAttempts.Load(); got != 2 {
		t.Fatalf("dial attempts = %d, want 2 (1 initial failed + 1 woken coalesced dial, no duplicate probe)", got)
	}
	if online := rSrv.Metrics().DaemonsOnline(); online != 1 {
		t.Fatalf("daemons online = %d, want 1", online)
	}
}
