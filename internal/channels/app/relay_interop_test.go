package appchannel_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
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
