package devices_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestWebLoginCLIOperationAndRedemption(t *testing.T) {
	t.Parallel()
	rig := newTestDevicesRig(t)
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       rig.db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return rig.mod.Bindings() },
	})

	cliCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}
	chatCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	if _, err := opRig.Registry.Invoke(t.Context(), "web.login", &operation.Call{
		Caller: chatCaller,
		Input:  json.RawMessage(`{}`),
	}); err == nil {
		t.Fatalf("expected web.login to be rejected on SurfaceChat")
	}

	res, err := opRig.Registry.Invoke(t.Context(), "web.login", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke(web.login): %v", err)
	}
	var payload struct {
		Code      string `json:"code"`
		LoginURL  string `json:"login_url"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		t.Fatalf("unmarshal web.login result: %v", err)
	}
	if len(payload.Code) != 17 || payload.Code[8] != '-' {
		t.Fatalf("unexpected recovery code format: %q", payload.Code)
	}
	if !strings.HasSuffix(payload.LoginURL, "/login?mode=recovery") {
		t.Fatalf("unexpected login_url: %q", payload.LoginURL)
	}
	if strings.Contains(payload.LoginURL, payload.Code) {
		t.Fatalf("login_url must never embed the recovery code: %q", payload.LoginURL)
	}
	if _, err := time.Parse(time.RFC3339, payload.ExpiresAt); err != nil {
		t.Fatalf("invalid expires_at %q: %v", payload.ExpiresAt, err)
	}

	redeemed, err := rig.store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:       payload.Code,
		UserAgent:  "Chrome/125.0 Linux",
		RemoteAddr: "127.0.0.1:4444",
	})
	if err != nil {
		t.Fatalf("RedeemWebCLILoginCode: %v", err)
	}
	if redeemed.Device.Platform != appdevice.PlatformWeb || redeemed.Device.HasCapability(appdevice.CapabilityNodes) {
		t.Fatalf("unexpected redeemed device: %+v", redeemed.Device)
	}
	if redeemed.CreatedSession.Session.LoginMethod != appdevice.WebLoginMethodCLI {
		t.Fatalf("login_method = %q, want cli", redeemed.CreatedSession.Session.LoginMethod)
	}

	rendered := runDevicesCLI(t, opRig.Registry, "web", "login")
	if !strings.Contains(rendered, "/login?mode=recovery") {
		t.Fatalf("CLI `aura web login` output missing login_url: %q", rendered)
	}
}
