package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestRelayLifecycleRestartBindingRevocationLatchedPanicAndHotReload(t *testing.T) {
	t.Parallel()

	h := startRelayTestHarness(t, "", nil)
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	routeBefore, err := h.identity.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID before restart: %v", err)
	}
	xPrivBefore, err := h.identity.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519 before restart: %v", err)
	}
	rpkBefore := xPrivBefore.PublicKey().Bytes()

	devAID, devAToken := pairDeviceDirect(ctx, t, h.store, h.resolver, "Phone A")
	devBID, devBToken := pairDeviceDirect(ctx, t, h.store, h.resolver, "Phone B")
	_ = devBID

	clientA := dialE2EERelayClient(ctx, t, h.relayWSURL, routeBefore, rpkBefore)
	status, _, _, err := clientA.doHTTP(ctx, http.MethodGet, "/v1/app/relay/status", map[string][]string{
		"Authorization": {"Bearer " + devAToken},
	}, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("initial status over relay: status=%d err=%v", status, err)
	}

	status, _, _, err = clientA.doHTTP(ctx, http.MethodGet, "/v1/app/relay/status", map[string][]string{
		"Authorization": {"Bearer " + devBToken},
	}, nil)
	if err != nil || status != http.StatusForbidden {
		t.Fatalf("expected 403 when reusing relay session for different dev.ID, got status=%d err=%v", status, err)
	}
	clientA.close()

	h.stopDaemon()
	h.startDaemon(t, "", true)
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

	routeAfter, err := h.identity.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID after restart: %v", err)
	}
	xPrivAfter, err := h.identity.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519 after restart: %v", err)
	}
	if routeAfter != routeBefore || !bytes.Equal(xPrivAfter.PublicKey().Bytes(), rpkBefore) {
		t.Fatal("relay route_id or static x25519 key changed across daemon restart")
	}

	resumedA := dialE2EERelayClient(ctx, t, h.relayWSURL, routeAfter, rpkBefore)
	defer resumedA.close()
	resumedB := dialE2EERelayClient(ctx, t, h.relayWSURL, routeAfter, rpkBefore)
	defer resumedB.close()

	status, _, _, err = resumedA.doHTTP(ctx, http.MethodGet, "/v1/app/personas", map[string][]string{"Authorization": {"Bearer " + devAToken}}, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("resumed client A failed after restart: status=%d err=%v", status, err)
	}
	status, _, _, err = resumedB.doHTTP(ctx, http.MethodGet, "/v1/app/personas", map[string][]string{"Authorization": {"Bearer " + devBToken}}, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("resumed client B failed after restart: status=%d err=%v", status, err)
	}

	revokeStart := time.Now()
	h.handler.CloseDeviceConnections(devAID)
	select {
	case <-resumedA.mux.Done():
	case <-time.After(time.Second):
		t.Fatal("CloseDeviceConnections did not close bound relay session A")
	}
	if elapsed := time.Since(revokeStart); elapsed > 50*time.Millisecond {
		t.Logf("revocation close elapsed %v", elapsed)
	}

	status, _, _, err = resumedB.doHTTP(ctx, http.MethodGet, "/v1/app/personas", map[string][]string{"Authorization": {"Bearer " + devBToken}}, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("unrelated client B should stay healthy after revoking A: status=%d err=%v", status, err)
	}

	panicStart := time.Now()
	panicReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.directHTTP.URL+"/v1/app/relay/disconnect", http.NoBody)
	if err != nil {
		t.Fatalf("new disconnect req: %v", err)
	}
	panicReq.Header.Set("Authorization", "Bearer "+devBToken)
	panicResp, err := http.DefaultClient.Do(panicReq)
	if err != nil {
		t.Fatalf("POST /v1/app/relay/disconnect: %v", err)
	}
	panicElapsed := time.Since(panicStart)
	var discOut appchannel.RelayDisconnectResponse
	if err := json.NewDecoder(panicResp.Body).Decode(&discOut); err != nil {
		_ = panicResp.Body.Close()
		t.Fatalf("decode disconnect response: %v", err)
	}
	_ = panicResp.Body.Close()

	if panicResp.StatusCode != http.StatusOK || !discOut.Disconnected || discOut.State != appchannel.RelayStatePaused || discOut.ClosedSessions < 1 {
		t.Fatalf("unexpected panic disconnect response: status=%d body=%+v", panicResp.StatusCode, discOut)
	}
	if panicElapsed > 500*time.Millisecond {
		t.Fatalf("panic disconnect took %v, want < 500ms", panicElapsed)
	}
	if panicElapsed > 50*time.Millisecond {
		t.Logf("panic disconnect elapsed %v", panicElapsed)
	}

	select {
	case <-resumedB.mux.Done():
	case <-time.After(time.Second):
		t.Fatal("client B was not severed on panic disconnect")
	}

	time.Sleep(1200 * time.Millisecond)
	if got := h.handler.RelayManager().Status().State; got != appchannel.RelayStatePaused {
		t.Fatalf("relay state drifted from latched paused during backoff window: got %q", got)
	}
	if online := h.relaySrv.Metrics().DaemonsOnline(); online != 0 {
		t.Fatalf("relay server still shows %d daemons online while paused", online)
	}

	recReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.directHTTP.URL+"/v1/app/relay/reconnect", http.NoBody)
	if err != nil {
		t.Fatalf("new reconnect req: %v", err)
	}
	recReq.Header.Set("Authorization", "Bearer "+devBToken)
	recResp, err := http.DefaultClient.Do(recReq)
	if err != nil {
		t.Fatalf("POST /v1/app/relay/reconnect: %v", err)
	}
	var recOut appchannel.RelayReconnectResponse
	_ = json.NewDecoder(recResp.Body).Decode(&recOut)
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK || !recOut.Reconnecting {
		t.Fatalf("unexpected reconnect response: status=%d body=%+v", recResp.StatusCode, recOut)
	}
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

	disabledCfg := h.handler.RelayManager().CurrentConfig()
	disabledCfg.Enabled = false
	if err := h.handler.ApplyRelayConfig(disabledCfg); err != nil {
		t.Fatalf("hot-reload disable relay: %v", err)
	}
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateDisabled, 5*time.Second)

	recDisabledReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, h.directHTTP.URL+"/v1/app/relay/reconnect", http.NoBody)
	recDisabledReq.Header.Set("Authorization", "Bearer "+devBToken)
	recDisabledResp, err := http.DefaultClient.Do(recDisabledReq)
	if err != nil {
		t.Fatalf("POST /v1/app/relay/reconnect when disabled: %v", err)
	}
	_ = recDisabledResp.Body.Close()
	if recDisabledResp.StatusCode != http.StatusConflict {
		t.Fatalf("reconnect while disabled status = %d, want 409", recDisabledResp.StatusCode)
	}

	enabledCfg := disabledCfg
	enabledCfg.Enabled = true
	if err := h.handler.ApplyRelayConfig(enabledCfg); err != nil {
		t.Fatalf("hot-reload enable relay: %v", err)
	}
	waitRelayState(t, h.handler.RelayManager(), appchannel.RelayStateConnected, 5*time.Second)

	if err := configcontrol.ValidateGlobalPatchMap(map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"relay": map[string]any{"enabled": true},
			},
		},
	}, nil); !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("expected mesh_scope_violation for global patch on channels.app.relay, got %v", err)
	}
}
